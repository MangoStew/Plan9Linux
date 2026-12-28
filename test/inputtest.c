/* For step31-input.sh: a window that says what the pointer does in it.
 * inputtest NAME [drag|mark|gone|lock|confine]
 *	drag: button 1 drags the text "from NAME", with a red square for a
 *	picture; gone: and the program ends as soon as it does. mark: button 1
 *	makes "mark NAME" the primary selection. Button 2 pastes that. What is
 *	dropped here is taken. lock: button 1 locks the pointer, or frees it, with
 *	10 20 for where it is then; confine: keeps it in 50 50 100x100. */
#define _GNU_SOURCE
#include <fcntl.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mman.h>
#include <unistd.h>
#include <linux/input-event-codes.h>
#include <wayland-client.h>
#include "xdg.h"
#include "primary.h"
#include "cons.h"
#include "rel.h"

static struct wl_display *dpy;
static struct wl_compositor *comp;
static struct wl_shm *shm;
static struct xdg_wm_base *base;
static struct wl_seat *seat;
static struct wl_data_device_manager *ddm;
static struct wl_data_device *dd;
static struct zwp_primary_selection_device_manager_v1 *pm;
static struct zwp_primary_selection_device_v1 *pd;
static struct wl_data_offer *offer, *dropped;
static struct zwp_primary_selection_offer_v1 *poffer;
static struct wl_surface *win;
static struct wl_pointer *ptr;
static struct zwp_pointer_constraints_v1 *cm;
static struct zwp_relative_pointer_manager_v1 *rm;
static struct zwp_locked_pointer_v1 *locked;
static struct zwp_confined_pointer_v1 *confined;
static const char *name, *mode = "";
static int w = 200, h = 200, ready;
static int infd = -1;
static const char *inwhat;

#define BIND(var, iface, v) if(strcmp(i, iface.name) == 0) var = wl_registry_bind(r, n, &iface, v)
static void
global(void *d, struct wl_registry *r, uint32_t n, const char *i, uint32_t v)
{
	BIND(comp, wl_compositor_interface, 5);
	BIND(shm, wl_shm_interface, 1);
	BIND(base, xdg_wm_base_interface, 1);
	BIND(seat, wl_seat_interface, 5);
	BIND(ddm, wl_data_device_manager_interface, 3);
	BIND(cm, zwp_pointer_constraints_v1_interface, 1);
	BIND(rm, zwp_relative_pointer_manager_v1_interface, 1);
	BIND(pm, zwp_primary_selection_device_manager_v1_interface, 1);
}
static void gone(void *d, struct wl_registry *r, uint32_t n) { }
static const struct wl_registry_listener reg = { global, gone };

static void
show(struct wl_surface *s, int w, int h, uint32_t colour)
{
	uint32_t *p;
	int i, fd;
	struct wl_shm_pool *pool;

	fd = memfd_create("inputtest", MFD_CLOEXEC);
	ftruncate(fd, 4*w*h);
	p = mmap(NULL, 4*w*h, PROT_READ|PROT_WRITE, MAP_SHARED, fd, 0);
	for(i = 0; i < w*h; i++)
		p[i] = colour;
	munmap(p, 4*w*h);
	pool = wl_shm_create_pool(shm, fd, 4*w*h);
	wl_surface_attach(s, wl_shm_pool_create_buffer(pool, 0, w, h, 4*w, WL_SHM_FORMAT_XRGB8888), 0, 0);
	wl_surface_damage(s, 0, 0, w, h);
	wl_surface_commit(s);
	close(fd);
}

static void conf(void *d, struct xdg_surface *x, uint32_t n) { xdg_surface_ack_configure(x, n); ready = 1; show(win, w, h, 0xff008000); }
static const struct xdg_surface_listener xl = { conf };
static void tconf(void *d, struct xdg_toplevel *t, int32_t cw, int32_t ch, struct wl_array *a) { if(cw > 0) w = cw, h = ch; }
static void tclose(void *d, struct xdg_toplevel *t) { exit(0); }
static const struct xdg_toplevel_listener tl = { tconf, tclose };

