/*
 * p9wl: Wayland clients in p9wm. A Wayland server without a display: each
 * toplevel is a p9wm window, layer-shell surfaces and popups are overlays,
 * and p9wm sends the input. The messages are described in wm/ext.c.
 *
 *	p9wl SOCKET	connect to p9wm there; prints the display name
 *			(WAYLAND_DISPLAY) on stdout, exits when p9wm does
 *
 * CPU path: a client's wl_shm buffer is copied at the commit and released
 * at once; the surface and its subsurfaces are composed into a memfd that
 * p9wm maps. Done by hand rather than with wlroots: no display, no GPU, and
 * p9wm decides everything about windows. MIT licence, as the rest.
 *
 * Not here yet: dmabuf (GL clients fall back to software), exclusive zones
 * (bars), drag and drop, primary selection, scaling, synchronized
 * subsurfaces (their commits show at once).
 */
#define _GNU_SOURCE
#include <errno.h>
#include <fcntl.h>
#include <pixman.h>
#include <signal.h>
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mman.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/un.h>
#include <time.h>
#include <unistd.h>
#include <wayland-server.h>
#include <xkbcommon/xkbcommon.h>
#include <linux/input-event-codes.h>
#include "xdg-shell.h"
#include "layer-shell.h"
#include "xdg-decoration.h"
#include "xdg-activation.h"

#define nelem(a) ((int)(sizeof(a)/sizeof(a)[0]))
#define NEW(p) ((p) = xcalloc(sizeof *(p)))

enum { Maxmsg = 65536 + 64, Maxout = 8, Maxsel = 65535 };
enum { None, Sub, Toplevel, Popup, Layer, Cursorrole };

typedef struct Box Box;
struct Box { int x0, y0, x1, y1; };

typedef struct Surf Surf;
struct Surf {
	int id;
	struct wl_resource *res;
	struct wl_list link;		/* surfs */
	int role;
	/* committed content, ARGB */
	uint32_t *pix;
	int w, h;
	/* pending state */
	int attached;
	struct wl_resource *buf;
	struct wl_listener bufgone;
	Box dmg;
	struct wl_list pframes, frames;	/* wl_callback resources */
	/* subsurfaces */
	Surf *parent;
	struct wl_resource *subres;
	int sx, sy;
	struct wl_list kids, klink;	/* bottom to top */
	/* xdg_surface and roles */
	struct wl_resource *xdg, *top, *pop, *layer, *deco;
	int configured, mapped;		/* mapped: p9wm shows it */
	int sentnew;
	Box geom;			/* window geometry; x1 0: the surface */
	int cw, ch;			/* size p9wm gave the window */
	char *title;
	/* popup and layer: the overlay */
	Surf *pparent;
	int ox, oy, ow, oh;
	int grab;
	uint32_t anchor, kbd;
	int mt, mr, mb, ml, lw, lh, lout;
	/* the image shared with p9wm */
	uint32_t *map;
	int mw, mh;
};

typedef struct Pos Pos;
struct Pos {
	int w, h, ax, ay, aw, ah, dx, dy;
	uint32_t anchor, gravity;
};

typedef struct Out Out;
struct Out {
	char name[32];
	int x, y, w, h;
	struct wl_global *g;
};

typedef struct Source Source;
struct Source {
	struct wl_resource *res;
	char *mime;			/* the text type it offers, if any */
	int rank;
};

static struct wl_display *dpy;
static struct wl_event_loop *loop;
static int sock;
static struct wl_list surfs, pointers, keyboards, datadevs;
static int nextid = 1;
static Out *outs[Maxout];
static int nout, curout;
static struct wl_event_source *frametimer;
static int framearmed;

static Surf *kfocus, *mfocus, *msub;	/* keyboard; pointer: root and subsurface */
static int buttons;
static struct wl_resource *cursurf;
static int curhx, curhy;

static struct xkb_context *xkb;
static struct xkb_keymap *keymap;
static struct xkb_state *xstate;
static int kmfd = -1, kmsize;
static uint32_t down[64];		/* keys the focused client has down */
static int ndown;
static unsigned char pressed[768];	/* as xstate knows */

static Source *selsrc;			/* a client's selection */
static char *snarf;
static char *selbuf;			/* being read from selsrc */
static int nsel;
static struct wl_event_source *selev;

static void*
xcalloc(size_t n)
{
	void *p;

	p = calloc(1, n);
	if(p == NULL){
		fprintf(stderr, "p9wl: out of memory\n");
		exit(1);
	}
	return p;
}

static uint32_t
msec(void)
{
	struct timespec t;

	clock_gettime(CLOCK_MONOTONIC, &t);
	return t.tv_sec*1000 + t.tv_nsec/1000000;
}

/* ---- to p9wm ---- */

static void
sendfd(int fd, const char *fmt, ...)
{
	static char buf[Maxmsg];
	struct msghdr m;
	struct iovec v;
	union { struct cmsghdr h; char b[CMSG_SPACE(sizeof(int))]; } c;
	va_list arg;
	int n;

	va_start(arg, fmt);
	n = vsnprintf(buf, sizeof buf, fmt, arg);
	va_end(arg);
	if(n >= (int)sizeof buf)
		n = sizeof buf - 1;
	memset(&m, 0, sizeof m);
	v.iov_base = buf;
	v.iov_len = n;
	m.msg_iov = &v;
	m.msg_iovlen = 1;
	if(fd >= 0){
		memset(&c, 0, sizeof c);
		m.msg_control = c.b;
		m.msg_controllen = sizeof c.b;
		c.h.cmsg_level = SOL_SOCKET;
		c.h.cmsg_type = SCM_RIGHTS;
		c.h.cmsg_len = CMSG_LEN(sizeof(int));
		memcpy(CMSG_DATA(&c.h), &fd, sizeof fd);
	}
	while(sendmsg(sock, &m, MSG_NOSIGNAL) < 0)	/* blocking: p9wm always reads */
		if(errno != EINTR){
			fprintf(stderr, "p9wl: p9wm: %s\n", strerror(errno));
			exit(1);
		}
}

#define tell(...) sendfd(-1, __VA_ARGS__)

static int
mkmem(size_t len, void **p)
{
	int fd;

	fd = memfd_create("p9wl", MFD_CLOEXEC|MFD_ALLOW_SEALING);
	if(fd < 0 || ftruncate(fd, len) < 0 || fcntl(fd, F_ADD_SEALS, F_SEAL_SHRINK) < 0
	|| (*p = mmap(NULL, len, PROT_READ|PROT_WRITE, MAP_SHARED, fd, 0)) == MAP_FAILED){
		fprintf(stderr, "p9wl: shared memory: %s\n", strerror(errno));
		if(fd >= 0)
			close(fd);
		*p = NULL;
		return -1;
	}
	return fd;
}

/* ---- composing ---- */

static void
addbox(Box *b, int x0, int y0, int x1, int y1)
{
	if(x1 <= x0 || y1 <= y0)
		return;
	if(b->x1 <= b->x0){
		*b = (Box){x0, y0, x1, y1};
		return;
	}
	if(x0 < b->x0) b->x0 = x0;
	if(y0 < b->y0) b->y0 = y0;
	if(x1 > b->x1) b->x1 = x1;
	if(y1 > b->y1) b->y1 = y1;
}

/* a + b without overflow, for sizes and offsets clients send */
static int
clampadd(int a, int b)
{
	long long s;

	s = (long long)a + b;
	return s > 1<<20 ? 1<<20 : s < -(1<<20) ? -(1<<20) : (int)s;
}

static Surf*
rootof(Surf *s)
{
	while(s->role == Sub && s->parent)
		s = s->parent;
	return s;
}

/* s's origin inside its root surface */
static void
origin(Surf *s, int *x, int *y)
{
	*x = *y = 0;
	for(; s->role == Sub && s->parent; s = s->parent){
		*x = clampadd(*x, s->sx);
		*y = clampadd(*y, s->sy);
	}
}

static Box
geomof(Surf *s)
{
	Box g;

	g = s->geom;
	if(g.x1 <= g.x0)
		return (Box){0, 0, s->w, s->h};
	/* never outside the surface: some clients get it wrong for a frame */
	if(g.x0 < 0) g.x0 = 0;
	if(g.y0 < 0) g.y0 = 0;
	if(g.x1 > s->w) g.x1 = s->w;
	if(g.y1 > s->h) g.y1 = s->h;
	if(g.x1 <= g.x0 || g.y1 <= g.y0)
		return (Box){0, 0, s->w, s->h};
	return g;
}

static void
paint(Surf *s, pixman_image_t *d, int x, int y, int op)
{
	pixman_image_t *i;
	Surf *k;

	if(s->pix == NULL)
		return;
	i = pixman_image_create_bits(PIXMAN_a8r8g8b8, s->w, s->h, s->pix, 4*s->w);
	pixman_image_composite32(op, i, NULL, d, 0, 0, 0, 0, x, y, s->w, s->h);
	pixman_image_unref(i);
	wl_list_for_each(k, &s->kids, klink)
		paint(k, d, clampadd(x, k->sx), clampadd(y, k->sy), PIXMAN_OP_OVER);
}

