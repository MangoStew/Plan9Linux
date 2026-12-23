//go:build nested

/*
 * Nested backend (development only): p9wm's screen is one xdg-shell window
 * in the current Wayland desktop. wl_shm buffers, wl_seat pointer and
 * keyboard (xkbcommon), key repeat, and the cursor as a cursor surface.
 */
#define _GNU_SOURCE
#include <errno.h>
#include <fcntl.h>
#include <poll.h>
#include <linux/input-event-codes.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mman.h>
#include <unistd.h>
#include <wayland-client.h>
#include <xkbcommon/xkbcommon.h>
#include "xdg-shell-client-protocol.h"
#include "p9wm.h"

typedef struct Buf Buf;
struct Buf {
	struct wl_buffer *wb;
	uint32_t *pix;
	int w, h, size;
	int busy;
	int dx0, dy0, dx1, dy1;	/* not yet copied here */
};

static struct {
	struct wl_display *d;
	struct wl_registry *reg;
	struct wl_compositor *comp;
	struct wl_shm *shm;
	struct xdg_wm_base *wm;
	struct wl_seat *seat;
	struct wl_pointer *ptr;
	struct wl_keyboard *kbd;
	struct wl_surface *surf;
	struct xdg_surface *xs;
	struct xdg_toplevel *top;
	struct wl_surface *cursurf;
	struct wl_buffer *curbuf;
	int curhx, curhy;
	uint32_t enterserial;
	int configured;
	int w, h;		/* current size */
	int nw, nh;		/* size from the last configure */
	Buf buf[2];
	int framepending;
	struct wl_callback *frame;
	/* input */
	int mx, my, buttons;
	struct xkb_context *xkb;
	struct xkb_keymap *keymap;
	struct xkb_state *xstate;
	int altdown;
	int reprate, repdelay;
	uint32_t repkey;	/* keycode repeating, 0 none */
	int reprune, repbase, repmods;
	uint32_t repnext;	/* msec */
	int reading;
	/* clipboard */
	struct wl_data_device_manager *ddm;
	struct wl_data_device *dd;
	struct wl_data_offer *offer;	/* the current selection, if not ours */
	struct wl_data_offer *drag;	/* what is dragged over us: not taken */
	int offertext;			/* it has text/plain;charset=utf-8 */
	struct wl_data_source *source;	/* ours, while we own the selection */
	char *snarf;
	uint32_t serial;		/* last input serial, for set_selection */
} nd;

static int
shmfd(int size)
{
	int fd;

	fd = memfd_create("p9wm", MFD_CLOEXEC);
	if(fd < 0)
		return -1;
	if(ftruncate(fd, size) < 0){
		close(fd);
		return -1;
	}
	return fd;
}

static void
buf_release(void *data, struct wl_buffer *wb)
{
	Buf *b = data;

	(void)wb;
	b->busy = 0;
}

static const struct wl_buffer_listener buf_listener = { buf_release };

static void
freebuf(Buf *b)
{
	if(b->wb)
		wl_buffer_destroy(b->wb);
	if(b->pix)
		munmap(b->pix, b->size);
	memset(b, 0, sizeof *b);
}

static int
allocbuf(Buf *b, int w, int h)
{
	struct wl_shm_pool *pool;
	int fd;

	freebuf(b);
	b->size = w*h*4;
	fd = shmfd(b->size);
	if(fd < 0)
		return -1;
	b->pix = mmap(NULL, b->size, PROT_READ|PROT_WRITE, MAP_SHARED, fd, 0);
	if(b->pix == MAP_FAILED){
		b->pix = NULL;
		close(fd);
		return -1;
	}
	pool = wl_shm_create_pool(nd.shm, fd, b->size);
	b->wb = wl_shm_pool_create_buffer(pool, 0, w, h, w*4, WL_SHM_FORMAT_XRGB8888);
	wl_shm_pool_destroy(pool);
	close(fd);
	wl_buffer_add_listener(b->wb, &buf_listener, b);
	b->w = w;
	b->h = h;
	b->dx0 = 0; b->dy0 = 0; b->dx1 = w; b->dy1 = h;
	return 0;
}

