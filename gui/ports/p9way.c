/*
 * p9way: run a Wayland program in p9wm windows, through the windows' files
 * alone. For programs too tied to Wayland to port.
 *
 *	p9way icecat
 *
 * It starts a p9wl of its own and plays p9wm's side of p9wl's socket
 * (gui/p9wm/wm/ext.c has the messages), with a P9win per window. So a program needs
 * no "p9wm -wl", and its window may be on another machine (p9 import).
 * The first window is the one p9way was started in, others are new.
 * Popups are drawn in their window: they can't leave it.
 * One taller than its window (a long menu) is cut off at the bottom.
 * There is no dmabuf: OpenGL programs draw with Mesa's software renderer.
 *
 * $P9WL is the p9wl to use, else one beside p9way or in $PATH. For a layout
 * other than US set XKB_DEFAULT_LAYOUT to p9wm's. MIT licence.
 */
#define _GNU_SOURCE
#include <errno.h>
#include <fcntl.h>
#include <linux/input-event-codes.h>
#include <poll.h>
#include <signal.h>
#include <stdarg.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mman.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/syscall.h>
#include <sys/un.h>
#include <sys/wait.h>
#include <unistd.h>
#include <xkbcommon/xkbcommon.h>
#include "p9win.h"

#define nelem(a) ((int)(sizeof(a)/sizeof(a)[0]))

enum { Maxmsg = 65536 + 64, Maxsurf = 256 };
enum { One = 120 };	/* the scale 1, as p9wl has it (../p9wm/wm/ext.c); others aren't used here */

typedef struct Surf Surf;
struct Surf {			/* a window, or a popup in one */
	int s;			/* p9wl's number */
	int parent;		/* popup: of whom; 0 for a window */
	int x, y, w, h;		/* popup: place in its parent; window: size */
	int kbd;
	P9win *win;		/* window only */
	int own;		/* the one p9way was started in */
	int dx0, dy0, dx1, dy1;	/* window: to be drawn again */
	int buttons;		/* window: last seen */
	uint32_t *pix;		/* premultiplied ARGB, shared with p9wl */
	int pw, ph, stride;
};

static Surf *surfs[Maxsurf];	/* oldest first: popups bottom to top */
static int nsurf;
static int sock = -1;
static int ownused;
static Surf *cur;		/* the window that has the keyboard */
static int told;		/* and the surface p9wl thinks has it */
static Surf *grab;		/* where a button went down */
static char *lastsnarf;

static void
fatal(const char *fmt, ...)
{
	va_list a;

	fprintf(stderr, "p9way: ");
	va_start(a, fmt);
	vfprintf(stderr, fmt, a);
	va_end(a);
	fprintf(stderr, "\n");
	exit(1);
}

static void
tell(const char *fmt, ...)
{
	static char b[Maxmsg];
	va_list a;
	int n;

	va_start(a, fmt);
	n = vsnprintf(b, sizeof b, fmt, a);
	va_end(a);
	if(n >= (int)sizeof b)
		n = sizeof b - 1;
	while(send(sock, b, n, MSG_NOSIGNAL) < 0)
		if(errno != EINTR)
			return;		/* its end is seen when reading */
}

/* ---- surfaces ---- */

static Surf*
find(int s)
{
	int i;

	for(i = 0; i < nsurf; i++)
		if(surfs[i]->s == s)
			return surfs[i];
	return NULL;
}

static void
dirty(Surf *w, int x0, int y0, int x1, int y1)
{
	if(x1 <= x0 || y1 <= y0)
		return;
	if(w->dx1 <= w->dx0){
		w->dx0 = x0; w->dy0 = y0; w->dx1 = x1; w->dy1 = y1;
		return;
	}
	if(x0 < w->dx0) w->dx0 = x0;
	if(y0 < w->dy0) w->dy0 = y0;
	if(x1 > w->dx1) w->dx1 = x1;
	if(y1 > w->dy1) w->dy1 = y1;
}

/* The window s is in, and s's place there: popups are pushed inside it. */
static Surf*
place(Surf *s, int *x, int *y)
{
	Surf *p, *w;
	int px, py;

	*x = *y = 0;
	if(s->win)
		return s;
	if((p = find(s->parent)) == NULL || (w = place(p, &px, &py)) == NULL)
		return NULL;
	*x = px + s->x;
	*y = py + s->y;
	if(*x + s->w > w->w) *x = w->w - s->w;
	if(*y + s->h > w->h) *y = w->h - s->h;
	if(*x < 0) *x = 0;
	if(*y < 0) *y = 0;
	return w;
}