/* Compose r's tree into the shared image where b (root coordinates)
 * says, and tell p9wm. */
static void
compose(Surf *r, Box b)
{
	pixman_image_t *d;
	pixman_region32_t clip;
	Box g;
	int w, h, fd;
	void *p;

	if(r->pix == NULL || !r->mapped)
		return;
	g = geomof(r);
	w = g.x1 - g.x0;
	h = g.y1 - g.y0;
	fd = -1;
	if(r->map == NULL || w != r->mw || h != r->mh){
		fd = mkmem((size_t)4*w*h, &p);
		if(fd < 0)
			return;
		if(r->map)
			munmap(r->map, (size_t)4*r->mw*r->mh);
		r->map = p;
		r->mw = w;
		r->mh = h;
		b = g;
	}
	b.x0 -= g.x0; b.x1 -= g.x0;
	b.y0 -= g.y0; b.y1 -= g.y0;
	if(b.x0 < 0) b.x0 = 0;
	if(b.y0 < 0) b.y0 = 0;
	if(b.x1 > w) b.x1 = w;
	if(b.y1 > h) b.y1 = h;
	if(b.x1 <= b.x0 || b.y1 <= b.y0)
		return;
	d = pixman_image_create_bits(PIXMAN_a8r8g8b8, w, h, r->map, 4*w);
	pixman_region32_init_rect(&clip, b.x0, b.y0, b.x1-b.x0, b.y1-b.y0);
	pixman_image_set_clip_region32(d, &clip);
	paint(r, d, -g.x0, -g.y0, PIXMAN_OP_SRC);
	pixman_region32_fini(&clip);
	pixman_image_unref(d);
	if(fd >= 0){
		sendfd(fd, "buf %d %d %d %d", r->id, w, h, 4*w);
		close(fd);
	}else
		tell("dmg %d %d %d %d %d", r->id, b.x0, b.y0, b.x1, b.y1);
}

static int
onframe(void *data)
{
	Surf *s;
	struct wl_resource *c, *t;
	uint32_t now;

	(void)data;
	framearmed = 0;
	now = msec();
	wl_list_for_each(s, &surfs, link)
		wl_resource_for_each_safe(c, t, &s->frames){
			wl_callback_send_done(c, now);
			wl_resource_destroy(c);
		}
	return 0;
}

static void
armframe(void)
{
	if(!framearmed)
		wl_event_source_timer_update(frametimer, 16);
	framearmed = 1;
}

/* ---- keyboard and pointer focus ---- */

static struct wl_client*
clientof(Surf *s)
{
	return wl_resource_get_client(s->res);
}

static void
sendmods(void)
{
	struct wl_resource *k;

	if(kfocus == NULL || xstate == NULL)
		return;
	wl_resource_for_each(k, &keyboards)
		if(wl_resource_get_client(k) == clientof(kfocus))
			wl_keyboard_send_modifiers(k, wl_display_next_serial(dpy),
				xkb_state_serialize_mods(xstate, XKB_STATE_MODS_DEPRESSED),
				xkb_state_serialize_mods(xstate, XKB_STATE_MODS_LATCHED),
				xkb_state_serialize_mods(xstate, XKB_STATE_MODS_LOCKED),
				xkb_state_serialize_layout(xstate, XKB_STATE_LAYOUT_EFFECTIVE));
}

static void sendselection(struct wl_client*, struct wl_resource*);
static void conftop(Surf*);

static void
kbdenter(struct wl_resource *k)
{
	struct wl_array keys;

	/* keys already down (super-return's, say) aren't the client's */
	wl_array_init(&keys);
	wl_keyboard_send_enter(k, wl_display_next_serial(dpy), kfocus->res, &keys);
	wl_array_release(&keys);
}

static void
setkfocus(Surf *s)
{
	struct wl_resource *k;
	Surf *old;

	if(s == kfocus)
		return;
	old = kfocus;
	if(old)
		wl_resource_for_each(k, &keyboards)
			if(wl_resource_get_client(k) == clientof(old))
				wl_keyboard_send_leave(k, wl_display_next_serial(dpy), old->res);
	ndown = 0;
	kfocus = s;
	if(s){
		if(old == NULL || clientof(old) != clientof(s))
			sendselection(clientof(s), NULL);
		wl_resource_for_each(k, &keyboards)
			if(wl_resource_get_client(k) == clientof(s))
				kbdenter(k);
		sendmods();
	}
	/* the activated state */
	if(old && old->top)
		conftop(old);
	if(s && s->top)
		conftop(s);
}

static void
sendkey(int code, int press)
{
	struct wl_resource *k;
	int i;

	if(kfocus == NULL)
		return;
	for(i = 0; i < ndown && down[i] != (uint32_t)code; i++)
		;
	if(press){
		if(i < ndown || ndown == nelem(down))
			return;
		down[ndown++] = code;
	}else{
		if(i == ndown)
			return;		/* its press went elsewhere */
		down[i] = down[--ndown];
	}
	wl_resource_for_each(k, &keyboards)
		if(wl_resource_get_client(k) == clientof(kfocus))
			wl_keyboard_send_key(k, wl_display_next_serial(dpy), msec(), code,
				press ? WL_KEYBOARD_KEY_STATE_PRESSED : WL_KEYBOARD_KEY_STATE_RELEASED);
}

/* A physical key. swallowed: p9wm used it, or a Plan 9 window has it. */
static void
onkey(int code, int press, int swallowed)
{
	enum xkb_state_component c;

	if(xstate == NULL || code < 0 || code >= nelem(pressed) || pressed[code] == press)
		return;
	pressed[code] = press;
	if(!press || !swallowed)
		sendkey(code, press);
	c = xkb_state_update_key(xstate, code+8, press ? XKB_KEY_DOWN : XKB_KEY_UP);
	if(c)
		sendmods();
}

static xkb_keysym_t
runesym(int r)
{
	switch(r){
	case 8: return XKB_KEY_BackSpace;
	case 9: return XKB_KEY_Tab;
	case 10: case 13: return XKB_KEY_Return;
	case 27: return XKB_KEY_Escape;
	case 127: return XKB_KEY_Delete;
	case 0x80: return XKB_KEY_Down;
	case 0xF00D: return XKB_KEY_Home;
	case 0xF00E: return XKB_KEY_Up;
	case 0xF00F: return XKB_KEY_Page_Up;
	case 0xF011: return XKB_KEY_Left;
	case 0xF012: return XKB_KEY_Right;
	case 0xF013: return XKB_KEY_Page_Down;
	case 0xF014: return XKB_KEY_Insert;
	case 0xF018: return XKB_KEY_End;
	}
	if(r > 0xF000 && r <= 0xF00C)
		return XKB_KEY_F1 + r - 0xF001;
	return xkb_utf32_to_keysym(r);
}

/* Type rune r with p9wm's modifiers mods, as if on the keyboard. */
static void
onrune(int r, int mods)
{
	static const struct { int bit, code; } mk[] = {
		{1, KEY_LEFTSHIFT}, {2, KEY_LEFTCTRL}, {4, KEY_LEFTALT}, {8, KEY_LEFTMETA},
	};
	const xkb_keysym_t *syms;
	xkb_keysym_t want;
	xkb_keycode_t c;
	int i, l;

	if(keymap == NULL)
		return;
	want = runesym(r);
	for(l = 0; l < 2; l++)
		for(c = xkb_keymap_min_keycode(keymap); c <= xkb_keymap_max_keycode(keymap); c++){
			if(c < 8 || xkb_keymap_key_get_syms_by_level(keymap, c, 0, l, &syms) < 1 || syms[0] != want)
				continue;
			if(l == 1)
				mods |= 1;
			for(i = 0; i < nelem(mk); i++)
				if(mods & mk[i].bit)
					onkey(mk[i].code, 1, 0);
			onkey(c-8, 1, 0);
			onkey(c-8, 0, 0);
			for(i = 0; i < nelem(mk); i++)
				if(mods & mk[i].bit)
					onkey(mk[i].code, 0, 0);
			return;
		}
	fprintf(stderr, "p9wl: no key types U+%04X\n", r);
}

static void
setkeymap(const char *text)
{
	struct xkb_keymap *m;
	struct xkb_rule_names names;
	struct wl_resource *k;
	char *s;
	void *p;

	memset(&names, 0, sizeof names);
	m = text ? xkb_keymap_new_from_string(xkb, text, XKB_KEYMAP_FORMAT_TEXT_V1, 0) :
		xkb_keymap_new_from_names(xkb, &names, 0);
	if(m == NULL){
		fprintf(stderr, "p9wl: bad keymap\n");
		return;
	}
	if(xstate)
		xkb_state_unref(xstate);
	if(keymap)
		xkb_keymap_unref(keymap);
	keymap = m;
	memset(pressed, 0, sizeof pressed);
	xstate = xkb_state_new(m);
	s = xkb_keymap_get_as_string(m, XKB_KEYMAP_FORMAT_TEXT_V1);
	if(kmfd >= 0)
		close(kmfd);
	kmsize = strlen(s)+1;
	kmfd = mkmem(kmsize, &p);
	if(kmfd >= 0){
		memcpy(p, s, kmsize);
		munmap(p, kmsize);
		fcntl(kmfd, F_ADD_SEALS, F_SEAL_GROW|F_SEAL_WRITE);
	}
	free(s);
	wl_resource_for_each(k, &keyboards)
		wl_keyboard_send_keymap(k, WL_KEYBOARD_KEYMAP_FORMAT_XKB_V1, kmfd, kmsize);
}

