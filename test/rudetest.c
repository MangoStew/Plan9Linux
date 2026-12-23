/* For step25-rude.sh: what clients may do that a server is caught out by.
 * rudetest top	hides its window as SDL does (the role's objects first, then
 *			an empty commit), and shows it again
 * rudetest popup	the same with a popup
 * rudetest late	draws once more after its xdg objects are gone
 * rudetest stride	a buffer with rows shorter than its width, at the very
 *			end of its memory
 * It says "ok" if the server goes on. */
#define _GNU_SOURCE
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mman.h>
#include <unistd.h>
#include <wayland-client.h>
#include "xdg.h"

static struct wl_compositor *comp;
static struct wl_shm *shm;
static struct xdg_wm_base *base;
static struct wl_display *d;
static int ready;

#define BIND(var, iface, v) if(strcmp(i, iface.name) == 0) var = wl_registry_bind(r, name, &iface, v)
static void
global(void *u, struct wl_registry *r, uint32_t name, const char *i, uint32_t v)
{
	BIND(comp, wl_compositor_interface, 4);
	BIND(shm, wl_shm_interface, 1);
	BIND(base, xdg_wm_base_interface, 1);
}
static void gone(void *u, struct wl_registry *r, uint32_t name) { }
static const struct wl_registry_listener reg = { global, gone };
static void conf(void *u, struct xdg_surface *x, uint32_t n) { xdg_surface_ack_configure(x, n); ready = 1; }
static const struct xdg_surface_listener xl = { conf };
static void tconf(void *u, struct xdg_toplevel *t, int32_t w, int32_t h, struct wl_array *a) { }
static void tclose(void *u, struct xdg_toplevel *t) { }
static const struct xdg_toplevel_listener tl = { tconf, tclose };
static void pconf(void *u, struct xdg_popup *p, int32_t x, int32_t y, int32_t w, int32_t h) { }
static void pdone(void *u, struct xdg_popup *p) { }
static const struct xdg_popup_listener ppl = { pconf, pdone };

static struct wl_buffer*
buffer(int w, int h, int stride)
{
	struct wl_shm_pool *p;
	struct wl_buffer *b;
	int fd;

	fd = memfd_create("rude", MFD_CLOEXEC);
	ftruncate(fd, stride*h);
	p = wl_shm_create_pool(shm, fd, stride*h);
	b = wl_shm_pool_create_buffer(p, 0, w, h, stride, WL_SHM_FORMAT_XRGB8888);
	wl_shm_pool_destroy(p);
	close(fd);
	return b;
}

static void
sync_(const char *what)
{
	if(wl_display_roundtrip(d) < 0){
		printf("%s: the server hung up\n", what);
		exit(1);
	}
}

static void
configured(void)
{
	alarm(3);	/* no answer: a window that never comes */
	while(!ready)
		if(wl_display_dispatch(d) < 0)
			sync_("configure");
	alarm(0);
	ready = 0;
}

static void
show(struct wl_surface *s, struct wl_buffer *b)
{
	wl_surface_attach(s, b, 0, 0);
	wl_surface_damage(s, 0, 0, 1<<20, 1<<20);
	wl_surface_commit(s);
	sync_("show");
}

static struct xdg_surface *x;

static struct xdg_toplevel*
top(struct wl_surface *s)
{
	struct xdg_toplevel *t;

	x = xdg_wm_base_get_xdg_surface(base, s);
	xdg_surface_add_listener(x, &xl, NULL);
	t = xdg_surface_get_toplevel(x);
	xdg_toplevel_add_listener(t, &tl, NULL);
	wl_surface_commit(s);
	configured();
	return t;
}

int
main(int argc, char **argv)
{
	const char *mode = argc > 1 ? argv[1] : "";
	struct wl_surface *s, *ps;
	struct xdg_surface *px;
	struct xdg_positioner *pos;
	struct xdg_toplevel *t;
	struct xdg_popup *p;
	struct wl_buffer *b;
	int i;

	d = wl_display_connect(NULL);
	if(d == NULL)
		return 1;
	wl_registry_add_listener(wl_display_get_registry(d), &reg, NULL);
	sync_("start");
	b = buffer(64, 64, 256);
	s = wl_compositor_create_surface(comp);
	t = top(s);
	show(s, b);
	if(strcmp(mode, "top") == 0)
		for(i = 0; i < 3; i++){
			xdg_toplevel_destroy(t);
			xdg_surface_destroy(x);
			wl_surface_attach(s, NULL, 0, 0);
			wl_surface_commit(s);
			sync_("hide");
			usleep(100000);
			t = top(s);
			show(s, b);
		}
	else if(strcmp(mode, "late") == 0){
		xdg_toplevel_destroy(t);
		xdg_surface_destroy(x);
		show(s, b);
	}else if(strcmp(mode, "stride") == 0)
		show(s, buffer(16384, 64, 16384));
	else if(strcmp(mode, "popup") == 0){
		ps = wl_compositor_create_surface(comp);
		px = xdg_wm_base_get_xdg_surface(base, ps);
		xdg_surface_add_listener(px, &xl, NULL);
		pos = xdg_wm_base_create_positioner(base);
		xdg_positioner_set_size(pos, 64, 64);
		xdg_positioner_set_anchor_rect(pos, 0, 0, 1, 1);
		p = xdg_surface_get_popup(px, x, pos);
		xdg_popup_add_listener(p, &ppl, NULL);
		wl_surface_commit(ps);
		configured();
		show(ps, b);
		xdg_popup_destroy(p);
		xdg_surface_destroy(px);
		wl_surface_attach(ps, NULL, 0, 0);
		wl_surface_commit(ps);
	}
	sync_(mode);
	usleep(100000);
	sync_(mode);
	printf("ok\n");
	return 0;
}
