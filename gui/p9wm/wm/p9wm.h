/*
 * p9wm internals shared by the C files. Plain C: no plan9port headers, so
 * the backends (Wayland, headless) can include it next to system headers.
 */
#include <stddef.h>
#include <stdint.h>
#include <poll.h>

/* Plan 9 runes for special keys (plan9port <keyboard.h>). */
enum {
	P9_KF = 0xF000,
	P9_Khome = P9_KF|0x0D,
	P9_Kup = P9_KF|0x0E,
	P9_Kpgup = P9_KF|0x0F,
	P9_Kprint = P9_KF|0x10,
	P9_Kleft = P9_KF|0x11,
	P9_Kright = P9_KF|0x12,
	P9_Kdown = 0x80,
	P9_Kpgdown = P9_KF|0x13,
	P9_Kins = P9_KF|0x14,
	P9_Kend = P9_KF|0x18,
	P9_Kalt = P9_KF|0x15,
	P9_Kshift = P9_KF|0x16,
	P9_Kctl = P9_KF|0x17,
	P9_Kaltgr = 0xF867,	/* these two are 9front's */
	P9_Kmod4 = 0xF868,
	/* volume and the like: nobody types them, but wm.bind takes them */
	P9_Kprev = P9_KF|0x20,
	P9_Knext = P9_KF|0x21,
	P9_Kplay = P9_KF|0x22,
	P9_Kvoldn = P9_KF|0x23,
	P9_Kvolup = P9_KF|0x24,
	P9_Kmute = P9_KF|0x25,
	P9_Kbrtdn = P9_KF|0x26,
	P9_Kbrtup = P9_KF|0x27,
	P9_Kmicmute = P9_KF|0x28,
	P9_Kbs = 0x08,
	P9_Kdel = 0x7f,
	P9_Kesc = 0x1b,
};

enum { Mshift = 1, Mctl = 2, Malt = 4, Msuper = 8 };

/* damage.c: the parts of the screen to draw again. All 0 is none. */
typedef struct Box Box;
struct Box {
	int x0, y0, x1, y1;
};
enum { Maxboxes = 4 };
typedef struct Damage Damage;
struct Damage {
	int n;
	Box b[Maxboxes];
};
void damage_add(Damage *d, Box b);
int damage_whole(Damage *d, Box b);

/* xcursor.c: the arrow of $XCURSOR_THEME; NULL: plan9port's. */
const uint32_t *xcursor_arrow(int times, int *w, int *h, int *hx, int *hy);

/*
 * An output backend. One is active; all calls happen on the core thread.
 * The core draws into its own XRGB8888 buffer; present copies the damaged
 * part out.
 */
typedef struct Backend Backend;
typedef struct Scanbuf Scanbuf;
struct Backend {
	const char *name;
	int (*init)(int w, int h, const char *arg);	/* calls core_resize; 0 = ok */
	int (*fd)(void);		/* fd to poll, or -1 */
	int (*timeout)(void);		/* ms until dispatch(0) is wanted, or -1 */
	void (*flush)(void);		/* before poll */
	int (*dispatch)(int revents);	/* < 0: backend died */
	int (*ready)(void);		/* may present now */
	void (*present)(const uint32_t *pix, int stride, int w, int h, const Damage *d);
	void (*setcursor)(const uint32_t *argb, int w, int h, int hotx, int hoty);
	/* optional host clipboard: malloc'd text or NULL (use p9wm's own) */
	char *(*getsnarf)(void);
	void (*putsnarf)(const char *s);
	/* optional: put the pointer there; the core tells itself */
	void (*warp)(int x, int y);
	/* optional: the outputs' places may have changed: core_place them again */
	void (*relayout)(void);
	/* optional: with the GPU up, the backend calls core_paint for its own
	 * buffers, and present's pix has no picture; else the core reads the
	 * GPU's back for present. nogpu: free them, the GPU goes away. */
	void (*nogpu)(void);
	void (*scanfree)(Scanbuf *b);	/* with nogpu: b goes away, held no more */
	/* with scanfree: the modifiers clients' buffers may be shown with */
	int (*scanmods)(uint32_t format, uint64_t *mods, int max);
	void (*inputset)(void);		/* optional: inputs[] changed */
	int (*power)(int on);		/* optional: the monitors' light; < 0: it can't */
};

/* What the policy says of mice and touchpads ("input KIND NAME VALUE"). */
enum { Imouse, Itouchpad, Ninput };
typedef struct Inputset Inputset;
struct Inputset {
	int natural;		/* scrolling moves the page, not the view */
	int tap;		/* a tap is a click */
	double speed;		/* the pointer's: -1 to 1, 0 as it comes */
	double scroll;		/* scrolling's: 1 as it comes */
	double swipe;		/* how far fingers go before it is a swipe */
};
extern Inputset inputs[Ninput];

extern Backend headless_backend;
extern Backend kms_backend;
extern Backend win_backend;
int kms_probe(void);