/* The surface of s's tree at x y (inside s), and the place in it. */
static Surf*
pick(Surf *s, int x, int y, int *px, int *py)
{
	Surf *k, *f;

	wl_list_for_each_reverse(k, &s->kids, klink)
		if((f = pick(k, x - k->sx, y - k->sy, px, py)) != NULL)
			return f;
	if(s->pix == NULL || x < 0 || y < 0 || x >= s->w || y >= s->h)
		return NULL;
	*px = x;
	*py = y;
	return s;
}

static void
ptrframe(struct wl_resource *p)
{
	if(wl_resource_get_version(p) >= WL_POINTER_FRAME_SINCE_VERSION)
		wl_pointer_send_frame(p);
}

static void
setmsub(Surf *s, int x, int y)
{
	struct wl_resource *p;

	if(s == msub)
		return;
	if(msub)
		wl_resource_for_each(p, &pointers)
			if(wl_resource_get_client(p) == clientof(msub)){
				wl_pointer_send_leave(p, wl_display_next_serial(dpy), msub->res);
				ptrframe(p);
			}
	if(s == NULL || msub == NULL || clientof(s) != clientof(msub)){
		cursurf = NULL;
		tell("cursor");
	}
	msub = s;
	if(s)
		wl_resource_for_each(p, &pointers)
			if(wl_resource_get_client(p) == clientof(s)){
				wl_pointer_send_enter(p, wl_display_next_serial(dpy), s->res,
					wl_fixed_from_int(x), wl_fixed_from_int(y));
				ptrframe(p);
			}
}

static void
onmouse(Surf *s, int x, int y, int b, uint32_t ms)
{
	static const int code[] = { BTN_LEFT, BTN_MIDDLE, BTN_RIGHT };
	struct wl_resource *p;
	Surf *t;
	Box g;
	int i, ch, px, py, ox, oy;

	mfocus = s;
	if(s == NULL){
		setmsub(NULL, 0, 0);
		buttons = 0;
		return;
	}
	g = geomof(s);
	x += g.x0;
	y += g.y0;
	if((buttons & 7) && msub && rootof(msub) == s){	/* a grab: stay on it */
		t = msub;
		origin(t, &ox, &oy);
		px = x - ox;
		py = y - oy;
	}else if((t = pick(s, x, y, &px, &py)) == NULL){
		t = s;
		px = x;
		py = y;
	}
	setmsub(t, px, py);
	ch = (b ^ buttons) & 7;
	wl_resource_for_each(p, &pointers){
		if(wl_resource_get_client(p) != clientof(t))
			continue;
		wl_pointer_send_motion(p, ms, wl_fixed_from_int(px), wl_fixed_from_int(py));
		for(i = 0; i < 3; i++)
			if(ch & (1<<i))
				wl_pointer_send_button(p, wl_display_next_serial(dpy), ms, code[i],
					b & (1<<i) ? WL_POINTER_BUTTON_STATE_PRESSED : WL_POINTER_BUTTON_STATE_RELEASED);
		if(b & (8|16)){
			i = b & 8 ? -1 : 1;
			if(wl_resource_get_version(p) >= WL_POINTER_AXIS_SOURCE_SINCE_VERSION){
				wl_pointer_send_axis_source(p, WL_POINTER_AXIS_SOURCE_WHEEL);
				wl_pointer_send_axis_discrete(p, WL_POINTER_AXIS_VERTICAL_SCROLL, i);
			}
			wl_pointer_send_axis(p, ms, WL_POINTER_AXIS_VERTICAL_SCROLL, wl_fixed_from_int(15*i));
		}
		ptrframe(p);
	}
	buttons = b & 7;
}

/* ---- roles ---- */

static void
unmap(Surf *s)
{
	if(s->mapped || s->sentnew)
		tell("del %d", s->id);
	s->mapped = s->sentnew = s->configured = 0;
	if(s->map)
		munmap(s->map, (size_t)4*s->mw*s->mh);
	s->map = NULL;
	if(kfocus == s)
		setkfocus(NULL);
	if(msub && rootof(msub) == s)
		setmsub(NULL, 0, 0);
	if(mfocus == s)
		mfocus = NULL;
}

/* Tell a toplevel its size and state. */
static void
conftop(Surf *s)
{
	struct wl_array a;
	uint32_t *p;
	int v;

	if(s->top == NULL || s->xdg == NULL || s->cw == 0)
		return;
	wl_array_init(&a);
	v = wl_resource_get_version(s->top);
#define ADD(x) if((p = wl_array_add(&a, sizeof *p)) != NULL) *p = (x)
	if(kfocus == s)
		ADD(XDG_TOPLEVEL_STATE_ACTIVATED);
	if(v >= XDG_TOPLEVEL_STATE_TILED_LEFT_SINCE_VERSION){	/* fill it exactly */
		ADD(XDG_TOPLEVEL_STATE_TILED_LEFT);
		ADD(XDG_TOPLEVEL_STATE_TILED_RIGHT);
		ADD(XDG_TOPLEVEL_STATE_TILED_TOP);
		ADD(XDG_TOPLEVEL_STATE_TILED_BOTTOM);
	}else
		ADD(XDG_TOPLEVEL_STATE_MAXIMIZED);
	xdg_toplevel_send_configure(s->top, s->cw, s->ch, &a);
	wl_array_release(&a);
	xdg_surface_send_configure(s->xdg, wl_display_next_serial(dpy));
	s->configured = 1;
}

static void
conflayer(Surf *s)
{
	Out *o;
	int w, h;
	uint32_t a;

	o = outs[s->lout < nout ? s->lout : 0];
	if(o == NULL)
		return;
	a = s->anchor;
	w = s->lw;
	h = s->lh;
	if(w == 0)
		w = o->w - s->ml - s->mr;
	if(h == 0)
		h = o->h - s->mt - s->mb;
	if(w < 1) w = 1;
	if(h < 1) h = 1;
	s->ow = w;
	s->oh = h;
#define L ZWLR_LAYER_SURFACE_V1_ANCHOR_LEFT
#define R ZWLR_LAYER_SURFACE_V1_ANCHOR_RIGHT
#define T ZWLR_LAYER_SURFACE_V1_ANCHOR_TOP
#define B ZWLR_LAYER_SURFACE_V1_ANCHOR_BOTTOM
	if((a & (L|R)) == L)
		s->ox = o->x + s->ml;
	else if((a & (L|R)) == R)
		s->ox = o->x + o->w - w - s->mr;
	else
		s->ox = o->x + (o->w - w)/2;
	if((a & (T|B)) == T)
		s->oy = o->y + s->mt;
	else if((a & (T|B)) == B)
		s->oy = o->y + o->h - h - s->mb;
	else
		s->oy = o->y + (o->h - h)/2;
#undef L
#undef R
#undef T
#undef B
	zwlr_layer_surface_v1_send_configure(s->layer, wl_display_next_serial(dpy), w, h);
	s->configured = 1;
}

static void
rolecommit(Surf *s)
{
	Box g;

	switch(s->role){
	case Toplevel:
		if(s->pix == NULL){
			if(s->mapped)
				unmap(s);
			else if(!s->sentnew){	/* the first commit: get a window; its size comes back */
				s->sentnew = 1;
				tell("new %d", s->id);
				tell("title %d %s", s->id, s->title ? s->title : "");
			}
			return;
		}
		s->mapped = s->sentnew;
		break;
	case Popup:
	case Layer:
		if(s->pix == NULL){
			if(s->mapped)
				unmap(s);
			if(!s->configured && s->role == Layer)
				conflayer(s);
			else if(!s->configured){
				xdg_popup_send_configure(s->pop, s->ox, s->oy, s->ow, s->oh);
				xdg_surface_send_configure(s->xdg, wl_display_next_serial(dpy));
				s->configured = 1;
			}
			return;
		}
		g = geomof(s);
		if(!s->mapped || g.x1-g.x0 != s->ow || g.y1-g.y0 != s->oh){
			s->mapped = 1;
			s->ow = g.x1 - g.x0;
			s->oh = g.y1 - g.y0;
			tell("over %d %d %d %d %d %d %d", s->id, s->ox, s->oy, s->ow, s->oh,
				s->role == Layer ? s->kbd != 0 : s->grab, s->pparent ? s->pparent->id : 0);
		}
		break;
	}
}

static void
sendcursor(Surf *s)
{
	void *p;
	int fd, w, h;

	if(s == NULL || s->pix == NULL){
		tell("cursor 0 0 0 0");
		return;
	}
	w = s->w > 64 ? 64 : s->w;
	h = s->h > 64 ? 64 : s->h;
	fd = mkmem(4*w*h, &p);
	if(fd < 0)
		return;
	for(int y = 0; y < h; y++)
		memcpy((uint32_t*)p + y*w, s->pix + y*s->w, 4*w);
	munmap(p, 4*w*h);
	sendfd(fd, "cursor %d %d %d %d", w, h, curhx, curhy);
	close(fd);
}