/* ---- xdg-shell ---- */

static void
wm_ping(void *data, struct xdg_wm_base *wm, uint32_t serial)
{
	(void)data;
	xdg_wm_base_pong(wm, serial);
}

static const struct xdg_wm_base_listener wm_listener = { wm_ping };

static void
xs_configure(void *data, struct xdg_surface *xs, uint32_t serial)
{
	int i, w, h;

	(void)data;
	xdg_surface_ack_configure(xs, serial);
	w = nd.nw > 0 ? nd.nw : nd.w;
	h = nd.nh > 0 ? nd.nh : nd.h;
	if(!nd.configured || w != nd.w || h != nd.h){
		nd.w = w;
		nd.h = h;
		for(i = 0; i < 2; i++)
			if(allocbuf(&nd.buf[i], w, h) < 0){
				fprintf(stderr, "p9wm: shm buffer: %s\n", strerror(errno));
				core_quit();
				return;
			}
		core_resize(w, h);
	}
	nd.configured = 1;
}

static const struct xdg_surface_listener xs_listener = { xs_configure };

static void
top_configure(void *data, struct xdg_toplevel *t, int32_t w, int32_t h, struct wl_array *states)
{
	(void)data; (void)t; (void)states;
	nd.nw = w;
	nd.nh = h;
}

static void
top_close(void *data, struct xdg_toplevel *t)
{
	(void)data; (void)t;
	core_quit();
}

static void
top_bounds(void *data, struct xdg_toplevel *t, int32_t w, int32_t h)
{
	(void)data; (void)t; (void)w; (void)h;
}

static void
top_caps(void *data, struct xdg_toplevel *t, struct wl_array *caps)
{
	(void)data; (void)t; (void)caps;
}

static const struct xdg_toplevel_listener top_listener = {
	top_configure, top_close, top_bounds, top_caps,
};

static void
frame_done(void *data, struct wl_callback *cb, uint32_t t)
{
	(void)data; (void)t;
	wl_callback_destroy(cb);
	nd.frame = NULL;
	nd.framepending = 0;
}

static const struct wl_callback_listener frame_listener = { frame_done };

/* ---- pointer ---- */

static int
keymods(struct xkb_state *x)
{
	int m;

	m = 0;
	if(xkb_state_mod_name_is_active(x, XKB_MOD_NAME_SHIFT, XKB_STATE_MODS_EFFECTIVE) > 0) m |= Mshift;
	if(xkb_state_mod_name_is_active(x, XKB_MOD_NAME_CTRL, XKB_STATE_MODS_EFFECTIVE) > 0) m |= Mctl;
	if(xkb_state_mod_name_is_active(x, XKB_MOD_NAME_ALT, XKB_STATE_MODS_EFFECTIVE) > 0) m |= Malt;
	if(xkb_state_mod_name_is_active(x, XKB_MOD_NAME_LOGO, XKB_STATE_MODS_EFFECTIVE) > 0) m |= Msuper;
	return m;
}

/* The modifiers now; none before the first keymap. */
static int
heldmods(void)
{
	return nd.xstate ? keymods(nd.xstate) : 0;
}

static void
setcursor_now(void)
{
	if(nd.ptr && nd.cursurf && nd.enterserial)
		wl_pointer_set_cursor(nd.ptr, nd.enterserial, nd.cursurf, nd.curhx, nd.curhy);
}

static void
p_enter(void *data, struct wl_pointer *p, uint32_t serial, struct wl_surface *s, wl_fixed_t x, wl_fixed_t y)
{
	(void)data; (void)p; (void)s;
	nd.enterserial = serial;
	setcursor_now();
	nd.mx = wl_fixed_to_int(x);
	nd.my = wl_fixed_to_int(y);
	core_mouse(nd.mx, nd.my, nd.buttons, heldmods(), wm_msec());
}

static void
p_leave(void *data, struct wl_pointer *p, uint32_t serial, struct wl_surface *s)
{
	(void)data; (void)p; (void)serial; (void)s;
}

