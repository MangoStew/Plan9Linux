/*
 * The GPU, for compositing: GBM and EGL without a window system, GLES 3.
 * Plain C; the core (core.c) decides what goes where, this file draws it.
 *
 * A Tex is a picture to draw: pixels uploaded from memory (devdraw images,
 * p9wl's shared memory) or a dmabuf used where it is. A Target is what is
 * drawn into: a texture to read back, or a scanout buffer kms.c shows.
 *
 * Rows count down from the top in memory, and GL's row 0 is memory's row 0:
 * nothing is flipped. But for gpu_drawscaled and the effects, everything is
 * whole pixels at scale 1, and texelFetch reads exact texels, so nothing is
 * filtered or rounded (but blending, by 1).
 */
#define _GNU_SOURCE
#include <fcntl.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mman.h>
#include <sys/stat.h>
#include <sys/sysmacros.h>
#include <unistd.h>
#include <drm_fourcc.h>
#include <gbm.h>
#include <xf86drm.h>
#define EGL_EGLEXT_PROTOTYPES
#include <EGL/egl.h>
#include <EGL/eglext.h>
#include <GLES3/gl3.h>
#include <GLES2/gl2ext.h>
#include "p9wm.h"

struct Tex {
	GLuint tex;
	EGLImageKHR img;	/* dmabufs */
	int w, h;
};

struct Target {
	GLuint fbo, tex;
	EGLImageKHR img;
	struct gbm_bo *bo;
	int w, h;
	int swap;		/* a texture of ours: BGRX in memory, as the core's images */
};

static struct {
	int up, lost;
	int fd;			/* ours to close, or -1 */
	struct gbm_device *gbm;
	EGLDisplay dpy;
	EGLContext ctx;
	int fences, modifiers;
	GLuint prog, vao;
	GLint uoff, uswap, uscaled, usrc, udst;
	EGLSyncKHR last;	/* the end of the last drawing */
	unsigned major, minor;	/* the render node's number */
	Target *to;
	int ox, oy;
	struct {		/* effects: made at their first use */
		int made, bad;
		GLuint prog, blur;
		GLint mode, swap, src, dst, box, rad, alpha, opaque, c1, c2, dir, width, scale, org;
		GLint bstep, bup, bscale;
		struct Blur {	/* for two sizes of monitor, or each frame makes them anew */
			GLuint tex[Maxblur+1], fbo[Maxblur+1];
			int w[Maxblur+1], h[Maxblur+1], tw, th;
		} blurs[2], *b;	/* b: the one in use */
	} fx;
	PFNEGLCREATEIMAGEKHRPROC mkimage;
	PFNEGLDESTROYIMAGEKHRPROC rmimage;
	PFNGLEGLIMAGETARGETTEXTURE2DOESPROC imagetex;
	PFNEGLQUERYDMABUFFORMATSEXTPROC qformats;
	PFNEGLQUERYDMABUFMODIFIERSEXTPROC qmods;
	PFNEGLCREATESYNCKHRPROC mksync;
	PFNEGLDESTROYSYNCKHRPROC rmsync;
	PFNEGLDUPNATIVEFENCEFDANDROIDPROC dupfence;
	PFNGLGETGRAPHICSRESETSTATUSEXTPROC resetstatus;
} g = { .fd = -1 };

/* One triangle over everything; the scissor cuts out the rectangle. */
static const char vert[] =
	"#version 300 es\n"
	"void main(){\n"
	"	vec2 p = vec2(gl_VertexID == 1 ? 3.0 : -1.0, gl_VertexID == 2 ? 3.0 : -1.0);\n"
	"	gl_Position = vec4(p, 0.0, 1.0);\n"
	"}\n";
static const char frag[] =
	"#version 300 es\n"
	"precision highp float;\n"
	"precision highp int;\n"
	"uniform highp sampler2D tex;\n"
	"uniform ivec2 off;\n"
	"uniform bool swap;\n"
	"uniform bool scaled;\n"
	"uniform vec4 src;\n"	/* in texels */
	"uniform vec4 dst;\n"
	"out vec4 c;\n"
	"void main(){\n"
	"	if(scaled){\n"
	"		vec2 p = src.xy + (gl_FragCoord.xy - dst.xy)*src.zw/dst.zw;\n"
	"		p = clamp(p, floor(src.xy) + 0.5, ceil(src.xy + src.zw) - 0.5);\n"
	"		c = texture(tex, p/vec2(textureSize(tex, 0)));\n"
	"	}else\n"
	"		c = texelFetch(tex, ivec2(gl_FragCoord.xy) - off, 0);\n"
	"	if(swap) c = c.bgra;\n"
	"}\n";

/* Effects: a shape with round corners (box and rad), filled in some way. */
enum { Fpic, Fring, Fshadow, Fblur };
static const char fxfrag[] =
	"#version 300 es\n"
	"precision highp float;\n"
	"precision highp int;\n"
	"uniform highp sampler2D tex;\n"	/* the picture; for Fblur, what the blur shows under */
	"uniform highp sampler2D under;\n"
	"uniform int mode;\n"
	"uniform bool swap, opaque;\n"
	"uniform vec4 src, dst, box, c1, c2;\n"
	"uniform vec2 dir, scale, org;\n"
	"uniform float rad, alpha, width;\n"
	"out vec4 c;\n"
	"float shape(vec4 b, float r){\n"	/* distance to its edge, < 0 inside */
	"	vec2 h = (b.zw - b.xy)*0.5;\n"
	"	r = min(r, min(h.x, h.y));\n"
	"	vec2 q = abs(gl_FragCoord.xy - b.xy - h) - h + r;\n"
	"	return length(max(q, 0.0)) + min(max(q.x, q.y), 0.0) - r;\n"
	"}\n"
	"vec4 pic(){\n"
	"	vec2 p = src.xy + (gl_FragCoord.xy - dst.xy)*src.zw/dst.zw;\n"
	"	p = clamp(p, floor(src.xy) + 0.5, ceil(src.xy + src.zw) - 0.5);\n"
	"	return texture(tex, p/vec2(textureSize(tex, 0)));\n"
	"}\n"
	"void main(){\n"
	"	float d = shape(box, rad), m = clamp(0.5 - d, 0.0, 1.0);\n"
	"	if(mode == 0){\n"
	"		c = pic();\n"
	"		if(opaque) c.a = 1.0;\n"
	"		c *= m;\n"
	"	}else if(mode == 1){\n"
	"		vec2 h = (box.zw - box.xy)*0.5;\n"
	"		float t = dot((gl_FragCoord.xy - box.xy - h)/h, dir)*0.5 + 0.5;\n"
	"		c = mix(c1, c2, clamp(t, 0.0, 1.0));\n"
	"		c.rgb *= c.a;\n"
	"		c *= m*clamp(d + width + 0.5, 0.0, 1.0);\n"
	"	}else if(mode == 2){\n"
	"		float f = 1.0 - smoothstep(-width, width, d);\n"
	"		c = vec4(c1.rgb*c1.a, c1.a)*f*(1.0 - clamp(0.5 - shape(dst, rad), 0.0, 1.0));\n"
	"	}else{\n"
	"		c = vec4(texture(under, gl_FragCoord.xy*scale - org).rgb, 1.0)*m;\n"
	"		if(opaque) c *= smoothstep(0.15, 0.35, pic().a);\n"
	"	}\n"
	"	c *= alpha;\n"
	"	if(swap && mode != 3) c = c.bgra;\n"
	"}\n";