/* ---- wl_surface ---- */

static void
nop(struct wl_client *c, struct wl_resource *r)
{
	(void)c; (void)r;
}

static void
destroyreq(struct wl_client *c, struct wl_resource *r)
{
	(void)c;
	wl_resource_destroy(r);
}

static void
setbuf_(Surf *s, struct wl_resource *b)
{
	if(s->buf)
		wl_list_remove(&s->bufgone.link);
	s->buf = b;
	if(b)
		wl_resource_add_destroy_listener(b, &s->bufgone);
}

static void
bufgone(struct wl_listener *l, void *data)
{
	Surf *s;

	(void)data;
	s = wl_container_of(l, s, bufgone);
	setbuf_(s, NULL);
}

static void
s_attach(struct wl_client *c, struct wl_resource *r, struct wl_resource *b, int32_t x, int32_t y)
{
	Surf *s = wl_resource_get_user_data(r);

	(void)c; (void)x; (void)y;
	setbuf_(s, b);
	s->attached = 1;
}

static void
s_damage(struct wl_client *c, struct wl_resource *r, int32_t x, int32_t y, int32_t w, int32_t h)
{
	Surf *s = wl_resource_get_user_data(r);

	(void)c;
	if(w > 0 && h > 0)	/* clients send INT32_MAX for "all" */
		addbox(&s->dmg, clampadd(x, 0), clampadd(y, 0), clampadd(x, w), clampadd(y, h));
}

static void
unlinkres(struct wl_resource *r)
{
	wl_list_remove(wl_resource_get_link(r));
}

static void
s_frame(struct wl_client *c, struct wl_resource *r, uint32_t id)
{
	Surf *s = wl_resource_get_user_data(r);
	struct wl_resource *cb;

	cb = wl_resource_create(c, &wl_callback_interface, 1, id);
	if(cb == NULL){
		wl_client_post_no_memory(c);
		return;
	}
	wl_resource_set_implementation(cb, NULL, NULL, unlinkres);
	wl_list_insert(s->pframes.prev, wl_resource_get_link(cb));
}

static void
s_region(struct wl_client *c, struct wl_resource *r, struct wl_resource *g)
{
	(void)c; (void)r; (void)g;
}

/* Copy the damage from the client's buffer; it gets it back at once. */
static void
takebuf(Surf *s, Box *b)
{
	struct wl_shm_buffer *m;
	uint32_t *src, *dst, f;
	int w, h, st, x, y;
	char *data;

	m = wl_shm_buffer_get(s->buf);
	if(m == NULL)
		return;
	w = wl_shm_buffer_get_width(m);
	h = wl_shm_buffer_get_height(m);
	st = wl_shm_buffer_get_stride(m);
	f = wl_shm_buffer_get_format(m);
	if(w <= 0 || h <= 0 || w > 16384 || h > 16384)
		return;
	if(s->pix == NULL || w != s->w || h != s->h){
		free(s->pix);
		s->pix = xcalloc((size_t)4*w*h);
		/* what a shrinking subsurface uncovers changes too */
		*b = (Box){0, 0, w > s->w ? w : s->w, h > s->h ? h : s->h};
		s->w = w;
		s->h = h;
	}
	wl_shm_buffer_begin_access(m);
	data = wl_shm_buffer_get_data(m);
	for(y = b->y0 < 0 ? 0 : b->y0; y < b->y1 && y < h; y++){
		src = (uint32_t*)(data + (size_t)y*st);
		dst = s->pix + (size_t)y*w;
		x = b->x0 < 0 ? 0 : b->x0;
		if(f == WL_SHM_FORMAT_XRGB8888)
			for(; x < b->x1 && x < w; x++)
				dst[x] = src[x] | 0xFF000000;
		else if(x < (b->x1 < w ? b->x1 : w))
			memcpy(dst+x, src+x, 4*((b->x1 < w ? b->x1 : w) - x));
	}
	wl_shm_buffer_end_access(m);
}

static void
s_commit(struct wl_client *c, struct wl_resource *r)
{
	Surf *s = wl_resource_get_user_data(r), *root;
	Box b;
	int x, y;

	(void)c;
	b = s->dmg;
	s->dmg = (Box){0, 0, 0, 0};
	if(s->attached){
		s->attached = 0;
		if(s->buf){
			if((s->role == Toplevel || s->role == Popup || s->role == Layer) && !s->configured){
				wl_resource_post_error(s->xdg ? s->xdg : s->layer,
					s->xdg ? XDG_SURFACE_ERROR_UNCONFIGURED_BUFFER : 0,
					"buffer committed before the first configure");
				return;
			}
			takebuf(s, &b);
			wl_buffer_send_release(s->buf);
			setbuf_(s, NULL);
		}else{
			b = (Box){0, 0, s->w, s->h};
			free(s->pix);
			s->pix = NULL;
			s->w = s->h = 0;
		}
	}
	wl_list_insert_list(s->frames.prev, &s->pframes);
	wl_list_init(&s->pframes);
	if(!wl_list_empty(&s->frames))
		armframe();
	if(s->role == Cursorrole){
		if(cursurf == s->res)
			sendcursor(s);
		return;
	}
	rolecommit(s);
	root = rootof(s);
	origin(s, &x, &y);
	if(b.x1 > b.x0)
		compose(root, (Box){b.x0+x, b.y0+y, b.x1+x, b.y1+y});
}

static void
s_int(struct wl_client *c, struct wl_resource *r, int32_t v)
{
	(void)c; (void)r; (void)v;	/* scale 1 and no transform are all we offer */
}

static void
s_offset(struct wl_client *c, struct wl_resource *r, int32_t x, int32_t y)
{
	(void)c; (void)r; (void)x; (void)y;
}

static const struct wl_surface_interface surface_impl = {
	.destroy = destroyreq, .attach = s_attach, .damage = s_damage, .frame = s_frame,
	.set_opaque_region = s_region, .set_input_region = s_region, .commit = s_commit,
	.set_buffer_transform = s_int, .set_buffer_scale = s_int, .damage_buffer = s_damage,
	.offset = s_offset,
};

static void
unparent(Surf *s)
{
	Surf *root;

	if(s->parent == NULL)
		return;
	root = rootof(s);
	wl_list_remove(&s->klink);
	s->parent = NULL;
	compose(root, (Box){0, 0, root->w, root->h});
}

static void
surfgone(struct wl_resource *r)
{
	Surf *s = wl_resource_get_user_data(r), *k, *t;
	struct wl_resource *c, *n;

	unmap(s);
	if(msub == s)
		setmsub(NULL, 0, 0);
	if(cursurf == r)
		cursurf = NULL;
	unparent(s);
	wl_list_for_each_safe(k, t, &s->kids, klink){
		wl_list_remove(&k->klink);
		k->parent = NULL;
	}
	wl_list_for_each(k, &surfs, link)
		if(k->pparent == s)
			k->pparent = NULL;
	/* role objects may outlive the surface */
	if(s->subres) wl_resource_set_user_data(s->subres, NULL);
	if(s->xdg) wl_resource_set_user_data(s->xdg, NULL);
	if(s->top) wl_resource_set_user_data(s->top, NULL);
	if(s->pop) wl_resource_set_user_data(s->pop, NULL);
	if(s->layer) wl_resource_set_user_data(s->layer, NULL);
	wl_resource_for_each_safe(c, n, &s->pframes)
		wl_resource_destroy(c);
	wl_resource_for_each_safe(c, n, &s->frames)
		wl_resource_destroy(c);
	setbuf_(s, NULL);
	wl_list_remove(&s->link);
	free(s->pix);
	free(s->title);
	free(s);
}

static void
region_rect(struct wl_client *c, struct wl_resource *r, int32_t x, int32_t y, int32_t w, int32_t h)
{
	(void)c; (void)r; (void)x; (void)y; (void)w; (void)h;
}

static const struct wl_region_interface region_impl = { destroyreq, region_rect, region_rect };

static struct wl_resource*
mkres(struct wl_client *c, const struct wl_interface *i, int v, uint32_t id, const void *impl,
	void *data, wl_resource_destroy_func_t gone)
{
	struct wl_resource *r;

	r = wl_resource_create(c, i, v, id);
	if(r == NULL)
		wl_client_post_no_memory(c);
	else
		wl_resource_set_implementation(r, impl, data, gone);
	return r;
}

static void
c_surface(struct wl_client *c, struct wl_resource *r, uint32_t id)
{
	Surf *s;

	NEW(s);
	s->res = mkres(c, &wl_surface_interface, wl_resource_get_version(r), id, &surface_impl, s, surfgone);
	if(s->res == NULL){
		free(s);
		return;
	}
	s->id = nextid++;
	s->bufgone.notify = bufgone;
	wl_list_init(&s->pframes);
	wl_list_init(&s->frames);
	wl_list_init(&s->kids);
	wl_list_insert(&surfs, &s->link);
}