static void
p_motion(void *data, struct wl_pointer *p, uint32_t t, wl_fixed_t x, wl_fixed_t y)
{
	(void)data; (void)p;
	nd.mx = wl_fixed_to_int(x);
	nd.my = wl_fixed_to_int(y);
	core_mouse(nd.mx, nd.my, nd.buttons, heldmods(), t);
}

static void
p_button(void *data, struct wl_pointer *p, uint32_t serial, uint32_t t, uint32_t button, uint32_t state)
{
	int b;

	(void)data; (void)p;
	nd.serial = serial;
	switch(button){
	case BTN_LEFT: b = 1; break;
	case BTN_MIDDLE: b = 2; break;
	case BTN_RIGHT: b = 4; break;
	default: return;
	}
	nd.altdown = 0;	/* alt-click is not Alt alone */
	if(state == WL_POINTER_BUTTON_STATE_PRESSED)
		nd.buttons |= b;
	else
		nd.buttons &= ~b;
	core_mouse(nd.mx, nd.my, nd.buttons, heldmods(), t);
}

/* What comes until the frame is one movement. */
static struct {
	double d[2];		/* by wl_pointer's axis: down, right */
	int source, any;
	uint32_t t;
} ax;

static void
p_axis(void *data, struct wl_pointer *p, uint32_t t, uint32_t axis, wl_fixed_t v)
{
	(void)data;
	if(axis > 1)
		return;
	if(ax.d[axis] == 0)	/* else in notches, by p_axis_discrete */
		ax.d[axis] = wl_fixed_to_double(v);
	ax.any = 1;
	ax.t = t;
	if(wl_pointer_get_version(p) < WL_POINTER_FRAME_SINCE_VERSION){
		core_scroll(ax.d[1], ax.d[0], Swheel, t);
		memset(&ax, 0, sizeof ax);
	}
}

static void
p_frame(void *d, struct wl_pointer *p)
{
	(void)d; (void)p;
	if(ax.any)
		core_scroll(ax.d[1], ax.d[0], ax.source == WL_POINTER_AXIS_SOURCE_FINGER ? Sfinger :
			ax.source == WL_POINTER_AXIS_SOURCE_CONTINUOUS ? Scontinuous : Swheel, ax.t);
	memset(&ax, 0, sizeof ax);
}

static void p_axis_source(void *d, struct wl_pointer *p, uint32_t s) { (void)d; (void)p; ax.source = s; }
static void p_axis_stop(void *d, struct wl_pointer *p, uint32_t t, uint32_t a) { (void)d; (void)p; (void)a; ax.any = 1; ax.t = t; }
static void p_axis_discrete(void *d, struct wl_pointer *p, uint32_t a, int32_t v) { (void)d; (void)p; if(a < 2) ax.d[a] = 15*v; }

static const struct wl_pointer_listener ptr_listener = {
	p_enter, p_leave, p_motion, p_button, p_axis,
	p_frame, p_axis_source, p_axis_stop, p_axis_discrete,
};

/* ---- keyboard ---- */

static void
k_keymap(void *data, struct wl_keyboard *k, uint32_t format, int fd, uint32_t size)
{
	char *s;

	(void)data; (void)k;
	if(format != WL_KEYBOARD_KEYMAP_FORMAT_XKB_V1){
		close(fd);
		return;
	}
	s = mmap(NULL, size, PROT_READ, MAP_PRIVATE, fd, 0);
	close(fd);
	if(s == MAP_FAILED)
		return;
	if(nd.xstate)
		xkb_state_unref(nd.xstate);
	if(nd.keymap)
		xkb_keymap_unref(nd.keymap);
	nd.keymap = xkb_keymap_new_from_string(nd.xkb, s, XKB_KEYMAP_FORMAT_TEXT_V1, 0);
	munmap(s, size);
	nd.xstate = nd.keymap ? xkb_state_new(nd.keymap) : NULL;
	if(nd.keymap)
		core_setkeymap(xkb_keymap_get_as_string(nd.keymap, XKB_KEYMAP_FORMAT_TEXT_V1));
}

static void
k_enter(void *data, struct wl_keyboard *k, uint32_t serial, struct wl_surface *s, struct wl_array *keys)
{
	(void)data; (void)k; (void)s; (void)keys;
	nd.serial = serial;
}

