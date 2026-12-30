/* For step24-daily.sh: a Wayland program that says what p9wl tells it.
 * scaletest frac	draws at the scale it is told, to the pixel: columns
 *			black and white by turns; a green subsurface of 20x20 at 10 10
 * scaletest int	the same with whole buffer scales, all red
 * scaletest none	knows nothing of scales; all red, and the subsurface
 * scaletest bar	a layer surface along the top, 30 high, blue
 * scaletest awake	as none, with an idle inhibitor; "end" on stdin ends that
 * It prints: scale N (in 1/120), size W H, motion X Y, output NAME X Y W H SCALE */
#define _GNU_SOURCE
#include <math.h>
#include <poll.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mman.h>
#include <unistd.h>
#include <wayland-client.h>
#include "xdg.h"
#include "viewporter.h"
#include "layer.h"
#include "frac.h"
#include "inhibit.h"
#include "xdgout.h"

static struct wl_compositor *comp;
static struct wl_subcompositor *subc;
static struct wl_shm *shm;
static struct wl_seat *seat;
static struct xdg_wm_base *base;
static struct wp_viewporter *vp;
static struct zwlr_layer_shell_v1 *ls;
static struct wp_fractional_scale_manager_v1 *fm;
static struct zwp_idle_inhibit_manager_v1 *im;
static struct zxdg_output_manager_v1 *om;
static struct wl_output *outs[8];
static int nout;

static struct wl_surface *surf, *sub;
static struct wp_viewport *view, *subview;
static int frac, whole, bar, w = 200, h = 100, k = 120, dirty, ready;

typedef struct O { char name[32]; int x, y, w, h, scale; } O;
static O info[8];

static void lpos(void *d, struct zxdg_output_v1 *o, int32_t x, int32_t y) { ((O*)d)->x = x; ((O*)d)->y = y; }
static void lsize(void *d, struct zxdg_output_v1 *o, int32_t w, int32_t h) { ((O*)d)->w = w; ((O*)d)->h = h; }
static void ldone(void *d, struct zxdg_output_v1 *o) { }
static void lname(void *d, struct zxdg_output_v1 *o, const char *s) { snprintf(((O*)d)->name, 32, "%s", s); }
static const struct zxdg_output_v1_listener xol = { lpos, lsize, ldone, lname, lname };
static void ogeom(void *d, struct wl_output *o, int32_t x, int32_t y, int32_t a, int32_t b, int32_t c, const char *m, const char *n, int32_t t) { }
static void omode(void *d, struct wl_output *o, uint32_t f, int32_t w, int32_t h, int32_t r) { }
static void odone(void *d, struct wl_output *o) { }
static void oscale(void *d, struct wl_output *o, int32_t s) { ((O*)d)->scale = s; }
static const struct wl_output_listener ol = { ogeom, omode, odone, oscale };

#define BIND(var, iface, v) if(strcmp(i, iface.name) == 0) var = wl_registry_bind(r, name, &iface, v)
static void
global(void *d, struct wl_registry *r, uint32_t name, const char *i, uint32_t v)
{
	BIND(comp, wl_compositor_interface, 4);
	BIND(subc, wl_subcompositor_interface, 1);
	BIND(shm, wl_shm_interface, 1);
	BIND(seat, wl_seat_interface, 1);
	BIND(base, xdg_wm_base_interface, 1);
	BIND(vp, wp_viewporter_interface, 1);
	BIND(ls, zwlr_layer_shell_v1_interface, 1);
	BIND(fm, wp_fractional_scale_manager_v1_interface, 1);
	BIND(im, zwp_idle_inhibit_manager_v1_interface, 1);
	BIND(om, zxdg_output_manager_v1_interface, 2);
	if(strcmp(i, wl_output_interface.name) == 0 && nout < 8){
		outs[nout] = wl_registry_bind(r, name, &wl_output_interface, 2);
		wl_output_add_listener(outs[nout], &ol, &info[nout]);
		nout++;
	}
}
static void gone(void *d, struct wl_registry *r, uint32_t name) { }
static const struct wl_registry_listener reg = { global, gone };

