/* p9gl.h says what this is. MIT licence. */
#ifndef _GNU_SOURCE
#define _GNU_SOURCE
#endif
#include <EGL/egl.h>
#include <EGL/eglext.h>
#include <dlfcn.h>
#include <errno.h>
#include <fcntl.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>
#include "p9gl.h"

#ifndef EGL_PLATFORM_GBM_KHR
#define EGL_PLATFORM_GBM_KHR 0x31D7
#endif
#ifndef EGL_PLATFORM_SURFACELESS_MESA
#define EGL_PLATFORM_SURFACELESS_MESA 0x31DD
#endif

enum { Nslot = 3 };	/* one on the screen, one about to be, one to draw in */

enum {	/* from GL's headers, which programs have in many flavours */
	Bgra = 0x80E1, Ubyte = 0x1401,
	Readfb = 0x8CA8, Readfbbinding = 0x8CAA,
	Drawfb = 0x8CA9, Drawfbbinding = 0x8CA6, Colour0 = 0x8CE0, Colourbit = 0x4000,
	Tex2d = 0x0DE1, Texbinding = 0x8069, Minfilter = 0x2801, Magfilter = 0x2800, Nearest = 0x2600,
	Rgba = 0x1908, Rgba8 = 0x8058, Scissor = 0x0C11, Srgbfb = 0x8DB9,
	Unpackbuf = 0x88EC, Unpackbufbinding = 0x88EF,
	Packbuf = 0x88EB, Packbufbinding = 0x88ED,
	Packrow = 0x0D02, Packskiprows = 0x0D03, Packskippix = 0x0D04, Packalign = 0x0D05
};

/*
 * With libgbm, which comes with Mesa, a program draws in buffers that p9wm
 * can show, and nothing is copied. It is loaded when it is there; this is all
 * that is used of gbm.h.
 */
enum { Argb = 0x34325241, Rendering = 1<<2, Mapread = 1<<0, Maxbo = 4, Nheld = 2, Maxmod = 64 };
#define Nomod 0xffffffffffffffULL	/* DRM_FORMAT_MOD_INVALID */
typedef struct Bo Bo;
typedef struct Bosurf Bosurf;
static struct {
	void *dev;
	void *(*create)(int);
	Bosurf *(*surface)(void*, uint32_t, uint32_t, uint32_t, uint32_t);
	Bosurf *(*modsurface)(void*, uint32_t, uint32_t, uint32_t, const uint64_t*, unsigned, uint32_t);	/* or nil */
	void (*rmsurface)(Bosurf*);
	Bo *(*lock)(Bosurf*);
	void (*release)(Bosurf*, Bo*);
	int (*planes)(Bo*);
	int (*fd)(Bo*, int);
	uint32_t (*stride)(Bo*, int);
	uint32_t (*offset)(Bo*, int);
	uint64_t (*modifier)(Bo*);
	void (*setdata)(Bo*, void*, void (*)(Bo*, void*));
	void *(*map)(Bo*, uint32_t, uint32_t, uint32_t, uint32_t, uint32_t, uint32_t*, void**);
	void (*unmap)(Bo*, void*);
	EGLuint64KHR mod[Maxmod];	/* the layouts we can draw in */
	int nmod;
} gbm;

struct P9gl {
	Bosurf *bosurf;		/* what surf is, with gbm; and then: */
	Bosurf *newbosurf;
	Bo *bo[Maxbo];		/* p9wm's slots */
	Bo *held[Nheld];	/* shown last, oldest first: not to be drawn in */
	EGLContext ctx;
	EGLSurface surf;
	EGLConfig conf;
	int w, h, srgb;
	uint8_t *back;		/* for reading back */
	int es, major;
	P9win *win;		/* has the slots */
	int sw, sh;		/* their size; 0: none */
	int slot;		/* the next one */
	int nogpu;		/* p9wm wouldn't take them */
	unsigned tex[Nslot];
	EGLImageKHR img[Nslot];
};

static EGLDisplay dpy = EGL_NO_DISPLAY;