/* Dual Kawase: down a level, each twice as coarse, and up again. */
static const char blurfrag[] =
	"#version 300 es\n"
	"precision highp float;\n"
	"uniform highp sampler2D tex;\n"
	"uniform vec2 px;\n"
	"uniform float scale;\n"
	"uniform bool up;\n"
	"out vec4 c;\n"
	"vec4 at(vec2 o){ return texture(tex, (gl_FragCoord.xy*scale + o)*px); }\n"
	"void main(){\n"
	"	if(up)\n"
	"		c = (at(vec2(-1,0)) + at(vec2(1,0)) + at(vec2(0,-1)) + at(vec2(0,1))\n"
	"		+ 2.0*(at(vec2(-.5,-.5)) + at(vec2(.5,-.5)) + at(vec2(-.5,.5)) + at(vec2(.5,.5))))/12.0;\n"
	"	else\n"
	"		c = (4.0*at(vec2(0)) + at(vec2(-1,-1)) + at(vec2(1,-1)) + at(vec2(-1,1)) + at(vec2(1,1)))/8.0;\n"
	"}\n";

static int
has(const char *exts, const char *name)
{
	const char *p;
	size_t n;

	n = strlen(name);
	for(p = exts; p && (p = strstr(p, name)) != NULL; p += n)
		if((p == exts || p[-1] == ' ') && (p[n] == ' ' || p[n] == 0))
			return 1;
	return 0;
}

static GLuint
shader(GLenum type, const char *src)
{
	GLuint s;
	GLint ok;
	char log[512];

	s = glCreateShader(type);
	glShaderSource(s, 1, &src, NULL);
	glCompileShader(s);
	glGetShaderiv(s, GL_COMPILE_STATUS, &ok);
	if(!ok){
		glGetShaderInfoLog(s, sizeof log, NULL, log);
		fprintf(stderr, "p9wm: gpu: shader: %s\n", log);
	}
	return s;
}

static GLuint
mklink(const char *frag)
{
	GLuint v, f, p;
	GLint ok;

	v = shader(GL_VERTEX_SHADER, vert);
	f = shader(GL_FRAGMENT_SHADER, frag);
	p = glCreateProgram();
	glAttachShader(p, v);
	glAttachShader(p, f);
	glLinkProgram(p);
	glDeleteShader(v);
	glDeleteShader(f);
	glGetProgramiv(p, GL_LINK_STATUS, &ok);
	if(ok)
		return p;
	glDeleteProgram(p);
	return 0;
}

static int
mkprog(void)
{
	g.prog = mklink(frag);
	if(g.prog == 0)
		return -1;
	g.uoff = glGetUniformLocation(g.prog, "off");
	g.uswap = glGetUniformLocation(g.prog, "swap");
	g.uscaled = glGetUniformLocation(g.prog, "scaled");
	g.usrc = glGetUniformLocation(g.prog, "src");
	g.udst = glGetUniformLocation(g.prog, "dst");
	glGenVertexArrays(1, &g.vao);
	return 0;
}

/* The number of the render node of fd's device: what clients should open. */
static void
devnum(int fd)
{
	struct stat st;
	char *node;

	node = drmGetRenderDeviceNameFromFd(fd);
	if((node && stat(node, &st) == 0) || fstat(fd, &st) == 0){
		g.major = major(st.st_rdev);
		g.minor = minor(st.st_rdev);
	}
	free(node);
}