static void
k_leave(void *data, struct wl_keyboard *k, uint32_t serial, struct wl_surface *s)
{
	(void)data; (void)k; (void)serial; (void)s;
	nd.repkey = 0;
	nd.altdown = 0;
	core_focusout();
}

/* keysym to Plan 9 rune, as plan9port's x11 devdraw does; -1 = none */
static int
torune(xkb_keysym_t k, uint32_t utf)
{
	switch(k){
	case XKB_KEY_BackSpace: return P9_Kbs;
	case XKB_KEY_Tab: case XKB_KEY_ISO_Left_Tab: return '\t';
	case XKB_KEY_Escape: return P9_Kesc;
	case XKB_KEY_Delete: case XKB_KEY_KP_Delete: return P9_Kdel;
	case XKB_KEY_Return: case XKB_KEY_KP_Enter: return '\n';
	case XKB_KEY_Linefeed: return '\r';
	case XKB_KEY_Home: case XKB_KEY_KP_Home: return P9_Khome;
	case XKB_KEY_End: case XKB_KEY_KP_End: return P9_Kend;
	case XKB_KEY_Left: case XKB_KEY_KP_Left: return P9_Kleft;
	case XKB_KEY_Right: case XKB_KEY_KP_Right: return P9_Kright;
	case XKB_KEY_Up: case XKB_KEY_KP_Up: return P9_Kup;
	case XKB_KEY_Down: case XKB_KEY_KP_Down: return P9_Kdown;
	case XKB_KEY_Page_Up: case XKB_KEY_KP_Page_Up: return P9_Kpgup;
	case XKB_KEY_Page_Down: case XKB_KEY_KP_Page_Down: return P9_Kpgdown;
	case XKB_KEY_Insert: case XKB_KEY_KP_Insert: return P9_Kins;
	case XKB_KEY_Print: return P9_Kprint;
	case XKB_KEY_XF86AudioPrev: return P9_Kprev;
	case XKB_KEY_XF86AudioNext: return P9_Knext;
	case XKB_KEY_XF86AudioPlay: case XKB_KEY_XF86AudioPause: return P9_Kplay;
	case XKB_KEY_XF86AudioLowerVolume: return P9_Kvoldn;
	case XKB_KEY_XF86AudioRaiseVolume: return P9_Kvolup;
	case XKB_KEY_XF86AudioMute: return P9_Kmute;
	case XKB_KEY_XF86AudioMicMute: return P9_Kmicmute;
	case XKB_KEY_XF86MonBrightnessDown: return P9_Kbrtdn;
	case XKB_KEY_XF86MonBrightnessUp: return P9_Kbrtup;
	}
	if(k >= XKB_KEY_F1 && k <= XKB_KEY_F12)
		return P9_KF | (k - XKB_KEY_F1 + 1);
	if(utf == 0)
		return -1;
	return utf;
}

/* The key's level-0 symbol as a rune (j for J, 1 for !): for bindings. */
static int
basekey(struct xkb_keymap *km, struct xkb_state *x, uint32_t code)
{
	const xkb_keysym_t *syms;
	xkb_layout_index_t l;

	l = xkb_state_key_get_layout(x, code);
	if(xkb_keymap_key_get_syms_by_level(km, code, l, 0, &syms) < 1)
		return -1;
	switch(syms[0]){	/* they type nothing, but /wm/kbd tells of them */
	case XKB_KEY_Shift_L: case XKB_KEY_Shift_R: return P9_Kshift;
	case XKB_KEY_Control_L: case XKB_KEY_Control_R: return P9_Kctl;
	case XKB_KEY_Alt_L: case XKB_KEY_Alt_R: case XKB_KEY_Meta_L: case XKB_KEY_Meta_R: return P9_Kalt;
	case XKB_KEY_ISO_Level3_Shift: return P9_Kaltgr;
	case XKB_KEY_Super_L: case XKB_KEY_Super_R: return P9_Kmod4;
	}
	return torune(syms[0], xkb_keysym_to_utf32(syms[0]));
}