static void
c_region(struct wl_client *c, struct wl_resource *r, uint32_t id)
{
	mkres(c, &wl_region_interface, wl_resource_get_version(r), id, &region_impl, NULL, NULL);
}

static const struct wl_compositor_interface compositor_impl = { .create_surface = c_surface, .create_region = c_region };

/* ---- subsurfaces ---- */

static void
subgone(struct wl_resource *r)
{
	Surf *s = wl_resource_get_user_data(r);

	if(s == NULL)
		return;
	s->subres = NULL;
	unparent(s);
}

static void
sub_pos(struct wl_client *c, struct wl_resource *r, int32_t x, int32_t y)
{
	Surf *s = wl_resource_get_user_data(r), *root;

	(void)c;
	if(s == NULL)
		return;
	s->sx = clampadd(x, 0);
	s->sy = clampadd(y, 0);
	root = rootof(s);
	compose(root, (Box){0, 0, root->w, root->h});
}

static void
sub_place(Surf *s, struct wl_resource *sib, int above)
{
	Surf *b;

	if(s == NULL || s->parent == NULL)
		return;
	b = wl_resource_get_user_data(sib);
	if(b == s || b->parent != s->parent && b != s->parent)
		return;
	wl_list_remove(&s->klink);
	if(b == s->parent)	/* we don't put anything below the parent */
		wl_list_insert(&s->parent->kids, &s->klink);
	else
		wl_list_insert(above ? &b->klink : b->klink.prev, &s->klink);
}

static void
sub_above(struct wl_client *c, struct wl_resource *r, struct wl_resource *sib)
{
	(void)c;
	sub_place(wl_resource_get_user_data(r), sib, 1);
}

static void
sub_below(struct wl_client *c, struct wl_resource *r, struct wl_resource *sib)
{
	(void)c;
	sub_place(wl_resource_get_user_data(r), sib, 0);
}

static const struct wl_subsurface_interface sub_impl = {
	destroyreq, sub_pos, sub_above, sub_below, nop, nop,
};

static void
sc_get(struct wl_client *c, struct wl_resource *r, uint32_t id, struct wl_resource *sr, struct wl_resource *pr)
{
	Surf *s = wl_resource_get_user_data(sr), *p = wl_resource_get_user_data(pr), *q;

	for(q = p; q; q = q->parent)
		if(q == s)
			break;
	if(q || s->role != None && s->role != Sub || s->subres){
		wl_resource_post_error(r, WL_SUBCOMPOSITOR_ERROR_BAD_SURFACE, "bad surface for a subsurface");
		return;
	}
	s->subres = mkres(c, &wl_subsurface_interface, wl_resource_get_version(r), id, &sub_impl, s, subgone);
	if(s->subres == NULL)
		return;
	s->role = Sub;
	s->parent = p;
	wl_list_insert(p->kids.prev, &s->klink);
}

static const struct wl_subcompositor_interface subcomp_impl = { destroyreq, sc_get };

/* ---- xdg-shell ---- */

static void
topgone(struct wl_resource *r)
{
	Surf *s = wl_resource_get_user_data(r);

	if(s == NULL)
		return;
	s->top = NULL;
	unmap(s);
}

static void
t_title(struct wl_client *c, struct wl_resource *r, const char *t)
{
	Surf *s = wl_resource_get_user_data(r);

	(void)c;
	if(s == NULL)
		return;
	free(s->title);
	s->title = strdup(t);
	if(s->sentnew)
		tell("title %d %.1000s", s->id, t);
}

static void t_parent(struct wl_client *c, struct wl_resource *r, struct wl_resource *p) { (void)c; (void)r; (void)p; }
static void t_appid(struct wl_client *c, struct wl_resource *r, const char *s) { (void)c; (void)r; (void)s; }
static void t_menu(struct wl_client *c, struct wl_resource *r, struct wl_resource *s, uint32_t n, int32_t x, int32_t y) { (void)c; (void)r; (void)s; (void)n; (void)x; (void)y; }
static void t_move(struct wl_client *c, struct wl_resource *r, struct wl_resource *s, uint32_t n) { (void)c; (void)r; (void)s; (void)n; }
static void t_resize(struct wl_client *c, struct wl_resource *r, struct wl_resource *s, uint32_t n, uint32_t e) { (void)c; (void)r; (void)s; (void)n; (void)e; }
static void t_size(struct wl_client *c, struct wl_resource *r, int32_t w, int32_t h) { (void)c; (void)r; (void)w; (void)h; }

/* maximize, fullscreen: refused by repeating the configure, as asked for */
static void
t_state(struct wl_client *c, struct wl_resource *r)
{
	Surf *s = wl_resource_get_user_data(r);

	(void)c;
	if(s && s->configured)
		conftop(s);
}

static void
t_full(struct wl_client *c, struct wl_resource *r, struct wl_resource *o)
{
	(void)o;
	t_state(c, r);
}

static const struct xdg_toplevel_interface top_impl = {
	.destroy = destroyreq, .set_parent = t_parent, .set_title = t_title, .set_app_id = t_appid,
	.show_window_menu = t_menu, .move = t_move, .resize = t_resize,
	.set_max_size = t_size, .set_min_size = t_size,
	.set_maximized = t_state, .unset_maximized = t_state,
	.set_fullscreen = t_full, .unset_fullscreen = t_state, .set_minimized = nop,
};

static void
popgone(struct wl_resource *r)
{
	Surf *s = wl_resource_get_user_data(r);

	if(s == NULL)
		return;
	s->pop = NULL;
	unmap(s);
}

static void
pop_grab(struct wl_client *c, struct wl_resource *r, struct wl_resource *seat, uint32_t n)
{
	Surf *s = wl_resource_get_user_data(r);

	(void)c; (void)seat; (void)n;
	if(s)
		s->grab = 1;
}

/* Where the positioner puts the popup, relative to its parent. */
static void
position(Surf *s, Pos *p)
{
	int x, y;

	x = p->ax + p->aw/2;
	y = p->ay + p->ah/2;
	switch(p->anchor){
	case XDG_POSITIONER_ANCHOR_LEFT: case XDG_POSITIONER_ANCHOR_TOP_LEFT:
	case XDG_POSITIONER_ANCHOR_BOTTOM_LEFT: x = p->ax; break;
	case XDG_POSITIONER_ANCHOR_RIGHT: case XDG_POSITIONER_ANCHOR_TOP_RIGHT:
	case XDG_POSITIONER_ANCHOR_BOTTOM_RIGHT: x = p->ax + p->aw; break;
	}
	switch(p->anchor){
	case XDG_POSITIONER_ANCHOR_TOP: case XDG_POSITIONER_ANCHOR_TOP_LEFT:
	case XDG_POSITIONER_ANCHOR_TOP_RIGHT: y = p->ay; break;
	case XDG_POSITIONER_ANCHOR_BOTTOM: case XDG_POSITIONER_ANCHOR_BOTTOM_LEFT:
	case XDG_POSITIONER_ANCHOR_BOTTOM_RIGHT: y = p->ay + p->ah; break;
	}
	switch(p->gravity){
	case XDG_POSITIONER_GRAVITY_LEFT: case XDG_POSITIONER_GRAVITY_TOP_LEFT:
	case XDG_POSITIONER_GRAVITY_BOTTOM_LEFT: x -= p->w; break;
	case XDG_POSITIONER_GRAVITY_RIGHT: case XDG_POSITIONER_GRAVITY_TOP_RIGHT:
	case XDG_POSITIONER_GRAVITY_BOTTOM_RIGHT: break;
	default: x -= p->w/2;
	}
	switch(p->gravity){
	case XDG_POSITIONER_GRAVITY_TOP: case XDG_POSITIONER_GRAVITY_TOP_LEFT:
	case XDG_POSITIONER_GRAVITY_TOP_RIGHT: y -= p->h; break;
	case XDG_POSITIONER_GRAVITY_BOTTOM: case XDG_POSITIONER_GRAVITY_BOTTOM_LEFT:
	case XDG_POSITIONER_GRAVITY_BOTTOM_RIGHT: break;
	default: y -= p->h/2;
	}
	s->ox = x + p->dx;
	s->oy = y + p->dy;
	s->ow = p->w;
	s->oh = p->h;
}

static void
pop_repos(struct wl_client *c, struct wl_resource *r, struct wl_resource *pr, uint32_t token)
{
	(void)c; (void)r; (void)pr; (void)token;	/* version 3; we offer 2 */
}

static const struct xdg_popup_interface pop_impl = { destroyreq, pop_grab, pop_repos };

static int
takerole(Surf *s, int role, struct wl_resource *r, uint32_t err)
{
	if(s == NULL || s->role != None && s->role != role || s->top || s->pop || s->layer){
		wl_resource_post_error(r, err, "the surface has another role");
		return -1;
	}
	s->role = role;
	return 0;
}