/* A monitor's place on the screen; the screen is their bounding box. */
typedef struct Output Output;
struct Output {
	char name[32];
	int x, y, w, h;
};
enum { Maxout = 8 };
void hl_outputs(const Output *o, int n);	/* headless.c */

/* gpu.c: drawing on the GPU, on the core's thread. Rectangles are x0 y0 x1 y1. */
typedef struct Tex Tex;
typedef struct Target Target;
typedef struct Dmabuf Dmabuf;
struct Dmabuf {
	int w, h;
	uint32_t format;	/* DRM_FORMAT_* */
	uint64_t mod;
	int n;			/* planes */
	int fd[4];
	uint32_t off[4], stride[4];
};
/* A client's dmabuf that a backend may show as it is. d.n 0: it can't be. */
struct Scanbuf {
	Dmabuf d;		/* its fds are kept open */
	void *bo;		/* the backend's, from here on: scan_import's, */
	uint32_t fb;
	int bad;		/* and that the display refused it */
};
int gpu_init(int drmfd, int soft);	/* -1: the first render node; soft: llvmpipe will do */
int gpu_up(void);
int gpu_lost(void);
void gpu_off(void);
int gpu_formats(int *count, unsigned *maj, unsigned *min);
int tex_upload(Tex **t, const uint32_t *pix, int stride, int w, int h, int x0, int y0, int x1, int y1);
Tex *tex_import(const Dmabuf *b);
void tex_free(Tex *t);
Target *target_new(int w, int h);
Target *target_scanout(int w, int h, const uint64_t *mods, int n, Dmabuf *b);
void target_free(Target *t);
void gpu_begin(Target *t, int ox, int oy);
void gpu_fill(int x0, int y0, int x1, int y1, uint32_t xrgb);
void gpu_draw(Tex *t, int x, int y, int x0, int y0, int x1, int y1, int over);
/* t's part sx sy sw sh (floating) scaled to x y w h, clipped. */
void gpu_drawscaled(Tex *t, int x, int y, int w, int h, double sx, double sy, double sw, double sh,
	int x0, int y0, int x1, int y1, int over);
int gpu_end(int fence);
void gpu_clear(void);
/* Effects. clip is x0 y0 x1 y1, dst and src are x y w h, colours are ARGB. */
typedef struct Shape Shape;
struct Shape {
	double x0, y0, x1, y1;
	double rad;		/* of its corners */
	double alpha;		/* of what is drawn in it */
};
enum { Maxblur = 5 };
int gpu_effects(void);
void gpu_shaped(Tex *t, const double *dst, const double *src, const Shape *s, int opaque, const int *clip);
void gpu_shapedall(Tex *t, const double *dst, const double *src, const Shape *s, int opaque, const int *clip);
void gpu_ring(const Shape *s, double width, uint32_t c1, uint32_t c2, double dx, double dy, const int *clip);
void gpu_shadow(const Shape *s, double size, double dx, double dy, uint32_t color, const int *clip);
/* A blur, kept while what is under it stays as it is. */
typedef struct Blurred Blurred;
struct Blurred {
	unsigned tex, fbo;	/* half as large as r */
	int r[4];		/* what of the target it is */
	double box[4];		/* key: whose, */
	int n, ox, oy, w, h, swap;	/* how much, and in which target */
	int ok;			/* it is as it should be */
	int seen;		/* drawn once since that changed: worth keeping */
	int again, was;		/* the core's: it changed since the last frame; there was one */
};
int gpu_blurkept(const Blurred *k, const Shape *s, int n);
void gpu_blurfree(Blurred *k);
void gpu_blur(const Shape *s, int n, Tex *t, double tx, double ty, const int *clip, Blurred *k);
int gpu_blurreach(int n);
Tex *target_tex(Target *t);
int gpu_fence(void);	/* a new fd: all drawing so far is done; -1: it is */
void *scan_import(const Dmabuf *d, Dmabuf *handles);	/* GEM handles as fds */
void scan_free(void *bo);
void gpu_read(Target *t, uint32_t *pix, int stride, int x0, int y0, int x1, int y1);

/* Called by backends. */
/* Draw this part of the screen, now, into t, whose corner is at ox oy;
 * gives what gpu_end does. */
int core_paint(Target *t, int ox, int oy, const Damage *d, int fence);
/* The buffer that is all there is to see there, or NULL. The backend holds
 * it (more than once, perhaps) from before the commit until it is off the
 * screen; its client doesn't draw in it meanwhile. */
Scanbuf *core_scanout(int x, int y, int w, int h);
void core_hold(Scanbuf *b);
void core_drop(Scanbuf *b);
void core_nogpu(void);		/* turn the GPU off, draw on the CPU from here on */
void core_outputs(const Output *o, int n);	/* the outputs now; n = 0 is ignored */
/* Fill in x and y: side by side in this order, or where the policy put them. */
void core_place(Output *o, int n);
void core_resize(int w, int h);		/* one output, "screen" */
void core_nearest(double *x, double *y);	/* clamp a pointer to the outputs */
void core_damageall(void);
/* mods: held modifiers, as for core_key. */
void core_mouse(int x, int y, int buttons, int mods, unsigned msec);
/* The mouse moved by dx dy (ux uy: without acceleration), which would take the
 * pointer from *x *y to nx ny: sets *x *y. 1: a program has it locked, it
 * stays, and there is no need for core_mouse. */