static void
fill(struct wl_surface *s, int bw, int bh, uint32_t c, int columns)
{
	struct wl_shm_pool *p;
	struct wl_buffer *b;
	uint32_t *m;
	int fd, i;

	fd = memfd_create("t", 0);
	ftruncate(fd, 4*bw*bh);
	m = mmap(NULL, 4*bw*bh, PROT_WRITE, MAP_SHARED, fd, 0);
	for(i = 0; i < bw*bh; i++)
		m[i] = columns ? i%bw & 1 ? 0xFFFFFFFF : 0xFF000000 : c;
	munmap(m, 4*bw*bh);
	p = wl_shm_create_pool(shm, fd, 4*bw*bh);
	b = wl_shm_pool_create_buffer(p, 0, bw, bh, 4*bw, WL_SHM_FORMAT_ARGB8888);
	wl_shm_pool_destroy(p);
	close(fd);
	wl_surface_attach(s, b, 0, 0);
	wl_surface_damage(s, 0, 0, 1<<20, 1<<20);
}

static int up(int v) { return (int)floor(v*k/120. + 0.5); }

static void
draw(void)
{
	int n;

	if(sub){
		if(frac){
			fill(sub, up(20), up(20), 0xFF00FF00, 0);
			wp_viewport_set_destination(subview, 20, 20);
		}else
			fill(sub, 20, 20, 0xFF00FF00, 0);
		wl_surface_commit(sub);
	}
	if(frac){
		fill(surf, up(w), up(h), 0, 1);
		wp_viewport_set_destination(view, w, h);
	}else{
		n = whole ? (k + 119)/120 : 1;
		wl_surface_set_buffer_scale(surf, n);
		fill(surf, n*w, n*h, bar ? 0xFF0000FF : 0xFFFF0000, 0);
	}
	wl_surface_commit(surf);
	dirty = 0;
}

static void conf(void *d, struct xdg_surface *x, uint32_t n) { xdg_surface_ack_configure(x, n); dirty = ready = 1; }
static const struct xdg_surface_listener xl = { conf };
static void tconf(void *d, struct xdg_toplevel *t, int32_t cw, int32_t ch, struct wl_array *a)
{ if(cw > 0 && (cw != w || ch != h)) printf("size %d %d\n", w = cw, h = ch); }
static void tclose(void *d, struct xdg_toplevel *t) { exit(0); }
static const struct xdg_toplevel_listener tl = { tconf, tclose };
static void lconf(void *d, struct zwlr_layer_surface_v1 *l, uint32_t n, uint32_t cw, uint32_t ch)
{ zwlr_layer_surface_v1_ack_configure(l, n); printf("size %d %d\n", w = cw, h = ch); dirty = ready = 1; }
static void lclose(void *d, struct zwlr_layer_surface_v1 *l) { exit(0); }
static const struct zwlr_layer_surface_v1_listener ll = { lconf, lclose };
static void pref(void *d, struct wp_fractional_scale_v1 *f, uint32_t s) { printf("scale %d\n", k = s); dirty = 1; }
static const struct wp_fractional_scale_v1_listener fl = { pref };

static void pleave(void *d, struct wl_pointer *p, uint32_t n, struct wl_surface *s) { }
static void pmotion(void *d, struct wl_pointer *p, uint32_t t, wl_fixed_t x, wl_fixed_t y) { printf("motion %g %g\n", wl_fixed_to_double(x), wl_fixed_to_double(y)); }
/* where it came in is told once: no motion to there follows */
static void penter(void *d, struct wl_pointer *p, uint32_t n, struct wl_surface *s, wl_fixed_t x, wl_fixed_t y) { pmotion(d, p, 0, x, y); }
static void pbutton(void *d, struct wl_pointer *p, uint32_t n, uint32_t t, uint32_t b, uint32_t s) { }
static void paxis(void *d, struct wl_pointer *p, uint32_t t, uint32_t a, wl_fixed_t v) { }
static const struct wl_pointer_listener pl = { penter, pleave, pmotion, pbutton, paxis };

