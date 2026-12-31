/*
 * Window backend: the screen is a window of another p9wm, by its files on
 * /wm (p9win.c, linked here from ../../ports). That p9wm may be on another
 * machine, so what is slow is done by a thread: showing pictures, cursors,
 * moving the pointer. The core's thread waits for the network only when the
 * window's size changes and for the snarf buffer.
 *
 * p9win.h allows one thread at a time. These two share a P9win, but not what
 * they touch in it: the core's reads events and sizes; pixels are the
 * thread's from post() until it says it is done, and the core's otherwise.
 *
 * Over a network all goes without loss (p9win.c), but squares of the picture
 * that change all the time and look like a photograph: those are JPEGs, until
 * they are still for a moment. Then they are sent once more, without loss.
 */
#define _GNU_SOURCE
#include <errno.h>
#include <linux/input-event-codes.h>
#include <pthread.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/epoll.h>
#include <sys/eventfd.h>
#include <unistd.h>
#include <xkbcommon/xkbcommon.h>
#include "p9wm.h"
#include "p9win.h"

#define nelem(a) ((int)(sizeof(a)/sizeof(a)[0]))

enum { Maxpart = 8, Gap = 24, Maxcur = 64 };	/* Gap: rows that part two changes */
enum {
	Side = 64,		/* of a square */
	Often = 3,		/* so many changes, each... */
	Soon = 150,		/* ...so many ms after the one before was sent: it moves */
	Still = 300,		/* and so many without one: it doesn't */
	Again = 1000,		/* so long after a picture that failed, all is sent */
};

typedef struct Part Part;
struct Part { int x0, y0, x1, y1; };

static P9win *win;
static int ep = -1, efd = -1;
static int width, height;
static uint32_t *old;		/* the pixels p9win_pixels gave last, */
static int oldstride, oldheight;
static int fresh = 1;		/* nothing there has been shown */
static uint32_t again;		/* the last wasn't: when to try, even if nothing changes */

typedef struct Square Square;
struct Square {
	uint32_t when;		/* it changed last, */
	uint8_t n;		/* for the nth time soon after another */
	uint8_t now;		/* it changed in this picture: Cqoi or Cjpeg */
	uint8_t blurred;	/* a JPEG is what is there */
};
enum { Cno, Cqoi, Cjpeg };
static Square *squares;
static int nx, ny;		/* so many */
static int nblurred;
static int quality = 75;	/* $P9WM_JPEG; 0: never */

/* photo.go */
long p9photo(void *pix, int stride, int h, int x0, int y0, int x1, int y1, int quality, void **out);

/* for the thread */
static pthread_mutex_t mu = PTHREAD_MUTEX_INITIALIZER;
static pthread_cond_t work = PTHREAD_COND_INITIALIZER;
static struct {
	Part part[Maxpart];
	int npart;
	int (*sharp)[4];	/* or these, over a network: room for all squares, */
	int nsharp;
	int (*blur)[4];		/* and those as JPEGs */
	int nblur;
	uint32_t done;		/* when it was done with the last */
	int busy;		/* it has the pixels */
	int failed;		/* they weren't shown */
	uint32_t cur[Maxcur*Maxcur];
	int cw, ch, hx, hy, newcur;
	int wx, wy, warp;
} job;

/* The squares' parts, all in one write. */
static int
showfar(void)
{
	char *more, *s;
	void *b;
	size_t n;
	long k;
	int i, r;

	more = NULL;
	n = 0;
	for(i = r = 0; i < job.nblur && r == 0; i++){
		k = p9photo(old, oldstride, oldheight, job.blur[i][0], job.blur[i][1], job.blur[i][2], job.blur[i][3], quality, &b);
		if(k < 0)
			r = -1;
		else{
			if((s = realloc(more, n+k)) == NULL)
				r = -1;
			else{
				more = s;
				memcpy(more+n, b, k);
				n += k;
			}
			free(b);
		}
	}
	if(r == 0)
		r = p9win_showfar(win, (const int(*)[4])job.sharp, job.nsharp, more, n);
	free(more);
	return r;
}