/* what is given */
static void
give(int fd, const char *what)
{
	dprintf(fd, "%s %s", what, name);
	close(fd);
}
static void starget(void *d, struct wl_data_source *s, const char *m) { }
static void ssend(void *d, struct wl_data_source *s, const char *m, int32_t fd) { give(fd, "from"); }
static void scancel(void *d, struct wl_data_source *s) { printf("drag cancelled\n"); wl_data_source_destroy(s); }
static void sperf(void *d, struct wl_data_source *s) { printf("drag dropped\n"); }
static void sfin(void *d, struct wl_data_source *s) { printf("drag finished\n"); wl_data_source_destroy(s); }
static void sact(void *d, struct wl_data_source *s, uint32_t a) { printf("drag action %u\n", a); }
static const struct wl_data_source_listener sl = { starget, ssend, scancel, sperf, sfin, sact };
static void psend(void *d, struct zwp_primary_selection_source_v1 *s, const char *m, int32_t fd) { give(fd, "mark"); }
static void pcancel(void *d, struct zwp_primary_selection_source_v1 *s) { printf("mark cancelled\n"); zwp_primary_selection_source_v1_destroy(s); }
static const struct zwp_primary_selection_source_v1_listener psl = { psend, pcancel };

/* the pointer */
static struct { int any, src; double v[2]; int n[2], stop; } ax;
static void penter(void *d, struct wl_pointer *p, uint32_t n, struct wl_surface *s, wl_fixed_t x, wl_fixed_t y) { printf("enter\n"); }
static void pleave(void *d, struct wl_pointer *p, uint32_t n, struct wl_surface *s) { printf("leave\n"); }
static void pmotion(void *d, struct wl_pointer *p, uint32_t ms, wl_fixed_t x, wl_fixed_t y)
{
	if(cm && (mode[0] == 'l' || mode[0] == 'c'))
		printf("at %d %d\n", wl_fixed_to_int(x), wl_fixed_to_int(y));
}
static void lon(void *d, struct zwp_locked_pointer_v1 *l) { printf("locked\n"); }
static void loff(void *d, struct zwp_locked_pointer_v1 *l) { printf("unlocked\n"); }
static const struct zwp_locked_pointer_v1_listener ll = { lon, loff };
static void con(void *d, struct zwp_confined_pointer_v1 *l) { printf("confined\n"); }
static void coff(void *d, struct zwp_confined_pointer_v1 *l) { printf("unconfined\n"); }
static const struct zwp_confined_pointer_v1_listener cl = { con, coff };
static void
rmotion(void *d, struct zwp_relative_pointer_v1 *r, uint32_t hi, uint32_t lo, wl_fixed_t x, wl_fixed_t y, wl_fixed_t ux, wl_fixed_t uy)
{
	printf("moved %g %g\n", wl_fixed_to_double(x), wl_fixed_to_double(y));
}
static const struct zwp_relative_pointer_v1_listener rl = { rmotion };
static void
hold(void)
{
	struct wl_region *r;

	if(mode[0] == 'l' && locked == NULL){
		locked = zwp_pointer_constraints_v1_lock_pointer(cm, win, ptr, NULL, ZWP_POINTER_CONSTRAINTS_V1_LIFETIME_PERSISTENT);
		zwp_locked_pointer_v1_add_listener(locked, &ll, NULL);
	}else if(mode[0] == 'l'){
		zwp_locked_pointer_v1_set_cursor_position_hint(locked, wl_fixed_from_int(10), wl_fixed_from_int(20));
		wl_surface_commit(win);
		zwp_locked_pointer_v1_destroy(locked);
		locked = NULL;
	}else if(confined == NULL){
		r = wl_compositor_create_region(comp);
		wl_region_add(r, 50, 50, 100, 100);
		confined = zwp_pointer_constraints_v1_confine_pointer(cm, win, ptr, r, ZWP_POINTER_CONSTRAINTS_V1_LIFETIME_PERSISTENT);
		zwp_confined_pointer_v1_add_listener(confined, &cl, NULL);
		wl_region_destroy(r);
	}else{
		zwp_confined_pointer_v1_destroy(confined);
		confined = NULL;
	}
}
static void
pbutton(void *d, struct wl_pointer *p, uint32_t n, uint32_t ms, uint32_t b, uint32_t on)
{
	struct wl_data_source *s;
	struct zwp_primary_selection_source_v1 *ps;
	struct wl_surface *icon;
	int f[2];

	printf("button %d %s\n", b - BTN_LEFT, on ? "down" : "up");
	if(!on)
		return;
	if(b == BTN_LEFT && (strcmp(mode, "drag") == 0 || strcmp(mode, "gone") == 0)){
		s = wl_data_device_manager_create_data_source(ddm);
		wl_data_source_add_listener(s, &sl, NULL);
		wl_data_source_offer(s, "text/x-test");
		wl_data_source_offer(s, "text/plain");
		wl_data_source_set_actions(s, WL_DATA_DEVICE_MANAGER_DND_ACTION_COPY|WL_DATA_DEVICE_MANAGER_DND_ACTION_MOVE);
		icon = wl_compositor_create_surface(comp);
		wl_data_device_start_drag(dd, s, win, icon, n);
		wl_surface_offset(icon, 5, 5);
		show(icon, 100, 80, 0xffff0000);
		if(mode[0] == 'g'){
			wl_display_roundtrip(dpy);
			exit(0);
		}
	}
	if(b == BTN_LEFT && (mode[0] == 'l' || mode[0] == 'c'))
		hold();
	if(b == BTN_LEFT && strcmp(mode, "mark") == 0){
		ps = zwp_primary_selection_device_manager_v1_create_source(pm);
		zwp_primary_selection_source_v1_add_listener(ps, &psl, NULL);
		zwp_primary_selection_source_v1_offer(ps, "text/plain");
		zwp_primary_selection_device_v1_set_selection(pd, ps, n);
	}
	if(b == BTN_MIDDLE){
		if(poffer == NULL){
			printf("nothing to paste\n");
			return;
		}
		pipe2(f, O_CLOEXEC);
		zwp_primary_selection_offer_v1_receive(poffer, "text/plain", f[1]);
		close(f[1]);
		infd = f[0];
		inwhat = "pasted";
	}
}
static void paxis(void *d, struct wl_pointer *p, uint32_t ms, uint32_t a, wl_fixed_t v) { ax.v[a] += wl_fixed_to_double(v); ax.any = 1; }
static void
pframe(void *d, struct wl_pointer *p)
{
	if(ax.any)
		printf("scroll %g %g source %d notches %d %d%s\n", ax.v[1], ax.v[0], ax.src, ax.n[1], ax.n[0], ax.stop ? " stop" : "");
	memset(&ax, 0, sizeof ax);
	if(mode[0] == 'l' || mode[0] == 'c')
		printf("frame\n");
}
static void psource(void *d, struct wl_pointer *p, uint32_t s) { ax.src = s; }
static void pstop(void *d, struct wl_pointer *p, uint32_t ms, uint32_t a) { ax.stop = ax.any = 1; }
static void pdisc(void *d, struct wl_pointer *p, uint32_t a, int32_t n) { ax.n[a] += n; }
static const struct wl_pointer_listener pl = { penter, pleave, pmotion, pbutton, paxis, pframe, psource, pstop, pdisc };

