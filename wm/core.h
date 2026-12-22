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
	int	keys;		/* wants keys going down and up (see Keydown) */
	Conn	*next;
};

/* core.c, for draw.c */
Memimage *core_attach(Conn*, char *label, char *winsize);
void	core_detach(Conn*);
void	core_flush(Conn*, Rectangle);
void	core_setlabel(Conn*, char*);
void	core_setcursor(Conn*, Cursor*);
void	core_topwin(Conn*);
void	core_resizewin(Conn*, Rectangle);
void	core_resizeimg(Conn*);
char	*core_getsnarf(void);
void	core_putsnarf(char*);

/* draw.c, for core.c */
void	draw_hangup(Conn*);