/* Start on the DRM device fd, which stays the caller's. */
static int
start(int fd, int soft)
{
	const char *ext, *glext, *name, *why;
	EGLint at[8];
	int n;

	why = "no GBM";
	g.gbm = gbm_create_device(fd);
	if(g.gbm == NULL)
		goto bad;
	why = "no EGL display";
	g.dpy = eglGetPlatformDisplay(EGL_PLATFORM_GBM_KHR, g.gbm, NULL);
	if(g.dpy == EGL_NO_DISPLAY || !eglInitialize(g.dpy, NULL, NULL))
		goto bad;
	ext = eglQueryString(g.dpy, EGL_EXTENSIONS);
	why = "EGL lacks dmabuf import or surfaceless contexts";
	if(!has(ext, "EGL_KHR_no_config_context") || !has(ext, "EGL_KHR_surfaceless_context")
	|| !has(ext, "EGL_KHR_image_base") || !has(ext, "EGL_EXT_image_dma_buf_import"))
		goto bad;
	g.modifiers = has(ext, "EGL_EXT_image_dma_buf_import_modifiers");
	g.fences = has(ext, "EGL_ANDROID_native_fence_sync");
	n = 0;
	at[n++] = EGL_CONTEXT_MAJOR_VERSION;
	at[n++] = 3;
	if(has(ext, "EGL_EXT_create_context_robustness")){
		at[n++] = EGL_CONTEXT_OPENGL_RESET_NOTIFICATION_STRATEGY_EXT;
		at[n++] = EGL_LOSE_CONTEXT_ON_RESET_EXT;
	}
	at[n] = EGL_NONE;
	why = "no OpenGL ES 3";
	eglBindAPI(EGL_OPENGL_ES_API);
	g.ctx = eglCreateContext(g.dpy, EGL_NO_CONFIG_KHR, EGL_NO_CONTEXT, at);
	if(g.ctx == EGL_NO_CONTEXT || !eglMakeCurrent(g.dpy, EGL_NO_SURFACE, EGL_NO_SURFACE, g.ctx))
		goto bad;
	name = (const char*)glGetString(GL_RENDERER);
	why = "OpenGL is software here, slower than doing without";
	if(!soft && (name == NULL || strstr(name, "llvmpipe") || strstr(name, "softpipe") || strstr(name, "swrast")))
		goto bad;
	glext = (const char*)glGetString(GL_EXTENSIONS);
	g.mkimage = (void*)eglGetProcAddress("eglCreateImageKHR");
	g.rmimage = (void*)eglGetProcAddress("eglDestroyImageKHR");
	g.imagetex = (void*)eglGetProcAddress("glEGLImageTargetTexture2DOES");
	g.qformats = (void*)eglGetProcAddress("eglQueryDmaBufFormatsEXT");
	g.qmods = (void*)eglGetProcAddress("eglQueryDmaBufModifiersEXT");
	g.mksync = (void*)eglGetProcAddress("eglCreateSyncKHR");
	g.rmsync = (void*)eglGetProcAddress("eglDestroySyncKHR");
	g.dupfence = (void*)eglGetProcAddress("eglDupNativeFenceFDANDROID");
	if(has(glext, "GL_EXT_robustness"))
		g.resetstatus = (void*)eglGetProcAddress("glGetGraphicsResetStatusEXT");
	why = "no GL_OES_EGL_image";
	if(!has(glext, "GL_OES_EGL_image") || !g.mkimage || !g.rmimage || !g.imagetex)
		goto bad;
	if(!g.mksync || !g.rmsync || !g.dupfence)
		g.fences = 0;
	why = "shaders";
	if(mkprog() < 0)
		goto bad;
	devnum(fd);
	g.up = 1;
	fprintf(stderr, "p9wm: drawing on the GPU: %s\n", name);
	return 0;
bad:
	fprintf(stderr, "p9wm: gpu: %s\n", why);
	gpu_off();
	return -1;
}

int
gpu_init(int drmfd, int soft)
{
	char path[32];
	int i, fd;

	if(drmfd >= 0)
		return start(drmfd, soft);
	for(i = 128; i < 144; i++){
		snprintf(path, sizeof path, "/dev/dri/renderD%d", i);
		fd = open(path, O_RDWR|O_CLOEXEC);
		if(fd < 0)
			continue;
		if(start(fd, soft) == 0){
			g.fd = fd;
			return 0;
		}
		close(fd);
	}
	fprintf(stderr, "p9wm: gpu: no usable render node in /dev/dri\n");
	return -1;
}

int
gpu_up(void)
{
	return g.up;
}

int
gpu_lost(void)
{
	return g.lost;
}

/* Every Tex and Target must be freed first. */
void
gpu_off(void)
{
	if(g.last != EGL_NO_SYNC_KHR)
		g.rmsync(g.dpy, g.last);
	if(g.ctx != EGL_NO_CONTEXT){
		eglMakeCurrent(g.dpy, EGL_NO_SURFACE, EGL_NO_SURFACE, EGL_NO_CONTEXT);
		eglDestroyContext(g.dpy, g.ctx);
	}
	if(g.dpy != EGL_NO_DISPLAY)
		eglTerminate(g.dpy);
	if(g.gbm)
		gbm_device_destroy(g.gbm);
	if(g.fd >= 0)
		close(g.fd);
	memset(&g, 0, sizeof g);
	g.fd = -1;
}

/* ---- pictures ---- */

static GLuint
mktex(void)
{
	GLuint t;

	glGenTextures(1, &t);
	glBindTexture(GL_TEXTURE_2D, t);
	glTexParameteri(GL_TEXTURE_2D, GL_TEXTURE_MIN_FILTER, GL_NEAREST);
	glTexParameteri(GL_TEXTURE_2D, GL_TEXTURE_MAG_FILTER, GL_NEAREST);
	glTexParameteri(GL_TEXTURE_2D, GL_TEXTURE_WRAP_S, GL_CLAMP_TO_EDGE);
	glTexParameteri(GL_TEXTURE_2D, GL_TEXTURE_WRAP_T, GL_CLAMP_TO_EDGE);
	return t;
}

/* Copy pix's rectangle x0 y0 x1 y1 to *t, made anew (and filled whole) if
 * its size isn't w by h. pix is B G R A in memory. */
int
tex_upload(Tex **tp, const uint32_t *pix, int stride, int w, int h, int x0, int y0, int x1, int y1)
{
	Tex *t;

	t = *tp;
	if(t == NULL || t->w != w || t->h != h || t->img){
		tex_free(t);
		*tp = t = calloc(1, sizeof *t);
		if(t == NULL)
			return -1;
		t->tex = mktex();
		t->w = w;
		t->h = h;
		glTexStorage2D(GL_TEXTURE_2D, 1, GL_RGBA8, w, h);
		glTexParameteri(GL_TEXTURE_2D, GL_TEXTURE_SWIZZLE_R, GL_BLUE);
		glTexParameteri(GL_TEXTURE_2D, GL_TEXTURE_SWIZZLE_B, GL_RED);
		x0 = y0 = 0;
		x1 = w;
		y1 = h;
	}
	if(x0 < 0) x0 = 0;
	if(y0 < 0) y0 = 0;
	if(x1 > w) x1 = w;
	if(y1 > h) y1 = h;
	if(x1 <= x0 || y1 <= y0)
		return 0;
	glBindTexture(GL_TEXTURE_2D, t->tex);
	glPixelStorei(GL_UNPACK_ROW_LENGTH, stride/4);
	glTexSubImage2D(GL_TEXTURE_2D, 0, x0, y0, x1-x0, y1-y0, GL_RGBA, GL_UNSIGNED_BYTE,
		(const char*)pix + (size_t)y0*stride + 4*x0);
	glPixelStorei(GL_UNPACK_ROW_LENGTH, 0);
	return 0;
}