typedef void Getint(unsigned, int*);
typedef void Store(unsigned, int);
typedef void Readpix(int, int, int, int, unsigned, unsigned, void*);
typedef void Bind(unsigned, unsigned);
typedef void Gen(int, unsigned*);
typedef void Param(unsigned, unsigned, int);
typedef void Teximage(unsigned, int, int, int, int, int, unsigned, unsigned, const void*);
typedef void Attach(unsigned, unsigned, unsigned, unsigned, int);
typedef void Blit(int, int, int, int, int, int, int, int, unsigned, unsigned);
typedef void Enable(unsigned);
typedef unsigned char Isenabled(unsigned);
typedef unsigned Geterror(void);
typedef void Flush(void);

static Getint *getint;
static Store *store;
static Readpix *readpix;
static Bind *bindfb, *bindbuf, *bindtex;
static Gen *gentex, *deltex, *genfb, *delfb;
static Param *texparam;
static Teximage *teximage;
static Attach *attach;
static Blit *blit;
static Enable *enable, *disable;
static Isenabled *isenabled;
static Geterror *geterror;
static Flush *flush;
static PFNEGLCREATEIMAGEKHRPROC mkimage;
static PFNEGLDESTROYIMAGEKHRPROC rmimage;
static PFNEGLEXPORTDMABUFIMAGEQUERYMESAPROC query;
static PFNEGLEXPORTDMABUFIMAGEMESAPROC export;

static int
hasword(const char *list, const char *word)
{
	size_t n;

	n = strlen(word);
	for(; list && (list = strstr(list, word)) != NULL; list += n)
		if(list[n] == 0 || list[n] == ' ')
			return 1;
	return 0;
}

int
p9gl_ext(const char *name)
{
	return hasword(eglQueryString(dpy, EGL_EXTENSIONS), name);
}

P9glproc
p9gl_proc(const char *name)
{
	return (P9glproc)eglGetProcAddress(name);
}

/* The first GPU there is, as for EGL without a platform. $P9GL=blit: not so. */
static int
gbminit(void)
{
	static const struct { const char *name; void *to; } f[] = {
		{ "gbm_create_device", &gbm.create },
		{ "gbm_surface_create", &gbm.surface },
		{ "gbm_surface_destroy", &gbm.rmsurface },
		{ "gbm_surface_lock_front_buffer", &gbm.lock },
		{ "gbm_surface_release_buffer", &gbm.release },
		{ "gbm_bo_get_plane_count", &gbm.planes },
		{ "gbm_bo_get_fd_for_plane", &gbm.fd },
		{ "gbm_bo_get_stride_for_plane", &gbm.stride },
		{ "gbm_bo_get_offset", &gbm.offset },
		{ "gbm_bo_get_modifier", &gbm.modifier },
		{ "gbm_bo_set_user_data", &gbm.setdata },
		{ "gbm_bo_map", &gbm.map },
		{ "gbm_bo_unmap", &gbm.unmap },
	};
	const char *e;
	char path[32];
	void *lib, *p;
	unsigned i;
	int fd;

	if((e = getenv("P9GL")) != NULL && *e)
		return -1;
	if(!hasword(eglQueryString(EGL_NO_DISPLAY, EGL_EXTENSIONS), "EGL_KHR_platform_gbm")
	|| (lib = dlopen("libgbm.so.1", RTLD_NOW|RTLD_LOCAL)) == NULL)
		return -1;
	for(i = 0; i < sizeof f/sizeof f[0]; i++){
		if((p = dlsym(lib, f[i].name)) == NULL)
			return -1;
		memcpy(f[i].to, &p, sizeof p);
	}
	p = dlsym(lib, "gbm_surface_create_with_modifiers2");
	memcpy(&gbm.modsurface, &p, sizeof p);
	fd = -1;
	for(i = 128; i < 136 && fd < 0; i++){
		snprintf(path, sizeof path, "/dev/dri/renderD%u", i);
		fd = open(path, O_RDWR|O_CLOEXEC);
	}
	if(fd < 0)
		return -1;
	if((gbm.dev = gbm.create(fd)) == NULL){
		close(fd);
		return -1;
	}
	return 0;
}

