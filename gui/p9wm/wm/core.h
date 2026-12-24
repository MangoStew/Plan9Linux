/*
 * Internals shared by core.c and draw.c, with plan9port types.
 * Include after the system headers.
 */
#include <u.h>
#include <libc.h>
#include <draw.h>
#include <memdraw.h>
#include <memlayer.h>
#include <keyboard.h>
#include <mouse.h>
#include <cursor.h>
#include <drawfcall.h>
#include "p9p-devdraw.h"

typedef struct Conn Conn;
typedef struct Win Win;

/* A devdraw client connection. Client must stay first: Client* == Conn*. */
struct Conn {
	Client	c;
	int	fd;
	Win	*win;		/* window it draws in, nil before Tinit */
	uchar	*buf;		/* partial message */
	int	nbuf, len;
	uchar	*obuf;		/* replies not yet written */
	int	nobuf, olen;
	Cursor	cursor;
	int	hascursor;	/* else the arrow */
	int	hungup;
	int	keys;		/* files.go's session number: it wants keys going
				 * down and up too (see Keydown); 0: a program's */
	u32int	*shm;		/* pixels it shares (/wm/shm); nil: none */
	ulong	shmlen;
	int	shmw, shmh, shmstride;
	int	awake;		/* its picture is watched: no idling while it shows */
	int	alpha;		/* its pictures say what shows through (style.alpha); a panel's always do */
	uint	shmseq;		/* shows so far */
	int	shmwait;	/* the last isn't on the screen yet */
	struct Tex *tex;	/* with the GPU: screenimage's copy there, */
	Rectangle stale;	/* and what of it is out of date */
	struct Buf *dma[4];	/* its GPU buffers (/wm/shm's dmabuf) */
	struct Buf *dcur;	/* the one it shows, instead of screenimage */
	struct Buf *dold;	/* that one, if its slot has another by now: it stays until the next show */
	Conn	*next;
};

/* core.c, for draw.c */
Memimage *core_attach(Conn*, char *label, char *winsize);
void	core_detach(Conn*);
void	core_flush(Conn*, Rectangle);
void	core_setlabel(Conn*, char*);
void	core_setcursor(Conn*, Cursor*);
void	core_topwin(Conn*);
char	*core_warp(Win*, Point);	/* nil: done */
void	core_resizewin(Conn*, Rectangle);
void	core_resizeimg(Conn*);
char	*core_getsnarf(void);
void	core_putsnarf(char*);

/* draw.c, for core.c */
void	draw_hangup(Conn*);