static void
dirtysurf(Surf *s)
{
	Surf *w;
	int x, y;

	if((w = place(s, &x, &y)) != NULL)
		dirty(w, x, y, x + s->w, y + s->h);
}

static uint32_t
over(uint32_t s, uint32_t d)
{
	uint32_t a, rb, g;

	a = 255 - (s>>24);
	if(a == 0)
		return s;
	rb = (d&0xFF00FF)*a + 0x800080;
	rb = (rb + (rb>>8 & 0xFF00FF))>>8 & 0xFF00FF;
	g = (d>>8&0xFF)*a + 0x80;
	g = (g + (g>>8))>>8;
	return s + (rb | g<<8);
}

/* s's pixels, at x y of the window, where the dirty rectangle is */
static void
paint(Surf *w, Surf *s, int x, int y, uint32_t *d, int stride)
{
	int x0, y0, x1, y1, i, j;
	uint32_t *sp, *dp;

	if(s->pix == NULL)
		return;
	x0 = w->dx0 > x ? w->dx0 : x;
	y0 = w->dy0 > y ? w->dy0 : y;
	x1 = w->dx1 < x + s->pw ? w->dx1 : x + s->pw;
	y1 = w->dy1 < y + s->ph ? w->dy1 : y + s->ph;
	for(j = y0; j < y1; j++){
		if(x1 <= x0)
			break;
		sp = s->pix + (size_t)(j-y)*(s->stride/4) + x0-x;
		dp = d + (size_t)j*(stride/4) + x0;
		if(s == w)
			memcpy(dp, sp, 4*(x1-x0));
		else
			for(i = 0; i < x1-x0; i++)
				dp[i] = over(sp[i], dp[i]);
	}
}

static void
flush(Surf *w)
{
	uint32_t *d;
	int i, x, y, stride;

	if(w->dx1 <= w->dx0 || w->pix == NULL)
		return;
	if(w->dx0 < 0) w->dx0 = 0;
	if(w->dy0 < 0) w->dy0 = 0;
	if(w->dx1 > w->w) w->dx1 = w->w;
	if(w->dy1 > w->h) w->dy1 = w->h;
	if(w->dx1 > w->dx0 && w->dy1 > w->dy0 && (d = p9win_pixels(w->win, w->w, w->h, &stride)) != NULL){
		if(w->pw < w->w || w->ph < w->h)	/* the program is late, or stays small */
			for(y = w->dy0; y < w->dy1; y++)
				memset(d + (size_t)y*(stride/4) + w->dx0, 0, 4*(w->dx1 - w->dx0));
		paint(w, w, 0, 0, d, stride);
		for(i = 0; i < nsurf; i++)
			if(surfs[i]->win == NULL && place(surfs[i], &x, &y) == w)
				paint(w, surfs[i], x, y, d, stride);
		p9win_show(w->win, w->dx0, w->dy0, w->dx1, w->dy1);
	}
	w->dx0 = w->dy0 = w->dx1 = w->dy1 = 0;
}

static void
freepix(Surf *s)
{
	if(s->pix)
		munmap(s->pix, (size_t)s->stride*s->ph);
	s->pix = NULL;
}

static int drags;		/* a program drags something */

/* Who gets the keys: the top popup that wants them, else the window. */
static void
focus(void)
{
	int i, x, y, s;

	s = 0;
	if(cur){
		s = cur->s;
		for(i = 0; i < nsurf; i++)
			if(surfs[i]->win == NULL && surfs[i]->kbd && surfs[i]->pix && place(surfs[i], &x, &y) == cur)
				s = surfs[i]->s;
	}
	if(s == told)
		return;
	told = s;
	tell("focus %d 0", s);
}

static void
setbuf_(Surf *s, uint32_t *pix, int w, int h, int stride)
{
	if(s->win == NULL)
		dirtysurf(s);
	freepix(s);
	s->pix = pix;
	s->pw = w;
	s->ph = h;
	s->stride = stride;
	if(s->win)
		dirty(s, 0, 0, s->w, s->h);
	else{
		s->w = w;
		s->h = h;
		dirtysurf(s);
	}
	focus();
}