/* The layouts there are for our buffers. Ones that can only be read are not for us. */
static void
modifiers(void)
{
	PFNEGLQUERYDMABUFMODIFIERSEXTPROC qmods;
	EGLBoolean ext[Maxmod];
	EGLint i, n;

	qmods = (PFNEGLQUERYDMABUFMODIFIERSEXTPROC)eglGetProcAddress("eglQueryDmaBufModifiersEXT");
	if(qmods == NULL || !p9gl_ext("EGL_EXT_image_dma_buf_import_modifiers")
	|| !qmods(dpy, Argb, Maxmod, gbm.mod, ext, &n))
		return;
	for(i = 0; i < n; i++)
		if(!ext[i])
			gbm.mod[gbm.nmod++] = gbm.mod[i];
}

static int
init(void)
{
	PFNEGLGETPLATFORMDISPLAYEXTPROC get;

	if(dpy != EGL_NO_DISPLAY)
		return 0;
	get = (PFNEGLGETPLATFORMDISPLAYEXTPROC)eglGetProcAddress("eglGetPlatformDisplayEXT");
	if(get && gbminit() == 0){
		dpy = get(EGL_PLATFORM_GBM_KHR, gbm.dev, NULL);
		if(dpy != EGL_NO_DISPLAY && eglInitialize(dpy, NULL, NULL)){
			modifiers();
			return 0;
		}
		dpy = EGL_NO_DISPLAY;
		gbm.dev = NULL;
	}
	if(get && hasword(eglQueryString(EGL_NO_DISPLAY, EGL_EXTENSIONS), "EGL_MESA_platform_surfaceless"))
		dpy = get(EGL_PLATFORM_SURFACELESS_MESA, EGL_DEFAULT_DISPLAY, NULL);
	if(dpy == EGL_NO_DISPLAY)
		dpy = eglGetDisplay(EGL_DEFAULT_DISPLAY);
	if(dpy == EGL_NO_DISPLAY || !eglInitialize(dpy, NULL, NULL)){
		fprintf(stderr, "p9gl: no EGL display: %#x\n", eglGetError());
		dpy = EGL_NO_DISPLAY;
		return -1;
	}
	return 0;
}

static void
functions(void)
{
	if(getint)
		return;
	getint = (Getint*)p9gl_proc("glGetIntegerv");
	store = (Store*)p9gl_proc("glPixelStorei");
	readpix = (Readpix*)p9gl_proc("glReadPixels");
	bindfb = (Bind*)p9gl_proc("glBindFramebuffer");
	bindbuf = (Bind*)p9gl_proc("glBindBuffer");
	bindtex = (Bind*)p9gl_proc("glBindTexture");
	gentex = (Gen*)p9gl_proc("glGenTextures");
	deltex = (Gen*)p9gl_proc("glDeleteTextures");
	genfb = (Gen*)p9gl_proc("glGenFramebuffers");
	delfb = (Gen*)p9gl_proc("glDeleteFramebuffers");
	texparam = (Param*)p9gl_proc("glTexParameteri");
	teximage = (Teximage*)p9gl_proc("glTexImage2D");
	attach = (Attach*)p9gl_proc("glFramebufferTexture2D");
	blit = (Blit*)p9gl_proc("glBlitFramebuffer");
	enable = (Enable*)p9gl_proc("glEnable");
	disable = (Enable*)p9gl_proc("glDisable");
	isenabled = (Isenabled*)p9gl_proc("glIsEnabled");
	geterror = (Geterror*)p9gl_proc("glGetError");
	flush = (Flush*)p9gl_proc("glFlush");
	if(p9gl_ext("EGL_MESA_image_dma_buf_export") && p9gl_ext("EGL_KHR_gl_texture_2D_image")){
		mkimage = (PFNEGLCREATEIMAGEKHRPROC)p9gl_proc("eglCreateImageKHR");
		rmimage = (PFNEGLDESTROYIMAGEKHRPROC)p9gl_proc("eglDestroyImageKHR");
		query = (PFNEGLEXPORTDMABUFIMAGEQUERYMESAPROC)p9gl_proc("eglExportDMABUFImageQueryMESA");
		export = (PFNEGLEXPORTDMABUFIMAGEMESAPROC)p9gl_proc("eglExportDMABUFImageMESA");
	}
}