static void*
shower(void *a)
{
	static uint32_t cur[Maxcur*Maxcur];
	Part part[Maxpart];
	int i, n, far, bad, newcur, cw, ch, hx, hy, warp, wx, wy;
	uint64_t one = 1;

	(void)a;
	pthread_mutex_lock(&mu);
	for(;;){
		while(!job.busy && !job.newcur && !job.warp)
			pthread_cond_wait(&work, &mu);
		n = job.busy ? job.npart : 0;
		far = job.busy && job.nsharp + job.nblur > 0;
		memcpy(part, job.part, sizeof part);
		if((newcur = job.newcur) != 0){
			memcpy(cur, job.cur, sizeof cur);
			cw = job.cw; ch = job.ch; hx = job.hx; hy = job.hy;
		}
		warp = job.warp; wx = job.wx; wy = job.wy;
		job.newcur = job.warp = 0;
		pthread_mutex_unlock(&mu);

		if(warp)
			p9win_warp(win, wx, wy);
		if(newcur)
			p9win_cursor(win, cur, cw, ch, hx, hy);
		for(i = bad = 0; i < n; i++)
			if(p9win_show(win, part[i].x0, part[i].y0, part[i].x1, part[i].y1) < 0)
				bad = 1;
		if(far && showfar() < 0)
			bad = 1;
		if((n > 0 || far) && !bad)
			p9win_vsync(win);

		pthread_mutex_lock(&mu);
		if(n > 0 || far){
			job.busy = 0;
			job.npart = job.nsharp = job.nblur = 0;
			job.done = wm_msec();
			job.failed = bad;
			if(write(efd, &one, sizeof one) < 0)
				perror("p9wm: eventfd");
		}
	}
	return NULL;
}

/* ---- keys ---- */

/* kbd names a key by what it types unshifted. The keymap here is
 * $XKB_DEFAULT_LAYOUT's, as kms.c's: with the other side's layout, Wayland
 * programs get real keys. What it can't type goes as a character. */
static struct { uint32_t rune; int code; } keys[512];
static int nkeys;
static struct xkb_keymap *keymap;
static struct xkb_state *xstate;

static struct {
	uint32_t rune;
	int code;		/* -1: it went as a character */
} downkeys[32];
static int ndown;
static uint32_t pending;	/* went down; what it types comes next */
static uint32_t lastbase;
static int mods;

static void
addkey(uint32_t r, int code)
{
	if(nkeys < nelem(keys)){
		keys[nkeys].rune = r;
		keys[nkeys++].code = code;
	}
}