static Surf*
newsurf(int s)
{
	Surf *n;

	if(nsurf == Maxsurf || (n = calloc(1, sizeof *n)) == NULL)
		return NULL;
	n->s = s;
	surfs[nsurf++] = n;
	return n;
}

static void
del(Surf *s)
{
	int i;

	if(s->win){
		if(cur == s)
			cur = NULL;
		if(s->own)
			ownused = 0;
		p9win_close(s->win);
	}else
		dirtysurf(s);
	if(grab == s)
		grab = NULL;
	freepix(s);
	for(i = 0; surfs[i] != s; i++)
		;
	memmove(surfs+i, surfs+i+1, (--nsurf - i)*sizeof surfs[0]);
	free(s);
	focus();
}

static void
window(int id, int w, int h)
{
	Surf *s;
	P9win *win;

	win = p9win_open(ownused);
	if(win == NULL || (s = newsurf(id)) == NULL){
		fprintf(stderr, "p9way: no window: %s\n", strerror(errno));
		if(win)
			p9win_close(win);
		tell("close %d", id);
		return;
	}
	s->own = !ownused;
	ownused = 1;
	s->win = win;
	if(w > 0)
		p9win_ask(win, w, h);
	if(p9win_size(win, &s->w, &s->h) < 0)
		s->w = s->h = 1;
	tell("size %d %d %d %d 0", id, s->w, s->h, One);
}

/* ---- from p9wl ---- */

static uint32_t*
map(int fd, int w, int h, int stride)
{
	struct stat st;
	void *p;

	if(fd < 0 || w <= 0 || h <= 0 || stride < 4*w || stride%4 || fstat(fd, &st) < 0 || st.st_size < (off_t)stride*h)
		return NULL;
	p = mmap(NULL, (size_t)stride*h, PROT_READ, MAP_SHARED, fd, 0);
	return p == MAP_FAILED ? NULL : p;
}

static void
cursor(const uint32_t *p, int w, int h, int hx, int hy, int arrow)
{
	int i;

	for(i = 0; i < nsurf; i++)
		if(surfs[i]->win && arrow)
			p9win_arrow(surfs[i]->win);
		else if(surfs[i]->win)
			p9win_cursor(surfs[i]->win, p, w, h, hx, hy);
}

static void
run(char *m, int fd)
{
	int id, a, b, c, d, e, f, g, n;
	uint32_t *p;
	Surf *s;

	n = 0;
	if(sscanf(m, "new %d", &id) == 1)
		window(id, 0, 0);
	else if(sscanf(m, "over %d %d %d %d %d %d %d %d", &id, &a, &b, &c, &d, &e, &f, &g) == 8){
		if(g == 2)		/* what is dragged: not shown */
			return;
		s = find(id);
		if(f == 0){		/* a bar or a launcher: a window here */
			if(s == NULL)
				window(id, c, d);
			return;
		}
		if(s == NULL && (s = newsurf(id)) == NULL || s->win)
			return;
		dirtysurf(s);
		s->x = a;
		s->y = b;
		s->w = c;
		s->h = d;
		s->kbd = e;
		s->parent = f == id ? 0 : f;
		dirtysurf(s);
	}else if(sscanf(m, "buf %d %d %d %d", &id, &a, &b, &c) == 4){
		if((s = find(id)) != NULL && (p = map(fd, a, b, c)) != NULL)
			setbuf_(s, p, a, b, c);
	}else if(sscanf(m, "dmg %d %d %d %d %d", &id, &a, &b, &c, &d) == 5){
		Surf *w;
		int x, y;

		if((s = find(id)) != NULL && (w = place(s, &x, &y)) != NULL)
			dirty(w, x+a, y+b, x+c, y+d);
	}else if(sscanf(m, "title %d %n", &id, &n) == 1 && n > 0){
		if((s = find(id)) != NULL && s->win)
			p9win_title(s->win, m+n);
	}else if(sscanf(m, "full %d %d", &id, &a) == 2){
		if((s = find(id)) != NULL && s->win){
			p9win_full(s->win, a);
			tell("full %d %d", id, a);
		}
	}else if(sscanf(m, "awake %d %d", &id, &a) == 2){
		if((s = find(id)) != NULL && s->win)
			p9win_awake(s->win, a);
	}else if(sscanf(m, "del %d", &id) == 1){
		if((s = find(id)) != NULL)
			del(s);
	}else if(sscanf(m, "cursor %d %d %d %d", &a, &b, &c, &d) == 4){
		if(a == 0)
			cursor(NULL, 0, 0, 0, 0, 0);
		else if((p = map(fd, a, b, 4*a)) != NULL){
			cursor(p, a, b, c, d, 0);
			munmap(p, 4*a*b);
		}
	}else if(strcmp(m, "cursor") == 0)
		cursor(NULL, 0, 0, 0, 0, 1);
	else if(strncmp(m, "snarf ", 6) == 0){
		free(lastsnarf);
		lastsnarf = strdup(m+6);
		p9win_putsnarf(m+6, strlen(m+6));
	}
	else if(strcmp(m, "drag") == 0){	/* it stays in the window */
		if(grab)
			drags = 1;
		else
			tell("drop 0");
	}
	/* use: what bars leave for windows, which is p9wm's business */
}