static void
x_top(struct wl_client *c, struct wl_resource *r, uint32_t id)
{
	Surf *s = wl_resource_get_user_data(r);

	if(takerole(s, Toplevel, r, XDG_SURFACE_ERROR_ALREADY_CONSTRUCTED) == 0)
		s->top = mkres(c, &xdg_toplevel_interface, wl_resource_get_version(r), id, &top_impl, s, topgone);
}

static void
x_popup(struct wl_client *c, struct wl_resource *r, uint32_t id, struct wl_resource *par, struct wl_resource *pos)
{
	Surf *s = wl_resource_get_user_data(r);

	if(takerole(s, Popup, r, XDG_SURFACE_ERROR_ALREADY_CONSTRUCTED) < 0)
		return;
	s->pparent = par ? wl_resource_get_user_data(par) : NULL;	/* else: layer get_popup */
	position(s, wl_resource_get_user_data(pos));
	s->pop = mkres(c, &xdg_popup_interface, wl_resource_get_version(r), id, &pop_impl, s, popgone);
}

static void
x_geom(struct wl_client *c, struct wl_resource *r, int32_t x, int32_t y, int32_t w, int32_t h)
{
	Surf *s = wl_resource_get_user_data(r);

	(void)c;
	if(s && w > 0 && h > 0)
		s->geom = (Box){clampadd(x, 0), clampadd(y, 0), clampadd(x, w), clampadd(y, h)};
}

static void x_ack(struct wl_client *c, struct wl_resource *r, uint32_t n) { (void)c; (void)r; (void)n; }

static const struct xdg_surface_interface xdg_impl = { destroyreq, x_top, x_popup, x_geom, x_ack };

static void
xdggone(struct wl_resource *r)
{
	Surf *s = wl_resource_get_user_data(r);

	if(s)
		s->xdg = NULL;
}

static void pos_size(struct wl_client *c, struct wl_resource *r, int32_t w, int32_t h)
{ Pos *p = wl_resource_get_user_data(r); (void)c; p->w = clampadd(w, 0); p->h = clampadd(h, 0); }
static void pos_rect(struct wl_client *c, struct wl_resource *r, int32_t x, int32_t y, int32_t w, int32_t h)
{ Pos *p = wl_resource_get_user_data(r); (void)c; p->ax = clampadd(x, 0); p->ay = clampadd(y, 0); p->aw = clampadd(w, 0); p->ah = clampadd(h, 0); }
static void pos_anchor(struct wl_client *c, struct wl_resource *r, uint32_t a)
{ Pos *p = wl_resource_get_user_data(r); (void)c; p->anchor = a; }
static void pos_grav(struct wl_client *c, struct wl_resource *r, uint32_t g)
{ Pos *p = wl_resource_get_user_data(r); (void)c; p->gravity = g; }
static void pos_adj(struct wl_client *c, struct wl_resource *r, uint32_t a) { (void)c; (void)r; (void)a; }
static void pos_off(struct wl_client *c, struct wl_resource *r, int32_t x, int32_t y)
{ Pos *p = wl_resource_get_user_data(r); (void)c; p->dx = clampadd(x, 0); p->dy = clampadd(y, 0); }

static const struct xdg_positioner_interface pos_impl = {
	.destroy = destroyreq, .set_size = pos_size, .set_anchor_rect = pos_rect,
	.set_anchor = pos_anchor, .set_gravity = pos_grav,
	.set_constraint_adjustment = pos_adj, .set_offset = pos_off,
};

static void posgone(struct wl_resource *r) { free(wl_resource_get_user_data(r)); }

static void
wb_pos(struct wl_client *c, struct wl_resource *r, uint32_t id)
{
	Pos *p;

	NEW(p);
	if(mkres(c, &xdg_positioner_interface, wl_resource_get_version(r), id, &pos_impl, p, posgone) == NULL)
		free(p);
}

static void
wb_surface(struct wl_client *c, struct wl_resource *r, uint32_t id, struct wl_resource *sr)
{
	Surf *s = wl_resource_get_user_data(sr);

	if(s->xdg || s->role == Sub || s->role == Layer || s->role == Cursorrole){
		wl_resource_post_error(r, XDG_WM_BASE_ERROR_ROLE, "the surface has another role");
		return;
	}
	s->xdg = mkres(c, &xdg_surface_interface, wl_resource_get_version(r), id, &xdg_impl, s, xdggone);
}

static const struct xdg_wm_base_interface wmbase_impl = { destroyreq, wb_pos, wb_surface, x_ack };

/* ---- xdg-decoration: p9wm draws the borders ---- */

static void
deco_mode(struct wl_client *c, struct wl_resource *r, uint32_t m)
{
	(void)c; (void)m;
	zxdg_toplevel_decoration_v1_send_configure(r, ZXDG_TOPLEVEL_DECORATION_V1_MODE_SERVER_SIDE);
}

static void deco_unset(struct wl_client *c, struct wl_resource *r) { deco_mode(c, r, 0); }

static const struct zxdg_toplevel_decoration_v1_interface deco_impl = { destroyreq, deco_mode, deco_unset };

static void
dm_get(struct wl_client *c, struct wl_resource *r, uint32_t id, struct wl_resource *top)
{
	struct wl_resource *d;

	(void)top;
	d = mkres(c, &zxdg_toplevel_decoration_v1_interface, wl_resource_get_version(r), id, &deco_impl, NULL, NULL);
	if(d)
		deco_mode(c, d, 0);
}

static const struct zxdg_decoration_manager_v1_interface decomgr_impl = { destroyreq, dm_get };

/* ---- layer-shell ---- */

static void
layergone(struct wl_resource *r)
{
	Surf *s = wl_resource_get_user_data(r);

	if(s == NULL)
		return;
	s->layer = NULL;
	unmap(s);
}

#define LSURF Surf *s = wl_resource_get_user_data(r); (void)c; if(s == NULL) return

/* A change after the first configure needs another one. */
static void
relayer(Surf *s)
{
	if(!s->configured)
		return;
	conflayer(s);
	if(s->mapped)
		tell("over %d %d %d %d %d %d 0", s->id, s->ox, s->oy, s->ow, s->oh, s->kbd != 0);
}

static void ls_size(struct wl_client *c, struct wl_resource *r, uint32_t w, uint32_t h)
{ LSURF; s->lw = w > 16384 ? 16384 : w; s->lh = h > 16384 ? 16384 : h; relayer(s); }
static void ls_anchor(struct wl_client *c, struct wl_resource *r, uint32_t a) { LSURF; s->anchor = a; relayer(s); }
static void ls_zone(struct wl_client *c, struct wl_resource *r, int32_t z) { (void)c; (void)r; (void)z; }
static void ls_margin(struct wl_client *c, struct wl_resource *r, int32_t t, int32_t rt, int32_t b, int32_t l)
{ LSURF; s->mt = clampadd(t, 0); s->mr = clampadd(rt, 0); s->mb = clampadd(b, 0); s->ml = clampadd(l, 0); relayer(s); }
static void ls_kbd(struct wl_client *c, struct wl_resource *r, uint32_t k) { LSURF; s->kbd = k; relayer(s); }
static void ls_layer(struct wl_client *c, struct wl_resource *r, uint32_t l) { (void)c; (void)r; (void)l; }
static void ls_edge(struct wl_client *c, struct wl_resource *r, uint32_t e) { (void)c; (void)r; (void)e; }

static void
ls_popup(struct wl_client *c, struct wl_resource *r, struct wl_resource *pop)
{
	Surf *p;
	LSURF;
	p = wl_resource_get_user_data(pop);
	if(p)
		p->pparent = s;
}

static const struct zwlr_layer_surface_v1_interface layer_impl = {
	.set_size = ls_size, .set_anchor = ls_anchor, .set_exclusive_zone = ls_zone,
	.set_margin = ls_margin, .set_keyboard_interactivity = ls_kbd, .get_popup = ls_popup,
	.ack_configure = x_ack, .destroy = destroyreq, .set_layer = ls_layer,
	.set_exclusive_edge = ls_edge,
};

static void
lsh_get(struct wl_client *c, struct wl_resource *r, uint32_t id, struct wl_resource *sr,
	struct wl_resource *o, uint32_t layer, const char *ns)
{
	Surf *s = wl_resource_get_user_data(sr);
	Out *w;
	int i;

	(void)layer; (void)ns;
	if(s->xdg || takerole(s, Layer, r, ZWLR_LAYER_SHELL_V1_ERROR_ROLE) < 0)
		return;
	s->lout = curout;
	w = o ? wl_resource_get_user_data(o) : NULL;
	for(i = 0; w && i < nout; i++)
		if(outs[i] == w)
			s->lout = i;
	s->layer = mkres(c, &zwlr_layer_surface_v1_interface, wl_resource_get_version(r), id, &layer_impl, s, layergone);
}

static const struct zwlr_layer_shell_v1_interface layershell_impl = { lsh_get, destroyreq };

/* ---- xdg-activation: tokens for launchers; focus stays p9wm's business ---- */