/* what is taken */
static void ooffer(void *d, struct wl_data_offer *o, const char *m) { if(strcmp(m, "text/x-test") == 0) wl_data_offer_set_user_data(o, "ours"); }
static void oacts(void *d, struct wl_data_offer *o, uint32_t a) { }
static void oact(void *d, struct wl_data_offer *o, uint32_t a) { printf("action %u\n", a); }
static const struct wl_data_offer_listener ol = { ooffer, oacts, oact };
static void doffer(void *d, struct wl_data_device *v, struct wl_data_offer *o) { wl_data_offer_add_listener(o, &ol, NULL); }
static void
denter(void *d, struct wl_data_device *v, uint32_t n, struct wl_surface *s, wl_fixed_t x, wl_fixed_t y, struct wl_data_offer *o)
{
	printf("drag enters at %d %d%s\n", wl_fixed_to_int(x), wl_fixed_to_int(y), o && wl_data_offer_get_user_data(o) ? " with ours" : "");
	offer = o;
	if(o && strcmp(mode, "mark") != 0){	/* that one wants none */
		wl_data_offer_accept(o, n, "text/plain");
		wl_data_offer_set_actions(o, WL_DATA_DEVICE_MANAGER_DND_ACTION_COPY|WL_DATA_DEVICE_MANAGER_DND_ACTION_MOVE, WL_DATA_DEVICE_MANAGER_DND_ACTION_MOVE);
	}
}
static void dleave(void *d, struct wl_data_device *v) { printf("drag leaves\n"); if(offer) wl_data_offer_destroy(offer); offer = NULL; }
static void dmotion(void *d, struct wl_data_device *v, uint32_t ms, wl_fixed_t x, wl_fixed_t y) { printf("drag at %d %d\n", wl_fixed_to_int(x), wl_fixed_to_int(y)); }
static void
ddrop(void *d, struct wl_data_device *v)
{
	int f[2];

	pipe2(f, O_CLOEXEC);
	wl_data_offer_receive(offer, "text/plain", f[1]);
	close(f[1]);
	infd = f[0];
	inwhat = "dropped";
	dropped = offer;
	offer = NULL;
}
static void dsel(void *d, struct wl_data_device *v, struct wl_data_offer *o) { }
static const struct wl_data_device_listener dl = { doffer, denter, dleave, dmotion, ddrop, dsel };
static void pooffer(void *d, struct zwp_primary_selection_offer_v1 *o, const char *m) { }
static const struct zwp_primary_selection_offer_v1_listener pol = { pooffer };
static void pdoffer(void *d, struct zwp_primary_selection_device_v1 *v, struct zwp_primary_selection_offer_v1 *o) { zwp_primary_selection_offer_v1_add_listener(o, &pol, NULL); }
static void
pdsel(void *d, struct zwp_primary_selection_device_v1 *v, struct zwp_primary_selection_offer_v1 *o)
{
	if(poffer)
		zwp_primary_selection_offer_v1_destroy(poffer);
	poffer = o;
	printf("primary %s\n", o ? "there" : "none");
}
static const struct zwp_primary_selection_device_v1_listener pdl = { pdoffer, pdsel };