/* 0 when p9wl is gone */
static int
fromp9wl(void)
{
	static char b[Maxmsg+1];
	struct msghdr m;
	struct iovec v;
	union { struct cmsghdr h; char b[CMSG_SPACE(4*sizeof(int))]; } c;
	struct cmsghdr *h;
	int n, i, nfd, fd[4];

	for(;;){
		memset(&m, 0, sizeof m);
		v.iov_base = b;
		v.iov_len = Maxmsg;
		m.msg_iov = &v;
		m.msg_iovlen = 1;
		m.msg_control = c.b;
		m.msg_controllen = sizeof c.b;
		n = recvmsg(sock, &m, MSG_DONTWAIT|MSG_CMSG_CLOEXEC);
		if(n < 0 && errno == EINTR)
			continue;
		if(n < 0 && errno == EAGAIN)
			return 1;
		if(n <= 0)
			return 0;
		nfd = 0;
		for(h = CMSG_FIRSTHDR(&m); h; h = CMSG_NXTHDR(&m, h))
			if(h->cmsg_level == SOL_SOCKET && h->cmsg_type == SCM_RIGHTS){
				nfd = (h->cmsg_len - CMSG_LEN(0))/sizeof(int);
				memcpy(fd, CMSG_DATA(h), nfd*sizeof(int));
			}
		b[n] = 0;
		run(b, nfd > 0 ? fd[0] : -1);
		for(i = 0; i < nfd; i++)
			close(fd[i]);
	}
}

/* ---- to p9wl ---- */

/* kbd names keys by what they type unshifted: where is that on the keyboard? */
static struct { uint32_t rune; int code; } keys[512];
static int nkeys;
static void snarfin(void);
static struct xkb_keymap *layout;

static void
mkkeys(void)
{
	static const struct { uint32_t rune; int code; } fixed[] = {
		{ P9Khome, KEY_HOME }, { P9Kup, KEY_UP }, { P9Kpgup, KEY_PAGEUP },
		{ P9Kprint, KEY_SYSRQ }, { P9Kleft, KEY_LEFT }, { P9Kright, KEY_RIGHT },
		{ P9Kpgdown, KEY_PAGEDOWN }, { P9Kins, KEY_INSERT }, { P9Kalt, KEY_LEFTALT },
		{ P9Kshift, KEY_LEFTSHIFT }, { P9Kctl, KEY_LEFTCTRL }, { P9Kend, KEY_END },
		{ P9Kaltgr, KEY_RIGHTALT }, { P9Ksuper, KEY_LEFTMETA }, { P9Kdown, KEY_DOWN },
		{ P9Kbs, KEY_BACKSPACE }, { P9Kesc, KEY_ESC }, { P9Kdel, KEY_DELETE },
		{ '\n', KEY_ENTER }, { '\r', KEY_ENTER }, { '\t', KEY_TAB }, { ' ', KEY_SPACE },
	};
	struct xkb_context *x;
	struct xkb_keymap *m;
	struct xkb_rule_names names;
	const xkb_keysym_t *sym;
	xkb_keycode_t k;
	uint32_t r;
	int i;

	for(i = 0; i < nelem(fixed); i++){
		keys[nkeys].rune = fixed[i].rune;
		keys[nkeys++].code = fixed[i].code;
	}
	for(i = 0; i < 12; i++){
		keys[nkeys].rune = P9KF1+i;
		keys[nkeys++].code = i < 10 ? KEY_F1+i : KEY_F11+i-10;
	}
	memset(&names, 0, sizeof names);	/* the default, as p9wl's */
	if((x = xkb_context_new(0)) == NULL || (m = xkb_keymap_new_from_names(x, &names, 0)) == NULL)
		return;
	for(k = xkb_keymap_min_keycode(m); k <= xkb_keymap_max_keycode(m) && nkeys < nelem(keys); k++)
		if(k >= 8 && xkb_keymap_key_get_syms_by_level(m, k, 0, 0, &sym) == 1
		&& (r = xkb_keysym_to_utf32(sym[0])) > ' ' && r != 127){
			keys[nkeys].rune = r;
			keys[nkeys++].code = k-8;
		}
	layout = m;
}