static EGLImageKHR
import(const Dmabuf *b)
{
	static const EGLint fd[] = { EGL_DMA_BUF_PLANE0_FD_EXT, EGL_DMA_BUF_PLANE1_FD_EXT,
		EGL_DMA_BUF_PLANE2_FD_EXT, EGL_DMA_BUF_PLANE3_FD_EXT };
	static const EGLint off[] = { EGL_DMA_BUF_PLANE0_OFFSET_EXT, EGL_DMA_BUF_PLANE1_OFFSET_EXT,
		EGL_DMA_BUF_PLANE2_OFFSET_EXT, EGL_DMA_BUF_PLANE3_OFFSET_EXT };
	static const EGLint pitch[] = { EGL_DMA_BUF_PLANE0_PITCH_EXT, EGL_DMA_BUF_PLANE1_PITCH_EXT,
		EGL_DMA_BUF_PLANE2_PITCH_EXT, EGL_DMA_BUF_PLANE3_PITCH_EXT };
	static const EGLint lo[] = { EGL_DMA_BUF_PLANE0_MODIFIER_LO_EXT, EGL_DMA_BUF_PLANE1_MODIFIER_LO_EXT,
		EGL_DMA_BUF_PLANE2_MODIFIER_LO_EXT, EGL_DMA_BUF_PLANE3_MODIFIER_LO_EXT };
	static const EGLint hi[] = { EGL_DMA_BUF_PLANE0_MODIFIER_HI_EXT, EGL_DMA_BUF_PLANE1_MODIFIER_HI_EXT,
		EGL_DMA_BUF_PLANE2_MODIFIER_HI_EXT, EGL_DMA_BUF_PLANE3_MODIFIER_HI_EXT };
	EGLint at[8 + 4*10];
	int i, n;

	if(b->mod != DRM_FORMAT_MOD_INVALID && !g.modifiers && b->mod != DRM_FORMAT_MOD_LINEAR)
		return EGL_NO_IMAGE_KHR;
	n = 0;
#define A(k, v) (at[n++] = (k), at[n++] = (EGLint)(v))
	A(EGL_WIDTH, b->w);
	A(EGL_HEIGHT, b->h);
	A(EGL_LINUX_DRM_FOURCC_EXT, b->format);
	for(i = 0; i < b->n; i++){
		A(fd[i], b->fd[i]);
		A(off[i], b->off[i]);
		A(pitch[i], b->stride[i]);
		if(b->mod != DRM_FORMAT_MOD_INVALID && g.modifiers){
			A(lo[i], b->mod & 0xFFFFFFFF);
			A(hi[i], b->mod >> 32);
		}
	}
#undef A
	at[n] = EGL_NONE;
	return g.mkimage(g.dpy, EGL_NO_CONTEXT, EGL_LINUX_DMA_BUF_EXT, NULL, at);
}

/* A client's buffer, without a copy; the fds stay the caller's. */
Tex*
tex_import(const Dmabuf *b)
{
	Tex *t;
	int i;

	t = calloc(1, sizeof *t);
	if(t == NULL)
		return NULL;
	t->img = import(b);
	if(t->img == EGL_NO_IMAGE_KHR){
		fprintf(stderr, "p9wm: gpu: can't use a %dx%d %.4s buffer, modifier %#llx: EGL error %#x\n",
			b->w, b->h, (const char*)&b->format, (unsigned long long)b->mod, eglGetError());
		free(t);
		return NULL;
	}
	for(i = 0; i < 16 && glGetError() != GL_NO_ERROR; i++)	/* a lost context may never stop */
		;
	t->tex = mktex();
	t->w = b->w;
	t->h = b->h;
	g.imagetex(GL_TEXTURE_2D, t->img);
	if(glGetError() != GL_NO_ERROR){
		fprintf(stderr, "p9wm: gpu: a client's buffer can't be a texture\n");
		tex_free(t);
		return NULL;
	}
	return t;
}

void
tex_free(Tex *t)
{
	if(t == NULL)
		return;
	glDeleteTextures(1, &t->tex);
	if(t->img)
		g.rmimage(g.dpy, t->img);
	free(t);
}

/* The formats and modifiers p9wl may offer, as zwp_linux_dmabuf's table
 * (16 bytes each: format, 0, modifier) in a sealed memfd; -1 for none. */
int
gpu_formats(int *count, unsigned *maj, unsigned *min)
{
	static const uint32_t want[] = {
		DRM_FORMAT_ARGB8888, DRM_FORMAT_XRGB8888, DRM_FORMAT_ABGR8888, DRM_FORMAT_XBGR8888,
		DRM_FORMAT_ARGB2101010, DRM_FORMAT_XRGB2101010, DRM_FORMAT_ABGR2101010, DRM_FORMAT_XBGR2101010,
		DRM_FORMAT_RGB565,
	};
	struct { uint32_t format, pad; uint64_t mod; } tab[1024];
	EGLint fmts[256];
	EGLuint64KHR mods[128];
	EGLBoolean ext[128];
	EGLint i, k, nf, nm;
	int n, j, fd;

	if(!g.up || !g.modifiers || !g.qformats || !g.qmods || !g.qformats(g.dpy, 256, fmts, &nf))
		return -1;
	memset(tab, 0, sizeof tab);
	n = 0;
	for(j = 0; j < (int)(sizeof want/sizeof want[0]); j++){
		for(i = 0; i < nf && (uint32_t)fmts[i] != want[j]; i++)
			;
		if(i == nf || !g.qmods(g.dpy, fmts[i], 128, mods, ext, &nm))
			continue;
		for(k = 0; k < nm && n < 1023; k++)
			if(!ext[k]){	/* those only samplerExternalOES reads */
				tab[n].format = want[j];
				tab[n++].mod = mods[k];
			}
		if(n < 1024){		/* the driver's own choice */
			tab[n].format = want[j];
			tab[n++].mod = DRM_FORMAT_MOD_INVALID;
		}
	}
	if(n == 0)
		return -1;
	fd = memfd_create("p9wm-formats", MFD_CLOEXEC|MFD_ALLOW_SEALING);
	if(fd < 0)
		return -1;
	if(write(fd, tab, n*sizeof tab[0]) != (ssize_t)(n*sizeof tab[0])
	|| fcntl(fd, F_ADD_SEALS, F_SEAL_SHRINK|F_SEAL_GROW|F_SEAL_WRITE) < 0){
		close(fd);
		return -1;
	}
	*count = n;
	*maj = g.major;
	*min = g.minor;
	return fd;
}

/* ---- targets ---- */