static int
isalt(xkb_keysym_t k)
{
	return k == XKB_KEY_Alt_L || k == XKB_KEY_Alt_R || k == XKB_KEY_Meta_L ||
		k == XKB_KEY_Meta_R || k == XKB_KEY_Multi_key;
}

static void
k_key(void *data, struct wl_keyboard *kb, uint32_t serial, uint32_t t, uint32_t key, uint32_t state)
{
	xkb_keysym_t k;
	uint32_t code, utf;
	int r, base, mods;

	(void)data; (void)kb; (void)t;
	nd.serial = serial;
	if(nd.xstate == NULL)
		return;
	code = key + 8;
	k = xkb_state_key_get_one_sym(nd.xstate, code);
	if(state == WL_KEYBOARD_KEY_STATE_RELEASED){
		core_keycode(key, 0, -1, -1, 0);
		if(nd.repkey == code)
			nd.repkey = 0;
		if(isalt(k) && nd.altdown){	/* Alt alone: compose, as plan9port */
			nd.altdown = 0;
			core_key(P9_Kalt, P9_Kalt, 0);
		}
		return;
	}
	base = basekey(nd.keymap, nd.xstate, code);
	if(isalt(k)){
		core_keycode(key, 1, -1, base, 0);
		nd.altdown = 1;
		return;
	}
	nd.altdown = 0;
	utf = xkb_state_key_get_utf32(nd.xstate, code);	/* applies Ctrl */
	r = torune(k, utf);
	if(r < 0){
		core_keycode(key, 1, -1, base, 0);
		return;
	}
	if(base < 0)
		base = r;
	mods = keymods(nd.xstate);
	core_keycode(key, 1, r, base, mods);
	if(nd.reprate > 0 && xkb_keymap_key_repeats(nd.keymap, code)){
		nd.repkey = code;
		nd.reprune = r;
		nd.repbase = base;
		nd.repmods = mods;
		nd.repnext = wm_msec() + nd.repdelay;
	}
}

static void
k_mods(void *data, struct wl_keyboard *k, uint32_t serial, uint32_t dep, uint32_t lat, uint32_t lock, uint32_t group)
{
	(void)data; (void)k; (void)serial;
	if(nd.xstate)
		xkb_state_update_mask(nd.xstate, dep, lat, lock, 0, 0, group);
}

static void
k_repeat(void *data, struct wl_keyboard *k, int32_t rate, int32_t delay)
{
	(void)data; (void)k;
	nd.reprate = rate;
	if(rate <= 0)
		nd.repkey = 0;
	nd.repdelay = delay;
}

static const struct wl_keyboard_listener kbd_listener = {
	k_keymap, k_enter, k_leave, k_key, k_mods, k_repeat,
};


/* ---- clipboard: snarf <-> the desktop's selection ---- */

static const char textmime[] = "text/plain;charset=utf-8";

static void
offer_mime(void *data, struct wl_data_offer *o, const char *mime)
{
	(void)data;
	/* mime events come before selection(): mark the offer itself */
	if(strcmp(mime, textmime) == 0)
		wl_data_offer_set_user_data(o, (void*)1);
}

static void offer_actions(void *d, struct wl_data_offer *o, uint32_t a) { (void)d; (void)o; (void)a; }
static void offer_action(void *d, struct wl_data_offer *o, uint32_t a) { (void)d; (void)o; (void)a; }

static const struct wl_data_offer_listener offer_listener = { offer_mime, offer_actions, offer_action };

static void
dd_offer(void *data, struct wl_data_device *dd, struct wl_data_offer *o)
{
	(void)data; (void)dd;
	wl_data_offer_add_listener(o, &offer_listener, NULL);
}

static void
dd_selection(void *data, struct wl_data_device *dd, struct wl_data_offer *o)
{
	(void)data; (void)dd;
	if(nd.offer)
		wl_data_offer_destroy(nd.offer);
	nd.offer = o;
	nd.offertext = o && wl_data_offer_get_user_data(o) != NULL;
}

static void
dd_leave(void *d, struct wl_data_device *dd)
{
	(void)d; (void)dd;
	if(nd.drag)
		wl_data_offer_destroy(nd.drag);
	nd.drag = NULL;
}

