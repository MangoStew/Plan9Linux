/* For step11-gpu.sh: viewports and explicit sync, by hand.
 * wltest view [crop]	a 40x40 buffer, red green / blue white, shown 200x200;
 *			crop: only its green quarter, 200x100
 * wltest input	a subsurface over all of the window, with an empty input
 *			region: says which of the two gets the button
 * wltest sync		dmabufs with drm_syncobj points. Red, drawn. Then green
 *			that isn't drawn yet; a line on stdin says it is. Then
 *			it waits for red's release point.
 * wltest nopoint	a dmabuf without points: a protocol error */
#define _GNU_SOURCE
#include <fcntl.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mman.h>
#include <time.h>
#include <unistd.h>
#include <drm_fourcc.h>
#include <gbm.h>
#include <wayland-client.h>
#include <xf86drm.h>
#include "xdg.h"
#include "dmabuf.h"
#include "viewporter.h"
#include "syncobj.h"

static struct wl_compositor *comp;
static struct wl_shm *shm;
static struct xdg_wm_base *base;
static struct wp_viewporter *vp;
static struct zwp_linux_dmabuf_v1 *dma;
static struct wp_linux_drm_syncobj_manager_v1 *sync_;
static struct wl_subcompositor *subc;
static struct wl_seat *seat;
static int ready;

#define BIND(var, iface, v) if(strcmp(i, iface.name) == 0) var = wl_registry_bind(r, name, &iface, v)
static void
global(void *d, struct wl_registry *r, uint32_t name, const char *i, uint32_t v)
{
	BIND(comp, wl_compositor_interface, 4);
	BIND(subc, wl_subcompositor_interface, 1);
	BIND(seat, wl_seat_interface, 1);
	BIND(shm, wl_shm_interface, 1);
	BIND(base, xdg_wm_base_interface, 1);
	BIND(vp, wp_viewporter_interface, 1);
	BIND(dma, zwp_linux_dmabuf_v1_interface, 3);
	BIND(sync_, wp_linux_drm_syncobj_manager_v1_interface, 1);
}
static void gone(void *d, struct wl_registry *r, uint32_t name) { }
static const struct wl_registry_listener reg = { global, gone };
static void conf(void *d, struct xdg_surface *x, uint32_t n) { xdg_surface_ack_configure(x, n); ready = 1; }
static const struct xdg_surface_listener xl = { conf };
static void tconf(void *d, struct xdg_toplevel *t, int32_t w, int32_t h, struct wl_array *a) { }
static void tclose(void *d, struct xdg_toplevel *t) { exit(0); }
static const struct xdg_toplevel_listener tl = { tconf, tclose };

static struct wl_surface *under, *over, *on;
static void penter(void *d, struct wl_pointer *p, uint32_t n, struct wl_surface *s, wl_fixed_t x, wl_fixed_t y) { on = s; }
static void pleave(void *d, struct wl_pointer *p, uint32_t n, struct wl_surface *s) { on = NULL; }
static void pmotion(void *d, struct wl_pointer *p, uint32_t ms, wl_fixed_t x, wl_fixed_t y) { }
static void
pbutton(void *d, struct wl_pointer *p, uint32_t n, uint32_t ms, uint32_t b, uint32_t down)
{
	if(down)
		printf("button: %s\n", on == under ? "window" : on == over ? "subsurface" : "nowhere");
}
static void paxis(void *d, struct wl_pointer *p, uint32_t ms, uint32_t a, wl_fixed_t v) { }
static const struct wl_pointer_listener pl = { penter, pleave, pmotion, pbutton, paxis };

static void die(const char *s) { printf("wltest: no %s\n", s); exit(1); }