static void ac_serial(struct wl_client *c, struct wl_resource *r, uint32_t n, struct wl_resource *s) { (void)c; (void)r; (void)n; (void)s; }
static void
ac_commit(struct wl_client *c, struct wl_resource *r)
{
	static int n;
	char t[32];

	(void)c;
	snprintf(t, sizeof t, "p9wl-%d", ++n);
	xdg_activation_token_v1_send_done(r, t);
}
static const struct xdg_activation_token_v1_interface token_impl = {
	.set_serial = ac_serial, .set_app_id = t_appid, .set_surface = t_parent, .commit = ac_commit, .destroy = destroyreq,
};
static void
ac_token(struct wl_client *c, struct wl_resource *r, uint32_t id)
{
	mkres(c, &xdg_activation_token_v1_interface, wl_resource_get_version(r), id, &token_impl, NULL, NULL);
}
static void ac_activate(struct wl_client *c, struct wl_resource *r, const char *t, struct wl_resource *s) { (void)c; (void)r; (void)t; (void)s; }
static const struct xdg_activation_v1_interface activation_impl = { destroyreq, ac_token, ac_activate };

/* ---- seat ---- */

static void
ptr_cursor(struct wl_client *c, struct wl_resource *r, uint32_t n, struct wl_resource *sr, int32_t hx, int32_t hy)
{
	Surf *s;

	(void)r; (void)n;
	if(msub == NULL || clientof(msub) != c)
		return;
	s = sr ? wl_resource_get_user_data(sr) : NULL;
	if(s && s->role != None && s->role != Cursorrole)
		return;
	if(s)
		s->role = Cursorrole;
	cursurf = sr;
	curhx = hx < 0 || hx > 63 ? 0 : hx;
	curhy = hy < 0 || hy > 63 ? 0 : hy;
	sendcursor(s);
}

static const struct wl_pointer_interface ptr_impl = { ptr_cursor, destroyreq };
static const struct wl_keyboard_interface kbd_impl = { destroyreq };
static const struct wl_touch_interface touch_impl = { destroyreq };

static void
seat_ptr(struct wl_client *c, struct wl_resource *r, uint32_t id)
{
	struct wl_resource *p;

	p = mkres(c, &wl_pointer_interface, wl_resource_get_version(r), id, &ptr_impl, NULL, unlinkres);
	if(p)
		wl_list_insert(&pointers, wl_resource_get_link(p));
}

static void
seat_kbd(struct wl_client *c, struct wl_resource *r, uint32_t id)
{
	struct wl_resource *k;

	k = mkres(c, &wl_keyboard_interface, wl_resource_get_version(r), id, &kbd_impl, NULL, unlinkres);
	if(k == NULL)
		return;
	wl_list_insert(&keyboards, wl_resource_get_link(k));
	if(kmfd >= 0)
		wl_keyboard_send_keymap(k, WL_KEYBOARD_KEYMAP_FORMAT_XKB_V1, kmfd, kmsize);
	if(wl_resource_get_version(k) >= WL_KEYBOARD_REPEAT_INFO_SINCE_VERSION)
		wl_keyboard_send_repeat_info(k, 30, 500);	/* as wm/kms.c */
	if(kfocus && clientof(kfocus) == c){
		kbdenter(k);
		sendmods();
	}
}

static void
seat_touch(struct wl_client *c, struct wl_resource *r, uint32_t id)
{
	mkres(c, &wl_touch_interface, wl_resource_get_version(r), id, &touch_impl, NULL, NULL);
}

static const struct wl_seat_interface seat_impl = { seat_ptr, seat_kbd, seat_touch, destroyreq };

/* ---- the selection: text, shared with p9wm's snarf ---- */

static const char *textmime[] = { "text/plain;charset=utf-8", "UTF8_STRING", "text/plain", "STRING", "TEXT" };

static void
off_receive(struct wl_client *c, struct wl_resource *r, const char *mime, int32_t fd)
{
	size_t n, w;
	ssize_t k;

	(void)c; (void)r; (void)mime;
	/* at most Maxsel bytes: that fits a pipe, so no need to wait */
	fcntl(fd, F_SETFL, O_NONBLOCK);
	n = snarf ? strlen(snarf) : 0;
	for(w = 0; w < n; w += k)
		if((k = write(fd, snarf+w, n-w)) <= 0)
			break;
	close(fd);
}

static void off_accept(struct wl_client *c, struct wl_resource *r, uint32_t n, const char *m) { (void)c; (void)r; (void)n; (void)m; }
static void off_actions(struct wl_client *c, struct wl_resource *r, uint32_t a, uint32_t b) { (void)c; (void)r; (void)a; (void)b; }

static const struct wl_data_offer_interface offer_impl = { off_accept, off_receive, destroyreq, nop, off_actions };

/* Offer the snarf text to a client's data devices (or only to dev). */
static void
sendselection(struct wl_client *c, struct wl_resource *dev)
{
	struct wl_resource *d, *o;
	int i;

	wl_resource_for_each(d, &datadevs){
		if(wl_resource_get_client(d) != c || dev && d != dev)
			continue;
		if(snarf == NULL || snarf[0] == 0){
			wl_data_device_send_selection(d, NULL);
			continue;
		}
		o = mkres(c, &wl_data_offer_interface, wl_resource_get_version(d), 0, &offer_impl, NULL, NULL);
		if(o == NULL)
			return;
		wl_data_device_send_data_offer(d, o);
		for(i = 0; i < nelem(textmime); i++)
			wl_data_offer_send_offer(o, textmime[i]);
		wl_data_device_send_selection(d, o);
	}
}

static void
endsel(void)
{
	if(selev)
		wl_event_source_remove(selev);
	selev = NULL;
	free(selbuf);
	selbuf = NULL;
}

static int
onsel(int fd, uint32_t mask, void *data)
{
	int n;

	(void)mask; (void)data;
	n = read(fd, selbuf+nsel, Maxsel-nsel);
	if(n < 0 && (errno == EAGAIN || errno == EINTR))
		return 0;
	if(n > 0)
		nsel += n;
	if(n > 0 && nsel < Maxsel)
		return 0;
	selbuf[nsel] = 0;
	free(snarf);
	snarf = strdup(selbuf);
	tell("snarf %s", snarf);
	endsel();
	close(fd);
	if(kfocus)
		sendselection(clientof(kfocus), NULL);
	return 0;
}

/* Read a client's new selection at once: it stays after the client exits. */
static void
readsel(Source *s)
{
	int p[2];

	if(s->mime == NULL || pipe2(p, O_CLOEXEC|O_NONBLOCK) < 0)
		return;
	if(selev)
		endsel();	/* its fd leaks only until the writer closes; rare */
	wl_data_source_send_send(s->res, s->mime, p[1]);
	close(p[1]);
	selbuf = xcalloc(Maxsel+1);
	nsel = 0;
	selev = wl_event_loop_add_fd(loop, p[0], WL_EVENT_READABLE, onsel, NULL);
}

static void
src_offer(struct wl_client *c, struct wl_resource *r, const char *mime)
{
	Source *s = wl_resource_get_user_data(r);
	int i;

	(void)c;
	for(i = 0; i < nelem(textmime); i++)
		if(strcmp(mime, textmime[i]) == 0 && (s->mime == NULL || i < s->rank)){
			free(s->mime);
			s->mime = strdup(mime);
			s->rank = i;
		}
}

static void src_actions(struct wl_client *c, struct wl_resource *r, uint32_t a) { (void)c; (void)r; (void)a; }
static const struct wl_data_source_interface src_impl = { src_offer, destroyreq, src_actions };

static void
srcgone(struct wl_resource *r)
{
	Source *s = wl_resource_get_user_data(r);

	if(selsrc == s)
		selsrc = NULL;
	free(s->mime);
	free(s);
}

static void
dd_drag(struct wl_client *c, struct wl_resource *r, struct wl_resource *src, struct wl_resource *o, struct wl_resource *i, uint32_t n)
{
	(void)c; (void)r; (void)o; (void)i; (void)n;
	if(src)
		wl_data_source_send_cancelled(src);
}

static void
dd_sel(struct wl_client *c, struct wl_resource *r, struct wl_resource *src, uint32_t n)
{
	Source *s = src ? wl_resource_get_user_data(src) : NULL;

	(void)c; (void)r; (void)n;
	if(selsrc && selsrc != s)
		wl_data_source_send_cancelled(selsrc->res);
	selsrc = s;
	if(s)
		readsel(s);
}

static const struct wl_data_device_interface dd_impl = { dd_drag, dd_sel, destroyreq };

static void
ddm_source(struct wl_client *c, struct wl_resource *r, uint32_t id)
{
	Source *s;

	NEW(s);
	s->res = mkres(c, &wl_data_source_interface, wl_resource_get_version(r), id, &src_impl, s, srcgone);
	if(s->res == NULL)
		free(s);
}

static void
ddm_dev(struct wl_client *c, struct wl_resource *r, uint32_t id, struct wl_resource *seat)
{
	struct wl_resource *d;

	(void)seat;
	d = mkres(c, &wl_data_device_interface, wl_resource_get_version(r), id, &dd_impl, NULL, unlinkres);
	if(d == NULL)
		return;
	wl_list_insert(&datadevs, wl_resource_get_link(d));
	if(kfocus && clientof(kfocus) == c)
		sendselection(c, d);
}