static void
dd_enter(void *d, struct wl_data_device *dd, uint32_t s, struct wl_surface *sf, wl_fixed_t x, wl_fixed_t y, struct wl_data_offer *o)
{
	(void)s; (void)sf; (void)x; (void)y;
	dd_leave(d, dd);
	nd.drag = o;
}

static void dd_motion(void *d, struct wl_data_device *dd, uint32_t t, wl_fixed_t x, wl_fixed_t y) { (void)d; (void)dd; (void)t; (void)x; (void)y; }

static const struct wl_data_device_listener dd_listener = {
	dd_offer, dd_enter, dd_leave, dd_motion, dd_leave, dd_selection,
};

static void
src_target(void *d, struct wl_data_source *s, const char *m) { (void)d; (void)s; (void)m; }

static void
src_send(void *data, struct wl_data_source *s, const char *mime, int fd)
{
	size_t n, off;
	ssize_t w;

	(void)data; (void)s; (void)mime;
	n = nd.snarf ? strlen(nd.snarf) : 0;
	for(off = 0; off < n; off += w)
		if((w = write(fd, nd.snarf+off, n-off)) <= 0)
			break;
	close(fd);
}

static void
src_cancelled(void *data, struct wl_data_source *s)
{
	(void)data;
	wl_data_source_destroy(s);
	if(nd.source == s)
		nd.source = NULL;
}

static void src_dnd_drop(void *d, struct wl_data_source *s) { (void)d; (void)s; }
static void src_dnd_finished(void *d, struct wl_data_source *s) { (void)d; (void)s; }
static void src_action(void *d, struct wl_data_source *s, uint32_t a) { (void)d; (void)s; (void)a; }

static const struct wl_data_source_listener src_listener = {
	src_target, src_send, src_cancelled, src_dnd_drop, src_dnd_finished, src_action,
};

/* The desktop's selection as text, NULL if there is none or it is ours. */
static char*
n_getsnarf(void)
{
	int p[2], n, len, cap;
	char *s;
	struct pollfd pf;

	if(nd.source || nd.offer == NULL || !nd.offertext)
		return NULL;
	if(pipe2(p, O_CLOEXEC) < 0)
		return NULL;
	wl_data_offer_receive(nd.offer, textmime, p[1]);
	close(p[1]);
	wl_display_flush(nd.d);
	cap = 4096;
	len = 0;
	s = malloc(cap+1);
	pf.fd = p[0];
	pf.events = POLLIN;
	for(;;){	/* the other client writes; give up after a second of silence */
		if(poll(&pf, 1, 1000) <= 0)
			break;
		if(len == cap){
			cap *= 2;
			s = realloc(s, cap+1);
		}
		n = read(p[0], s+len, cap-len);
		if(n <= 0)
			break;
		len += n;
	}
	close(p[0]);
	s[len] = 0;
	return s;
}

static void
n_putsnarf(const char *text)
{
	if(nd.ddm == NULL || nd.dd == NULL)
		return;
	free(nd.snarf);
	nd.snarf = strdup(text);
	if(nd.source)
		wl_data_source_destroy(nd.source);
	nd.source = wl_data_device_manager_create_data_source(nd.ddm);
	wl_data_source_add_listener(nd.source, &src_listener, NULL);
	wl_data_source_offer(nd.source, textmime);
	wl_data_source_offer(nd.source, "text/plain");
	wl_data_source_offer(nd.source, "UTF8_STRING");
	wl_data_source_offer(nd.source, "TEXT");
	wl_data_device_set_selection(nd.dd, nd.source, nd.serial);
}

/* ---- seat, registry ---- */

static void
seat_caps(void *data, struct wl_seat *s, uint32_t caps)
{
	(void)data;
	if((caps & WL_SEAT_CAPABILITY_POINTER) && nd.ptr == NULL){
		nd.ptr = wl_seat_get_pointer(s);
		wl_pointer_add_listener(nd.ptr, &ptr_listener, NULL);
	}
	if((caps & WL_SEAT_CAPABILITY_KEYBOARD) && nd.kbd == NULL){
		nd.kbd = wl_seat_get_keyboard(s);
		wl_keyboard_add_listener(nd.kbd, &kbd_listener, NULL);
	}
}