static int
codeof(uint32_t r)
{
	int i;

	for(i = 0; i < nkeys; i++)
		if(keys[i].rune == r)
			return keys[i].code;
	return -1;
}

/* The memory of a keymap goes to p9wl with its message. */
static void
tellkeymap(const char *text)
{
	struct msghdr m;
	struct iovec v;
	union { struct cmsghdr h; char b[CMSG_SPACE(sizeof(int))]; } c;
	int fd, n;

	n = strlen(text)+1;
	if((fd = memfd_create("p9way", MFD_CLOEXEC)) < 0)
		return;
	if(write(fd, text, n) == n){
		memset(&m, 0, sizeof m);
		memset(&c, 0, sizeof c);
		v.iov_base = "keymap";
		v.iov_len = 6;
		m.msg_iov = &v;
		m.msg_iovlen = 1;
		m.msg_control = c.b;
		m.msg_controllen = sizeof c.b;
		c.h.cmsg_level = SOL_SOCKET;
		c.h.cmsg_type = SCM_RIGHTS;
		c.h.cmsg_len = CMSG_LEN(sizeof fd);
		memcpy(CMSG_DATA(&c.h), &fd, sizeof fd);
		while(sendmsg(sock, &m, MSG_NOSIGNAL) < 0 && errno == EINTR)
			;
	}
	close(fd);
}

/*
 * Wayland has only keys, so text that no key of the layout types gets one:
 * those without a meaning take the latest such runes in turn.
 */
static void
typerune(uint32_t r)
{
	static uint32_t extra[16];
	static int next;
	const xkb_keysym_t *sym;
	xkb_keycode_t k;
	char *s, *q, *t, *e;
	size_t max;
	int i, l;

	if(layout == NULL)
		return;
	for(i = 0; i < nelem(extra); i++)
		if(extra[i] == r)
			goto have;
	for(k = xkb_keymap_min_keycode(layout); k <= xkb_keymap_max_keycode(layout); k++)
		for(l = 0; l < 2; l++)
			if(xkb_keymap_key_get_syms_by_level(layout, k, 0, l, &sym) == 1 && xkb_keysym_to_utf32(sym[0]) == r)
				goto have;
	extra[next] = r;
	next = (next+1)%nelem(extra);
	if((s = xkb_keymap_get_as_string(layout, XKB_KEYMAP_FORMAT_TEXT_V1)) == NULL)
		return;
	max = strlen(s) + 64*nelem(extra);
	/* the end of the symbols: the last "};" but one, or more */
	if((q = strstr(s, "xkb_symbols")) == NULL || (q = strstr(q, "\n};")) == NULL || (t = malloc(max)) == NULL){
		free(s);
		return;
	}
	memcpy(t, s, q-s);
	e = t + (q-s);
	i = 0;
	for(k = xkb_keymap_max_keycode(layout); k > 8 && i < nelem(extra) && extra[i]; k--)
		if(xkb_keymap_key_get_name(layout, k) && xkb_keymap_num_layouts_for_key(layout, k) == 0)
			e += sprintf(e, "\n\tkey <%s> { [ U%04X ] };", xkb_keymap_key_get_name(layout, k), extra[i++]);
	strcpy(e, q);
	tellkeymap(t);
	free(t);
	free(s);
have:
	tell("rune %d 0", (int)r);
}

static int keyed;	/* the last key that went down has a code: p9wl makes its text */