static EGLSurface
surface(P9gl *g, int w, int h)
{
	EGLint a[8];
	int n;

	n = 0;
	a[n++] = EGL_WIDTH;
	a[n++] = w;
	a[n++] = EGL_HEIGHT;
	a[n++] = h;
	if(g->srgb){
		a[n++] = EGL_GL_COLORSPACE;
		a[n++] = EGL_GL_COLORSPACE_SRGB;
	}
	a[n] = EGL_NONE;
	return eglCreatePbufferSurface(dpy, g->conf, a);
}

static EGLSurface
newsurface(P9gl *g, int w, int h)
{
	EGLSurface s;

	if(gbm.dev){
		/* Say which layouts, as for Wayland: the best is chosen, and Mesa (26.3, Intel)
		 * gives a wrong modifier for a large buffer that was made without */
		if(gbm.modsurface && gbm.nmod > 0
		&& (g->newbosurf = gbm.modsurface(gbm.dev, w, h, Argb, gbm.mod, gbm.nmod, Rendering)) != NULL){
			s = eglCreateWindowSurface(dpy, g->conf, (EGLNativeWindowType)g->newbosurf, NULL);
			if(s != EGL_NO_SURFACE)
				return s;
			gbm.rmsurface(g->newbosurf);
		}
		if((g->newbosurf = gbm.surface(gbm.dev, w, h, Argb, Rendering)) == NULL)
			return EGL_NO_SURFACE;
		s = eglCreateWindowSurface(dpy, g->conf, (EGLNativeWindowType)g->newbosurf, NULL);
		if(s == EGL_NO_SURFACE)
			gbm.rmsurface(g->newbosurf);
		return s;
	}
	s = surface(g, w, h);
	if(s == EGL_NO_SURFACE && g->srgb){	/* as with Mesa: none off screen */
		g->srgb = 0;
		s = surface(g, w, h);
	}
	return s;
}

P9gl*
p9gl_open(const P9glconf *c, P9gl *share, int w, int h)
{
	P9gl *g;
	EGLint a[16], nconf;
	const char *e;
	EGLConfig conf[64];
	EGLint id;
	int i;
	EGLint want[] = {
		EGL_SURFACE_TYPE, EGL_PBUFFER_BIT,
		EGL_RENDERABLE_TYPE, c->es ? EGL_OPENGL_ES2_BIT : EGL_OPENGL_BIT,
		EGL_RED_SIZE, 8, EGL_GREEN_SIZE, 8, EGL_BLUE_SIZE, 8, EGL_ALPHA_SIZE, 8,
		EGL_NONE
	};
	int n;

	if(init() < 0 || (g = calloc(1, sizeof *g)) == NULL)
		return NULL;
	if(gbm.dev)
		want[1] = EGL_WINDOW_BIT;
	g->es = c->es;
	g->major = c->major;
	g->nogpu = (e = getenv("P9GL")) != NULL && strcmp(e, "readback") == 0;
	g->srgb = c->srgb && p9gl_ext("EGL_KHR_gl_colorspace");
	eglBindAPI(c->es ? EGL_OPENGL_ES_API : EGL_OPENGL_API);
	if(!eglChooseConfig(dpy, want, conf, 64, &nconf) || nconf < 1)
		goto bad;
	g->conf = conf[0];
	if(gbm.dev){		/* it has to be the buffers' format */
		for(i = 0; i < nconf; i++)
			if(eglGetConfigAttrib(dpy, conf[i], EGL_NATIVE_VISUAL_ID, &id) && id == Argb)
				break;
		if(i == nconf)
			goto bad;
		g->conf = conf[i];
		g->srgb = 0;
	}
	n = 0;
	a[n++] = EGL_CONTEXT_MAJOR_VERSION;
	a[n++] = c->major;
	a[n++] = EGL_CONTEXT_MINOR_VERSION;
	a[n++] = c->minor;
	if(c->core && !c->es){
		a[n++] = EGL_CONTEXT_OPENGL_PROFILE_MASK;
		a[n++] = EGL_CONTEXT_OPENGL_CORE_PROFILE_BIT;
	}
	if(c->forward && !c->es){
		a[n++] = EGL_CONTEXT_OPENGL_FORWARD_COMPATIBLE;
		a[n++] = EGL_TRUE;
	}
	if(c->debug){
		a[n++] = EGL_CONTEXT_OPENGL_DEBUG;
		a[n++] = EGL_TRUE;
	}
	a[n] = EGL_NONE;
	g->ctx = eglCreateContext(dpy, g->conf, share ? share->ctx : EGL_NO_CONTEXT, a);
	if(g->ctx == EGL_NO_CONTEXT)
		goto bad;
	if(p9gl_size(g, w, h) < 0)
		goto bad;
	functions();
	return g;
bad:
	fprintf(stderr, "p9gl: no OpenGL %s%d.%d: %#x\n", c->es ? "ES " : "", c->major, c->minor, eglGetError());
	if(g->ctx)
		eglDestroyContext(dpy, g->ctx);
	free(g);
	return NULL;
}