static void
seat_name(void *data, struct wl_seat *s, const char *name)
{
	(void)data; (void)s; (void)name;
}

static const struct wl_seat_listener seat_listener = { seat_caps, seat_name };

static void
reg_global(void *data, struct wl_registry *r, uint32_t name, const char *iface, uint32_t version)
{
	(void)data;
	if(strcmp(iface, wl_compositor_interface.name) == 0)
		nd.comp = wl_registry_bind(r, name, &wl_compositor_interface, version < 4 ? version : 4);
	else if(strcmp(iface, wl_shm_interface.name) == 0)
		nd.shm = wl_registry_bind(r, name, &wl_shm_interface, 1);
	else if(strcmp(iface, xdg_wm_base_interface.name) == 0){
		nd.wm = wl_registry_bind(r, name, &xdg_wm_base_interface, 1);
		xdg_wm_base_add_listener(nd.wm, &wm_listener, NULL);
	}else if(strcmp(iface, wl_data_device_manager_interface.name) == 0)
		nd.ddm = wl_registry_bind(r, name, &wl_data_device_manager_interface, version < 3 ? version : 3);
	else if(strcmp(iface, wl_seat_interface.name) == 0 && nd.seat == NULL){
		nd.seat = wl_registry_bind(r, name, &wl_seat_interface, version < 5 ? version : 5);
		wl_seat_add_listener(nd.seat, &seat_listener, NULL);
	}
}

static void
reg_remove(void *data, struct wl_registry *r, uint32_t name)
{
	(void)data; (void)r; (void)name;
}

static const struct wl_registry_listener reg_listener = { reg_global, reg_remove };

/* ---- Backend ---- */

static int
n_init(int w, int h, const char *arg)
{
	(void)arg;
	nd.d = wl_display_connect(NULL);
	if(nd.d == NULL){
		fprintf(stderr, "p9wm: cannot connect to the Wayland display\n");
		return -1;
	}
	nd.xkb = xkb_context_new(XKB_CONTEXT_NO_FLAGS);
	nd.reg = wl_display_get_registry(nd.d);
	wl_registry_add_listener(nd.reg, &reg_listener, NULL);
	wl_display_roundtrip(nd.d);
	if(nd.comp == NULL || nd.shm == NULL || nd.wm == NULL){
		fprintf(stderr, "p9wm: compositor lacks wl_compositor, wl_shm or xdg_wm_base\n");
		return -1;
	}
	if(nd.ddm && nd.seat){
		nd.dd = wl_data_device_manager_get_data_device(nd.ddm, nd.seat);
		wl_data_device_add_listener(nd.dd, &dd_listener, NULL);
	}
	nd.w = w > 0 ? w : 1024;
	nd.h = h > 0 ? h : 768;
	nd.surf = wl_compositor_create_surface(nd.comp);
	nd.cursurf = wl_compositor_create_surface(nd.comp);
	nd.xs = xdg_wm_base_get_xdg_surface(nd.wm, nd.surf);
	xdg_surface_add_listener(nd.xs, &xs_listener, NULL);
	nd.top = xdg_surface_get_toplevel(nd.xs);
	xdg_toplevel_add_listener(nd.top, &top_listener, NULL);
	xdg_toplevel_set_title(nd.top, "p9wm");
	xdg_toplevel_set_app_id(nd.top, "p9wm");
	wl_surface_commit(nd.surf);
	while(!nd.configured)
		if(wl_display_dispatch(nd.d) < 0)
			return -1;
	return 0;
}

static int
n_fd(void)
{
	return wl_display_get_fd(nd.d);
}

static int
n_timeout(void)
{
	int32_t d;

	if(nd.repkey == 0)
		return -1;
	d = (int32_t)(nd.repnext - wm_msec());
	return d < 0 ? 0 : d;
}

static void
n_flush(void)
{
	if(nd.reading)		/* a signal ended the poll: n_dispatch didn't run */
		wl_display_cancel_read(nd.d);
	while(wl_display_prepare_read(nd.d) != 0)
		wl_display_dispatch_pending(nd.d);
	nd.reading = 1;
	wl_display_flush(nd.d);
}

