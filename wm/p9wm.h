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
	P9_Kbs = 0x08,
	P9_Kdel = 0x7f,
	P9_Kesc = 0x1b,
};

enum { Mshift = 1, Mctl = 2, Malt = 4, Msuper = 8 };

/*
 * An output backend. One is active; all calls happen on the core thread.
 * The core draws into its own XRGB8888 buffer; present copies the damaged
 * part out.
 */
typedef struct Backend Backend;
struct Backend {
	const char *name;
	int (*init)(int w, int h, const char *arg);	/* calls core_resize; 0 = ok */
	int (*fd)(void);		/* fd to poll, or -1 */
	int (*timeout)(void);		/* ms until dispatch(0) is wanted, or -1 */
	void (*flush)(void);		/* before poll */
	int (*dispatch)(int revents);	/* < 0: backend died */
	int (*ready)(void);		/* may present now */
	void (*present)(const uint32_t *pix, int stride, int w, int h,
		int x0, int y0, int x1, int y1);
	void (*setcursor)(const uint32_t *argb, int w, int h, int hotx, int hoty);
	/* optional host clipboard: malloc'd text or NULL (use p9wm's own) */
	char *(*getsnarf)(void);
	void (*putsnarf)(const char *s);
};

extern Backend headless_backend;
extern Backend nested_backend __attribute__((weak));
extern Backend kms_backend;
int kms_probe(void);

/* A monitor's place on the screen; the screen is their bounding box. */
typedef struct Output Output;
struct Output {
	char name[32];
	int x, y, w, h;
};
enum { Maxout = 8 };

/* Called by backends. */
void core_outputs(const Output *o, int n);	/* the outputs now; n = 0 is ignored */
void core_resize(int w, int h);		/* one output, "screen" */
void core_nearest(double *x, double *y);	/* clamp a pointer to the outputs */
void core_damageall(void);
/* mods: held modifiers, as for core_key; they matter for presses only. */
void core_mouse(int x, int y, int buttons, int mods, unsigned msec);
/* rune: what the key types (Ctrl applied); base: the key without Ctrl
 * (for bindings); mods: Mshift|Mctl|Malt|Msuper held. */
void core_key(int rune, int base, int mods);	/* repeats, compose */
/* Every physical key, down and up; code is evdev's, rune -1 for none
 * (modifiers, releases); on a press base names the key, modifiers too, if
 * a rune can (else -1). The first press comes here, not to core_key. */
void core_keycode(int code, int down, int rune, int base, int mods);
void core_setkeymap(char *xkbtext);	/* malloc'd; the core keeps it */
void core_focusout(void);
void core_quit(void);

/* core.c, called by loop.c */
int core_init(const char *drawname);
char *core_request(const char *req);	/* malloc'd reply; "!err" on error */
void core_frame(void);			/* composite + present if damaged */
int core_quitting(void);

/* draw.c: the devdraw socket server */
int draw_listen(const char *name);
int draw_pollfds(struct pollfd *p, int max);
void draw_dispatch(struct pollfd *p, int n);

/* ext.c: the socket to p9wl */
int ext_listen(const char *path);
int ext_up(void);
void ext_send(const char *fmt, ...) __attribute__((format(printf, 1, 2)));
void ext_sendtext(const char *msg, const char *text);
int ext_pollfds(struct pollfd *p);	/* fills 2 */
void ext_dispatch(struct pollfd *p);
void ext_unmap(uint32_t *p, size_t len);

/* core.c, for ext.c */
void core_exthello(void);
void core_extgone(void);
void core_extnew(int s);
void core_extover(int s, int x, int y, int w, int h, int kbd, int parent);
void core_extbuf(int s, uint32_t *pix, size_t len, int w, int h, int stride);	/* takes pix */
void core_extdamage(int s, int x0, int y0, int x1, int y1);
void core_exttitle(int s, const char *title);
void core_extdel(int s);
void core_extcursor(const uint32_t *pix, int w, int h, int hx, int hy);
void core_extsnarf(const char *text);
void core_extflush(void);	/* before poll: tell p9wl what changed */

/* loop.c */
extern Backend *backend;
void wm_emit(const char *fmt, ...);	/* event line to Go */
uint32_t wm_msec(void);
