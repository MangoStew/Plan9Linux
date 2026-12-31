/*
 * p9win: a p9wm window for a C program, through the window's files alone
 * (/wm; doc/PORTING.org says what each file does). Copy p9win.[ch] into the
 * program; they need only libc and pthreads. MIT licence.
 *
 *	P9win *w = p9win_open(0);
 *	for(;;){
 *		poll p9win_fd(w); while(p9win_event(w, &e)) ...
 *		pix = p9win_pixels(w, width, height, &stride);	draw;
 *		p9win_show(w, 0, 0, width, height);
 *	}
 *
 * Functions that can fail return -1 or NULL, and errno says why. Use a
 * window from one thread at a time; but one may have what is about pictures
 * (p9win_pixels to p9win_vsync), or p9win_cursor and p9win_warp, while another
 * has events and the rest, unless it is paced.
 */
#ifndef P9WIN_H
#define P9WIN_H
#include <stddef.h>
#include <stdint.h>

typedef struct P9win P9win;
typedef struct P9event P9event;

enum {	/* P9event.type */
	P9mouse = 1,	/* x y buttons msec: moved, or a button changed */
	P9resize,	/* the window has a new size: p9win_size, draw again */
	P9key,		/* rune, the key as it types unshifted, went down or up */
	P9text,		/* rune was typed; after its P9key, if it has one */
	P9focus,	/* down: 1 the keyboard is ours, 0 it isn't */
	P9gone,		/* the window was deleted: end */
	P9scale,	/* scale: how large things are to be; first, or changed */
	P9frame,	/* after p9win_pace: what was shown is on the screen */
	P9lost		/* after p9win_pace: a show failed, or there are no more P9frames */
};

enum {	/* buttons */
	P9left = 1, P9middle = 2, P9right = 4, P9up = 8, P9down = 16	/* the wheel */
};

enum {	/* mods */
	P9shift = 1, P9ctrl = 2, P9alt = 4, P9super = 8, P9altgr = 16
};

enum {	/* keys that type no character, as Plan 9 numbers them */
	P9KF1 = 0xF001,		/* to F12, 0xF00C */
	P9Khome = 0xF00D, P9Kup, P9Kpgup, P9Kprint, P9Kleft, P9Kright, P9Kpgdown, P9Kins,
	P9Kalt, P9Kshift, P9Kctl, P9Kend,
	P9Kaltgr = 0xF867, P9Ksuper,
	P9Kdown = 0x80, P9Kbs = 8, P9Kesc = 27, P9Kdel = 127
};

struct P9event {
	int type;
	int x, y, buttons;
	uint32_t msec;
	uint32_t rune;
	int down;
	int mods;	/* held now */
	int repeat;	/* P9text: the key is being held */
	double scale;	/* P9scale: what p9win_scale would say */
};

int	p9win_here(void);	/* 1 if this program is in a p9wm window */
int	p9win_new(void);	/* 1 if p9win_open(1) can make one, also where there is none to be in */
P9win*	p9win_open(int another);	/* 0: the window we are in; 1: a new one */
/* p9win_open(1) in a thread of its own: sized(arg, w, h) is called as soon as
 * the size is known, or not at all. If it isn't that any more once the window is
 * open, a P9resize comes. */
P9win*	p9win_opensized(void (*sized)(void*, int, int), void *arg);
void	p9win_close(P9win*);
int	p9win_fd(P9win*);	/* readable when there are events */
int	p9win_event(P9win*, P9event*);	/* 1, or 0: none now */

int	p9win_size(P9win*, int *w, int *h);
/* How large to draw, 1 for normal: the scale of the monitor the window is on;
 * NULL: of the first one. Sizes are pixels whatever it is. */
double	p9win_scale(P9win*);
void	p9win_ask(P9win*, int w, int h);	/* a size we'd like; a P9resize if we get it */
/* Pixels, x8r8g8b8, to draw in. The same ones until w or h changes. */
uint32_t*	p9win_pixels(P9win*, int w, int h, int *stride);
/* Show a part. When it returns the pixels may be drawn in again. */
int	p9win_show(P9win*, int x0, int y0, int x1, int y1);
/*
 * Over a network: n parts at once, x0 y0 x1 y1 each, and then more pictures as
 * the file window takes them, which the program made itself (JPEGs, say).
 * p9win_far says whether that is of use: 0 if p9wm has our memory.
 */
int	p9win_far(P9win*);
int	p9win_showfar(P9win*, const int (*part)[4], int n, const void *more, size_t nmore);
/*
 * Pictures in GPU memory, which p9wm shows without a copy if it draws on a
 * GPU of this machine; else -1, and p9win_pixels is the way. slot: 0 to 3;
 * n planes; the descriptors may be closed after. p9gl.c uses these.
 */
int	p9win_dmabuf(P9win*, int slot, int w, int h, uint32_t format, uint64_t modifier,
		int n, const int *fd, const int *off, const int *stride);
int	p9win_showbuf(P9win*, int slot);
/* Wait until what was shown is on the screen: at most 0.1 s. */
int	p9win_vsync(P9win*);
/* Don't wait: from now on a P9frame says it, for the last thing shown. For a window that is hidden it
 * comes when the window shows. -1: not here, so use p9win_vsync. */
int	p9win_pace(P9win*);

void	p9win_title(P9win*, const char*);
void	p9win_full(P9win*, int on);
/* The pixels are a8r8g8b8, premultiplied, and show what is behind, if the policy
 * allows it and a GPU draws. Say so before the first p9win_show. */
void	p9win_alpha(P9win*, int on);
void	p9win_awake(P9win*, int on);	/* a film is on: the screen isn't to lock */
/* Have the keys that are the window manager's too, for a desktop in a window;
 * super-escape is the user's way to turn that off and on. */
void	p9win_allkeys(P9win*, int on);
void	p9win_hide(P9win*, int on);
void	p9win_raise(P9win*);	/* and give it the keyboard */
void	p9win_warp(P9win*, int x, int y);
void	p9win_arrow(P9win*);	/* the usual cursor */
/* A cursor of premultiplied ARGB, made 16 by 16 in black and white; NULL: none. */
void	p9win_cursor(P9win*, const uint32_t *argb, int w, int h, int hotx, int hoty);
void	p9win_setcursor(P9win*, const uint8_t *c);	/* one as /wm/cursor has it: 72 bytes */

int	p9win_outputs(int (*r)[4], int max);	/* monitors: x0 y0 x1 y1 */
char*	p9win_getsnarf(void);	/* the clipboard; free it */
int	p9win_putsnarf(const char*, long n);
int	p9win_utf8(uint32_t rune, char *buf);	/* bytes put in buf[5], with a 0 after */
#endif