static int
mkkeys(void)
{
	static const struct { uint32_t rune; int code; } fixed[] = {
		{ P9Khome, KEY_HOME }, { P9Kup, KEY_UP }, { P9Kpgup, KEY_PAGEUP },
		{ P9Kprint, KEY_SYSRQ }, { P9Kleft, KEY_LEFT }, { P9Kright, KEY_RIGHT },
		{ P9Kpgdown, KEY_PAGEDOWN }, { P9Kins, KEY_INSERT }, { P9Kalt, KEY_LEFTALT },
		{ P9Kshift, KEY_LEFTSHIFT }, { P9Kctl, KEY_LEFTCTRL }, { P9Kend, KEY_END },
		{ P9Kaltgr, KEY_RIGHTALT }, { P9Ksuper, KEY_LEFTMETA }, { P9Kdown, KEY_DOWN },
		{ P9Kbs, KEY_BACKSPACE }, { P9Kesc, KEY_ESC }, { P9Kdel, KEY_DELETE },
		{ '\n', KEY_ENTER }, { '\t', KEY_TAB }, { ' ', KEY_SPACE },
	};
	struct xkb_context *x;
	struct xkb_rule_names names;
	const xkb_keysym_t *sym;
	xkb_keycode_t k;
	uint32_t r;
	int i;

	for(i = 0; i < nelem(fixed); i++)
		addkey(fixed[i].rune, fixed[i].code);
	for(i = 0; i < 12; i++)
		addkey(P9KF1+i, i < 10 ? KEY_F1+i : KEY_F11+i-10);
	memset(&names, 0, sizeof names);
	if((x = xkb_context_new(0)) == NULL || (keymap = xkb_keymap_new_from_names(x, &names, 0)) == NULL
	|| (xstate = xkb_state_new(keymap)) == NULL)
		return -1;
	for(k = xkb_keymap_min_keycode(keymap); k <= xkb_keymap_max_keycode(keymap); k++)
		if(k >= 8 && k <= 255 && xkb_keymap_key_get_syms_by_level(keymap, k, 0, 0, &sym) == 1
		&& (r = xkb_keysym_to_utf32(sym[0])) > ' ' && r != 127)
			addkey(r, k-8);
	core_setkeymap(xkb_keymap_get_as_string(keymap, XKB_KEYMAP_FORMAT_TEXT_V1));
	return 0;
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

static int
ismod(uint32_t r)
{
	return r == P9Kshift || r == P9Kctl || r == P9Kalt || r == P9Kaltgr || r == P9Ksuper;
}

/* base went down, and typed r; -1: nothing. */
static void
press(uint32_t base, int r)
{
	int code;

	code = codeof(base);
	/* would that key type r here? Those with a fixed place, and what Ctrl makes, do. */
	if(code >= 0 && r > ' ' && r != 127 && r != P9Kdown && (r & ~0xFFF) != 0xF000
	&& xkb_state_key_get_utf32(xstate, code+8) != (uint32_t)r)
		code = -1;
	if(code < 0 && r < 0)
		return;
	if(ndown < nelem(downkeys)){
		downkeys[ndown].rune = base;
		downkeys[ndown++].code = code;
	}
	lastbase = base;
	if(code < 0){
		core_rune(r, base, mods & 15);
		return;
	}
	xkb_state_update_key(xstate, code+8, XKB_KEY_DOWN);
	core_keycode(code, 1, r, base, mods & 15);
}

static void
settle(void)
{
	uint32_t r;

	r = pending;
	pending = 0;
	if(r)
		press(r, -1);
}

static void
release(uint32_t base)
{
	int i, code;

	for(i = 0; i < ndown && downkeys[i].rune != base; i++)
		;
	if(i == ndown)
		return;
	code = downkeys[i].code;
	downkeys[i] = downkeys[--ndown];
	if(code < 0){
		core_runeup(base);
		return;
	}
	xkb_state_update_key(xstate, code+8, XKB_KEY_UP);
	core_keycode(code, 0, -1, -1, 0);
}

static void
key(P9event *e)
{
	settle();
	mods = e->mods;
	if(!e->down)
		release(e->rune);
	else if(ismod(e->rune))
		press(e->rune, -1);
	else
		pending = e->rune;
}

static void
text(P9event *e)
{
	uint32_t base;

	if((base = pending) != 0){
		pending = 0;
		press(base, e->rune);
	}else if(e->repeat && lastbase)
		core_key(e->rune, lastbase, mods & 15);
	else{			/* composed there, or written by a program */
		core_rune(e->rune, e->rune, 0);
		core_runeup(e->rune);
	}
}

/* ---- Backend ---- */

static int
w_init(int w, int h, const char *arg)
{
	struct epoll_event ev;
	pthread_t t;
	char *s;

	if((s = getenv("P9WM_JPEG")) != NULL && *s){
		quality = atoi(s);
		quality = quality < 0 ? 0 : quality > 100 ? 100 : quality;
	}

	(void)w; (void)h; (void)arg;
	if(!p9win_here()){
		fprintf(stderr, "p9wm: no window on /wm: -b win is for a program in a p9wm -ns window (or see p9desk)\n");
		return -1;
	}
	if((win = p9win_open(0)) == NULL || p9win_size(win, &width, &height) < 0){
		fprintf(stderr, "p9wm: the window on /wm: %s\n", strerror(errno));
		return -1;
	}
	if(mkkeys() < 0){
		fprintf(stderr, "p9wm: no xkb keymap\n");
		return -1;
	}
	efd = eventfd(0, EFD_CLOEXEC|EFD_NONBLOCK);
	ep = epoll_create1(EPOLL_CLOEXEC);
	memset(&ev, 0, sizeof ev);
	ev.events = EPOLLIN;
	if(efd < 0 || ep < 0 || epoll_ctl(ep, EPOLL_CTL_ADD, efd, &ev) < 0
	|| epoll_ctl(ep, EPOLL_CTL_ADD, p9win_fd(win), &ev) < 0
	|| pthread_create(&t, NULL, shower, NULL) != 0){
		fprintf(stderr, "p9wm: cannot start the window's thread\n");
		return -1;
	}
	pthread_detach(t);
	p9win_allkeys(win, 1);
	core_resize(width, height);
	return 0;
}

static int w_fd(void) { return ep; }
static void w_flush(void) { }

/* ---- squares ---- */

static int
w_ready(void)
{
	int busy;

	pthread_mutex_lock(&mu);
	busy = job.busy;
	if(job.failed){
		job.failed = 0;
		fresh = 1;
		again = (wm_msec() + Again) | 1;
	}
	pthread_mutex_unlock(&mu);
	return !busy;
}

/* Does it look like a photograph? Then what is beside each other is a little
 * different; in text and windows it is the same, or something else. */
static int
isphoto(int sx, int sy)
{
	const uint32_t *p;
	int x, y, x1, y1, r, g, b, n, soft, hard;

	x1 = (sx+1)*Side < width ? (sx+1)*Side : width;
	y1 = (sy+1)*Side < height ? (sy+1)*Side : height;
	n = soft = hard = 0;
	for(y = sy*Side; y < y1; y += 4){
		p = (const uint32_t*)((char*)old + (size_t)y*oldstride);
		for(x = sx*Side+1; x < x1; x++, n++){
			if(((p[x] ^ p[x-1]) & 0xFFFFFF) == 0)
				continue;
			r = (int)(p[x]>>16&255) - (int)(p[x-1]>>16&255);
			g = (int)(p[x]>>8&255) - (int)(p[x-1]>>8&255);
			b = (int)(p[x]&255) - (int)(p[x-1]&255);
			if(abs(r) < 24 && abs(g) < 24 && abs(b) < 24)
				soft++;
			else
				hard++;
		}
	}
	return n > 0 && (4*soft > n || 2*hard > n);
}

/* The squares that are to go as kind, joined to rectangles. */
static int
join(int kind, int (*r)[4])
{
	Square *s;
	int x, y, a, b, n;

	n = 0;
	for(y = 0; y < ny; y++)
		for(x = 0; x < nx; x = b){
			b = x+1;
			if(squares[y*nx+x].now != kind)
				continue;
			while(b < nx && squares[y*nx+b].now == kind)
				b++;
			for(a = y; a < ny; a++){
				for(s = &squares[a*nx+x]; s < &squares[a*nx+b] && s->now == kind; s++)
					;
				if(s < &squares[a*nx+b])
					break;
				for(s = &squares[a*nx+x]; s < &squares[a*nx+b]; s++){
					s->now = Cno;
					nblurred += (kind == Cjpeg) - s->blurred;
					s->blurred = kind == Cjpeg;
				}
			}
			r[n][0] = x*Side;
			r[n][1] = y*Side;
			r[n][2] = b*Side < width ? b*Side : width;
			r[n][3] = a*Side < height ? a*Side : height;
			n++;
		}
	return n;
}

/* A picture has changed: are there squares for a JPEG, or that were one? If
 * not, all goes by its parts. */
static int
moving(void)
{
	Square *s;
	uint32_t t, last;
	int i, any;

	t = wm_msec();
	any = 0;
	for(i = 0; i < nx*ny; i++){
		s = &squares[i];
		if(!s->now)
			continue;
		last = s->when;
		if((int32_t)(job.done - last) > 0)
			last = job.done;
		if(t - last >= Soon)
			s->n = 0;
		if(s->n < Often)
			s->n++;
		s->when = t;
		if(s->n >= Often && isphoto(i%nx, i/nx))
			s->now = Cjpeg;
		if(s->now == Cjpeg || s->blurred)
			any = 1;
	}
	return any;
}

static void
clearsquares(void)
{
	if(squares)
		memset(squares, 0, nx*ny*sizeof squares[0]);
	nblurred = 0;
}

/* As many as the window needs; for the thread too, which isn't at work now. */
static int
mksquares(void)
{
	int x, y;

	x = (width+Side-1)/Side;
	y = (height+Side-1)/Side;
	if(squares && x == nx && y == ny)
		return 0;
	free(squares);
	free(job.sharp);
	free(job.blur);
	nblurred = 0;
	nx = x;
	ny = y;
	squares = calloc(nx*ny, sizeof squares[0]);
	job.sharp = calloc(nx*ny, sizeof job.sharp[0]);
	job.blur = calloc(nx*ny, sizeof job.blur[0]);
	if(squares && job.sharp && job.blur)
		return 0;
	free(squares);
	squares = NULL;
	return -1;
}

static void
post(void)
{
	pthread_mutex_lock(&mu);
	job.busy = 1;
	job.failed = 0;
	again = 0;
	pthread_cond_signal(&work);
	pthread_mutex_unlock(&mu);
}

/* ms until a blurred square has been still for long enough; -1: there is none.
 * sharpen: mark those. */
static int
still(int sharpen)
{
	Square *s;
	uint32_t t;
	int i, d, least;

	least = -1;
	t = wm_msec();
	for(i = 0; i < nx*ny; i++){
		s = &squares[i];
		if(!s->blurred)
			continue;
		d = Still - (int)(t - s->when);
		if(d <= 0){
			d = 0;
			if(sharpen)
				s->now = Cqoi;
		}
		if(least < 0 || d < least)
			least = d;
	}
	return least;
}

static int
w_timeout(void)
{
	int d;

	if(!w_ready())
		return -1;	/* done, the thread wakes us */
	if(again)
		return (d = (int)(again - wm_msec())) > 0 ? d : 0;
	return nblurred > 0 && !fresh ? still(0) : -1;
}

static int
w_dispatch(int revents)
{
	P9event e;
	uint64_t v;
	int w, h, resized;

	if(nblurred > 0 && !fresh && w_ready() && still(1) == 0){
		job.nsharp = join(Cqoi, job.sharp);
		post();
	}
	if(again && (int)(wm_msec() - again) >= 0){
		again = 0;
		core_damageall();
	}
	if((revents & POLLIN) == 0)
		return 0;
	while(read(efd, &v, sizeof v) > 0)
		;
	resized = 0;
	while(p9win_event(win, &e))
		switch(e.type){
		case P9mouse:
			core_mouseabs(e.x, e.y, e.buttons, mods & 15, wm_msec());
			break;
		case P9resize:
			resized = 1;
			break;
		case P9key:
			key(&e);
			break;
		case P9text:
			text(&e);
			break;
		case P9focus:
			if(!e.down){
				pending = 0;
				while(ndown > 0)
					release(downkeys[0].rune);
				mods = 0;
				core_focusout();
			}
			break;
		case P9gone:
			return -1;
		}
	if(resized && p9win_size(win, &w, &h) == 0){
		width = w;
		height = h;
		fresh = 1;	/* it is blank, even at the same size */
		core_resize(w, h);
		core_damageall();
	}
	return 0;
}

/* Copy what changed, and find where that is: the network is slower than
 * looking at every pixel. */
static void
w_present(const uint32_t *pix, int stride, int w, int h, const Damage *d)
{
	static Damage all;
	Part part[Maxpart], *p;
	Box r;
	uint32_t *to;
	const uint32_t *from;
	int i, st, n, y, a, b, c, e, last, far;
	Square *sq;

	if((to = p9win_pixels(win, w, h, &st)) == NULL)
		return;
	oldstride = st;
	oldheight = h;
	far = quality > 0 && p9win_far(win) && w == width && h == height && mksquares() == 0;
	if(to != old)
		fresh = 1;
	old = to;
	if(fresh){
		clearsquares();
		all.n = 1;
		all.b[0] = (Box){ 0, 0, w, h };
		d = &all;
	}
	n = 0;
	for(i = 0; i < d->n; i++){
		r = d->b[i];
		last = r.y0 - Gap - 2;	/* a box begins a part */
		for(y = r.y0; y < r.y1; y++){
			from = (const uint32_t*)((const char*)pix + (size_t)y*stride);
			to = (uint32_t*)((char*)old + (size_t)y*st);
			a = r.x0;
			b = r.x1;
			if(!fresh){
				if(memcmp(from+a, to+a, 4*(b-a)) == 0)
					continue;
				while(from[a] == to[a])
					a++;
				while(from[b-1] == to[b-1])
					b--;
			}
			if(far && !fresh)
				for(c = a; c < b; c = e){
					e = (c/Side+1)*Side < b ? (c/Side+1)*Side : b;
					sq = &squares[y/Side*nx + c/Side];
					if(!sq->now && memcmp(from+c, to+c, 4*(e-c)) != 0)
						sq->now = Cqoi;
				}
			memcpy(to+a, from+a, 4*(b-a));
			if(n == 0 || y - last > Gap && n < Maxpart){
				p = &part[n++];
				p->x0 = a;
				p->x1 = b;
				p->y0 = y;
				p->y1 = y+1;
			}
			p = &part[n-1];
			if(a < p->x0) p->x0 = a;
			if(b > p->x1) p->x1 = b;
			if(y < p->y0) p->y0 = y;
			if(y >= p->y1) p->y1 = y+1;
			last = y;
		}
	}
	if(n == 0){
		fresh = 0;
		return;
	}
	if(far && !fresh && moving()){
		job.nblur = join(Cjpeg, job.blur);
		job.nsharp = join(Cqoi, job.sharp);
	}else{
		memcpy(job.part, part, sizeof part);
		job.npart = n;
		if(far)
			for(i = 0; i < nx*ny; i++)
				squares[i].now = Cno;
	}
	fresh = 0;
	post();
}

static void
w_setcursor(const uint32_t *argb, int w, int h, int hx, int hy)
{
	int y;

	pthread_mutex_lock(&mu);
	job.cw = w < Maxcur ? w : Maxcur;
	job.ch = h < Maxcur ? h : Maxcur;
	for(y = 0; y < job.ch; y++)
		memcpy(job.cur + y*job.cw, argb + y*w, 4*job.cw);
	job.hx = hx;
	job.hy = hy;
	job.newcur = 1;
	pthread_cond_signal(&work);
	pthread_mutex_unlock(&mu);
}

static void
w_warp(int x, int y)
{
	pthread_mutex_lock(&mu);
	job.wx = x;
	job.wy = y;
	job.warp = 1;
	pthread_cond_signal(&work);
	pthread_mutex_unlock(&mu);
}

/* NULL without the focus there: then p9wm's own. */
static char *w_getsnarf(void) { return p9win_getsnarf(); }
static void w_putsnarf(const char *s) { p9win_putsnarf(s, strlen(s)); }

Backend win_backend = {
	"win",
	w_init,
	w_fd,
	w_timeout,
	w_flush,
	w_dispatch,
	w_ready,
	w_present,
	w_setcursor,
	w_getsnarf,
	w_putsnarf,
	w_warp,
};