/* g is current. */
static void
freeslots(P9gl *g)
{
	int i;

	for(i = 0; i < Nslot; i++){
		if(g->img[i])
			rmimage(dpy, g->img[i]);
		if(g->tex[i])
			deltex(1, &g->tex[i]);
		g->img[i] = NULL;
		g->tex[i] = 0;
	}
	g->sw = g->sh = 0;
}

/* Give slot i a texture of the window's size, and p9wm the same memory. */
static int
mkslot(P9gl *g, P9win *w, int i)
{
	int j, n, fourcc, r, fd[4] = { -1, -1, -1, -1 };
	EGLint off[4], stride[4];
	EGLuint64KHR mod[4];

	gentex(1, &g->tex[i]);
	bindtex(Tex2d, g->tex[i]);
	texparam(Tex2d, Minfilter, Nearest);
	texparam(Tex2d, Magfilter, Nearest);
	teximage(Tex2d, 0, Rgba8, g->w, g->h, 0, Rgba, Ubyte, NULL);
	g->img[i] = mkimage(dpy, g->ctx, EGL_GL_TEXTURE_2D_KHR, (EGLClientBuffer)(uintptr_t)g->tex[i], NULL);
	if(g->img[i] == NULL || !query(dpy, g->img[i], &fourcc, &n, NULL) || n < 1 || n > 4
	|| !query(dpy, g->img[i], NULL, NULL, mod) || !export(dpy, g->img[i], fd, stride, off))
		return -1;
	for(j = 1; j < n; j++)		/* planes of one buffer may share a descriptor */
		if(fd[j] < 0)
			fd[j] = fd[0];
	r = p9win_dmabuf(w, i, g->w, g->h, fourcc, mod[0], n, fd, off, stride);
	for(j = 0; j < n; j++)
		if(fd[j] >= 0 && (j == 0 || fd[j] != fd[0]))
			close(fd[j]);
	return r;
}

static int
mkslots(P9gl *g, P9win *w)
{
	int i, tex, pbo, r;

	freeslots(g);
	getint(Texbinding, &tex);
	getint(Unpackbufbinding, &pbo);
	if(pbo)
		bindbuf(Unpackbuf, 0);
	r = 0;
	for(i = 0; i < Nslot && r == 0; i++)
		r = mkslot(g, w, i);
	bindtex(Tex2d, tex);
	if(pbo)
		bindbuf(Unpackbuf, pbo);
	g->win = w;
	g->sw = g->w;
	g->sh = g->h;
	g->slot = 0;
	return r;
}