static void
key(P9event *e)
{
	int c;

	c = codeof(e->rune);
	if(e->down)
		keyed = c >= 0;
	else if(e->mods == 0)
		keyed = 0;
	if(e->down && (e->rune == P9Kctl || e->rune == P9Ksuper))
		snarfin();	/* it may be to paste: nothing says when snarf changes */
	if(c >= 0)
		tell("key %d %d 0", c, e->down);
}

static void
snarfin(void)
{
	char *s;

	if((s = p9win_getsnarf()) == NULL)
		return;
	if(s[0] == 0 || strlen(s) >= 65536 || lastsnarf && strcmp(s, lastsnarf) == 0){
		free(s);
		return;
	}
	free(lastsnarf);
	lastsnarf = s;
	tell("snarf %s", s);
}

static void
mouse(Surf *w, P9event *e)
{
	Surf *t;
	int i, x, y, tx, ty, down, popups;

	down = e->buttons & ~w->buttons & 7;
	w->buttons = e->buttons;
	if(down)
		snarfin();
	t = grab;
	if(t == NULL || place(t, &tx, &ty) != w){
		t = w;
		tx = ty = 0;
		popups = 0;
		for(i = 0; i < nsurf; i++)
			if(surfs[i]->win == NULL && surfs[i]->pix && place(surfs[i], &x, &y) == w){
				popups = 1;
				if(e->x >= x && e->y >= y && e->x < x+surfs[i]->w && e->y < y+surfs[i]->h){
					t = surfs[i];
					tx = x;
					ty = y;
				}
			}
		if(down && popups && t == w)
			tell("outside");
	}
	grab = e->buttons & 7 ? t : NULL;
	tell("mouse %d %d %d %d %u", t->s, e->x-tx, e->y-ty, e->buttons, e->msec);
	if(drags && grab == NULL){
		drags = 0;
		tell("drop 1");
	}
}

/* w's events; 0 if w was deleted */
static int
events(Surf *w)
{
	P9event e;

	while(p9win_event(w->win, &e))
		switch(e.type){
		case P9mouse:
			mouse(w, &e);
			break;
		case P9resize:
			if(p9win_size(w->win, &w->w, &w->h) == 0){
				tell("size %d %d %d %d 0", w->s, w->w, w->h, One);
				dirty(w, 0, 0, w->w, w->h);
			}
			break;
		case P9key:
			key(&e);
			break;
		case P9text:
			/* typed by no key: composed, or by a program */
			if(!keyed && !e.repeat)
				typerune(e.rune);
			break;
		case P9focus:
			if(e.down){
				cur = w;
				snarfin();
			}else if(cur == w)
				cur = NULL;
			focus();
			break;
		case P9gone:
			tell("close %d", w->s);
			return 0;
		}
	return 1;
}

/* ---- starting ---- */

static char*
p9wl(void)
{
	static char b[4096];
	char *e;
	ssize_t n;

	if((e = getenv("P9WL")) != NULL && *e)
		return e;
	n = readlink("/proc/self/exe", b, sizeof b - 6);
	if(n > 0){
		b[n] = 0;
		strcpy(strrchr(b, '/')+1, "p9wl");
		if(access(b, X_OK) == 0)
			return b;
	}
	return "p9wl";
}