int core_moved(double *x, double *y, double nx, double ny, double dx, double dy, double ux, double uy, unsigned msec);
/* core_mouse for a backend that only knows where the pointer is, not how far it went. */
void core_mouseabs(int x, int y, int buttons, int mods, unsigned msec);
/* Scrolling, by dx dy: 15 is a notch of a wheel. 0 0: the fingers are off
 * the touchpad. Values are the source's, as wl_pointer has them. */
enum { Swheel, Sfinger, Scontinuous };
void core_scroll(double dx, double dy, int source, int mods, unsigned msec);
/* Fingers on the touchpad begin a swipe, and go on by dx dy. */
void core_swipebegin(void);
void core_swipe(int fingers, double dx, double dy, int mods);
/* rune: what the key types (Ctrl applied); base: the key without Ctrl
 * (for bindings); mods: Mshift|Mctl|Malt|Msuper held. */
void core_key(int rune, int base, int mods);	/* repeats, compose */
/* Every physical key, down and up; code is evdev's, rune -1 for none
 * (modifiers, releases); on a press base names the key, modifiers too, if
 * a rune can (else -1). The first press comes here, not to core_key. */
void core_keycode(int code, int down, int rune, int base, int mods);
/* For a keyboard laid out unlike the keymap: base went down and typed r; up. */
void core_rune(int r, int base, int mods);
void core_runeup(int base);
void core_lid(int closed);
void core_setkeymap(char *xkbtext);	/* malloc'd; the core keeps it */
void core_focusout(void);
void core_quit(void);
void core_snarfed(void);
void core_extsecret(void);
void core_lit(void);		/* the backend turned the monitors on by itself */
int core_locked(void);			/* then no key may end p9wm */

/* core.c, called by loop.c */
int core_init(const char *drawname);
char *core_request(const char *req);	/* malloc'd reply; "!err" on error */
void core_frame(void);			/* composite + present if damaged */
int core_animwait(void);		/* ms until core_frame has something to move, or -1 */
int core_quitting(void);
void core_startlocked(void);

/* draw.c: the devdraw socket server */
int draw_listen(const char *name);
int draw_pollfds(struct pollfd *p, int max);
void draw_tell(void);
void draw_dispatch(struct pollfd *p, int n);

/* ext.c: the socket to p9wl */
int ext_listen(const char *path);
int ext_up(void);
void ext_send(const char *fmt, ...) __attribute__((format(printf, 1, 2)));
void ext_sendtext(const char *msg, const char *text);
void ext_sendfd(int fd, const char *fmt, ...) __attribute__((format(printf, 2, 3)));
int ext_pollfds(struct pollfd *p);	/* fills 2 */
void ext_dispatch(struct pollfd *p);
void ext_unmap(uint32_t *p, size_t len);
int ext_memfd(const void *p, int n);	/* a memfd with p in it, or -1 */
uint32_t *ext_map(int fd, int w, int h, int stride, size_t *len);

/* core.c, for ext.c */
void core_exthello(void);
void core_extgone(void);
void core_extnew(int s);
void core_extover(int s, int x, int y, int w, int h, int kbd, int parent, int under);
void core_exttakes(int s, int n, const int *r);
void core_extuse(int out, int x0, int y0, int x1, int y1);
void core_extbuf(int s, uint32_t *pix, size_t len, int w, int h, int stride);	/* takes pix */
void core_extshm(int b, uint32_t *pix, size_t len, int w, int h, int stride);	/* takes pix */
void core_extshmdamage(int b, int x0, int y0, int x1, int y1);
void core_extdmabuf(int b, const Dmabuf *d);
void core_extfree(int b);
enum { Partn = 9 };	/* a part: buffer x y w h, and of the buffer, in 1/256: x y w h */
void core_exttree(int s, int w, int h, int n, const int *part);	/* n times Partn */
void core_extfull(int s, int on);
void core_extawake(int s, int on);
void core_extlock(int s, int mode, int x0, int y0, int x1, int y1);
void core_extwarp(int s, int x, int y);
void core_extrelative(int on);
void core_extdamage(int s, int x0, int y0, int x1, int y1);
void core_exttitle(int s, const char *title);
void core_extdel(int s);
void core_extcursor(const uint32_t *pix, int w, int h, int hx, int hy);
void core_extsnarf(const char *text);
void core_extask(int s, int id, const char *what);
void core_extdrag(void);
void core_extflush(void);	/* before poll: tell p9wl what changed */

/* loop.c */
extern Backend *backend;
void wm_emit(const char *fmt, ...);	/* event line to Go */
uint32_t wm_msec(void);
void wm_acceptfail(void);		/* accept failed: don't poll for calls a while */
int wm_acceptwait(void);		/* ms left of that; 0: poll for them */