/* Copy the frame to the next slot, right way up, and show that. */
static int
showslot(P9gl *g, P9win *w)
{
	int i, rfb, dfb, scissor, srgb;
	unsigned fb;

	if(export == NULL || (g->es && g->major < 3))
		return -1;
	for(i = 0; i < 16 && geterror() != 0; i++)
		;
	if((g->sw != g->w || g->sh != g->h || g->win != w) && mkslots(g, w) < 0)
		return -1;
	/* whatever state the program left, it finds again */
	scissor = isenabled(Scissor);
	srgb = !g->es && isenabled(Srgbfb);
	getint(Readfbbinding, &rfb);
	getint(Drawfbbinding, &dfb);
	if(scissor)
		disable(Scissor);
	if(srgb)
		disable(Srgbfb);
	genfb(1, &fb);
	bindfb(Readfb, 0);
	bindfb(Drawfb, fb);
	attach(Drawfb, Colour0, Tex2d, g->tex[g->slot], 0);
	blit(0, 0, g->w, g->h, 0, g->h, g->w, 0, Colourbit, Nearest);
	bindfb(Readfb, rfb);
	bindfb(Drawfb, dfb);
	delfb(1, &fb);
	if(scissor)
		enable(Scissor);
	if(srgb)
		enable(Srgbfb);
	flush();	/* the kernel has p9wm's GPU work wait for ours */
	if(geterror() != 0 || p9win_showbuf(w, g->slot) < 0)
		return -1;
	g->slot = (g->slot+1)%Nslot;
	return 0;
}

static void
forget(Bo *b, void *a)
{
	P9gl *g;
	int i;

	g = a;
	for(i = 0; i < Maxbo; i++)
		if(g->bo[i] == b)
			g->bo[i] = NULL;
}

/* Has p9wm a slot for b? Give it one if not. */
static int
boslot(P9gl *g, P9win *w, Bo *b)
{
	int i, j, n, r, fd[4], off[4], stride[4];
	uint64_t mod;

	for(i = 0; i < Maxbo; i++)
		if(g->bo[i] == b)
			return i;
	for(i = 0; i < Maxbo && g->bo[i]; i++)
		;
	n = gbm.planes(b);
	mod = gbm.modifier(b);
	for(j = 0; j < gbm.nmod && gbm.mod[j] != mod; j++)
		;
	if(gbm.nmod > 0 && j == gbm.nmod)	/* not true: the kernel knows the layout */
		mod = Nomod;
	if(i == Maxbo || n < 1 || n > 4)
		return -1;
	r = 0;
	for(j = 0; j < n; j++){
		if((fd[j] = gbm.fd(b, j)) < 0)
			r = -1;
		off[j] = gbm.offset(b, j);
		stride[j] = gbm.stride(b, j);
	}
	if(r == 0)
		r = p9win_dmabuf(w, i, g->w, g->h, Argb, mod, n, fd, off, stride);
	for(j = 0; j < n; j++)
		if(fd[j] >= 0)
			close(fd[j]);
	if(r < 0)
		return -1;
	g->bo[i] = b;
	gbm.setdata(b, g, forget);
	return i;
}

/* p9wm won't take b: put it in the window's memory. */
static int
copybo(P9gl *g, P9win *w, Bo *b)
{
	uint32_t *pix, from;
	uint8_t *s;
	void *m;
	int y, stride;

	m = NULL;
	if((pix = p9win_pixels(w, g->w, g->h, &stride)) == NULL
	|| (s = gbm.map(b, 0, 0, g->w, g->h, Mapread, &from, &m)) == NULL)
		return -1;
	for(y = 0; y < g->h; y++)
		memcpy((uint8_t*)pix + (size_t)y*stride, s + (size_t)y*from, (size_t)4*g->w);
	gbm.unmap(b, m);
	return p9win_show(w, 0, 0, g->w, g->h);
}

/* The frame is a buffer already. */
static int
showbo(P9gl *g, P9win *w)
{
	Bo *b;
	int i, r;

	if(g->win != w){
		memset(g->bo, 0, sizeof g->bo);
		g->win = w;
	}
	if(!eglSwapBuffers(dpy, g->surf) || (b = gbm.lock(g->bosurf)) == NULL)
		return -1;
	r = 0;
	if((i = boslot(g, w, b)) < 0 || p9win_showbuf(w, i) < 0){
		g->nogpu = 1;
		r = copybo(g, w, b);
	}
	if(g->held[0])
		gbm.release(g->bosurf, g->held[0]);
	memmove(g->held, g->held+1, sizeof g->held - sizeof g->held[0]);
	g->held[Nheld-1] = b;
	return r;
}

/* EGL has let go of the surface. */
static void
rmbosurf(P9gl *g)
{
	int i;

	if(g->bosurf == NULL)
		return;
	for(i = 0; i < Nheld; i++)
		if(g->held[i])
			gbm.release(g->bosurf, g->held[i]);
	memset(g->held, 0, sizeof g->held);
	gbm.rmsurface(g->bosurf);
	memset(g->bo, 0, sizeof g->bo);
	g->bosurf = NULL;
}