/* whole scales come with the monitor the surface is on */
static void
enter(void *d, struct wl_surface *s, struct wl_output *o)
{
	int i;

	for(i = 0; i < nout; i++)
		if(outs[i] == o){
			printf("on %s\n", info[i].name);
			if(whole){
				k = 120*info[i].scale;
				dirty = 1;
			}
		}
}
static void leave(void *d, struct wl_surface *s, struct wl_output *o) { }
static const struct wl_surface_listener sl = { enter, leave };

int
main(int argc, char **argv)
{
	struct wl_display *dpy;
	struct wl_registry *r;
	struct zwp_idle_inhibitor_v1 *inh;
	struct pollfd p[2];
	struct wl_region *g;
	char *mode, b[16];
	int i;

	mode = argc > 1 ? argv[1] : "none";
	setlinebuf(stdout);
	dpy = wl_display_connect(NULL);
	if(dpy == NULL)
		return 1;
	r = wl_display_get_registry(dpy);
	wl_registry_add_listener(r, &reg, NULL);
	wl_display_roundtrip(dpy);
	for(i = 0; i < nout; i++)
		zxdg_output_v1_add_listener(zxdg_output_manager_v1_get_xdg_output(om, outs[i]), &xol, &info[i]);
	wl_display_roundtrip(dpy);
	for(i = 0; i < nout; i++)
		printf("output %s %d %d %d %d %d\n", info[i].name, info[i].x, info[i].y, info[i].w, info[i].h, info[i].scale);
	frac = strcmp(mode, "frac") == 0;
	whole = strcmp(mode, "int") == 0;
	bar = strcmp(mode, "bar") == 0;
	wl_pointer_add_listener(wl_seat_get_pointer(seat), &pl, NULL);
	surf = wl_compositor_create_surface(comp);
	wl_surface_add_listener(surf, &sl, NULL);
	inh = NULL;
	if(strcmp(mode, "awake") == 0)
		inh = zwp_idle_inhibit_manager_v1_create_inhibitor(im, surf);
	if(frac){
		wp_fractional_scale_v1_add_listener(wp_fractional_scale_manager_v1_get_fractional_scale(fm, surf), &fl, NULL);
		view = wp_viewporter_get_viewport(vp, surf);
	}
	if(!whole && !bar){
		sub = wl_compositor_create_surface(comp);
		subview = wp_viewporter_get_viewport(vp, sub);
		wl_subsurface_set_position(wl_subcompositor_get_subsurface(subc, sub, surf), 10, 10);
		g = wl_compositor_create_region(comp);	/* the mouse is for surf */
		wl_surface_set_input_region(sub, g);
	}
	if(bar){
		struct zwlr_layer_surface_v1 *l = zwlr_layer_shell_v1_get_layer_surface(ls, surf, NULL, ZWLR_LAYER_SHELL_V1_LAYER_TOP, "t");
		zwlr_layer_surface_v1_add_listener(l, &ll, NULL);
		zwlr_layer_surface_v1_set_anchor(l, 1|4|8);	/* top left right */
		zwlr_layer_surface_v1_set_size(l, 0, 30);
		zwlr_layer_surface_v1_set_exclusive_zone(l, 30);
	}else{
		struct xdg_surface *x = xdg_wm_base_get_xdg_surface(base, surf);
		struct xdg_toplevel *t = xdg_surface_get_toplevel(x);
		xdg_surface_add_listener(x, &xl, NULL);
		xdg_toplevel_add_listener(t, &tl, NULL);
		xdg_toplevel_set_title(t, mode);
	}
	wl_surface_commit(surf);
	p[0] = (struct pollfd){ wl_display_get_fd(dpy), POLLIN, 0 };
	p[1] = (struct pollfd){ inh ? 0 : -1, POLLIN, 0 };
	for(;;){
		wl_display_dispatch_pending(dpy);
		if(dirty && ready)
			draw();
		if(wl_display_flush(dpy) < 0 || poll(p, 2, -1) < 0)
			return 0;
		if(p[1].revents){
			p[1].fd = -1;
			if(read(0, b, sizeof b) > 0)
				zwp_idle_inhibitor_v1_destroy(inh);
		}
		if(p[0].revents && wl_display_dispatch(dpy) < 0)
			return 0;
	}
}