static struct wl_buffer*
dmabuf(struct gbm_device *g, uint32_t colour)
{
	struct zwp_linux_buffer_params_v1 *p;
	struct wl_buffer *b;
	struct gbm_bo *bo;
	uint32_t stride, x, y;
	void *m = NULL;
	char *pix;

	bo = gbm_bo_create(g, 200, 200, GBM_FORMAT_XRGB8888, GBM_BO_USE_LINEAR|GBM_BO_USE_RENDERING);
	if(bo == NULL || (pix = gbm_bo_map(bo, 0, 0, 200, 200, GBM_BO_TRANSFER_WRITE, &stride, &m)) == NULL)
		die("buffer");
	for(y = 0; y < 200; y++)
		for(x = 0; x < 200; x++)
			((uint32_t*)(pix + y*stride))[x] = colour;
	gbm_bo_unmap(bo, m);
	p = zwp_linux_dmabuf_v1_create_params(dma);
	zwp_linux_buffer_params_v1_add(p, gbm_bo_get_fd(bo), 0, 0, gbm_bo_get_stride(bo), 0, 0);
	b = zwp_linux_buffer_params_v1_create_immed(p, 200, 200, DRM_FORMAT_XRGB8888, 0);
	zwp_linux_buffer_params_v1_destroy(p);
	return b;
}