int
main(int argc, char **argv)
{
	struct xdg_surface *x;
	struct xdg_toplevel *t;
	char b[200];
	int n;

	setvbuf(stdout, NULL, _IOLBF, 0);
	name = argv[1];
	if(argc > 2)
		mode = argv[2];
	if((dpy = wl_display_connect(NULL)) == NULL)
		return 1;
	wl_registry_add_listener(wl_display_get_registry(dpy), &reg, NULL);
	wl_display_roundtrip(dpy);
	ptr = wl_seat_get_pointer(seat);
	wl_pointer_add_listener(ptr, &pl, NULL);
	if(mode[0] == 'l' || mode[0] == 'c')
		zwp_relative_pointer_v1_add_listener(zwp_relative_pointer_manager_v1_get_relative_pointer(rm, ptr), &rl, NULL);
	dd = wl_data_device_manager_get_data_device(ddm, seat);
	wl_data_device_add_listener(dd, &dl, NULL);
	pd = zwp_primary_selection_device_manager_v1_get_device(pm, seat);
	zwp_primary_selection_device_v1_add_listener(pd, &pdl, NULL);
	win = wl_compositor_create_surface(comp);
	x = xdg_wm_base_get_xdg_surface(base, win);
	xdg_surface_add_listener(x, &xl, NULL);
	t = xdg_surface_get_toplevel(x);
	xdg_toplevel_add_listener(t, &tl, NULL);
	xdg_toplevel_set_title(t, name);
	wl_surface_commit(win);
	while(wl_display_dispatch(dpy) >= 0)
		if(infd >= 0){
			wl_display_roundtrip(dpy);
			n = read(infd, b, sizeof b - 1);
			b[n > 0 ? n : 0] = 0;
			close(infd);
			infd = -1;
			printf("%s %s\n", inwhat, b);
			if(dropped){
				wl_data_offer_finish(dropped);
				wl_data_offer_destroy(dropped);
				dropped = NULL;
			}
		}
	return 0;
}