static int
mkfbo(Target *t)
{
	int ok;

	glGenFramebuffers(1, &t->fbo);
	glBindFramebuffer(GL_FRAMEBUFFER, t->fbo);
	glFramebufferTexture2D(GL_FRAMEBUFFER, GL_COLOR_ATTACHMENT0, GL_TEXTURE_2D, t->tex, 0);
	ok = glCheckFramebufferStatus(GL_FRAMEBUFFER) == GL_FRAMEBUFFER_COMPLETE;
	glBindFramebuffer(GL_FRAMEBUFFER, 0);
	return ok ? 0 : -1;
}

/* One to read back from. */
Target*
target_new(int w, int h)
{
	Target *t;

	t = calloc(1, sizeof *t);
	if(t == NULL)
		return NULL;
	t->w = w;
	t->h = h;
	t->swap = 1;
	t->tex = mktex();
	glTexStorage2D(GL_TEXTURE_2D, 1, GL_RGBA8, w, h);
	if(mkfbo(t) < 0){
		target_free(t);
		return NULL;
	}
	return t;
}

/* One the display controller can show, XRGB8888 with one of the modifiers
 * (n 0: the driver's choice); *b describes it, with GEM handles as fds. */
Target*
target_scanout(int w, int h, const uint64_t *mods, int n, Dmabuf *b)
{
	Target *t;
	Dmabuf d;
	int i;

	t = calloc(1, sizeof *t);
	if(t == NULL)
		return NULL;
	t->w = w;
	t->h = h;
	if(n > 0)
		t->bo = gbm_bo_create_with_modifiers2(g.gbm, w, h, GBM_FORMAT_XRGB8888, mods, n,
			GBM_BO_USE_SCANOUT|GBM_BO_USE_RENDERING);
	else
		t->bo = gbm_bo_create(g.gbm, w, h, GBM_FORMAT_XRGB8888, GBM_BO_USE_SCANOUT|GBM_BO_USE_RENDERING);
	if(t->bo == NULL){
		free(t);
		return NULL;
	}
	memset(&d, 0, sizeof d);
	d.w = w;
	d.h = h;
	d.format = DRM_FORMAT_XRGB8888;
	d.mod = n > 0 ? gbm_bo_get_modifier(t->bo) : DRM_FORMAT_MOD_INVALID;
	d.n = gbm_bo_get_plane_count(t->bo);
	if(d.n > 4)
		d.n = 4;
	for(i = 0; i < d.n; i++){
		d.off[i] = gbm_bo_get_offset(t->bo, i);
		d.stride[i] = gbm_bo_get_stride_for_plane(t->bo, i);
	}
	*b = d;
	for(i = 0; i < d.n; i++){
		b->fd[i] = gbm_bo_get_handle_for_plane(t->bo, i).u32;
		d.fd[i] = gbm_bo_get_fd_for_plane(t->bo, i);
	}
	t->img = import(&d);
	for(i = 0; i < d.n; i++)
		if(d.fd[i] >= 0)
			close(d.fd[i]);
	if(t->img == EGL_NO_IMAGE_KHR){
		target_free(t);
		return NULL;
	}
	t->tex = mktex();
	g.imagetex(GL_TEXTURE_2D, t->img);
	if(mkfbo(t) < 0){
		target_free(t);
		return NULL;
	}
	return t;
}

void
target_free(Target *t)
{
	if(t == NULL)
		return;
	if(g.to == t)
		g.to = NULL;
	if(t->fbo)
		glDeleteFramebuffers(1, &t->fbo);
	if(t->tex)
		glDeleteTextures(1, &t->tex);
	if(t->img)
		g.rmimage(g.dpy, t->img);
	if(t->bo)
		gbm_bo_destroy(t->bo);
	free(t);
}

/* ---- drawing ---- */

/* Draw into t, whose top left corner is the screen's ox oy; the calls
 * below take screen coordinates. */
void
gpu_begin(Target *t, int ox, int oy)
{
	g.to = t;
	g.ox = ox;
	g.oy = oy;
	glBindFramebuffer(GL_FRAMEBUFFER, t->fbo);
	glViewport(0, 0, t->w, t->h);
	glEnable(GL_SCISSOR_TEST);
	glDisable(GL_DITHER);
	glBlendFunc(GL_ONE, GL_ONE_MINUS_SRC_ALPHA);
	glUseProgram(g.prog);
	glBindVertexArray(g.vao);
	glActiveTexture(GL_TEXTURE0);
	glUniform1i(g.uswap, t->swap);
	glUniform1i(g.uscaled, 0);
}

void
gpu_fill(int x0, int y0, int x1, int y1, uint32_t xrgb)
{
	float r, gr, b;

	if(x1 <= x0 || y1 <= y0)
		return;
	r = (xrgb>>16 & 0xFF)/255.0f;
	gr = (xrgb>>8 & 0xFF)/255.0f;
	b = (xrgb & 0xFF)/255.0f;
	glScissor(x0 - g.ox, y0 - g.oy, x1-x0, y1-y0);
	if(g.to->swap)
		glClearColor(b, gr, r, 1);
	else
		glClearColor(r, gr, b, 1);
	glClear(GL_COLOR_BUFFER_BIT);
}

void
gpu_clear(void)
{
	glScissor(0, 0, g.to->w, g.to->h);
	glClearColor(0, 0, 0, 0);
	glClear(GL_COLOR_BUFFER_BIT);
}

/* t's top left corner is at x y; draw what is in x0 y0 x1 y1. */
void
gpu_draw(Tex *t, int x, int y, int x0, int y0, int x1, int y1, int over)
{
	if(x0 < x) x0 = x;
	if(y0 < y) y0 = y;
	if(x1 > x + t->w) x1 = x + t->w;
	if(y1 > y + t->h) y1 = y + t->h;
	if(x1 <= x0 || y1 <= y0)
		return;
	glScissor(x0 - g.ox, y0 - g.oy, x1-x0, y1-y0);
	if(over)
		glEnable(GL_BLEND);
	else
		glDisable(GL_BLEND);
	glBindTexture(GL_TEXTURE_2D, t->tex);
	glUniform2i(g.uoff, x - g.ox, y - g.oy);
	glDrawArrays(GL_TRIANGLES, 0, 3);
}