int
main(int argc, char **argv)
{
	struct wl_display *d;
	struct wl_surface *s;
	struct xdg_surface *x;
	struct xdg_toplevel *t;
	struct wp_viewport *v;
	struct wl_buffer *b, *b2;
	struct wp_linux_drm_syncobj_surface_v1 *ss;
	struct wp_linux_drm_syncobj_timeline_v1 *tm;
	struct gbm_device *g;
	struct timespec ts;
	const char *mode = argc > 1 ? argv[1] : "";
	char line[8];
	uint32_t *p, h;
	uint64_t pt;
	int64_t until;
	int i, fd, ofd;

	setvbuf(stdout, NULL, _IOLBF, 0);
	d = wl_display_connect(NULL);
	if(d == NULL)
		return 1;
	wl_registry_add_listener(wl_display_get_registry(d), &reg, NULL);
	wl_display_roundtrip(d);
	s = wl_compositor_create_surface(comp);
	x = xdg_wm_base_get_xdg_surface(base, s);
	xdg_surface_add_listener(x, &xl, NULL);
	t = xdg_surface_get_toplevel(x);
	xdg_toplevel_add_listener(t, &tl, NULL);
	xdg_toplevel_set_title(t, "wltest");
	wl_surface_commit(s);
	while(!ready)
		wl_display_dispatch(d);
	if(strcmp(mode, "view") == 0){
		if(vp == NULL)
			die("viewporter");
		fd = memfd_create("view", MFD_CLOEXEC);
		ftruncate(fd, 4*40*40);
		p = mmap(NULL, 4*40*40, PROT_READ|PROT_WRITE, MAP_SHARED, fd, 0);
		for(i = 0; i < 40*40; i++)
			p[i] = i/40 < 20 ? i%40 < 20 ? 0xffff0000 : 0xff00ff00 : i%40 < 20 ? 0xff0000ff : 0xffffffff;
		b = wl_shm_pool_create_buffer(wl_shm_create_pool(shm, fd, 4*40*40), 0, 40, 40, 160, WL_SHM_FORMAT_XRGB8888);
		v = wp_viewporter_get_viewport(vp, s);
		if(argc > 2){
			wp_viewport_set_source(v, wl_fixed_from_int(20), 0, wl_fixed_from_int(20), wl_fixed_from_int(20));
			wp_viewport_set_destination(v, 200, 100);
		}else
			wp_viewport_set_destination(v, 200, 200);
		wl_surface_attach(s, b, 0, 0);
		wl_surface_damage(s, 0, 0, 200, 200);
		wl_surface_commit(s);
		printf("shown\n");
		while(wl_display_dispatch(d) >= 0)
			;
		return 0;
	}
	if(strcmp(mode, "input") == 0){
		if(subc == NULL || seat == NULL)
			die("subsurfaces or seat");
		wl_pointer_add_listener(wl_seat_get_pointer(seat), &pl, NULL);
		fd = memfd_create("input", MFD_CLOEXEC);
		ftruncate(fd, 4*200*200);
		p = mmap(NULL, 4*200*200, PROT_READ|PROT_WRITE, MAP_SHARED, fd, 0);
		for(i = 0; i < 200*200; i++)
			p[i] = 0xff00ff00;
		b = wl_shm_pool_create_buffer(wl_shm_create_pool(shm, fd, 4*200*200), 0, 200, 200, 800, WL_SHM_FORMAT_XRGB8888);
		under = s;
		over = wl_compositor_create_surface(comp);
		wl_subsurface_set_desync(wl_subcompositor_get_subsurface(subc, over, under));
		wl_surface_set_input_region(over, wl_compositor_create_region(comp));
		wl_surface_attach(over, b, 0, 0);
		wl_surface_damage(over, 0, 0, 200, 200);
		wl_surface_commit(over);
		wl_surface_attach(under, b, 0, 0);
		wl_surface_damage(under, 0, 0, 200, 200);
		wl_surface_commit(under);
		printf("shown\n");
		while(wl_display_dispatch(d) >= 0)
			;
		return 0;
	}
	if(dma == NULL || sync_ == NULL)
		die("explicit sync");
	fd = open("/dev/dri/renderD128", O_RDWR|O_CLOEXEC);
	g = gbm_create_device(fd);
	if(g == NULL || drmSyncobjCreate(fd, 0, &h) != 0 || drmSyncobjHandleToFD(fd, h, &ofd) != 0)
		die("syncobj");
	tm = wp_linux_drm_syncobj_manager_v1_import_timeline(sync_, ofd);
	ss = wp_linux_drm_syncobj_manager_v1_get_surface(sync_, s);
	b = dmabuf(g, 0xff0000);
	b2 = dmabuf(g, 0x00ff00);
	wl_surface_attach(s, b, 0, 0);
	wl_surface_damage(s, 0, 0, 200, 200);
	if(strcmp(mode, "nopoint") != 0){
		pt = 1;
		drmSyncobjTimelineSignal(fd, &h, &pt, 1);
		wp_linux_drm_syncobj_surface_v1_set_acquire_point(ss, tm, 0, 1);
		wp_linux_drm_syncobj_surface_v1_set_release_point(ss, tm, 0, 3);
	}
	wl_surface_commit(s);
	if(wl_display_roundtrip(d) < 0){
		printf("error %d\n", (int)wl_display_get_protocol_error(d, NULL, NULL));
		return 0;
	}
	printf("red\n");
	/* 2 on another timeline, so that 3 can come from the compositor */
	uint32_t h2;
	int o2;
	drmSyncobjCreate(fd, 0, &h2);
	drmSyncobjHandleToFD(fd, h2, &o2);
	struct wp_linux_drm_syncobj_timeline_v1 *tm2 = wp_linux_drm_syncobj_manager_v1_import_timeline(sync_, o2);
	wl_surface_attach(s, b2, 0, 0);
	wl_surface_damage(s, 0, 0, 200, 200);
	wp_linux_drm_syncobj_surface_v1_set_acquire_point(ss, tm2, 0, 1);
	wp_linux_drm_syncobj_surface_v1_set_release_point(ss, tm2, 0, 2);
	wl_surface_commit(s);
	wl_display_roundtrip(d);
	pt = 3;
	if(drmSyncobjTimelineWait(fd, &h, &pt, 1, 0, DRM_SYNCOBJ_WAIT_FLAGS_WAIT_FOR_SUBMIT, NULL) == 0)
		printf("red released too early\n");
	printf("green waits\n");
	fgets(line, sizeof line, stdin);
	pt = 1;
	drmSyncobjTimelineSignal(fd, &h2, &pt, 1);
	clock_gettime(CLOCK_MONOTONIC, &ts);
	until = (ts.tv_sec + 3)*1000000000LL + ts.tv_nsec;
	pt = 3;
	if(drmSyncobjTimelineWait(fd, &h, &pt, 1, until, DRM_SYNCOBJ_WAIT_FLAGS_WAIT_FOR_SUBMIT, NULL) == 0)
		printf("red released\n");
	else
		printf("red never released\n");
	while(wl_display_dispatch(d) >= 0)
		;
	return 0;
}