static int
n_dispatch(int revents)
{
	if(nd.reading){
		nd.reading = 0;
		if(revents & POLLIN){
			if(wl_display_read_events(nd.d) < 0)
				return -1;
		}else
			wl_display_cancel_read(nd.d);
	}
	if(revents & (POLLERR|POLLHUP))
		return -1;
	if(wl_display_dispatch_pending(nd.d) < 0)
		return -1;
	if(nd.repkey && (int32_t)(nd.repnext - wm_msec()) <= 0){
		core_key(nd.reprune, nd.repbase, nd.repmods);
		nd.repnext = wm_msec() + 1000/nd.reprate;
	}
	return 0;
}

static Buf*
freebuffer(void)
{
	int i;

	for(i = 0; i < 2; i++)
		if(!nd.buf[i].busy && nd.buf[i].wb)
			return &nd.buf[i];
	return NULL;
}

static int
n_ready(void)
{
	return nd.configured && !nd.framepending && freebuffer() != NULL;
}

static void
n_present(const uint32_t *pix, int stride, int w, int h, int x0, int y0, int x1, int y1)
{
	Buf *b;
	int i, y;

	for(i = 0; i < 2; i++){
		b = &nd.buf[i];
		if(b->dx1 <= b->dx0){
			b->dx0 = x0; b->dy0 = y0; b->dx1 = x1; b->dy1 = y1;
		}else{
			if(x0 < b->dx0) b->dx0 = x0;
			if(y0 < b->dy0) b->dy0 = y0;
			if(x1 > b->dx1) b->dx1 = x1;
			if(y1 > b->dy1) b->dy1 = y1;
		}
	}
	b = freebuffer();
	if(b == NULL || b->w != w || b->h != h)
		return;
	if(b->dx1 > w) b->dx1 = w;
	if(b->dy1 > h) b->dy1 = h;
	for(y = b->dy0; y < b->dy1; y++)
		memcpy(b->pix + y*w + b->dx0, (const char*)pix + y*stride + 4*b->dx0, 4*(b->dx1 - b->dx0));
	wl_surface_attach(nd.surf, b->wb, 0, 0);
	wl_surface_damage_buffer(nd.surf, b->dx0, b->dy0, b->dx1 - b->dx0, b->dy1 - b->dy0);
	b->dx0 = b->dy0 = b->dx1 = b->dy1 = 0;
	nd.frame = wl_surface_frame(nd.surf);
	wl_callback_add_listener(nd.frame, &frame_listener, NULL);
	nd.framepending = 1;
	b->busy = 1;
	wl_surface_commit(nd.surf);
}

static void
n_setcursor(const uint32_t *argb, int w, int h, int hx, int hy)
{
	struct wl_shm_pool *pool;
	void *p;
	int fd, size;

	size = w*h*4;
	fd = shmfd(size);
	if(fd < 0)
		return;
	p = mmap(NULL, size, PROT_READ|PROT_WRITE, MAP_SHARED, fd, 0);
	if(p == MAP_FAILED){
		close(fd);
		return;
	}
	memcpy(p, argb, size);
	munmap(p, size);
	pool = wl_shm_create_pool(nd.shm, fd, size);
	if(nd.curbuf)
		wl_buffer_destroy(nd.curbuf);
	nd.curbuf = wl_shm_pool_create_buffer(pool, 0, w, h, w*4, WL_SHM_FORMAT_ARGB8888);
	wl_shm_pool_destroy(pool);
	close(fd);
	wl_surface_attach(nd.cursurf, nd.curbuf, 0, 0);
	wl_surface_damage_buffer(nd.cursurf, 0, 0, w, h);
	wl_surface_commit(nd.cursurf);
	nd.curhx = hx;
	nd.curhy = hy;
	setcursor_now();
}

Backend nested_backend = {
	"nested",
	n_init,
	n_fd,
	n_timeout,
	n_flush,
	n_dispatch,
	n_ready,
	n_present,
	n_setcursor,
	n_getsnarf,
	n_putsnarf,
};