void
gpu_drawscaled(Tex *t, int x, int y, int w, int h, double sx, double sy, double sw, double sh,
	int x0, int y0, int x1, int y1, int over)
{
	if(x0 < x) x0 = x;
	if(y0 < y) y0 = y;
	if(x1 > x + w) x1 = x + w;
	if(y1 > y + h) y1 = y + h;
	if(x1 <= x0 || y1 <= y0)
		return;
	glScissor(x0 - g.ox, y0 - g.oy, x1-x0, y1-y0);
	if(over)
		glEnable(GL_BLEND);
	else
		glDisable(GL_BLEND);
	glBindTexture(GL_TEXTURE_2D, t->tex);
	glTexParameteri(GL_TEXTURE_2D, GL_TEXTURE_MIN_FILTER, GL_LINEAR);
	glTexParameteri(GL_TEXTURE_2D, GL_TEXTURE_MAG_FILTER, GL_LINEAR);
	glUniform1i(g.uscaled, 1);
	glUniform4f(g.usrc, sx, sy, sw, sh);
	glUniform4f(g.udst, x - g.ox, y - g.oy, w, h);
	glDrawArrays(GL_TRIANGLES, 0, 3);
	glUniform1i(g.uscaled, 0);
}

/* ---- effects ---- */

static int
mkfx(void)
{
	GLuint p;

	if(g.fx.made)
		return !g.fx.bad;
	g.fx.made = 1;
	g.fx.prog = p = mklink(fxfrag);
	g.fx.blur = mklink(blurfrag);
	if(p == 0 || g.fx.blur == 0){
		g.fx.bad = 1;
		return 0;
	}
#define U(f, n) g.fx.f = glGetUniformLocation(p, n)
	U(mode, "mode"); U(swap, "swap"); U(src, "src"); U(dst, "dst"); U(box, "box");
	U(rad, "rad"); U(alpha, "alpha"); U(opaque, "opaque"); U(c1, "c1"); U(c2, "c2");
	U(dir, "dir"); U(width, "width"); U(scale, "scale"); U(org, "org");
	glUseProgram(p);
	glUniform1i(glGetUniformLocation(p, "under"), 1);
	p = g.fx.blur;
	U(bstep, "px"); U(bup, "up"); U(bscale, "scale");
#undef U
	glUseProgram(g.prog);
	return 1;
}

/* Whether the calls below work here. */
int
gpu_effects(void)
{
	return g.up && mkfx();
}

/* Begin a shape, clipped to c; 0: there is nothing of it. */
static int
fxbegin(int mode, const Shape *s, const int *c)
{
	if(!mkfx() || c[2] <= c[0] || c[3] <= c[1])
		return 0;
	glScissor(c[0] - g.ox, c[1] - g.oy, c[2]-c[0], c[3]-c[1]);
	glEnable(GL_BLEND);
	glUseProgram(g.fx.prog);
	glUniform1i(g.fx.mode, mode);
	glUniform1i(g.fx.swap, g.to->swap);
	glUniform4f(g.fx.box, s->x0 - g.ox, s->y0 - g.oy, s->x1 - g.ox, s->y1 - g.oy);
	glUniform1f(g.fx.rad, s->rad);
	glUniform1f(g.fx.alpha, s->alpha);
	return 1;
}

static void
fxend(void)
{
	glDrawArrays(GL_TRIANGLES, 0, 3);
	glUseProgram(g.prog);
}

static void
fxcolor(GLint u, uint32_t argb)
{
	glUniform4f(u, (argb>>16 & 0xFF)/255.0f, (argb>>8 & 0xFF)/255.0f, (argb & 0xFF)/255.0f, (argb>>24)/255.0f);
}

static void
fxpic(Tex *t, const double *dst, const double *src)
{
	glBindTexture(GL_TEXTURE_2D, t->tex);
	glTexParameteri(GL_TEXTURE_2D, GL_TEXTURE_MIN_FILTER, GL_LINEAR);
	glTexParameteri(GL_TEXTURE_2D, GL_TEXTURE_MAG_FILTER, GL_LINEAR);
	glUniform4f(g.fx.src, src[0], src[1], src[2], src[3]);
	glUniform4f(g.fx.dst, dst[0] - g.ox, dst[1] - g.oy, dst[2], dst[3]);
}

/* t's part src (x y w h) scaled to dst, where s is. opaque: t's alpha isn't one. */
void
gpu_shaped(Tex *t, const double *dst, const double *src, const Shape *s, int opaque, const int *clip)
{
	int c[4];

	c[0] = dst[0] > clip[0] ? (int)dst[0] : clip[0];
	c[1] = dst[1] > clip[1] ? (int)dst[1] : clip[1];
	c[2] = dst[0]+dst[2] < clip[2] ? (int)(dst[0]+dst[2]+0.999) : clip[2];
	c[3] = dst[1]+dst[3] < clip[3] ? (int)(dst[1]+dst[3]+0.999) : clip[3];
	gpu_shapedall(t, dst, src, s, opaque, c);
}

/* The same, and what of s is beyond dst is as dst's nearest edge. */
void
gpu_shapedall(Tex *t, const double *dst, const double *src, const Shape *s, int opaque, const int *clip)
{
	if(!fxbegin(Fpic, s, clip))
		return;
	fxpic(t, dst, src);
	glUniform1i(g.fx.opaque, opaque);
	fxend();
}

/* The outermost width pixels of s, from colour c1 to c2 along dx dy. */
void
gpu_ring(const Shape *s, double width, uint32_t c1, uint32_t c2, double dx, double dy, const int *clip)
{
	if(!fxbegin(Fring, s, clip))
		return;
	fxcolor(g.fx.c1, c1);
	fxcolor(g.fx.c2, c2);
	glUniform2f(g.fx.dir, dx, dy);
	glUniform1f(g.fx.width, width);
	fxend();
}

/* s's shadow, moved by dx dy, size wide; none where s is. */
void
gpu_shadow(const Shape *s, double size, double dx, double dy, uint32_t color, const int *clip)
{
	Shape m;

	m = *s;
	m.x0 += dx; m.x1 += dx;
	m.y0 += dy; m.y1 += dy;
	if(!fxbegin(Fshadow, &m, clip))
		return;
	fxcolor(g.fx.c1, color);
	glUniform4f(g.fx.dst, s->x0 - g.ox, s->y0 - g.oy, s->x1 - g.ox, s->y1 - g.oy);
	glUniform1f(g.fx.width, size);
	fxend();
}

static void
blurfree(void)
{
	glDeleteTextures(Maxblur+1, g.fx.b->tex);
	glDeleteFramebuffers(Maxblur+1, g.fx.b->fbo);
	memset(g.fx.b, 0, sizeof *g.fx.b);
}