/* Start p9wl and put its display's name in name. */
static void
startp9wl(char *name, int max)
{
	char dir[256], path[300];
	const char *run;
	struct sockaddr_un sa;
	struct pollfd p;
	int l, out[2], i, n, r[8][4];
	pid_t pid;

	run = getenv("XDG_RUNTIME_DIR");
	snprintf(dir, sizeof dir, "%s/p9way.XXXXXX", run && *run ? run : "/tmp");
	if(mkdtemp(dir) == NULL)
		fatal("%s: %s", dir, strerror(errno));
	snprintf(path, sizeof path, "%s/s", dir);
	memset(&sa, 0, sizeof sa);
	sa.sun_family = AF_UNIX;
	if(strlen(path) >= sizeof sa.sun_path)
		fatal("%s: too long a name", path);
	strcpy(sa.sun_path, path);
	l = socket(AF_UNIX, SOCK_SEQPACKET|SOCK_CLOEXEC, 0);
	if(l < 0 || bind(l, (struct sockaddr*)&sa, sizeof sa) < 0 || listen(l, 1) < 0 || pipe2(out, O_CLOEXEC) < 0)
		fatal("%s: %s", path, strerror(errno));
	if((pid = fork()) == 0){
		setpgid(0, 0);	/* it ends with our socket, after the program */
		dup2(out[1], 1);
		execlp(p9wl(), "p9wl", path, NULL);
		fprintf(stderr, "p9way: %s: %s\n", p9wl(), strerror(errno));
		_exit(127);
	}
	close(out[1]);
	for(i = 0; i < 50 && sock < 0; i++){
		p.fd = l;
		p.events = POLLIN;
		if(poll(&p, 1, 100) > 0)
			sock = accept4(l, NULL, NULL, SOCK_CLOEXEC);
		else if(waitpid(pid, NULL, WNOHANG) == pid)
			break;
	}
	close(l);
	unlink(path);
	rmdir(dir);
	if(sock < 0)
		fatal("p9wl doesn't start");
	n = p9win_outputs(r, nelem(r));
	tell("outs %d", n > 0 ? n : 1);
	for(i = 0; i < n; i++)
		tell("out p9-%d %d %d %d %d %d", i+1, r[i][0], r[i][1], r[i][2]-r[i][0], r[i][3]-r[i][1], One);
	if(n <= 0)
		tell("out p9-1 0 0 1024 768 %d", One);
	snarfin();
	for(n = 0; n < max-1; n += i){
		if((i = read(out[0], name+n, max-1-n)) <= 0)
			break;
		if(memchr(name+n, '\n', i)){
			n += i;
			break;
		}
	}
	close(out[0]);
	name[n] = 0;
	name[strcspn(name, "\n")] = 0;
	if(name[0] == 0)
		fatal("p9wl gave no display");
}

int
main(int argc, char **argv)
{
	struct pollfd p[Maxsurf+2];
	Surf *w[Maxsurf];
	char name[128];
	int i, n, child, status, ended, hup;
	pid_t pid;

	if(argc < 2){
		fprintf(stderr, "usage: p9way program [argument ...]\n");
		return 2;
	}
	if(!p9win_here())
		fatal("no window files in %s: start it in a window of p9wm -ns", getenv("WM") ? getenv("WM") : "/wm");
	signal(SIGPIPE, SIG_IGN);
	mkkeys();
	startp9wl(name, sizeof name);
	setenv("WAYLAND_DISPLAY", name, 1);
	setenv("XDG_SESSION_TYPE", "wayland", 1);
	unsetenv("WAYLAND_SOCKET");
	unsetenv("DISPLAY");
	if((pid = fork()) == 0){
		signal(SIGPIPE, SIG_DFL);
		execvp(argv[1], argv+1);
		fprintf(stderr, "p9way: %s: %s\n", argv[1], strerror(errno));
		_exit(127);
	}
	if(pid < 0)
		fatal("fork: %s", strerror(errno));
	child = syscall(SYS_pidfd_open, pid, 0);
	status = ended = hup = 0;
	/* until the program ended and its windows are closed: some fork */
	while(!ended || nsurf > 0){
		p[0].fd = sock;
		p[1].fd = ended ? -1 : child;
		p[0].events = p[1].events = POLLIN;
		n = 0;
		for(i = 0; i < nsurf; i++)
			if(surfs[i]->win){
				w[n] = surfs[i];
				p[2+n].fd = p9win_fd(surfs[i]->win);
				p[2+n].events = POLLIN;
				n++;
			}
		if(poll(p, 2+n, hup && !ended ? 3000 : -1) == 0){
			kill(pid, SIGHUP);	/* told to close, 3 seconds ago */
			hup = 0;
		}
		for(i = 0; i < n; i++)
			if(p[2+i].revents && !events(w[i])){
				w[i]->own = 0;	/* not to be used again */
				del(w[i]);
				for(n = 0; n < nsurf && surfs[n]->win == NULL; n++)
					;
				hup = n == nsurf;	/* no window is left */
				break;		/* the others next time round */
			}
		if(p[0].revents && !fromp9wl())
			break;
		if(p[1].revents && waitpid(pid, &status, WNOHANG) == pid)
			ended = 1;
		for(i = 0; i < nsurf; i++)
			if(surfs[i]->win)
				flush(surfs[i]);
	}
	if(!ended){
		fprintf(stderr, "p9way: p9wl is gone\n");
		kill(pid, SIGHUP);
		waitpid(pid, &status, 0);
	}
	return WIFEXITED(status) ? WEXITSTATUS(status) : 128 + WTERMSIG(status);
}