void
p9gl_close(P9gl *g)
{
	EGLContext ctx;
	EGLSurface draw, read;

	if(g == NULL)
		return;
	/* textures may be shared: they don't go with the context */
	ctx = eglGetCurrentContext();
	draw = eglGetCurrentSurface(EGL_DRAW);
	read = eglGetCurrentSurface(EGL_READ);
	if(g->sw && p9gl_current(g) == 0){
		freeslots(g);
		if(ctx != g->ctx)
			eglMakeCurrent(dpy, draw, read, ctx);
	}
	if(eglGetCurrentContext() == g->ctx)
		p9gl_current(NULL);
	eglDestroySurface(dpy, g->surf);
	rmbosurf(g);
	eglDestroyContext(dpy, g->ctx);
	free(g->back);
	free(g);
}

int
p9gl_current(P9gl *g)
{
	EGLBoolean ok;

	if(dpy == EGL_NO_DISPLAY)
		return g ? -1 : 0;
	if(g)
		ok = eglMakeCurrent(dpy, g->surf, g->surf, g->ctx);
	else
		ok = eglMakeCurrent(dpy, EGL_NO_SURFACE, EGL_NO_SURFACE, EGL_NO_CONTEXT);
	return ok ? 0 : -1;
}

int
p9gl_size(P9gl *g, int w, int h)
{
	EGLSurface s, old;

	if(g->surf && w == g->w && h == g->h)
		return 0;
	if(w <= 0 || h <= 0 || (s = newsurface(g, w, h)) == EGL_NO_SURFACE)
		return -1;
	old = g->surf;
	free(g->back);
	g->back = NULL;
	g->surf = s;
	g->w = w;
	g->h = h;
	if(old){
		if(eglGetCurrentContext() == g->ctx)
			p9gl_current(g);
		eglDestroySurface(dpy, old);
		rmbosurf(g);
	}
	g->bosurf = g->newbosurf;
	return 0;
}

static int
readback(P9gl *g, P9win *w)
{
	static const unsigned pack[] = { Packalign, Packrow, Packskiprows, Packskippix };
	int old[4], fb, pbo, i, y, stride;
	uint32_t *pix;
	size_t line;

	if((g->back == NULL && (g->back = malloc((size_t)4*g->w*g->h)) == NULL)
	|| (pix = p9win_pixels(w, g->w, g->h, &stride)) == NULL)
		return -1;
	getint(Readfbbinding, &fb);
	getint(Packbufbinding, &pbo);
	if(fb)
		bindfb(Readfb, 0);
	if(pbo)
		bindbuf(Packbuf, 0);
	for(i = 0; i < 4; i++){
		getint(pack[i], &old[i]);
		store(pack[i], i == 0 ? 4 : 0);
	}
	readpix(0, 0, g->w, g->h, Bgra, Ubyte, g->back);
	for(i = 0; i < 4; i++)
		store(pack[i], old[i]);
	if(pbo)
		bindbuf(Packbuf, pbo);
	if(fb)
		bindfb(Readfb, fb);
	line = (size_t)4*g->w;
	for(y = 0; y < g->h; y++)	/* OpenGL's first row is the lowest */
		memcpy((uint8_t*)pix + (size_t)y*stride, g->back + (g->h-1-y)*line, line);
	return p9win_show(w, 0, 0, g->w, g->h);
}

void
p9gl_nogpu(P9gl *g)
{
	g->nogpu = 1;	/* p9gl_close frees the slots */
}

int
p9gl_show(P9gl *g, P9win *w, int vsync)
{
	if(g->bosurf && !g->nogpu){
		if(showbo(g, w) < 0)
			return -1;
	}else if(g->nogpu || showslot(g, w) < 0){
		if(!g->nogpu)	/* not here, or not any more */
			freeslots(g);
		g->nogpu = 1;
		if(readback(g, w) < 0)
			return -1;
	}
	return vsync ? p9win_vsync(w) : 0;
}