static int
blurlevels(int w, int h)
{
	int i;

	for(i = 0; i < 2; i++)
		if(g.fx.blurs[i].tw == w && g.fx.blurs[i].th == h){
			g.fx.b = &g.fx.blurs[i];
			return 1;
		}
	g.fx.b = &g.fx.blurs[g.fx.b == &g.fx.blurs[0]];	/* not the last used */
	blurfree();
	for(i = 0; i <= Maxblur; i++){
		g.fx.b->w[i] = w = (w+1)/2;
		g.fx.b->h[i] = h = (h+1)/2;
		g.fx.b->tex[i] = mktex();
		glTexParameteri(GL_TEXTURE_2D, GL_TEXTURE_MIN_FILTER, GL_LINEAR);
		glTexParameteri(GL_TEXTURE_2D, GL_TEXTURE_MAG_FILTER, GL_LINEAR);
		glTexStorage2D(GL_TEXTURE_2D, 1, GL_RGBA8, w, h);
		glGenFramebuffers(1, &g.fx.b->fbo[i]);
		glBindFramebuffer(GL_FRAMEBUFFER, g.fx.b->fbo[i]);
		glFramebufferTexture2D(GL_FRAMEBUFFER, GL_COLOR_ATTACHMENT0, GL_TEXTURE_2D, g.fx.b->tex[i], 0);
		if(glCheckFramebufferStatus(GL_FRAMEBUFFER) != GL_FRAMEBUFFER_COMPLETE){
			blurfree();
			return 0;
		}
	}
	g.fx.b->tw = g.to->w;
	g.fx.b->th = g.to->h;
	return 1;
}

static void
blurpass(int from, int to, const int *r)
{
	int k;

	k = to + 1;
	glBindFramebuffer(GL_FRAMEBUFFER, g.fx.b->fbo[to]);
	glViewport(0, 0, g.fx.b->w[to], g.fx.b->h[to]);
	glScissor(r[0]>>k, r[1]>>k, ((r[2]-r[0])>>k) + 1, ((r[3]-r[1])>>k) + 1);
	glBindTexture(GL_TEXTURE_2D, g.fx.b->tex[from]);
	glUniform2f(g.fx.bstep, 1.0f/g.fx.b->w[from], 1.0f/g.fx.b->h[from]);
	glUniform1f(g.fx.bscale, to > from ? 2.0f : 0.5f);
	glUniform1i(g.fx.bup, to < from);
	glDrawArrays(GL_TRIANGLES, 0, 3);
}

/* Whether k is the blur for s in the target in use. */
int
gpu_blurkept(const Blurred *k, const Shape *s, int n)
{
	return k->ok && k->n == (n > Maxblur ? Maxblur : n)
		&& k->box[0] == s->x0 && k->box[1] == s->y0 && k->box[2] == s->x1 && k->box[3] == s->y1
		&& k->ox == g.ox && k->oy == g.oy && k->w == g.to->w && k->h == g.to->h && k->swap == g.to->swap;
}

void
gpu_blurfree(Blurred *k)
{
	if(k->tex){
		glDeleteFramebuffers(1, &k->fbo);
		glDeleteTextures(1, &k->tex);
	}
	k->tex = k->fbo = 0;
	k->ok = k->seen = 0;
}

/* Keep the blur just made of r. */
static void
blurkeep(Blurred *k, const Shape *s, int n, const int *r)
{
	int w, h;

	w = (r[2]+1)/2 - r[0]/2;
	h = (r[3]+1)/2 - r[1]/2;
	if(k->tex == 0 || (k->r[2]+1)/2 - k->r[0]/2 != w || (k->r[3]+1)/2 - k->r[1]/2 != h){
		gpu_blurfree(k);
		k->tex = mktex();
		glTexParameteri(GL_TEXTURE_2D, GL_TEXTURE_MIN_FILTER, GL_LINEAR);
		glTexParameteri(GL_TEXTURE_2D, GL_TEXTURE_MAG_FILTER, GL_LINEAR);
		glTexStorage2D(GL_TEXTURE_2D, 1, GL_RGBA8, w, h);
		glGenFramebuffers(1, &k->fbo);
		glBindFramebuffer(GL_FRAMEBUFFER, k->fbo);
		glFramebufferTexture2D(GL_FRAMEBUFFER, GL_COLOR_ATTACHMENT0, GL_TEXTURE_2D, k->tex, 0);
		if(glCheckFramebufferStatus(GL_FRAMEBUFFER) != GL_FRAMEBUFFER_COMPLETE){
			gpu_blurfree(k);
			return;
		}
	}
	glDisable(GL_SCISSOR_TEST);
	glBindFramebuffer(GL_READ_FRAMEBUFFER, g.fx.b->fbo[0]);
	glBindFramebuffer(GL_DRAW_FRAMEBUFFER, k->fbo);
	glBlitFramebuffer(r[0]/2, r[1]/2, r[0]/2 + w, r[1]/2 + h, 0, 0, w, h, GL_COLOR_BUFFER_BIT, GL_NEAREST);
	glEnable(GL_SCISSOR_TEST);
	memcpy(k->r, r, sizeof k->r);
	k->box[0] = s->x0; k->box[1] = s->y0; k->box[2] = s->x1; k->box[3] = s->y1;
	k->n = n;
	k->ox = g.ox; k->oy = g.oy;
	k->w = g.to->w; k->h = g.to->h;
	k->swap = g.to->swap;	/* its colours are in that order */
	k->ok = 1;
}

/* What is drawn so far, blurred, where s is; with t, only where that, drawn
 * at tx ty, isn't (nearly) clear. n: how much, 1 to Maxblur; the blur takes
 * in gpu_blurreach(n) pixels around s, which must be drawn, unless k is it
 * already (gpu_blurkept). It becomes that the second time in a row: what
 * changes with each frame isn't worth a copy. */
