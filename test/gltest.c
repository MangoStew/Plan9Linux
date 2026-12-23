/* For step11-gpu.sh: an OpenGL client, so its buffers are dmabufs.
 * gltest [sub] [full] [frames N]
 * Quarters: red green / blue white. sub: a half transparent red 30x30
 * subsurface in shared memory at 40 40. full: fullscreen.
 * frames: first draw N of them. */
#define _GNU_SOURCE
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mman.h>
#include <time.h>
#include <unistd.h>
#include <wayland-client.h>
#include <wayland-egl.h>
#include <EGL/egl.h>
#include <GLES2/gl2.h>
#include "xdg.h"

static struct wl_compositor *comp;
static struct wl_subcompositor *subcomp;
static struct wl_shm *shm;
static struct xdg_wm_base *base;
static int w = 300, h = 200, nw, nh, ready;

static void
global(void *d, struct wl_registry *r, uint32_t name, const char *i, uint32_t v)
{
	if(strcmp(i, "wl_compositor") == 0) comp = wl_registry_bind(r, name, &wl_compositor_interface, 4);
	if(strcmp(i, "wl_subcompositor") == 0) subcomp = wl_registry_bind(r, name, &wl_subcompositor_interface, 1);
	if(strcmp(i, "wl_shm") == 0) shm = wl_registry_bind(r, name, &wl_shm_interface, 1);
	if(strcmp(i, "xdg_wm_base") == 0) base = wl_registry_bind(r, name, &xdg_wm_base_interface, 1);
}
static void gone(void *d, struct wl_registry *r, uint32_t name) { }
static const struct wl_registry_listener reg = { global, gone };
static void conf(void *d, struct xdg_surface *x, uint32_t n) { xdg_surface_ack_configure(x, n); ready = 1; }
static const struct xdg_surface_listener xl = { conf };
static void tconf(void *d, struct xdg_toplevel *t, int32_t cw, int32_t ch, struct wl_array *a) { if(cw && ch){ nw = cw; nh = ch; } }
static void tclose(void *d, struct xdg_toplevel *t) { exit(0); }
static const struct xdg_toplevel_listener tl = { tconf, tclose };

static void
quad(int x, int y, float r, float g, float b)
{
	glScissor(x, y, w/2, h/2);
	glClearColor(r, g, b, 1);
	glClear(GL_COLOR_BUFFER_BIT);
}

static void
draw(void)
{
	glEnable(GL_SCISSOR_TEST);
	quad(0, h/2, 1, 0, 0);	/* GL counts from the bottom */
	quad(w/2, h/2, 0, 1, 0);
	quad(0, 0, 0, 0, 1);
	quad(w/2, 0, 1, 1, 1);
}

static double
now(void)
{
	struct timespec t;

	clock_gettime(CLOCK_MONOTONIC, &t);
	return t.tv_sec + t.tv_nsec/1e9;
}

int
main(int argc, char **argv)
{
	struct wl_display *d;
	struct wl_surface *s, *ss;
	struct wl_egl_window *win;
	struct wl_shm_pool *pool;
	struct xdg_surface *x;
	struct xdg_toplevel *t;
	EGLDisplay e;
	EGLConfig cfg;
	EGLContext ctx;
	EGLSurface es;
	EGLint n, ca[] = { EGL_CONTEXT_CLIENT_VERSION, 2, EGL_NONE };
	EGLint at[] = { EGL_SURFACE_TYPE, EGL_WINDOW_BIT, EGL_RENDERABLE_TYPE, EGL_OPENGL_ES2_BIT,
		EGL_RED_SIZE, 8, EGL_GREEN_SIZE, 8, EGL_BLUE_SIZE, 8, EGL_ALPHA_SIZE, 0, EGL_NONE };
	int i, sub = 0, full = 0, frames = 0, fd;
	uint32_t *p;
	double t0;

	for(i = 1; i < argc; i++){
		if(strcmp(argv[i], "sub") == 0) sub = 1;
		if(strcmp(argv[i], "full") == 0) full = 1;
		if(strcmp(argv[i], "frames") == 0 && i+1 < argc) frames = atoi(argv[++i]);
	}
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
	xdg_toplevel_set_title(t, "gltest");
	if(full)
		xdg_toplevel_set_fullscreen(t, NULL);
	wl_surface_commit(s);
	while(!ready)
		wl_display_dispatch(d);
	if(nw){ w = nw; h = nh; }
	e = eglGetDisplay((EGLNativeDisplayType)d);
	if(!eglInitialize(e, NULL, NULL))
		return 1;
	eglBindAPI(EGL_OPENGL_ES_API);
	eglChooseConfig(e, at, &cfg, 1, &n);
	ctx = eglCreateContext(e, cfg, EGL_NO_CONTEXT, ca);
	win = wl_egl_window_create(s, w, h);
	es = eglCreateWindowSurface(e, cfg, (EGLNativeWindowType)win, NULL);
	eglMakeCurrent(e, es, es, ctx);
	fprintf(stderr, "gltest: %s\n", glGetString(GL_RENDERER));
	if(sub){
		ss = wl_compositor_create_surface(comp);
		struct wl_subsurface *su = wl_subcompositor_get_subsurface(subcomp, ss, s);
		wl_subsurface_set_position(su, 40, 40);
		wl_subsurface_set_desync(su);
		fd = memfd_create("sub", MFD_CLOEXEC);
		ftruncate(fd, 4*30*30);
		p = mmap(NULL, 4*30*30, PROT_READ|PROT_WRITE, MAP_SHARED, fd, 0);
		for(i = 0; i < 30*30; i++)
			p[i] = 0x80008000;	/* green, half there */
		pool = wl_shm_create_pool(shm, fd, 4*30*30);
		wl_surface_attach(ss, wl_shm_pool_create_buffer(pool, 0, 30, 30, 4*30, WL_SHM_FORMAT_ARGB8888), 0, 0);
		wl_surface_damage(ss, 0, 0, 30, 30);
		wl_surface_commit(ss);
	}
	eglSwapInterval(e, 0);
	t0 = now();
	for(i = 0; i < frames; i++){
		draw();
		if(!eglSwapBuffers(e, es)){
			fprintf(stderr, "gltest: swap failed\n");
			return 1;
		}
	}
	if(frames)
		fprintf(stderr, "gltest: %d frames, %.0f a second\n", frames, frames/(now()-t0));
	for(;;){
		if(nw && (nw != w || nh != h)){
			w = nw;
			h = nh;
			wl_egl_window_resize(win, w, h, 0, 0);
		}
		draw();
		eglSwapBuffers(e, es);
		ready = 0;
		while(!ready)
			if(wl_display_dispatch(d) < 0)
				return 0;
	}
}