static const struct wl_data_device_manager_interface ddm_impl = { ddm_source, ddm_dev };

/* ---- outputs and globals ---- */

static const struct wl_output_interface output_impl = { destroyreq };

static void
bindout(struct wl_client *c, void *data, uint32_t v, uint32_t id)
{
	Out *o = data;
	struct wl_resource *r;

	r = mkres(c, &wl_output_interface, v, id, &output_impl, o, NULL);
	if(r == NULL)
		return;
	wl_output_send_geometry(r, o->x, o->y, 0, 0, WL_OUTPUT_SUBPIXEL_UNKNOWN, "p9wm", o->name, 0);
	wl_output_send_mode(r, WL_OUTPUT_MODE_CURRENT, o->w, o->h, 60000);
	if(v >= WL_OUTPUT_SCALE_SINCE_VERSION)
		wl_output_send_scale(r, 1);
	if(v >= WL_OUTPUT_NAME_SINCE_VERSION)
		wl_output_send_name(r, o->name);
	if(v >= WL_OUTPUT_DONE_SINCE_VERSION)
		wl_output_send_done(r);
}

/* Old outputs are withdrawn but kept: clients may still bind or name them. */
static void
clearouts(void)
{
	while(nout > 0)
		wl_global_remove(outs[--nout]->g);
	curout = 0;
}

static void
addout(char *name, int x, int y, int w, int h)
{
	Out *o;
	Surf *s;

	if(nout == Maxout)
		return;
	NEW(o);
	snprintf(o->name, sizeof o->name, "%s", name);
	o->x = x; o->y = y; o->w = w; o->h = h;
	o->g = wl_global_create(dpy, &wl_output_interface, 4, o, bindout);
	outs[nout++] = o;
	wl_list_for_each(s, &surfs, link)
		if(s->role == Layer && s->layer && s->lout == nout-1)
			relayer(s);
}

typedef struct Global Global;
struct Global {
	const struct wl_interface *i;
	int v;
	const void *impl;
};

static const Global globals[] = {
	{ &wl_compositor_interface, 4, &compositor_impl },
	{ &wl_subcompositor_interface, 1, &subcomp_impl },
	{ &wl_data_device_manager_interface, 3, &ddm_impl },
	{ &wl_seat_interface, 5, &seat_impl },
	{ &xdg_wm_base_interface, 2, &wmbase_impl },
	{ &zxdg_decoration_manager_v1_interface, 1, &decomgr_impl },
	{ &zwlr_layer_shell_v1_interface, 4, &layershell_impl },
	{ &xdg_activation_v1_interface, 1, &activation_impl },
};

static void
bindglobal(struct wl_client *c, void *data, uint32_t v, uint32_t id)
{
	const Global *g = data;
	struct wl_resource *r;

	r = mkres(c, g->i, v, id, g->impl, NULL, NULL);
	if(r && g->i == &wl_seat_interface){
		wl_seat_send_capabilities(r, WL_SEAT_CAPABILITY_POINTER|WL_SEAT_CAPABILITY_KEYBOARD);
		if(v >= WL_SEAT_NAME_SINCE_VERSION)
			wl_seat_send_name(r, "seat0");
	}
}

/* ---- from p9wm ---- */

static Surf*
surfid(int id)
{
	Surf *s;

	wl_list_for_each(s, &surfs, link)
		if(s->id == id)
			return s;
	return NULL;
}

static void
run(char *m, int fd)
{
	char name[32];
	Surf *s, *t;
	struct stat st;
	int id, a, b, c, d;
	unsigned ms;
	char *p;

	if(sscanf(m, "mouse %d %d %d %d %u", &id, &a, &b, &c, &ms) == 5)
		onmouse(id ? surfid(id) : NULL, a, b, c, ms);
	else if(sscanf(m, "key %d %d %d", &a, &b, &c) == 3)
		onkey(a, b, c);
	else if(strcmp(m, "release") == 0){
		for(a = 0; a < nelem(pressed); a++)
			if(pressed[a])
				onkey(a, 0, 1);
	}else if(sscanf(m, "rune %d %d", &a, &b) == 2)
		onrune(a, b);
	else if(sscanf(m, "focus %d %d", &id, &a) == 2){
		curout = a;
		setkfocus(id ? surfid(id) : NULL);
	}else if(sscanf(m, "size %d %d %d", &id, &a, &b) == 3){
		s = surfid(id);
		if(s && s->top){
			s->cw = a;
			s->ch = b;
			conftop(s);
		}
	}else if(sscanf(m, "close %d", &id) == 1){
		s = surfid(id);
		if(s && s->top)
			xdg_toplevel_send_close(s->top);
	}else if(strcmp(m, "outside") == 0){
		wl_list_for_each_safe(s, t, &surfs, link)
			if(s->pop && s->grab && s->mapped)
				xdg_popup_send_popup_done(s->pop);
	}else if(sscanf(m, "outs %d", &a) == 1)
		clearouts();
	else if(sscanf(m, "out %31s %d %d %d %d", name, &a, &b, &c, &d) == 5)
		addout(name, a, b, c, d);
	else if(strncmp(m, "snarf ", 6) == 0){
		if(snarf && strcmp(snarf, m+6) == 0)
			return;		/* our own, coming back */
		free(snarf);
		snarf = strdup(m+6);
		if(selsrc)
			wl_data_source_send_cancelled(selsrc->res);
		selsrc = NULL;
		if(kfocus)
			sendselection(clientof(kfocus), NULL);
	}else if(strcmp(m, "keymap") == 0 && fd >= 0 && fstat(fd, &st) == 0 && st.st_size > 0){
		p = mmap(NULL, st.st_size, PROT_READ, MAP_PRIVATE, fd, 0);
		if(p != MAP_FAILED){
			setkeymap(p);
			munmap(p, st.st_size);
		}
	}else
		fprintf(stderr, "p9wl: from p9wm: %.60s?\n", m);
}

static int
onp9wm(int s, uint32_t mask, void *data)
{
	static char buf[Maxmsg+1];
	struct msghdr m;
	struct iovec v;
	union { struct cmsghdr h; char b[CMSG_SPACE(sizeof(int))]; } c;
	struct cmsghdr *h;
	int n, fd;

	(void)mask; (void)data;
	for(;;){
		memset(&m, 0, sizeof m);
		v.iov_base = buf;
		v.iov_len = Maxmsg;
		m.msg_iov = &v;
		m.msg_iovlen = 1;
		m.msg_control = c.b;
		m.msg_controllen = sizeof c.b;
		n = recvmsg(s, &m, MSG_DONTWAIT|MSG_CMSG_CLOEXEC);
		if(n < 0 && (errno == EAGAIN || errno == EINTR))
			return 0;
		if(n <= 0){
			wl_display_terminate(dpy);
			return 0;
		}
		fd = -1;
		for(h = CMSG_FIRSTHDR(&m); h; h = CMSG_NXTHDR(&m, h))
			if(h->cmsg_level == SOL_SOCKET && h->cmsg_type == SCM_RIGHTS)
				memcpy(&fd, CMSG_DATA(h), sizeof fd);
		buf[n] = 0;
		run(buf, fd);
		if(fd >= 0)
			close(fd);
	}
}

int
main(int argc, char **argv)
{
	struct sockaddr_un sa;
	const char *name;
	int i;

	if(argc != 2 || strlen(argv[1]) >= sizeof sa.sun_path){
		fprintf(stderr, "usage: p9wl socket (p9wm starts it)\n");
		return 2;
	}
	signal(SIGPIPE, SIG_IGN);
	sock = socket(AF_UNIX, SOCK_SEQPACKET|SOCK_CLOEXEC, 0);
	memset(&sa, 0, sizeof sa);
	sa.sun_family = AF_UNIX;
	strcpy(sa.sun_path, argv[1]);
	if(sock < 0 || connect(sock, (struct sockaddr*)&sa, sizeof sa) < 0){
		fprintf(stderr, "p9wl: %s: %s\n", argv[1], strerror(errno));
		return 1;
	}
	wl_list_init(&surfs);
	wl_list_init(&pointers);
	wl_list_init(&keyboards);
	wl_list_init(&datadevs);
	xkb = xkb_context_new(XKB_CONTEXT_NO_FLAGS);
	setkeymap(NULL);
	dpy = wl_display_create();
	loop = wl_display_get_event_loop(dpy);
	frametimer = wl_event_loop_add_timer(loop, onframe, NULL);
	wl_display_init_shm(dpy);
	for(i = 0; i < nelem(globals); i++)
		wl_global_create(dpy, globals[i].i, globals[i].v, (void*)&globals[i], bindglobal);
	onp9wm(sock, 0, NULL);		/* the outputs, before any client */
	wl_event_loop_add_fd(loop, sock, WL_EVENT_READABLE, onp9wm, NULL);
	name = wl_display_add_socket_auto(dpy);
	if(name == NULL){
		fprintf(stderr, "p9wl: no Wayland socket: %s\n", strerror(errno));
		return 1;
	}
	printf("%s\n", name);
	fflush(stdout);
	wl_display_run(dpy);
	wl_display_destroy_clients(dpy);
	return 0;
}