void
gpu_blur(const Shape *s, int n, Tex *t, double tx, double ty, const int *clip, Blurred *k)
{
	int i, m, kept, r[4];
	double dst[4], src[4];

	if(!mkfx())
		return;
	if(n > Maxblur)
		n = Maxblur;
	kept = gpu_blurkept(k, s, n);
	if(kept)
		goto draw;
	m = gpu_blurreach(n);
	/* whole pixels of the coarsest level, so that nothing shimmers */
	r[0] = ((int)s->x0 - g.ox - m) & -(2<<n);
	r[1] = ((int)s->y0 - g.oy - m) & -(2<<n);
	r[2] = ((int)s->x1 - g.ox + m + (2<<n)) & -(2<<n);
	r[3] = ((int)s->y1 - g.oy + m + (2<<n)) & -(2<<n);
	if(r[0] < 0) r[0] = 0;
	if(r[1] < 0) r[1] = 0;
	if(r[2] > g.to->w) r[2] = g.to->w;
	if(r[3] > g.to->h) r[3] = g.to->h;
	if(r[2] <= r[0] || r[3] <= r[1])
		return;
	if(!blurlevels(g.to->w, g.to->h)){
		g.fx.bad = 1;
		glBindFramebuffer(GL_FRAMEBUFFER, g.to->fbo);
		return;
	}
	glDisable(GL_BLEND);
	glDisable(GL_SCISSOR_TEST);	/* blits heed it */
	glBindFramebuffer(GL_READ_FRAMEBUFFER, g.to->fbo);
	glBindFramebuffer(GL_DRAW_FRAMEBUFFER, g.fx.b->fbo[0]);
	glBlitFramebuffer(r[0], r[1], r[2], r[3], r[0]/2, r[1]/2, (r[2]+1)/2, (r[3]+1)/2,
		GL_COLOR_BUFFER_BIT, GL_LINEAR);
	glEnable(GL_SCISSOR_TEST);
	glUseProgram(g.fx.blur);
	for(i = 0; i < n; i++)
		blurpass(i, i+1, r);
	for(i = n; i > 0; i--)
		blurpass(i, i-1, r);
	if(k->seen)
		blurkeep(k, s, n, r);
	k->seen = 1;
	glBindFramebuffer(GL_FRAMEBUFFER, g.to->fbo);
	glViewport(0, 0, g.to->w, g.to->h);
draw:
	glActiveTexture(GL_TEXTURE1);
	glBindTexture(GL_TEXTURE_2D, kept ? k->tex : g.fx.b->tex[0]);
	glActiveTexture(GL_TEXTURE0);
	if(fxbegin(Fblur, s, clip)){
		if(kept){
			i = (k->r[2]+1)/2 - k->r[0]/2;
			m = (k->r[3]+1)/2 - k->r[1]/2;
			glUniform2f(g.fx.scale, 0.5f/i, 0.5f/m);
			glUniform2f(g.fx.org, (float)(k->r[0]/2)/i, (float)(k->r[1]/2)/m);
		}else{
			glUniform2f(g.fx.scale, 0.5f/g.fx.b->w[0], 0.5f/g.fx.b->h[0]);
			glUniform2f(g.fx.org, 0, 0);
		}
		glUniform1i(g.fx.opaque, t != NULL);
		if(t){
			dst[0] = tx; dst[1] = ty; dst[2] = src[2] = t->w; dst[3] = src[3] = t->h;
			src[0] = src[1] = 0;
			fxpic(t, dst, src);
		}
		fxend();
	}
}

int
gpu_blurreach(int n)
{
	return 8<<n;
}

/* t's picture, to draw; t itself goes. */
Tex*
target_tex(Target *t)
{
	Tex *x;

	x = calloc(1, sizeof *x);
	if(x == NULL){
		target_free(t);
		return NULL;
	}
	x->tex = t->tex;
	x->w = t->w;
	x->h = t->h;
	glBindTexture(GL_TEXTURE_2D, x->tex);
	glTexParameteri(GL_TEXTURE_2D, GL_TEXTURE_SWIZZLE_R, GL_BLUE);
	glTexParameteri(GL_TEXTURE_2D, GL_TEXTURE_SWIZZLE_B, GL_RED);
	t->tex = 0;
	target_free(t);
	return x;
}

/* Send it off. With fence, a sync file that says when it is drawn; if
 * there are none it waits here, and gives -1. */
int
gpu_end(int fence)
{
	int fd;

	fd = -1;
	if(g.last != EGL_NO_SYNC_KHR)
		g.rmsync(g.dpy, g.last);
	g.last = g.fences ? g.mksync(g.dpy, EGL_SYNC_NATIVE_FENCE_ANDROID, NULL) : EGL_NO_SYNC_KHR;
	glFlush();
	if(fence && (fd = gpu_fence()) < 0)
		glFinish();
	if(g.resetstatus && g.resetstatus() != GL_NO_ERROR){
		if(!g.lost)
			fprintf(stderr, "p9wm: gpu: reset; going on without it\n");
		g.lost = 1;
	}
	return fd;
}

int
gpu_fence(void)
{
	if(!g.up || g.last == EGL_NO_SYNC_KHR)
		return -1;
	return g.dupfence(g.dpy, g.last);
}

/* A client's buffer as GEM handles of our device, for a framebuffer. */
void*
scan_import(const Dmabuf *d, Dmabuf *h)
{
	struct gbm_import_fd_modifier_data im;
	struct gbm_bo *bo;
	int i;

	memset(&im, 0, sizeof im);
	im.width = d->w;
	im.height = d->h;
	im.format = d->format;
	im.modifier = d->mod;
	im.num_fds = d->n;
	for(i = 0; i < d->n; i++){
		im.fds[i] = d->fd[i];
		im.strides[i] = d->stride[i];
		im.offsets[i] = d->off[i];
	}
	bo = gbm_bo_import(g.gbm, GBM_BO_IMPORT_FD_MODIFIER, &im, GBM_BO_USE_SCANOUT);
	if(bo == NULL)
		return NULL;
	*h = *d;
	for(i = 0; i < d->n; i++)
		h->fd[i] = gbm_bo_get_handle_for_plane(bo, i).u32;
	return bo;
}

void
scan_free(void *bo)
{
	gbm_bo_destroy(bo);
}

/* Read x0 y0 x1 y1 of a target_new into the same place of pix. */
void
gpu_read(Target *t, uint32_t *pix, int stride, int x0, int y0, int x1, int y1)
{
	if(x1 <= x0 || y1 <= y0)
		return;
	glBindFramebuffer(GL_FRAMEBUFFER, t->fbo);
	glPixelStorei(GL_PACK_ROW_LENGTH, stride/4);
	glReadPixels(x0, y0, x1-x0, y1-y0, GL_RGBA, GL_UNSIGNED_BYTE, (char*)pix + (size_t)y0*stride + 4*x0);
	glPixelStorei(GL_PACK_ROW_LENGTH, 0);
}
