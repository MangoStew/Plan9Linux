/*
 * p9wl: Wayland clients in p9wm. A Wayland server without a display: each
 * toplevel is a p9wm window, layer-shell surfaces and popups are overlays,
 * and p9wm sends the input. The messages are described in gui/p9wm/wm/ext.c.
 *
 *	p9wl SOCKET	connect to p9wm there; prints the display name
 *			(WAYLAND_DISPLAY) on stdout, exits when p9wm does
 *
 * A client's wl_shm buffer is copied at the commit and released at once;
 * the surface and its subsurfaces are composed into a memfd that p9wm maps.
 * If p9wm draws on the GPU, clients may give dmabufs too: a surface tree
 * with one in it isn't composed here, p9wm gets its parts ("Trees") and
 * reads the dmabufs where they are. Done by hand rather than with wlroots:
 * no display, no GPU of our own, and p9wm decides everything about windows.
 * MIT licence, as the rest.
 *
 * With explicit sync a commit waits here until its picture is drawn, so
 * p9wm never waits; the client's release points get p9wm's own fence.
 *
 * Scales: p9wm's numbers are pixels. Programs' are smaller by their
 * monitor's scale (Surf.w, geom, cw, ox and so on), and are made pixels, by
 * px(), only where they go to p9wm. A program that draws at the scale it is
 * told has its pixels shown as they are; others' are enlarged.
 *
 * What taskbars, pagers and the like ask for is in desktop.c.
 *
 * Not here yet: synchronized subsurfaces (their commits show at once).
 */
#define _GNU_SOURCE
#include <errno.h>
#include <fcntl.h>
#include <pixman.h>
#include <poll.h>
#include <signal.h>
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <math.h>
#include <sys/eventfd.h>
#include <sys/file.h>
#include <sys/wait.h>
#include <sys/mman.h>
#include <sys/random.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/sysmacros.h>
#include <sys/un.h>
#include <time.h>
#include <unistd.h>
#include <wayland-server.h>
#include <xkbcommon/xkbcommon.h>
#include <linux/input-event-codes.h>
#include "xdg-shell.h"
#include "layer-shell.h"
#include "xdg-decoration.h"
#include "xdg-activation.h"
#include "linux-dmabuf.h"
#include "viewporter.h"
#include "xdg-output.h"
#include "idle-inhibit.h"
#include "fractional-scale.h"
#include "primary-selection.h"
#include "pointer-constraints.h"
#include "relative-pointer.h"
#ifdef SYNCOBJ
#include "syncobj.h"
#endif
#include <xf86drm.h>
#include "p9wl.h"

#define nelem(a) ((int)(sizeof(a)/sizeof(a)[0]))
#define NEW(p) ((p) = xcalloc(sizeof *(p)))

enum { Maxmsg = 65536 + 64, Maxsel = 65535 };
enum { Maxmime = 256 };	/* that a source offers; the rest is lost */
enum { One = 120 };	/* a scale of 1, as wp_fractional_scale counts */
enum { None, Sub, Toplevel, Popup, Layer, Cursorrole, Icon };

/* A client's drm_syncobj, and a point on it to signal. */
typedef struct Timeline Timeline;
struct Timeline {
	uint32_t handle;
	int refs;
};
typedef struct Point Point;
struct Point {
	Timeline *t;
	uint64_t n;
};

/* What part of the buffer to show, and how big: unset if negative. Once
 * committed, the part is in the buffer's pixels. */
typedef struct View View;
struct View {
	double x, y, w, h;
	int dw, dh;
};

/* A commit: made at once, or when its picture is drawn. */
typedef struct Dbuf Dbuf;
typedef struct Commit Commit;
struct Commit {
	struct wl_list link;		/* Surf.waiting */
	int attached;
	Dbuf *db;
	struct wl_resource *shm;	/* only at once: never waiting */
	Box dmg, bdmg;			/* the surface's, the buffer's */
	View view;
	int bs;				/* buffer scale */
	int inset;			/* in is new; NULL: all of the surface */
	pixman_region32_t *in;
	struct wl_list frames;
	Point rel;
	int evfd;			/* -1: ready */
	struct wl_event_source *ev;
	struct Surf *s;
};

/* A client's dmabuf. It lives while the client, a surface or p9wm has it. */
struct Dbuf {
	int id;
	struct wl_list link;		/* dbufs */
	struct wl_resource *res;	/* wl_buffer; NULL: destroyed */
	int w, h, n, fd[4];
	uint32_t format, off[4], stride[4];
	uint64_t mod;
	int sent;		/* p9wm knows it, and has the fds */
	int attached;		/* surfaces showing it */
	int uses;		/* times it is in trees */
	int held;		/* times p9wm took it, and hasn't said rel yet */
	int owed;		/* the client waits for a release, */
	Point *rel;		/* or for these points */
	int nrel;
	int fence;		/* p9wm's reading ends with it; -1 */
};

typedef struct Part Part;
struct Part {
	int id, v[8];			/* x y w h, of the buffer in 1/256 x y w h */
	Dbuf *d;			/* or NULL: shared memory */
};
enum { Maxpart = 256 };

typedef struct Surf Surf;
struct Surf {
	int id;
	struct wl_resource *res;
	struct wl_list link;		/* surfs */
	int role;
	/* committed content: ARGB, or a dmabuf */
	uint32_t *pix;
	Dbuf *db;
	int bw, bh;		/* the buffer's size; as shown: */
	int w, h;
	View view;
	int bs;			/* the buffer is so much larger */
	/* pix again, shared with p9wm, for trees */
	uint32_t *pmap;
	int pid, pw, ph;
	Box pstale;		/* not yet copied there */
	pixman_region32_t *in;	/* where it takes the mouse; NULL: everywhere */
	/* pending state */
	int attached;
	struct wl_resource *buf;
	struct wl_listener bufgone;
	Box dmg, bdmg;
	View pview;
	int pbs;
	int inset;
	pixman_region32_t *pin;
	struct wl_resource *viewres, *syncres, *fracres;
	int k, toldk;			/* toplevel: its window's scale; any: the last it was told */
	Out *on;			/* the monitor it was told it is on */
	struct wl_list feedbacks;	/* resources: its dmabuf feedback */
	Point acq, rel;
	struct wl_list waiting;		/* commits, oldest first */
	struct wl_list pframes, frames;	/* wl_callback resources */
	/* subsurfaces */
	Surf *parent;
	struct wl_resource *subres;
	int sx, sy;
	struct wl_list kids, klink;	/* bottom to top */
	/* xdg_surface and roles */
	struct wl_resource *xdg, *top, *pop, *layer;
	int configured, mapped;		/* mapped: p9wm shows it */
	int sentnew;
	int watched, awake;		/* idle inhibitors on it; so p9wm was told, of its window */
	Box geom;			/* window geometry; x1 0: the surface */
	int cw, ch;			/* size p9wm gave the window */
	int wantfull, full;		/* fullscreen: asked for, and so */
	int wantmax, max;
	uint32_t conf, acked;		/* configures: the last one, and the client's */
	int aw, ah;			/* the size it chose itself, as p9wm was told */
	char *title, *app;
	/* popup and layer: the overlay */
	Surf *pparent;
	int ox, oy, ow, oh;
	int grab;
	uint32_t anchor, kbd;
	int mt, mr, mb, ml, lw, lh, lout;
	int zone, under, reconf;	/* under: below the windows */
	char *takes;			/* where p9wm was told it takes the mouse; NULL: everywhere */
	uint32_t edge;
	/* the image shared with p9wm */
	uint32_t *map;
	int mw, mh;
	/* or the tree p9wm composes */
	Part *tree;
	int ntree, tw, th;
};

typedef struct Pos Pos;
struct Pos {
	int w, h, ax, ay, aw, ah, dx, dy;
	uint32_t anchor, gravity;
};

typedef struct Source Source;
struct Source {
	struct wl_resource *res;
	char *mime;			/* the text type it offers, if any */
	int rank;
	char **mimes;			/* all it offers */
	int nmime;
	uint32_t actions;		/* a drag's: what may be done with it */
	struct wl_list offers;		/* resources, of a drag or the primary selection */
	int dropped;			/* and the taker hasn't said that it is done */
};

struct wl_display *dpy;
static struct wl_event_loop *loop;
static int sock;
static struct wl_list surfs, dbufs, pointers, keyboards, datadevs, primdevs, inhibitors;
static int nextid = 1;
Out *outs[Maxout];
int nout;
static int curout, gotouts, wantouts;
static Surf *kfocus, *msub;	/* keyboard; pointer: the subsurface it is on */
static struct wl_event_source *frametimer;
static int framearmed;

/* A program holds the pointer in s: where it is, or inside a region. */
typedef struct Con Con;
struct Con {
	struct wl_list link;		/* cons */
	struct wl_resource *res;
	Surf *s;			/* NULL: it is gone */
	int confine, oneshot, dead;
	pixman_region32_t *in;		/* NULL: all of s */
	int hinted;			/* where the program shows a pointer of its own: */
	double hx, hy;
};
static struct wl_list cons, relptrs;
static Con *con;			/* the one in force */
static double msx, msy;			/* the pointer, in msub, */
static double toldx, toldy;		/* and as its program was told */
static void checkcon(void);

static int buttons;
static struct wl_resource *cursurf;
static int curhx, curhy;

static struct xkb_context *xkb;
static struct xkb_keymap *keymap;
static struct xkb_state *xstate;
static int kmfd = -1, kmsize;
static char *basemap;			/* keymap's text, before addkey */
static uint32_t down[64];		/* keys the focused client has down */
static int ndown;
static unsigned char pressed[768];	/* as xstate knows */

static Source *selsrc;			/* a client's selection */
static char *snarf;
static Source *primsrc;			/* the primary selection: the last text marked */
static struct {
	int on;
	struct wl_client *c;
	Source *src;			/* NULL: it is c's own business */
	Surf *icon, *over;		/* what it looks like; the surface it is on, */
	int accepted;			/* which wants it, */
	uint32_t action;		/* to do this with it */
} drag;
static char *selbuf;			/* being read from selsrc */
static int nsel;
static struct wl_event_source *selev;

static struct { uint32_t format, pad; uint64_t mod; } *formats;	/* what p9wm's GPU reads */
static int nformats, formatfd = -1;
static void sendfeedback(struct wl_resource*, int);
static uint16_t *scans;			/* those the display can show itself */
static int nscans;
static dev_t gpudev;
static struct wl_global *dmaglobal, *syncglobal;
static int drmfd = -1;			/* for syncobjs only */

void*
xcalloc(size_t n)
{
	void *p;

	p = calloc(1, n);
	if(p == NULL){
		fprintf(stderr, "p9wl: out of memory\n");
		exit(1);
	}
	return p;
}

static uint32_t
msec(void)
{
	struct timespec t;

	clock_gettime(CLOCK_MONOTONIC, &t);
	return t.tv_sec*1000 + t.tv_nsec/1000000;
}

/* ---- to p9wm ---- */

static void
vsendfds(const int *fd, int nfd, const char *fmt, va_list arg)
{
	static char buf[Maxmsg];
	struct msghdr m;
	struct iovec v;
	union { struct cmsghdr h; char b[CMSG_SPACE(4*sizeof(int))]; } c;
	int n;

	n = vsnprintf(buf, sizeof buf, fmt, arg);
	if(n >= (int)sizeof buf)
		n = sizeof buf - 1;
	memset(&m, 0, sizeof m);
	v.iov_base = buf;
	v.iov_len = n;
	m.msg_iov = &v;
	m.msg_iovlen = 1;
	if(nfd > 0){
		memset(&c, 0, sizeof c);
		m.msg_control = c.b;
		m.msg_controllen = CMSG_SPACE(nfd*sizeof(int));
		c.h.cmsg_level = SOL_SOCKET;
		c.h.cmsg_type = SCM_RIGHTS;
		c.h.cmsg_len = CMSG_LEN(nfd*sizeof(int));
		memcpy(CMSG_DATA(&c.h), fd, nfd*sizeof(int));
	}
	while(sendmsg(sock, &m, MSG_NOSIGNAL) < 0)	/* blocking: p9wm always reads */
		if(errno != EINTR){
			fprintf(stderr, "p9wl: p9wm: %s\n", strerror(errno));
			exit(1);
		}
}

static void
sendfds(const int *fd, int nfd, const char *fmt, ...)
{
	va_list arg;

	va_start(arg, fmt);
	vsendfds(fd, nfd, fmt, arg);
	va_end(arg);
}

void
sendfd(int fd, const char *fmt, ...)
{
	va_list arg;

	va_start(arg, fmt);
	vsendfds(&fd, fd >= 0, fmt, arg);
	va_end(arg);
}

static int
mkmem(size_t len, void **p)
{
	int fd;

	fd = memfd_create("p9wl", MFD_CLOEXEC|MFD_ALLOW_SEALING);
	if(fd < 0 || ftruncate(fd, len) < 0 || fcntl(fd, F_ADD_SEALS, F_SEAL_SHRINK) < 0
	|| (*p = mmap(NULL, len, PROT_READ|PROT_WRITE, MAP_SHARED, fd, 0)) == MAP_FAILED){
		fprintf(stderr, "p9wl: shared memory: %s\n", strerror(errno));
		if(fd >= 0)
			close(fd);
		*p = NULL;
		return -1;
	}
	return fd;
}

/* ---- composing ---- */

static void
addbox(Box *b, int x0, int y0, int x1, int y1)
{
	if(x1 <= x0 || y1 <= y0)
		return;
	if(b->x1 <= b->x0){
		*b = (Box){x0, y0, x1, y1};
		return;
	}
	if(x0 < b->x0) b->x0 = x0;
	if(y0 < b->y0) b->y0 = y0;
	if(x1 > b->x1) b->x1 = x1;
	if(y1 > b->y1) b->y1 = y1;
}

/* a + b without overflow, for sizes and offsets clients send */
static int
clampadd(int a, int b)
{
	long long s;

	s = (long long)a + b;
	return s > 1<<20 ? 1<<20 : s < -(1<<20) ? -(1<<20) : (int)s;
}

/* A program's number v in pixels, at scale k. */
static int
px(int v, int k)
{
	return (int)floor(((double)v*k + One/2)/One);
}

/* The least size that fills n pixels: at most a few pixels of it are cut off. */
static int
unpx(int n, int k)
{
	int v;

	if(k == One)
		return n;
	for(v = n*One/k - 1; px(v, k) < n; v++)
		;
	return v;
}

/* and times, for a buffer scale */
static int
clampmul(int a, int b)
{
	return a > (1<<20)/b ? 1<<20 : a < -(1<<20)/b ? -(1<<20) : a*b;
}

static Surf*
rootof(Surf *s)
{
	while(s->role == Sub && s->parent)
		s = s->parent;
	return s;
}

static Out*
outofsurf(Surf *s)
{
	int i;

	s = rootof(s);
	for(i = 0; i < 100 && s->role == Popup && s->pparent; i++)
		s = rootof(s->pparent);
	i = s->lout >= 0 && (s->role == Layer || s->role == Toplevel) ? s->lout : curout;
	return i >= 0 && i < nout ? outs[i] : nout > 0 ? outs[0] : NULL;
}

/* The scale of what is drawn with s. */
static int
kof(Surf *s)
{
	Out *o;
	int i;

	s = rootof(s);
	for(i = 0; i < 100 && s->role == Popup && s->pparent; i++)
		s = rootof(s->pparent);
	if(s->role == Toplevel && s->k)
		return s->k;
	if(s->role == Cursorrole && msub && rootof(msub)->role != Cursorrole)
		return kof(msub);
	o = outofsurf(s);
	return o ? o->k : One;
}

/* s's origin inside its root surface */
static void
origin(Surf *s, int *x, int *y)
{
	*x = *y = 0;
	for(; s->role == Sub && s->parent; s = s->parent){
		*x = clampadd(*x, s->sx);
		*y = clampadd(*y, s->sy);
	}
}

static int
hascontent(Surf *s)
{
	return s->pix != NULL || s->db != NULL;
}

/* b grows to hold s and its subsurfaces, s at x y: some draw their title bar in one. */
static void
bounds(Surf *s, int x, int y, Box *b)
{
	Surf *k;

	if(!hascontent(s))
		return;
	if(x < b->x0) b->x0 = x;
	if(y < b->y0) b->y0 = y;
	if(clampadd(x, s->w) > b->x1) b->x1 = clampadd(x, s->w);
	if(clampadd(y, s->h) > b->y1) b->y1 = clampadd(y, s->h);
	wl_list_for_each(k, &s->kids, klink)
		bounds(k, clampadd(x, k->sx), clampadd(y, k->sy), b);
}

static Box
geomof(Surf *s)
{
	Box g, a;

	g = s->geom;
	if(g.x1 <= g.x0)
		return (Box){0, 0, s->w, s->h};
	/* never outside what there is: some clients get it wrong for a frame */
	a = (Box){0, 0, 0, 0};
	bounds(s, 0, 0, &a);
	if(g.x0 < a.x0) g.x0 = a.x0;
	if(g.y0 < a.y0) g.y0 = a.y0;
	if(g.x1 > a.x1) g.x1 = a.x1;
	if(g.y1 > a.y1) g.y1 = a.y1;
	if(g.x1 <= g.x0 || g.y1 <= g.y0)
		return (Box){0, 0, s->w, s->h};
	return g;
}

/* At scale k, s's buffer is shown pixel for pixel. */
static int
asis(Surf *s, int k)
{
	return s->view.x == 0 && s->view.y == 0 && s->view.w == s->bw && s->view.h == s->bh
		&& s->bw == px(s->w, k) && s->bh == px(s->h, k);
}

/* s and what is in it, at scale k; s is at x y, and 0 0 at the pixel -ox -oy. */
static void
paint(Surf *s, pixman_image_t *d, int x, int y, int ox, int oy, int k, int op)
{
	pixman_image_t *i;
	Surf *kid;
	int w, h;

	if(s->pix == NULL)
		return;
	w = px(s->w, k);
	h = px(s->h, k);
	if(asis(s, k))
		i = pixman_image_create_bits(PIXMAN_a8r8g8b8, s->bw, s->bh, s->pix, 4*s->bw);
	else{
		pixman_transform_t t;
		int sx = s->view.x, sy = s->view.y;

		/* only the pixels of the part: its edges don't mix with others */
		i = pixman_image_create_bits(PIXMAN_a8r8g8b8, ceil(s->view.x+s->view.w) - sx,
			ceil(s->view.y+s->view.h) - sy, s->pix + (size_t)sy*s->bw + sx, 4*s->bw);

		pixman_transform_init_scale(&t, pixman_double_to_fixed(s->view.w/w), pixman_double_to_fixed(s->view.h/h));
		t.matrix[0][2] = pixman_double_to_fixed(s->view.x - sx);
		t.matrix[1][2] = pixman_double_to_fixed(s->view.y - sy);
		pixman_image_set_transform(i, &t);
		pixman_image_set_filter(i, PIXMAN_FILTER_BILINEAR, NULL, 0);
		pixman_image_set_repeat(i, PIXMAN_REPEAT_PAD);
	}
	pixman_image_composite32(op, i, NULL, d, 0, 0, 0, 0, ox + px(x, k), oy + px(y, k), w, h);
	pixman_image_unref(i);
	wl_list_for_each(kid, &s->kids, klink)
		paint(kid, d, clampadd(x, kid->sx), clampadd(y, kid->sy), ox, oy, k, PIXMAN_OP_OVER);
}

/* ---- Trees ----
 * p9wm gets a "tree" message with the buffers a surface shows. It says rel
 * when a buffer is in no tree any more; until then the client mustn't draw
 * in it. Both sides count the uses alike, since both see the same messages
 * in the same order: held goes up as the uses here leave 0, down with rel. */

static void
freepoint(Point *p)
{
	if(p->t && --p->t->refs == 0){
		drmSyncobjDestroy(drmfd, p->t->handle);
		free(p->t);
	}
	p->t = NULL;
}

/* Signal p, when fence is done (-1: now). */
static void
signalpoint(Point *p, int fence)
{
	uint32_t h;
	int ok;

	if(p->t == NULL)
		return;
	ok = 0;
	if(fence >= 0 && drmSyncobjCreate(drmfd, 0, &h) == 0){
		ok = drmSyncobjImportSyncFile(drmfd, h, fence) == 0 &&
			drmSyncobjTransfer(drmfd, p->t->handle, p->n, h, 0, 0) == 0;
		drmSyncobjDestroy(drmfd, h);
	}
	if(!ok)
		drmSyncobjTimelineSignal(drmfd, &p->t->handle, &p->n, 1);
	freepoint(p);
}

/* Release d if nothing shows it; free it if its client has, too. */
static void
dbcheck(Dbuf *d)
{
	int i;

	if(d == NULL || d->attached > 0 || d->uses > 0 || d->held > 0)
		return;
	for(i = 0; i < d->nrel; i++)
		signalpoint(&d->rel[i], d->fence);
	free(d->rel);
	d->rel = NULL;
	d->nrel = 0;
	if(d->fence >= 0)
		close(d->fence);
	d->fence = -1;
	if(d->res){
		if(d->owed)
			wl_buffer_send_release(d->res);
		d->owed = 0;
		return;
	}
	if(d->sent)
		tell("free %d", d->id);
	for(i = 0; i < d->n; i++)
		if(d->fd[i] >= 0)
			close(d->fd[i]);
	wl_list_remove(&d->link);
	free(d);
}

static void
setdb(Surf *s, Dbuf *d)
{
	Dbuf *old;

	old = s->db;
	if(d)
		d->attached++;
	s->db = d;
	if(old){
		old->attached--;
		dbcheck(old);
	}
}

/* r's tree becomes p, which is its own; NULL for none. */
static void
settree(Surf *r, Part *p, int n)
{
	Part *old;
	int i, nold;

	old = r->tree;
	nold = r->ntree;
	for(i = 0; i < n; i++)
		if(p[i].d && p[i].d->uses++ == 0)
			p[i].d->held++;
	r->tree = p;
	r->ntree = n;
	for(i = 0; i < nold; i++)
		if(old[i].d){
			old[i].d->uses--;
			dbcheck(old[i].d);
		}
	free(old);
}

static void
freepart(Surf *s)
{
	if(s->pmap == NULL)
		return;
	tell("free %d", s->pid);
	munmap(s->pmap, (size_t)4*s->pw*s->ph);
	s->pmap = NULL;
}

/* Have p9wm know s's pixels as they are now; the buffer's number. */
static int
sharepart(Surf *s)
{
	Dbuf *d;
	Box b;
	void *p;
	int fd, y;
	char m[256];

	if((d = s->db) != NULL){
		if(!d->sent){
			y = snprintf(m, sizeof m, "dbuf %d %d %d %u %llx %d", d->id, d->w, d->h, d->format,
				(unsigned long long)d->mod, d->n);
			for(int i = 0; i < d->n; i++)
				y += snprintf(m+y, sizeof m - y, " %u %u", d->off[i], d->stride[i]);
			sendfds(d->fd, d->n, "%s", m);
			d->sent = 1;
			for(int i = 0; i < d->n; i++){
				close(d->fd[i]);
				d->fd[i] = -1;
			}
		}
		return d->id;
	}
	fd = -1;
	if(s->pmap == NULL || s->pw != s->bw || s->ph != s->bh){
		freepart(s);
		fd = mkmem((size_t)4*s->bw*s->bh, &p);
		if(fd < 0)
			return 0;
		s->pmap = p;
		s->pw = s->bw;
		s->ph = s->bh;
		s->pid = nextid++;
		s->pstale = (Box){0, 0, s->bw, s->bh};
	}
	b = s->pstale;
	s->pstale = (Box){0, 0, 0, 0};
	if(b.x0 < 0) b.x0 = 0;
	if(b.y0 < 0) b.y0 = 0;
	if(b.x1 > s->bw) b.x1 = s->bw;
	if(b.y1 > s->bh) b.y1 = s->bh;
	if(b.x1 > b.x0)
		for(y = b.y0; y < b.y1; y++)
			memcpy(s->pmap + (size_t)y*s->bw + b.x0, s->pix + (size_t)y*s->bw + b.x0, 4*(b.x1 - b.x0));
	if(fd >= 0){
		sendfd(fd, "sbuf %d %d %d %d", s->pid, s->bw, s->bh, 4*s->bw);
		close(fd);
	}else if(b.x1 > b.x0 && b.y1 > b.y0)
		tell("sdmg %d %d %d %d %d", s->pid, b.x0, b.y0, b.x1, b.y1);
	return s->pid;
}

/* The parts of s's tree, bottom to top; as paint. */
static int
parts(Surf *s, int x, int y, int ox, int oy, int k, Part *p, int n)
{
	Surf *kid;
	int id;

	if(!hascontent(s))
		return n;
	if(n < Maxpart && (id = sharepart(s)) != 0)
		p[n++] = (Part){ id, { ox + px(x, k), oy + px(y, k), px(s->w, k), px(s->h, k),
			s->view.x*256, s->view.y*256, s->view.w*256, s->view.h*256 }, s->db };
	wl_list_for_each(kid, &s->kids, klink)
		n = parts(kid, clampadd(x, kid->sx), clampadd(y, kid->sy), ox, oy, k, p, n);
	return n;
}

static int
hasdmabuf(Surf *s)
{
	Surf *k;

	if(!hascontent(s))
		return 0;
	if(s->db)
		return 1;
	wl_list_for_each(k, &s->kids, klink)
		if(hasdmabuf(k))
			return 1;
	return 0;
}

static void
freeparts(Surf *s)
{
	Surf *k;

	freepart(s);
	wl_list_for_each(k, &s->kids, klink)
		freeparts(k);
}

/* g, r's geometry, and b, what changed, are in pixels. */
static void
sendtree(Surf *r, Box g, Box b, int k)
{
	static char m[Maxmsg];
	Part p[Maxpart], *q;
	int i, j, n, w, h, len, same;

	w = g.x1 - g.x0;
	h = g.y1 - g.y0;
	n = parts(r, 0, 0, -g.x0, -g.y0, k, p, 0);
	if(n <= 0)
		return;
	if(r->map)
		munmap(r->map, (size_t)4*r->mw*r->mh);
	r->map = NULL;
	if(w != r->tw || h != r->th)
		b = g;
	same = n == r->ntree && w == r->tw && h == r->th;
	for(i = 0; same && i < n; i++)
		same = p[i].id == r->tree[i].id && memcmp(p[i].v, r->tree[i].v, sizeof p[i].v) == 0;
	if(!same){
		len = snprintf(m, sizeof m, "tree %d %d %d %d", r->id, w, h, n);
		for(i = 0; i < n; i++){
			len += snprintf(m+len, sizeof m - len, " %d", p[i].id);
			for(j = 0; j < 8; j++)
				len += snprintf(m+len, sizeof m - len, " %d", p[i].v[j]);
		}
		tell("%s", m);
		q = xcalloc(n*sizeof p[0]);
		memcpy(q, p, n*sizeof p[0]);
		settree(r, q, n);
		r->tw = w;
		r->th = h;
	}
	if(b.x0 < g.x0) b.x0 = g.x0;
	if(b.y0 < g.y0) b.y0 = g.y0;
	if(b.x1 > g.x1) b.x1 = g.x1;
	if(b.y1 > g.y1) b.y1 = g.y1;
	if(b.x1 > b.x0 && b.y1 > b.y0)
		tell("dmg %d %d %d %d %d", r->id, b.x0-g.x0, b.y0-g.y0, b.x1-g.x0, b.y1-g.y0);
}

/* A box of size w h that a program gave, in pixels: its size doesn't depend
 * on where it is. */
static Box
pxbox(Box g, int k)
{
	Box b;

	b.x0 = px(g.x0, k);
	b.y0 = px(g.y0, k);
	b.x1 = b.x0 + px(g.x1 - g.x0, k);
	b.y1 = b.y0 + px(g.y1 - g.y0, k);
	return b;
}

/* Compose r's tree into the shared image where b (pixels from r's corner)
 * says, and tell p9wm. */
static void
compose(Surf *r, Box b)
{
	pixman_image_t *d;
	pixman_region32_t clip;
	Box g;
	int w, h, fd, k;
	void *p;

	if(!hascontent(r) || !r->mapped)
		return;
	k = kof(r);
	g = pxbox(geomof(r), k);
	if(hasdmabuf(r)){
		sendtree(r, g, b, k);
		return;
	}
	w = g.x1 - g.x0;
	h = g.y1 - g.y0;
	fd = -1;
	if(r->map == NULL || w != r->mw || h != r->mh){
		fd = mkmem((size_t)4*w*h, &p);
		if(fd < 0)
			return;
		if(r->map)
			munmap(r->map, (size_t)4*r->mw*r->mh);
		r->map = p;
		r->mw = w;
		r->mh = h;
		b = g;
	}
	b.x0 -= g.x0; b.x1 -= g.x0;
	b.y0 -= g.y0; b.y1 -= g.y0;
	if(b.x0 < 0) b.x0 = 0;
	if(b.y0 < 0) b.y0 = 0;
	if(b.x1 > w) b.x1 = w;
	if(b.y1 > h) b.y1 = h;
	if(b.x1 <= b.x0 || b.y1 <= b.y0)
		return;
	d = pixman_image_create_bits(PIXMAN_a8r8g8b8, w, h, r->map, 4*w);
	pixman_region32_init_rect(&clip, b.x0, b.y0, b.x1-b.x0, b.y1-b.y0);
	pixman_image_set_clip_region32(d, &clip);
	if(g.x0 < 0 || g.y0 < 0 || g.x1 > px(r->w, k) || g.y1 > px(r->h, k))	/* r doesn't cover it all */
		pixman_image_fill_rectangles(PIXMAN_OP_CLEAR, d, &(pixman_color_t){0}, 1,
			&(pixman_rectangle16_t){0, 0, w, h});
	paint(r, d, 0, 0, -g.x0, -g.y0, k, PIXMAN_OP_SRC);
	pixman_region32_fini(&clip);
	pixman_image_unref(d);
	if(fd >= 0){
		sendfd(fd, "buf %d %d %d %d", r->id, w, h, 4*w);
		close(fd);
		settree(r, NULL, 0);	/* buf ends it */
		r->tw = r->th = 0;
		freeparts(r);
	}else
		tell("dmg %d %d %d %d %d", r->id, b.x0, b.y0, b.x1, b.y1);
}

static void
composeall(Surf *r)
{
	compose(r, (Box){-(1<<20), -(1<<20), 1<<20, 1<<20});
}

static int
onframe(void *data)
{
	Surf *s;
	struct wl_resource *c, *t;
	uint32_t now;

	(void)data;
	framearmed = 0;
	now = msec();
	wl_list_for_each(s, &surfs, link)
		wl_resource_for_each_safe(c, t, &s->frames){
			wl_callback_send_done(c, now);
			wl_resource_destroy(c);
		}
	return 0;
}

static void
armframe(void)
{
	if(!framearmed)
		wl_event_source_timer_update(frametimer, 16);
	framearmed = 1;
}

/* ---- keyboard and pointer focus ---- */

static struct wl_client *clicked;	/* the last one a button went down in; only to compare */
static uint32_t clickms;

static struct wl_client*
clientof(Surf *s)
{
	return wl_resource_get_client(s->res);
}

static void
sendmods(void)
{
	struct wl_resource *k;

	if(kfocus == NULL || xstate == NULL)
		return;
	wl_resource_for_each(k, &keyboards)
		if(wl_resource_get_client(k) == clientof(kfocus))
			wl_keyboard_send_modifiers(k, wl_display_next_serial(dpy),
				xkb_state_serialize_mods(xstate, XKB_STATE_MODS_DEPRESSED),
				xkb_state_serialize_mods(xstate, XKB_STATE_MODS_LATCHED),
				xkb_state_serialize_mods(xstate, XKB_STATE_MODS_LOCKED),
				xkb_state_serialize_layout(xstate, XKB_STATE_LAYOUT_EFFECTIVE));
}

static void sendselection(struct wl_client*, struct wl_resource*);
static void sendprimary(struct wl_client*, struct wl_resource*);
static void dragto(Surf*, double, double, uint32_t);
static void enddrag(void);
static void tellscale(Surf*);
static void rescaled(Surf*);
static void conftop(Surf*);

static void
kbdenter(struct wl_resource *k)
{
	struct wl_array keys;

	/* keys already down (super-return's, say) aren't the client's */
	wl_array_init(&keys);
	wl_keyboard_send_enter(k, wl_display_next_serial(dpy), kfocus->res, &keys);
	wl_array_release(&keys);
}

static void
setkfocus(Surf *s)
{
	struct wl_resource *k;
	Surf *old;

	if(s == kfocus)
		return;
	old = kfocus;
	if(old)
		wl_resource_for_each(k, &keyboards)
			if(wl_resource_get_client(k) == clientof(old))
				wl_keyboard_send_leave(k, wl_display_next_serial(dpy), old->res);
	ndown = 0;
	kfocus = s;
	if(s){
		if(old == NULL || clientof(old) != clientof(s)){
			sendselection(clientof(s), NULL);
			sendprimary(clientof(s), NULL);
		}
		wl_resource_for_each(k, &keyboards)
			if(wl_resource_get_client(k) == clientof(s))
				kbdenter(k);
		sendmods();
	}
	/* the activated state */
	if(old && old->top)
		conftop(old);
	if(s && s->top)
		conftop(s);
	checkcon();
}

static void
sendkey(int code, int press)
{
	struct wl_resource *k;
	int i;

	if(kfocus == NULL)
		return;
	for(i = 0; i < ndown && down[i] != (uint32_t)code; i++)
		;
	if(press){
		if(i < ndown || ndown == nelem(down))
			return;
		down[ndown++] = code;
	}else{
		if(i == ndown)
			return;		/* its press went elsewhere */
		down[i] = down[--ndown];
	}
	wl_resource_for_each(k, &keyboards)
		if(wl_resource_get_client(k) == clientof(kfocus))
			wl_keyboard_send_key(k, wl_display_next_serial(dpy), msec(), code,
				press ? WL_KEYBOARD_KEY_STATE_PRESSED : WL_KEYBOARD_KEY_STATE_RELEASED);
}

/* A physical key. swallowed: p9wm used it, or a Plan 9 window has it. */
static void
onkey(int code, int press, int swallowed)
{
	enum xkb_state_component c;

	if(xstate == NULL || code < 0 || code >= nelem(pressed) || pressed[code] == press)
		return;
	pressed[code] = press;
	if(!press || !swallowed)
		sendkey(code, press);
	c = xkb_state_update_key(xstate, code+8, press ? XKB_KEY_DOWN : XKB_KEY_UP);
	if(c)
		sendmods();
}

static xkb_keysym_t
runesym(int r)
{
	switch(r){
	case 8: return XKB_KEY_BackSpace;
	case 9: return XKB_KEY_Tab;
	case 10: case 13: return XKB_KEY_Return;
	case 27: return XKB_KEY_Escape;
	case 127: return XKB_KEY_Delete;
	case 0x80: return XKB_KEY_Down;
	case 0xF00D: return XKB_KEY_Home;
	case 0xF00E: return XKB_KEY_Up;
	case 0xF00F: return XKB_KEY_Page_Up;
	case 0xF011: return XKB_KEY_Left;
	case 0xF012: return XKB_KEY_Right;
	case 0xF013: return XKB_KEY_Page_Down;
	case 0xF014: return XKB_KEY_Insert;
	case 0xF018: return XKB_KEY_End;
	}
	if(r > 0xF000 && r <= 0xF00C)
		return XKB_KEY_F1 + r - 0xF001;
	return xkb_utf32_to_keysym(r);
}

static void setkeymap(const char*);
static void usekeymap(struct xkb_keymap*, int);

/* Give a key that types nothing the symbol want, for a letter that is on no key.
 * It keeps it: a program may read the keymap long after the key. */
static int
addkey(xkb_keysym_t want)
{
	struct xkb_keymap *m;
	xkb_keycode_t c;
	const char *name;
	char sym[64], *s, *t, *p, *q;
	size_t n;

	if(want == XKB_KEY_NoSymbol || xkb_keysym_get_name(want, sym, sizeof sym) <= 0)
		return 0;
	/* not above 255: X programs can't have those */
	for(c = 255; c > 8; c--)
		if(xkb_keymap_key_get_name(keymap, c) && xkb_keymap_num_layouts_for_key(keymap, c) == 0)
			break;
	if(c == 8)
		return 0;
	name = xkb_keymap_key_get_name(keymap, c);
	if((s = xkb_keymap_get_as_string(keymap, XKB_KEYMAP_FORMAT_TEXT_V1)) == NULL)
		return 0;
	m = NULL;
	n = strlen(s) + sizeof sym + 64;
	if((p = strstr(s, "xkb_symbols")) && (p = strchr(p, '{')) && (t = malloc(n))){
		q = p+1;
		snprintf(t, n, "%.*s\n\tkey <%s> { [ %s ] };%s", (int)(q-s), s, name, sym, q);
		m = xkb_keymap_new_from_string(xkb, t, XKB_KEYMAP_FORMAT_TEXT_V1, 0);
		free(t);
	}
	free(s);
	if(m == NULL)
		return 0;
	usekeymap(m, 1);
	return 1;
}

/* Type rune r with p9wm's modifiers mods, as if on the keyboard. */
static void
onrune(int r, int mods)
{
	static const struct { int bit, code; } mk[] = {
		{1, KEY_LEFTSHIFT}, {2, KEY_LEFTCTRL}, {4, KEY_LEFTALT}, {8, KEY_LEFTMETA},
	};
	const xkb_keysym_t *syms;
	xkb_keysym_t want;
	xkb_keycode_t c;
	int i, l, n, added;

	if(keymap == NULL)
		return;
	want = runesym(r);
	added = 0;
again:
	/* first the keys X programs can have, up to 255: newer keymaps give
	 * $ a second one, 442 */
	for(n = 0; n < 4; n++)
		for(l = n%2, c = xkb_keymap_min_keycode(keymap); c <= xkb_keymap_max_keycode(keymap); c++){
			if(c < 8 || (c > 255) != n/2 || xkb_keymap_key_get_syms_by_level(keymap, c, 0, l, &syms) < 1 || syms[0] != want)
				continue;
			if(l == 1)
				mods |= 1;
			for(i = 0; i < nelem(mk); i++)
				if(mods & mk[i].bit)
					onkey(mk[i].code, 1, 0);
			onkey(c-8, 1, 0);
			onkey(c-8, 0, 0);
			for(i = 0; i < nelem(mk); i++)
				if(mods & mk[i].bit)
					onkey(mk[i].code, 0, 0);
			return;
		}
	if(!added++){
		if(addkey(want))
			goto again;
		if(basemap){	/* all spare keys taken: start over */
			setkeymap(basemap);
			sendmods();
			if(addkey(want))
				goto again;
		}
	}
	fprintf(stderr, "p9wl: no key types U+%04X\n", r);
}

static void
setkeymap(const char *text)
{
	struct xkb_keymap *m;
	struct xkb_rule_names names;

	memset(&names, 0, sizeof names);
	m = text ? xkb_keymap_new_from_string(xkb, text, XKB_KEYMAP_FORMAT_TEXT_V1, 0) :
		xkb_keymap_new_from_names(xkb, &names, 0);
	if(m == NULL){
		fprintf(stderr, "p9wl: bad keymap\n");
		return;
	}
	usekeymap(m, 0);
	free(basemap);
	basemap = xkb_keymap_get_as_string(m, XKB_KEYMAP_FORMAT_TEXT_V1);
}

/* Take m, and tell the clients. keep: it has the old one's keys, so what is
 * held and locked stays so. */
static void
usekeymap(struct xkb_keymap *m, int keep)
{
	struct xkb_state *old;
	struct wl_resource *k;
	char *s;
	void *p;
	int i;

	old = xstate;
	xstate = xkb_state_new(m);
	if(keep && old && xstate){
		for(i = 0; i < nelem(pressed); i++)
			if(pressed[i])
				xkb_state_update_key(xstate, i+8, XKB_KEY_DOWN);
		xkb_state_update_mask(xstate,
			xkb_state_serialize_mods(old, XKB_STATE_MODS_DEPRESSED),
			xkb_state_serialize_mods(old, XKB_STATE_MODS_LATCHED),
			xkb_state_serialize_mods(old, XKB_STATE_MODS_LOCKED),
			xkb_state_serialize_layout(old, XKB_STATE_LAYOUT_DEPRESSED),
			xkb_state_serialize_layout(old, XKB_STATE_LAYOUT_LATCHED),
			xkb_state_serialize_layout(old, XKB_STATE_LAYOUT_LOCKED));
	}else
		memset(pressed, 0, sizeof pressed);
	if(old)
		xkb_state_unref(old);
	if(keymap)
		xkb_keymap_unref(keymap);
	keymap = m;
	s = xkb_keymap_get_as_string(m, XKB_KEYMAP_FORMAT_TEXT_V1);
	if(kmfd >= 0)
		close(kmfd);
	kmsize = strlen(s)+1;
	kmfd = mkmem(kmsize, &p);
	if(kmfd >= 0){
		memcpy(p, s, kmsize);
		munmap(p, kmsize);
		fcntl(kmfd, F_ADD_SEALS, F_SEAL_GROW|F_SEAL_WRITE);
	}
	free(s);
	if(kmfd >= 0)
		wl_resource_for_each(k, &keyboards)
			wl_keyboard_send_keymap(k, WL_KEYBOARD_KEYMAP_FORMAT_XKB_V1, kmfd, kmsize);
	if(keep)
		sendmods();
}

static void
freeregion(pixman_region32_t *g)
{
	if(g == NULL)
		return;
	pixman_region32_fini(g);
	free(g);
}

/* The surface of s's tree that takes the mouse at x y (inside s), and the
 * place in it. Firefox's picture is a subsurface with an empty input region:
 * the mouse is for the surface below. */
static Surf*
pick(Surf *s, double x, double y, double *sx, double *sy)
{
	Surf *k, *f;

	wl_list_for_each_reverse(k, &s->kids, klink)
		if((f = pick(k, x - k->sx, y - k->sy, sx, sy)) != NULL)
			return f;
	if(!hascontent(s) || x < 0 || y < 0 || x >= s->w || y >= s->h)
		return NULL;
	if(s->in && !pixman_region32_contains_point(s->in, floor(x), floor(y), NULL))
		return NULL;
	*sx = x;
	*sy = y;
	return s;
}

static void
ptrframe(struct wl_resource *p)
{
	if(wl_resource_get_version(p) >= WL_POINTER_FRAME_SINCE_VERSION)
		wl_pointer_send_frame(p);
}

static void
setmsub(Surf *s, double x, double y)
{
	struct wl_resource *p;

	if(s == msub)
		return;
	if(msub)
		wl_resource_for_each(p, &pointers)
			if(wl_resource_get_client(p) == clientof(msub)){
				wl_pointer_send_leave(p, wl_display_next_serial(dpy), msub->res);
				ptrframe(p);
			}
	if(s == NULL || msub == NULL || clientof(s) != clientof(msub)){
		cursurf = NULL;
		tell("cursor");
	}
	msub = s;
	toldx = x;
	toldy = y;
	if(s)
		wl_resource_for_each(p, &pointers)
			if(wl_resource_get_client(p) == clientof(s)){
				wl_pointer_send_enter(p, wl_display_next_serial(dpy), s->res,
					wl_fixed_from_double(x), wl_fixed_from_double(y));
				ptrframe(p);
			}
	msx = x;
	msy = y;
	checkcon();
}

static void
onmouse(Surf *s, int mx, int my, int b, uint32_t ms)
{
	static const int code[] = { BTN_LEFT, BTN_MIDDLE, BTN_RIGHT };
	struct wl_resource *p;
	Surf *t;
	Box g;
	double x, y, sx, sy;
	int i, ch, ox, oy, k, moved;

	if(s == NULL){
		if(drag.on)
			dragto(NULL, 0, 0, ms);
		setmsub(NULL, 0, 0);
		buttons = 0;
		return;
	}
	g = geomof(s);
	k = kof(s);
	x = (double)(mx + px(g.x0, k))*One/k;
	y = (double)(my + px(g.y0, k))*One/k;
	if(drag.on){
		t = pick(s, x, y, &sx, &sy);
		dragto(t, sx, sy, ms);
		buttons = b & 7;
		return;
	}
	if((buttons & 7) && msub && rootof(msub) == s){	/* a grab: stay on it */
		t = msub;
		origin(t, &ox, &oy);
		sx = x - ox;
		sy = y - oy;
	}else if((t = pick(s, x, y, &sx, &sy)) == NULL){
		t = s;
		sx = x;
		sy = y;
	}
	setmsub(t, sx, sy);
	msx = sx;
	msy = sy;
	checkcon();
	ch = (b ^ buttons) & 7;
	/* Not without need: for Xwayland a motion that no relative one goes with is
	 * another device's, and SDL then takes how far for where. */
	if(ch & b){
		clicked = clientof(t);
		clickms = msec();
	}
	moved = (con == NULL || con->confine) && (sx != toldx || sy != toldy);
	if(moved){
		toldx = sx;
		toldy = sy;
	}
	wl_resource_for_each(p, &pointers){
		if(wl_resource_get_client(p) != clientof(t))
			continue;
		if(moved)
			wl_pointer_send_motion(p, ms, wl_fixed_from_double(sx), wl_fixed_from_double(sy));
		for(i = 0; i < 3; i++)
			if(ch & (1<<i))
				wl_pointer_send_button(p, wl_display_next_serial(dpy), ms, code[i],
					b & (1<<i) ? WL_POINTER_BUTTON_STATE_PRESSED : WL_POINTER_BUTTON_STATE_RELEASED);
		if(b & (8|16)){
			i = b & 8 ? -1 : 1;
			if(wl_resource_get_version(p) >= WL_POINTER_AXIS_SOURCE_SINCE_VERSION){
				wl_pointer_send_axis_source(p, WL_POINTER_AXIS_SOURCE_WHEEL);
				wl_pointer_send_axis_discrete(p, WL_POINTER_AXIS_VERTICAL_SCROLL, i);
			}
			wl_pointer_send_axis(p, ms, WL_POINTER_AXIS_VERTICAL_SCROLL, wl_fixed_from_int(15*i));
		}
		ptrframe(p);
	}
	buttons = b & 7;
}

/* The pointer scrolls by dx dy, in 1/256 as wl_fixed_t is: where it is, so
 * a mouse message came before. */
static void
onscroll(Surf *s, int dx, int dy, int source, uint32_t ms)
{
	static int moving[2], part[2];	/* by wl_pointer's axis: down, right */
	struct wl_resource *p;
	int a, v, stop, d[2] = { dy, dx }, n[2] = { 0, 0 };

	stop = dx == 0 && dy == 0;
	if(source == WL_POINTER_AXIS_SOURCE_WHEEL)	/* whole notches, for those that count them */
		for(a = 0; a < 2; a++){
			part[a] += d[a];
			n[a] = part[a]/(15*256);
			part[a] -= n[a]*15*256;
		}
	if(s && msub && rootof(msub) == s)
		wl_resource_for_each(p, &pointers){
			if(wl_resource_get_client(p) != clientof(msub))
				continue;
			v = wl_resource_get_version(p);
			if(v >= WL_POINTER_AXIS_SOURCE_SINCE_VERSION)
				wl_pointer_send_axis_source(p, source);
			for(a = 0; a < 2; a++){
				if(stop && moving[a] && v >= WL_POINTER_AXIS_STOP_SINCE_VERSION)
					wl_pointer_send_axis_stop(p, ms, a);
				if(d[a] == 0)
					continue;
				if(n[a] && v >= WL_POINTER_AXIS_DISCRETE_SINCE_VERSION)
					wl_pointer_send_axis_discrete(p, a, n[a]);
				wl_pointer_send_axis(p, ms, a, d[a]);
			}
			ptrframe(p);
		}
	for(a = 0; a < 2; a++)
		moving[a] = !stop && (moving[a] || d[a]) && source != WL_POINTER_AXIS_SOURCE_WHEEL;
}

/* ---- the pointer held by a program, and how far the mouse moves ----
 * Only while the pointer is in its window and that has the keyboard: with
 * another window current the pointer is free. p9wm holds it ("lock"). */

static void
freecon(Con *c)
{
	if(c == con){
		con = NULL;
		tell("lock 0 0 0 0 0 0");
	}
}

/* c's region is new, or it is in force now. */
static void
tellcon(Con *c)
{
	Surf *r;
	Box g, b;
	pixman_box32_t *e;
	int k, ox, oy;

	r = rootof(c->s);
	b = (Box){0, 0, 1<<20, 1<<20};		/* p9wm cuts it to the window */
	if(c->in || c->s != r){
		k = kof(r);
		g = geomof(r);
		origin(c->s, &ox, &oy);
		b = (Box){0, 0, c->s->w, c->s->h};
		if(c->in){
			e = pixman_region32_extents(c->in);
			if(e->x1 > b.x0) b.x0 = e->x1;
			if(e->y1 > b.y0) b.y0 = e->y1;
			if(e->x2 < b.x1) b.x1 = e->x2;
			if(e->y2 < b.y1) b.y1 = e->y2;
		}
		b.x0 = px(b.x0 + ox, k) - px(g.x0, k);
		b.x1 = px(b.x1 + ox, k) - px(g.x0, k);
		b.y0 = px(b.y0 + oy, k) - px(g.y0, k);
		b.y1 = px(b.y1 + oy, k) - px(g.y0, k);
	}
	tell("lock %d %d %d %d %d %d", r->id, c->confine ? 2 : 1, b.x0, b.y0, b.x1, b.y1);
}

static int
mayhold(Con *c)
{
	if(c->dead || c->s == NULL || c->s != msub || kfocus == NULL || kfocus->top == NULL || rootof(msub) != kfocus)
		return 0;
	if(c == con && !c->confine)
		return 1;
	return c->in == NULL || pixman_region32_contains_point(c->in, floor(msx), floor(msy), NULL);
}

static void
checkcon(void)
{
	Con *c;

	if(con && !mayhold(con)){
		c = con;
		freecon(c);
		if(c->oneshot)
			c->dead = 1;
		if(c->confine)
			zwp_confined_pointer_v1_send_unconfined(c->res);
		else
			zwp_locked_pointer_v1_send_unlocked(c->res);
	}
	if(con)
		return;
	wl_list_for_each(c, &cons, link)
		if(mayhold(c)){
			con = c;
			tellcon(c);
			if(c->confine)
				zwp_confined_pointer_v1_send_confined(c->res);
			else
				zwp_locked_pointer_v1_send_locked(c->res);
			return;
		}
}

static void
congone(struct wl_resource *r)
{
	Con *c = wl_resource_get_user_data(r);
	Surf *s;
	Box g;
	int k, ox, oy;

	if(c == con){
		freecon(c);
		if(c->hinted && c->s){
			s = rootof(c->s);
			k = kof(s);
			g = geomof(s);
			origin(c->s, &ox, &oy);
			tell("warp %d %d %d", s->id, (int)floor((c->hx + ox)*k/One) - px(g.x0, k),
				(int)floor((c->hy + oy)*k/One) - px(g.y0, k));
		}
	}
	wl_list_remove(&c->link);
	freeregion(c->in);
	free(c);
	checkcon();
}

static void
setconin(Con *c, struct wl_resource *region)
{
	freeregion(c->in);
	c->in = NULL;
	if(region == NULL)
		return;
	NEW(c->in);
	pixman_region32_init(c->in);
	pixman_region32_copy(c->in, wl_resource_get_user_data(region));
}

/* At once, though it should wait for the surface's commit. */
static void
con_region(struct wl_client *cl, struct wl_resource *r, struct wl_resource *region)
{
	Con *c = wl_resource_get_user_data(r);

	(void)cl;
	setconin(c, region);
	checkcon();
	if(c == con)
		tellcon(c);
}

static void
con_hint(struct wl_client *cl, struct wl_resource *r, wl_fixed_t x, wl_fixed_t y)
{
	Con *c = wl_resource_get_user_data(r);

	(void)cl;
	c->hx = wl_fixed_to_double(x);
	c->hy = wl_fixed_to_double(y);
	c->hinted = c->s && c->hx >= 0 && c->hy >= 0 && c->hx < c->s->w && c->hy < c->s->h;
}

static const struct zwp_locked_pointer_v1_interface locked_impl = { destroyreq, con_hint, con_region };
static const struct zwp_confined_pointer_v1_interface confined_impl = { destroyreq, con_region };

static void
hold(struct wl_client *cl, struct wl_resource *r, uint32_t id, struct wl_resource *sr,
	struct wl_resource *region, uint32_t life, int confine)
{
	Surf *s = wl_resource_get_user_data(sr);
	Con *c;

	wl_list_for_each(c, &cons, link)
		if(c->s == s && !c->dead){
			wl_resource_post_error(r, ZWP_POINTER_CONSTRAINTS_V1_ERROR_ALREADY_CONSTRAINED,
				"the pointer is constrained to this surface already");
			return;
		}
	NEW(c);
	c->res = confine ? mkres(cl, &zwp_confined_pointer_v1_interface, wl_resource_get_version(r), id, &confined_impl, c, congone)
		: mkres(cl, &zwp_locked_pointer_v1_interface, wl_resource_get_version(r), id, &locked_impl, c, congone);
	if(c->res == NULL){
		free(c);
		return;
	}
	c->s = s;
	c->confine = confine;
	c->oneshot = life == ZWP_POINTER_CONSTRAINTS_V1_LIFETIME_ONESHOT;
	setconin(c, region);
	wl_list_insert(&cons, &c->link);
	checkcon();
}

static void
con_lock(struct wl_client *c, struct wl_resource *r, uint32_t id, struct wl_resource *s,
	struct wl_resource *p, struct wl_resource *region, uint32_t life)
{
	(void)p;
	hold(c, r, id, s, region, life, 0);
}

static void
con_confine(struct wl_client *c, struct wl_resource *r, uint32_t id, struct wl_resource *s,
	struct wl_resource *p, struct wl_resource *region, uint32_t life)
{
	(void)p;
	hold(c, r, id, s, region, life, 1);
}

static const struct zwp_pointer_constraints_v1_interface cons_impl = { destroyreq, con_lock, con_confine };

static void
relgone(struct wl_resource *r)
{
	wl_list_remove(wl_resource_get_link(r));
	if(wl_list_empty(&relptrs))
		tell("relative 0");
}

static const struct zwp_relative_pointer_v1_interface rel_impl = { destroyreq };

static void
rel_get(struct wl_client *c, struct wl_resource *r, uint32_t id, struct wl_resource *p)
{
	struct wl_resource *n;

	(void)p;
	n = mkres(c, &zwp_relative_pointer_v1_interface, wl_resource_get_version(r), id, &rel_impl, NULL, relgone);
	if(n == NULL)
		return;
	if(wl_list_empty(&relptrs))
		tell("relative 1");
	wl_list_insert(&relptrs, wl_resource_get_link(n));
}

static const struct zwp_relative_pointer_manager_v1_interface relmgr_impl = { destroyreq, rel_get };

/* The mouse moved by dx dy, or ux uy without acceleration, in 1/256. Unless the
 * pointer is locked "mouse" follows, and is of the same frame. */
static void
onmoved(int dx, int dy, int ux, int uy, uint32_t ms)
{
	struct wl_resource *r;
	uint64_t us;

	if(msub == NULL || drag.on)
		return;
	us = (uint64_t)ms*1000;
	wl_resource_for_each(r, &relptrs)
		if(wl_resource_get_client(r) == clientof(msub))
			zwp_relative_pointer_v1_send_relative_motion(r, us>>32, us, dx, dy, ux, uy);
	if(con && !con->confine)
		wl_resource_for_each(r, &pointers)
			if(wl_resource_get_client(r) == clientof(msub))
				ptrframe(r);
}

/* ---- roles ---- */

static void arrange(int);
static void tellawake(Surf*);

static void
unmap(Surf *s)
{
	if(s->mapped || s->sentnew)
		tell("del %d", s->id);
	free(s->takes);
	s->takes = NULL;
	settree(s, NULL, 0);
	s->tw = s->th = 0;
	s->mapped = s->sentnew = s->configured = s->awake = 0;
	if(s->role == Layer)
		arrange(s->lout);
	if(s->map)
		munmap(s->map, (size_t)4*s->mw*s->mh);
	s->map = NULL;
	if(kfocus == s)
		setkfocus(NULL);
	if(msub && rootof(msub) == s)
		setmsub(NULL, 0, 0);
}

/* Its name says that the program isn't a native one. */
static void
telltitle(Surf *s)
{
	if(s->title && s->title[0])
		tell("title %d p9wl %.1000s", s->id, s->title);
	else
		tell("title %d p9wl", s->id);
}

/* Tell a toplevel its size and state. */
static void
conftop(Surf *s)
{
	struct wl_array a;
	uint32_t *p;
	int v;

	if(s->top == NULL || s->xdg == NULL || s->cw == 0)
		return;
	wl_array_init(&a);
	v = wl_resource_get_version(s->top);
#define ADD(x) if((p = wl_array_add(&a, sizeof *p)) != NULL) *p = (x)
	if(kfocus == s)
		ADD(XDG_TOPLEVEL_STATE_ACTIVATED);
	if(s->full)
		ADD(XDG_TOPLEVEL_STATE_FULLSCREEN);
	if(s->max)
		ADD(XDG_TOPLEVEL_STATE_MAXIMIZED);
	if(v >= XDG_TOPLEVEL_STATE_TILED_LEFT_SINCE_VERSION){	/* fill it exactly */
		ADD(XDG_TOPLEVEL_STATE_TILED_LEFT);
		ADD(XDG_TOPLEVEL_STATE_TILED_RIGHT);
		ADD(XDG_TOPLEVEL_STATE_TILED_TOP);
		ADD(XDG_TOPLEVEL_STATE_TILED_BOTTOM);
	}else if(!s->max)
		ADD(XDG_TOPLEVEL_STATE_MAXIMIZED);
	/* on a desktop a new window has the size it likes: see ownsize */
	v = desks && !s->mapped && !s->max && !s->full;
	xdg_toplevel_send_configure(s->top, v ? 0 : s->cw, v ? 0 : s->ch, &a);
	wl_array_release(&a);
	xdg_surface_send_configure(s->xdg, s->conf = wl_display_next_serial(dpy));
	s->configured = 1;
}

#define L ZWLR_LAYER_SURFACE_V1_ANCHOR_LEFT
#define R ZWLR_LAYER_SURFACE_V1_ANCHOR_RIGHT
#define T ZWLR_LAYER_SURFACE_V1_ANCHOR_TOP
#define B ZWLR_LAYER_SURFACE_V1_ANCHOR_BOTTOM

/* The edge a layer surface keeps clear, 0 for none. */
static uint32_t
zoneedge(Surf *s)
{
	uint32_t a;

	if(s->zone <= 0)
		return 0;
	a = s->anchor;
	if(s->edge && (a & s->edge))
		return s->edge;
	switch(a){
	case L: case R: case T: case B:
		return a;
	case L|T|B:	return L;
	case R|T|B:	return R;
	case T|L|R:	return T;
	case B|L|R:	return B;
	}
	return 0;
}

/* Layer surface s in pixels, on the screen: up to the monitor's edges. */
static Box
layerbox(Surf *s)
{
	Out *o;
	Box b;

	b = pxbox((Box){s->ox, s->oy, s->ox + s->ow, s->oy + s->oh}, kof(s));
	if(s->lout >= nout)
		return b;
	o = outs[s->lout];
	if(o->k != One){	/* sizes were rounded */
		if(s->ox + s->ow == o->lw)
			b.x1 = o->w;
		if(s->oy + s->oh == o->lh)
			b.y1 = o->h;
	}
	return (Box){b.x0 + o->x, b.y0 + o->y, b.x1 + o->x, b.y1 + o->y};
}

static void
tellover(Surf *s)
{
	Box b;

	b = s->role == Layer ? layerbox(s) : pxbox((Box){s->ox, s->oy, s->ox + s->ow, s->oy + s->oh}, kof(s));
	tell("over %d %d %d %d %d %d %d %d", s->id, b.x0, b.y0, b.x1-b.x0, b.y1-b.y0,
		s->role == Layer ? (int)s->kbd : s->grab, s->pparent ? s->pparent->id : 0,
		s->role == Icon ? 2 : s->role == Layer && s->under);
}

/* Where s and its subsurfaces take the mouse (as pick has it), into g. */
static void
takes(Surf *s, int x, int y, pixman_region32_t *g)
{
	Surf *k;
	pixman_region32_t r;

	wl_list_for_each(k, &s->kids, klink)
		takes(k, clampadd(x, k->sx), clampadd(y, k->sy), g);
	if(!hascontent(s))
		return;
	pixman_region32_init_rect(&r, 0, 0, s->w, s->h);
	if(s->in)
		pixman_region32_intersect(&r, &r, s->in);
	pixman_region32_translate(&r, x, y);
	pixman_region32_union(g, g, &r);
	pixman_region32_fini(&r);
}

/* Tell p9wm where overlay s takes the mouse, if that is new: a click beside
 * it is for what is below. */
static void
telltakes(Surf *s)
{
	enum { Most = 256 };
	pixman_region32_t g;
	pixman_box32_t *b;
	Box o;
	char *m;
	int i, n, k, len;

	if(s->role != Popup && s->role != Layer || !s->mapped)
		return;
	o = s->role == Popup ? geomof(s) : (Box){0, 0, s->ow, s->oh};
	k = kof(s);
	pixman_region32_init(&g);
	takes(s, 0, 0, &g);
	pixman_region32_translate(&g, -o.x0, -o.y0);
	pixman_region32_intersect_rect(&g, &g, 0, 0, s->ow, s->oh);
	b = pixman_region32_rectangles(&g, &n);
	if(n > Most){		/* too fine: all round them */
		b = pixman_region32_extents(&g);
		n = 1;
	}
	m = NULL;
	if(n != 1 || b->x1 > 0 || b->y1 > 0 || b->x2 < s->ow || b->y2 < s->oh){
		m = malloc(16 + 48*n);
		if(m == NULL){
			pixman_region32_fini(&g);
			return;
		}
		len = sprintf(m, "%d", n);
		for(i = 0; i < n; i++)
			len += sprintf(m+len, " %d %d %d %d", px(b[i].x1, k), px(b[i].y1, k),
				b[i].x2 < s->ow ? px(b[i].x2, k) : 1<<20,	/* the last pixels: see layerbox */
				b[i].y2 < s->oh ? px(b[i].y2, k) : 1<<20);
	}
	pixman_region32_fini(&g);
	if(m == NULL ? s->takes == NULL : s->takes && strcmp(m, s->takes) == 0){
		free(m);
		return;
	}
	free(s->takes);
	s->takes = m;
	tell("takes %d %s", s->id, m ? m : "-1");
}

/* Place a layer surface in b, part of a monitor: from its corner, in a
 * program's sizes, as ox and oy are. */
static void
placelayer(Surf *s, Box b)
{
	int x, y, w, h;
	uint32_t a;

	a = s->anchor;
	w = s->lw ? s->lw : b.x1-b.x0 - s->ml - s->mr;
	h = s->lh ? s->lh : b.y1-b.y0 - s->mt - s->mb;
	if(w < 1) w = 1;
	if(h < 1) h = 1;
	if((a & (L|R)) == L)
		x = b.x0 + s->ml;
	else if((a & (L|R)) == R)
		x = b.x1 - w - s->mr;
	else
		x = b.x0 + (b.x1-b.x0 - w)/2;
	if((a & (T|B)) == T)
		y = b.y0 + s->mt;
	else if((a & (T|B)) == B)
		y = b.y1 - h - s->mb;
	else
		y = b.y0 + (b.y1-b.y0 - h)/2;
	if(s->reconf || w != s->ow || h != s->oh){
		zwlr_layer_surface_v1_send_configure(s->layer, wl_display_next_serial(dpy), w, h);
		s->reconf = 0;
	}
	if(s->mapped && (x != s->ox || y != s->oy || w != s->ow || h != s->oh)){
		s->ox = x; s->oy = y; s->ow = w; s->oh = h;
		tellover(s);
	}
	s->ox = x; s->oy = y; s->ow = w; s->oh = h;
}

/* Place all layer surfaces of monitor n: first those that keep an edge
 * clear (bars), the oldest outermost; then the others in what is left. */
static void
arrange(int n)
{
	Surf *s;
	Out *o;
	Box b, full;
	int d;

	if(n < 0 || n >= nout)
		return;
	o = outs[n];
	full = (Box){0, 0, o->lw, o->lh};
	b = full;
	wl_list_for_each_reverse(s, &surfs, link){
		if(s->role != Layer || s->layer == NULL || !s->configured || s->lout != n || zoneedge(s) == 0)
			continue;
		placelayer(s, b);
		d = s->zone;
		switch(zoneedge(s)){
		case L:	b.x0 += d + s->ml; break;
		case R:	b.x1 -= d + s->mr; break;
		case T:	b.y0 += d + s->mt; break;
		case B:	b.y1 -= d + s->mb; break;
		}
		if(b.x1 - b.x0 < 100 || b.y1 - b.y0 < 100)
			b = full;	/* nonsense: leave room for windows */
	}
	wl_list_for_each_reverse(s, &surfs, link)
		if(s->role == Layer && s->layer && s->configured && s->lout == n && zoneedge(s) == 0)
			placelayer(s, s->zone < 0 ? full : b);
	b.x1 = b.x1 == o->lw ? o->w : px(b.x1, o->k);
	b.y1 = b.y1 == o->lh ? o->h : px(b.y1, o->k);
	b = (Box){o->x + px(b.x0, o->k), o->y + px(b.y0, o->k), o->x + b.x1, o->y + b.y1};
	if(memcmp(&b, &o->use, sizeof b) != 0){
		o->use = b;
		tell("use %d %d %d %d %d", n, b.x0, b.y0, b.x1, b.y1);
	}
}
#undef L
#undef R
#undef T
#undef B

static void
conflayer(Surf *s)
{
	if(s->lout >= nout)
		s->lout = 0;
	if(nout == 0)
		return;
	s->configured = s->reconf = 1;
	arrange(s->lout);
}

/* On a desktop: the client knows what size we want, and yet has another. */
static void
ownsize(Surf *s)
{
	Box g;
	int w, h;

	g = geomof(s);
	w = g.x1 - g.x0;
	h = g.y1 - g.y0;
	if(!desks || s->acked != s->conf || w == s->cw && h == s->ch || w == s->aw && h == s->ah)
		return;
	s->aw = w;
	s->ah = h;
	tell("ask %d 0 size %d %d", s->id, px(w, kof(s)), px(h, kof(s)));
}

static void
rolecommit(Surf *s)
{
	Box g;

	if(s->on == NULL && s->role != None)
		tellscale(s);
	/* the role stays when its objects are gone (SDL hides a window so) */
	if(s->role == Toplevel && (s->top == NULL || s->xdg == NULL)
	|| s->role == Popup && (s->pop == NULL || s->xdg == NULL)
	|| s->role == Layer && s->layer == NULL
	|| s->role == Icon && s != drag.icon)
		return;
	switch(s->role){
	case Toplevel:
		if(!hascontent(s)){
			if(s->mapped)
				unmap(s);
			else if(!s->sentnew){	/* the first commit: get a window; its size comes back */
				s->sentnew = 1;
				tell("new %d", s->id);
				telltitle(s);
				tellawake(s);
				if(s->wantfull)
					tell("full %d 1", s->id);
				if(s->wantmax && desks)
					tell("ask %d 0 max 1", s->id);
			}
			return;
		}
		s->mapped = s->sentnew;
		ownsize(s);
		break;
	case Popup:
	case Layer:
	case Icon:
		if(!hascontent(s)){
			if(s->mapped)
				unmap(s);
			if(s->role == Icon)
				return;
			if(!s->configured && s->role == Layer)
				conflayer(s);
			else if(!s->configured){
				xdg_popup_send_configure(s->pop, s->ox, s->oy, s->ow, s->oh);
				xdg_surface_send_configure(s->xdg, wl_display_next_serial(dpy));
				s->configured = 1;
			}
			return;
		}
		g = geomof(s);
		if(!s->mapped || g.x1-g.x0 != s->ow || g.y1-g.y0 != s->oh){
			s->mapped = 1;
			s->ow = g.x1 - g.x0;
			s->oh = g.y1 - g.y0;
			tellover(s);
		}
		break;
	}
}

static void
sendcursor(Surf *s)
{
	void *p;
	int fd, w, h, k;
	double f;
	pixman_image_t *d;

	if(s && s->db){		/* we can't read it: the arrow */
		tell("cursor");
		return;
	}
	if(s == NULL || s->pix == NULL){
		tell("cursor 0 0 0 0");
		return;
	}
	k = msub ? kof(msub) : One;
	w = px(s->w, k);
	h = px(s->h, k);
	if(asis(s, k)){		/* cut, if too large */
		if(w > 64) w = 64;
		if(h > 64) h = 64;
	}else if((f = 64./(w > h ? w : h)) < 1){
		k *= f;
		w = px(s->w, k);
		h = px(s->h, k);
	}
	if(w < 1) w = 1;
	if(h < 1) h = 1;
	fd = mkmem(4*w*h, &p);
	if(fd < 0)
		return;
	d = pixman_image_create_bits(PIXMAN_a8r8g8b8, w, h, p, 4*w);
	paint(s, d, 0, 0, 0, 0, k, PIXMAN_OP_SRC);
	pixman_image_unref(d);
	munmap(p, 4*w*h);
	sendfd(fd, "cursor %d %d %d %d", w, h, px(curhx, k), px(curhy, k));
	close(fd);
}

/* ---- wl_surface ---- */

void
nop(struct wl_client *c, struct wl_resource *r)
{
	(void)c; (void)r;
}

void
destroyreq(struct wl_client *c, struct wl_resource *r)
{
	(void)c;
	wl_resource_destroy(r);
}

static void
setbuf_(Surf *s, struct wl_resource *b)
{
	if(s->buf)
		wl_list_remove(&s->bufgone.link);
	s->buf = b;
	if(b)
		wl_resource_add_destroy_listener(b, &s->bufgone);
}

static void
bufgone(struct wl_listener *l, void *data)
{
	Surf *s;

	(void)data;
	s = wl_container_of(l, s, bufgone);
	setbuf_(s, NULL);
}

/* Only what is dragged moves so. */
static void
s_offset(struct wl_client *c, struct wl_resource *r, int32_t x, int32_t y)
{
	Surf *s = wl_resource_get_user_data(r);

	(void)c;
	if(s->role != Icon || x == 0 && y == 0)
		return;
	s->ox = clampadd(s->ox, x);
	s->oy = clampadd(s->oy, y);
	if(s->mapped)
		tellover(s);
}

static void
s_attach(struct wl_client *c, struct wl_resource *r, struct wl_resource *b, int32_t x, int32_t y)
{
	Surf *s = wl_resource_get_user_data(r);

	setbuf_(s, b);
	s->attached = 1;
	s_offset(c, r, x, y);
}

static void
s_damage(struct wl_client *c, struct wl_resource *r, int32_t x, int32_t y, int32_t w, int32_t h)
{
	Surf *s = wl_resource_get_user_data(r);

	(void)c;
	if(w > 0 && h > 0)	/* clients send INT32_MAX for "all" */
		addbox(&s->dmg, clampadd(x, 0), clampadd(y, 0), clampadd(x, w), clampadd(y, h));
}

static void
s_bdamage(struct wl_client *c, struct wl_resource *r, int32_t x, int32_t y, int32_t w, int32_t h)
{
	Surf *s = wl_resource_get_user_data(r);

	(void)c;
	if(w > 0 && h > 0)
		addbox(&s->bdmg, clampadd(x, 0), clampadd(y, 0), clampadd(x, w), clampadd(y, h));
}

void
unlinkres(struct wl_resource *r)
{
	wl_list_remove(wl_resource_get_link(r));
}

static void
s_frame(struct wl_client *c, struct wl_resource *r, uint32_t id)
{
	Surf *s = wl_resource_get_user_data(r);
	struct wl_resource *cb;

	cb = wl_resource_create(c, &wl_callback_interface, 1, id);
	if(cb == NULL){
		wl_client_post_no_memory(c);
		return;
	}
	wl_resource_set_implementation(cb, NULL, NULL, unlinkres);
	wl_list_insert(s->pframes.prev, wl_resource_get_link(cb));
}

static void
s_opaque(struct wl_client *c, struct wl_resource *r, struct wl_resource *g)
{
	(void)c; (void)r; (void)g;
}

static void
s_input(struct wl_client *c, struct wl_resource *r, struct wl_resource *g)
{
	Surf *s = wl_resource_get_user_data(r);

	(void)c;
	freeregion(s->pin);
	s->pin = NULL;
	s->inset = 1;
	if(g){
		NEW(s->pin);
		pixman_region32_init(s->pin);
		pixman_region32_copy(s->pin, wl_resource_get_user_data(g));
	}
}

static const struct wl_buffer_interface dbuf_impl = { destroyreq };

/* Show the client's dmabuf; it is released when p9wm is done with it. */
static void
takedbuf(Surf *s, Dbuf *d, Box *b)
{
	if(!hascontent(s) || b->x1 <= b->x0)
		*b = (Box){0, 0, 1<<20, 1<<20};
	free(s->pix);
	s->pix = NULL;
	freepart(s);
	s->bw = d->w;
	s->bh = d->h;
	d->owed = 1;
	setdb(s, d);
}

/* Copy the damage from the client's buffer; it gets it back at once. */
static void
takebuf(Surf *s, struct wl_resource *buf, Box *b)
{
	struct wl_shm_buffer *m;
	uint32_t *src, *dst, f;
	int w, h, st, x, y;
	char *data;

	m = wl_shm_buffer_get(buf);
	if(m == NULL)
		return;
	w = wl_shm_buffer_get_width(m);
	h = wl_shm_buffer_get_height(m);
	st = wl_shm_buffer_get_stride(m);
	f = wl_shm_buffer_get_format(m);
	if(w <= 0 || h <= 0 || w > 16384 || h > 16384 || st < 4*w)	/* libwayland lets st == w pass */
		return;
	if(s->pix == NULL || w != s->bw || h != s->bh){
		free(s->pix);
		s->pix = xcalloc((size_t)4*w*h);
		*b = (Box){0, 0, w, h};
		s->bw = w;
		s->bh = h;
	}
	wl_shm_buffer_begin_access(m);
	data = wl_shm_buffer_get_data(m);
	for(y = b->y0 < 0 ? 0 : b->y0; y < b->y1 && y < h; y++){
		src = (uint32_t*)(data + (size_t)y*st);
		dst = s->pix + (size_t)y*w;
		x = b->x0 < 0 ? 0 : b->x0;
		if(f == WL_SHM_FORMAT_XRGB8888)
			for(; x < b->x1 && x < w; x++)
				dst[x] = src[x] | 0xFF000000;
		else if(x < (b->x1 < w ? b->x1 : w))
			memcpy(dst+x, src+x, 4*((b->x1 < w ? b->x1 : w) - x));
	}
	wl_shm_buffer_end_access(m);
	addbox(&s->pstale, b->x0, b->y0, b->x1, b->y1);
	setdb(s, NULL);
}

/* The size s has now: its buffer's, or what the viewport says. */
static int
viewsize(Surf *s)
{
	View *v;
	int whole;

	v = &s->view;
	if(v->dw >= 0){
		s->w = v->dw;
		s->h = v->dh;
	}else if(v->w >= 0){
		s->w = v->w;
		s->h = v->h;
	}else{		/* not divisible: an error, but older programs do it */
		s->w = (s->bw + s->bs-1)/s->bs;
		s->h = (s->bh + s->bs-1)/s->bs;
	}
	whole = v->dw >= 0 || v->w < 0 || s->w == v->w && s->h == v->h;
	if(v->w < 0){
		v->x = v->y = 0;
		v->w = s->bw;
		v->h = s->bh;
	}else{
		v->x *= s->bs;
		v->y *= s->bs;
		v->w *= s->bs;
		v->h *= s->bs;
	}
	if(v->x + v->w > s->bw || v->y + v->h > s->bh){
		if(s->viewres)
			wl_resource_post_error(s->viewres, WP_VIEWPORT_ERROR_OUT_OF_BUFFER, "source outside the buffer");
		return -1;
	}
	if(!whole){
		if(s->viewres)
			wl_resource_post_error(s->viewres, WP_VIEWPORT_ERROR_BAD_SIZE, "size not whole");
		return -1;
	}
	return 0;
}

static void
apply(Surf *s, Commit *m)
{
	Surf *root;
	Box b;
	View old;
	int x, y, ow, oh, k, same;

	/* what changed, in the buffer */
	b = m->bdmg;
	if(m->dmg.x1 > m->dmg.x0){
		if(m->view.w >= 0 || m->view.dw >= 0)
			b = (Box){0, 0, 1<<20, 1<<20};
		else
			addbox(&b, clampmul(m->dmg.x0, m->bs), clampmul(m->dmg.y0, m->bs), clampmul(m->dmg.x1, m->bs), clampmul(m->dmg.y1, m->bs));
	}
	ow = s->w;
	oh = s->h;
	old = s->view;
	if(m->attached){
		if(m->db){
			takedbuf(s, m->db, &b);
			if(m->rel.t){
				m->db->rel = realloc(m->db->rel, (m->db->nrel+1)*sizeof m->rel);
				if(m->db->rel == NULL)
					exit(1);
				m->db->rel[m->db->nrel++] = m->rel;
				m->rel.t = NULL;
				m->db->owed = 0;
			}
		}else if(m->shm){
			takebuf(s, m->shm, &b);
			wl_buffer_send_release(m->shm);
		}else{
			free(s->pix);
			s->pix = NULL;
			setdb(s, NULL);
			s->bw = s->bh = 0;
		}
	}
	s->view = m->view;
	s->bs = m->bs;
	if(m->inset){
		freeregion(s->in);
		s->in = m->in;
		m->in = NULL;
	}
	if(hascontent(s)){
		if(viewsize(s) < 0)
			s->view = (View){0, 0, s->w = s->bw, s->h = s->bh, -1, -1};
	}else
		s->w = s->h = 0;
	/* and on the screen; what a shrinking subsurface uncovers changes too */
	k = kof(s);
	same = memcmp(&old, &s->view, sizeof old) == 0;
	if(s->w != ow || s->h != oh || !asis(s, k) && (b.x1 > b.x0 || !same))
		b = (Box){0, 0, px(s->w > ow ? s->w : ow, k), px(s->h > oh ? s->h : oh, k)};
	wl_list_insert_list(s->frames.prev, &m->frames);
	wl_list_init(&m->frames);
	if(!wl_list_empty(&s->frames))
		armframe();
	if(s->role == Cursorrole){
		if(cursurf == s->res)
			sendcursor(s);
		return;
	}
	rolecommit(s);
	root = rootof(s);
	telltakes(root);
	origin(s, &x, &y);
	if(b.x1 > b.x0)
		compose(root, (Box){clampadd(b.x0, px(x, k)), clampadd(b.y0, px(y, k)), clampadd(b.x1, px(x, k)), clampadd(b.y1, px(y, k))});
}

/* Forget m, made or not. */
static void
freecommit(Commit *m)
{
	struct wl_resource *c, *n;

	wl_list_remove(&m->link);
	if(m->ev)
		wl_event_source_remove(m->ev);
	if(m->evfd >= 0)
		close(m->evfd);
	signalpoint(&m->rel, -1);	/* if apply didn't take it */
	freeregion(m->in);
	wl_resource_for_each_safe(c, n, &m->frames)
		wl_resource_destroy(c);
	if(m->db){
		m->db->attached--;
		dbcheck(m->db);
	}
	free(m);
}

/* Make s's waiting commits, up to the first whose picture isn't drawn. */
static void
runcommits(Surf *s, int all)
{
	Commit *m;

	while(!wl_list_empty(&s->waiting)){
		m = wl_container_of(s->waiting.next, m, link);
		if(m->evfd >= 0 && !all)
			break;
		apply(s, m);
		freecommit(m);
	}
}

static int
ondrawn(int fd, uint32_t mask, void *data)
{
	Commit *m = data;

	(void)fd; (void)mask;
	wl_event_source_remove(m->ev);
	m->ev = NULL;
	close(m->evfd);
	m->evfd = -1;
	runcommits(m->s, 0);
	return 0;
}

/* Have m wait for p. */
static void
waitfor(Commit *m, Point *p)
{
	uint64_t now;

	if(p->t && !(drmSyncobjQuery(drmfd, &p->t->handle, &now, 1) == 0 && now >= p->n)){
		m->evfd = eventfd(0, EFD_CLOEXEC|EFD_NONBLOCK);
		if(m->evfd >= 0 && drmSyncobjEventfd(drmfd, p->t->handle, p->n, m->evfd, 0) == 0)
			m->ev = wl_event_loop_add_fd(loop, m->evfd, WL_EVENT_READABLE, ondrawn, m);
		if(m->ev == NULL && m->evfd >= 0){
			close(m->evfd);
			m->evfd = -1;
		}
	}
	freepoint(p);
}

/* The explicit sync of a commit is as the protocol wants it. */
static int
goodsync(Surf *s, int isdb)
{
#ifdef SYNCOBJ
	int err;
	const char *why;

	if(s->syncres == NULL)
		return 1;
	err = 0;
	if((s->acq.t || s->rel.t) && !(s->attached && s->buf)){
		err = WP_LINUX_DRM_SYNCOBJ_SURFACE_V1_ERROR_NO_BUFFER;
		why = "points without a buffer";
	}else if(!(s->attached && s->buf))
		return 1;
	else if(!isdb){
		err = WP_LINUX_DRM_SYNCOBJ_SURFACE_V1_ERROR_UNSUPPORTED_BUFFER;
		why = "only dmabufs have explicit sync";
	}else if(s->acq.t == NULL){
		err = WP_LINUX_DRM_SYNCOBJ_SURFACE_V1_ERROR_NO_ACQUIRE_POINT;
		why = "no acquire point";
	}else if(s->rel.t == NULL){
		err = WP_LINUX_DRM_SYNCOBJ_SURFACE_V1_ERROR_NO_RELEASE_POINT;
		why = "no release point";
	}else if(s->acq.t == s->rel.t && s->acq.n >= s->rel.n){
		err = WP_LINUX_DRM_SYNCOBJ_SURFACE_V1_ERROR_CONFLICTING_POINTS;
		why = "released before it is drawn";
	}
	if(err)
		wl_resource_post_error(s->syncres, err, "%s", why);
	return err == 0;
#else
	return 1;
#endif
}

static void
s_commit(struct wl_client *c, struct wl_resource *r)
{
	Surf *s = wl_resource_get_user_data(r);
	Commit *m;
	int isdb;

	(void)c;
	isdb = s->buf && wl_resource_instance_of(s->buf, &wl_buffer_interface, &dbuf_impl);
	if(!goodsync(s, isdb))
		return;
	if(s->attached && s->buf && !s->configured && (s->xdg || s->layer)
	&& (s->role == Toplevel || s->role == Popup || s->role == Layer)){
		wl_resource_post_error(s->xdg ? s->xdg : s->layer,
			s->xdg ? XDG_SURFACE_ERROR_UNCONFIGURED_BUFFER : 0,
			"buffer committed before the first configure");
		return;
	}
	NEW(m);
	m->s = s;
	m->evfd = -1;
	m->dmg = s->dmg;
	m->bdmg = s->bdmg;
	s->dmg = s->bdmg = (Box){0, 0, 0, 0};
	m->view = s->pview;
	m->bs = s->pbs;
	m->inset = s->inset;
	m->in = s->pin;
	s->inset = 0;
	s->pin = NULL;
	m->attached = s->attached;
	s->attached = 0;
	wl_list_init(&m->frames);
	wl_list_insert_list(&m->frames, &s->pframes);
	wl_list_init(&s->pframes);
	m->rel = s->rel;
	s->rel.t = NULL;
	if(m->attached && isdb){
		m->db = wl_resource_get_user_data(s->buf);
		m->db->attached++;
		waitfor(m, &s->acq);
	}else if(m->attached)
		m->shm = s->buf;
	wl_list_insert(s->waiting.prev, &m->link);
	runcommits(s, m->shm != NULL);	/* its memory is the client's again after this */
	setbuf_(s, NULL);
}

static void
s_int(struct wl_client *c, struct wl_resource *r, int32_t v)
{
	(void)c; (void)r; (void)v;	/* we offer no transform */
}

static void
s_scale(struct wl_client *c, struct wl_resource *r, int32_t v)
{
	Surf *s = wl_resource_get_user_data(r);

	(void)c;
	if(v < 1 || v > 64)
		wl_resource_post_error(r, WL_SURFACE_ERROR_INVALID_SCALE, "bad scale");
	else
		s->pbs = v;
}

static const struct wl_surface_interface surface_impl = {
	.destroy = destroyreq, .attach = s_attach, .damage = s_damage, .frame = s_frame,
	.set_opaque_region = s_opaque, .set_input_region = s_input, .commit = s_commit,
	.set_buffer_transform = s_int, .set_buffer_scale = s_scale, .damage_buffer = s_bdamage,
	.offset = s_offset,
};

static void
unparent(Surf *s)
{
	Surf *root;

	if(s->parent == NULL)
		return;
	root = rootof(s);
	wl_list_remove(&s->klink);
	s->parent = NULL;
	tellawake(root);
	composeall(root);
}

static void
surfgone(struct wl_resource *r)
{
	Surf *s = wl_resource_get_user_data(r), *k, *t;
	struct wl_resource *c, *n;

	while(!wl_list_empty(&s->waiting))
		{
		Commit *m = wl_container_of(s->waiting.next, m, link);
		freecommit(m);
	}
	wl_resource_for_each(c, &inhibitors)
		if(wl_resource_get_user_data(c) == s)
			wl_resource_set_user_data(c, NULL);
	unmap(s);
	if(msub == s)
		setmsub(NULL, 0, 0);
	Con *q;
	wl_list_for_each(q, &cons, link)
		if(q->s == s)
			q->s = NULL;
	if(cursurf == r)
		cursurf = NULL;
	if(drag.over == s)
		dragto(NULL, 0, 0, 0);
	if(drag.icon == s)
		drag.icon = NULL;
	unparent(s);
	wl_list_for_each_safe(k, t, &s->kids, klink){
		wl_list_remove(&k->klink);
		k->parent = NULL;
	}
	wl_list_for_each(k, &surfs, link)
		if(k->pparent == s)
			k->pparent = NULL;
	/* role objects may outlive the surface */
	if(s->subres) wl_resource_set_user_data(s->subres, NULL);
	if(s->xdg) wl_resource_set_user_data(s->xdg, NULL);
	if(s->top) wl_resource_set_user_data(s->top, NULL);
	if(s->pop) wl_resource_set_user_data(s->pop, NULL);
	if(s->layer) wl_resource_set_user_data(s->layer, NULL);
	if(s->viewres) wl_resource_set_user_data(s->viewres, NULL);
	while(!wl_list_empty(&s->feedbacks)){
		struct wl_list *l = s->feedbacks.next;
		wl_list_remove(l);
		wl_list_init(l);
	}
	if(s->syncres) wl_resource_set_user_data(s->syncres, NULL);
	if(s->fracres) wl_resource_set_user_data(s->fracres, NULL);
	freepoint(&s->acq);
	freepoint(&s->rel);
	wl_resource_for_each_safe(c, n, &s->pframes)
		wl_resource_destroy(c);
	wl_resource_for_each_safe(c, n, &s->frames)
		wl_resource_destroy(c);
	setbuf_(s, NULL);
	setdb(s, NULL);
	freepart(s);
	wl_list_remove(&s->link);
	freeregion(s->in);
	freeregion(s->pin);
	free(s->takes);
	free(s->pix);
	free(s->title);
	free(s->app);
	free(s);
}

static void
region_add(struct wl_client *c, struct wl_resource *r, int32_t x, int32_t y, int32_t w, int32_t h)
{
	pixman_region32_t *g = wl_resource_get_user_data(r);

	(void)c;
	if(w > 0 && h > 0)
		pixman_region32_union_rect(g, g, x, y, w, h);
}

static void
region_sub(struct wl_client *c, struct wl_resource *r, int32_t x, int32_t y, int32_t w, int32_t h)
{
	pixman_region32_t *g = wl_resource_get_user_data(r), b;

	(void)c;
	if(w <= 0 || h <= 0)
		return;
	pixman_region32_init_rect(&b, x, y, w, h);
	pixman_region32_subtract(g, g, &b);
	pixman_region32_fini(&b);
}

static void
regiongone(struct wl_resource *r)
{
	freeregion(wl_resource_get_user_data(r));
}

static const struct wl_region_interface region_impl = { destroyreq, region_add, region_sub };

struct wl_resource*
mkres(struct wl_client *c, const struct wl_interface *i, int v, uint32_t id, const void *impl,
	void *data, wl_resource_destroy_func_t gone)
{
	struct wl_resource *r;

	r = wl_resource_create(c, i, v, id);
	if(r == NULL)
		wl_client_post_no_memory(c);
	else
		wl_resource_set_implementation(r, impl, data, gone);
	return r;
}

static void
c_surface(struct wl_client *c, struct wl_resource *r, uint32_t id)
{
	Surf *s;

	NEW(s);
	s->res = mkres(c, &wl_surface_interface, wl_resource_get_version(r), id, &surface_impl, s, surfgone);
	if(s->res == NULL){
		free(s);
		return;
	}
	s->id = nextid++;
	s->bufgone.notify = bufgone;
	wl_list_init(&s->pframes);
	wl_list_init(&s->frames);
	wl_list_init(&s->kids);
	wl_list_init(&s->waiting);
	wl_list_init(&s->feedbacks);
	s->pview = s->view = (View){0, 0, -1, -1, -1, -1};
	s->pbs = s->bs = 1;
	s->lout = -1;
	wl_list_insert(&surfs, &s->link);
}

static void
c_region(struct wl_client *c, struct wl_resource *r, uint32_t id)
{
	pixman_region32_t *g;

	NEW(g);
	pixman_region32_init(g);
	if(mkres(c, &wl_region_interface, wl_resource_get_version(r), id, &region_impl, g, regiongone) == NULL)
		freeregion(g);
}

static const struct wl_compositor_interface compositor_impl = { .create_surface = c_surface, .create_region = c_region };

/* ---- subsurfaces ---- */

static void
subgone(struct wl_resource *r)
{
	Surf *s = wl_resource_get_user_data(r);

	if(s == NULL)
		return;
	s->subres = NULL;
	unparent(s);
}

static void
sub_pos(struct wl_client *c, struct wl_resource *r, int32_t x, int32_t y)
{
	Surf *s = wl_resource_get_user_data(r);

	(void)c;
	if(s == NULL)
		return;
	s->sx = clampadd(x, 0);
	s->sy = clampadd(y, 0);
	composeall(rootof(s));
}

static void
sub_place(Surf *s, struct wl_resource *sib, int above)
{
	Surf *b;

	if(s == NULL || s->parent == NULL)
		return;
	b = wl_resource_get_user_data(sib);
	if(b == s || b->parent != s->parent && b != s->parent)
		return;
	wl_list_remove(&s->klink);
	if(b == s->parent)	/* we don't put anything below the parent */
		wl_list_insert(&s->parent->kids, &s->klink);
	else
		wl_list_insert(above ? &b->klink : b->klink.prev, &s->klink);
}

static void
sub_above(struct wl_client *c, struct wl_resource *r, struct wl_resource *sib)
{
	(void)c;
	sub_place(wl_resource_get_user_data(r), sib, 1);
}

static void
sub_below(struct wl_client *c, struct wl_resource *r, struct wl_resource *sib)
{
	(void)c;
	sub_place(wl_resource_get_user_data(r), sib, 0);
}

static const struct wl_subsurface_interface sub_impl = {
	destroyreq, sub_pos, sub_above, sub_below, nop, nop,
};

static void
sc_get(struct wl_client *c, struct wl_resource *r, uint32_t id, struct wl_resource *sr, struct wl_resource *pr)
{
	Surf *s = wl_resource_get_user_data(sr), *p = wl_resource_get_user_data(pr), *q;

	for(q = p; q; q = q->parent)
		if(q == s)
			break;
	if(q || s->role != None && s->role != Sub || s->subres){
		wl_resource_post_error(r, WL_SUBCOMPOSITOR_ERROR_BAD_SURFACE, "bad surface for a subsurface");
		return;
	}
	s->subres = mkres(c, &wl_subsurface_interface, wl_resource_get_version(r), id, &sub_impl, s, subgone);
	if(s->subres == NULL)
		return;
	s->role = Sub;
	s->parent = p;
	wl_list_insert(p->kids.prev, &s->klink);
	tellawake(s);
}

static const struct wl_subcompositor_interface subcomp_impl = { destroyreq, sc_get };

/* ---- xdg-shell ---- */

static void
topgone(struct wl_resource *r)
{
	Surf *s = wl_resource_get_user_data(r);

	if(s == NULL)
		return;
	s->top = NULL;
	unmap(s);
}

static void
t_title(struct wl_client *c, struct wl_resource *r, const char *t)
{
	Surf *s = wl_resource_get_user_data(r);

	(void)c;
	if(s == NULL)
		return;
	free(s->title);
	s->title = strdup(t);
	if(s->sentnew)
		telltitle(s);
}

static void t_parent(struct wl_client *c, struct wl_resource *r, struct wl_resource *p) { (void)c; (void)r; (void)p; }
static void
t_appid(struct wl_client *c, struct wl_resource *r, const char *app)
{
	Surf *s = wl_resource_get_user_data(r);

	(void)c;
	if(s == NULL)
		return;
	free(s->app);
	s->app = strdup(app);
}

/* What only a desktop's policy does; the others hear nothing of it. */
static void
ask(struct wl_resource *r, const char *what)
{
	Surf *s = wl_resource_get_user_data(r);

	if(s && s->sentnew && desks)
		tell("ask %d 0 %s", s->id, what);
}

static void t_min(struct wl_client *c, struct wl_resource *r) { (void)c; ask(r, "min 1"); }
static void t_menu(struct wl_client *c, struct wl_resource *r, struct wl_resource *s, uint32_t n, int32_t x, int32_t y) { (void)c; (void)r; (void)s; (void)n; (void)x; (void)y; }
static void t_move(struct wl_client *c, struct wl_resource *r, struct wl_resource *s, uint32_t n) { (void)c; (void)s; (void)n; ask(r, "move"); }
static void t_resize(struct wl_client *c, struct wl_resource *r, struct wl_resource *s, uint32_t n, uint32_t e) { (void)c; (void)s; (void)n; (void)e; ask(r, "resize"); }
static void t_size(struct wl_client *c, struct wl_resource *r, int32_t w, int32_t h) { (void)c; (void)r; (void)w; (void)h; }

/* A configure must follow; p9wm's, with the size, comes later if it agrees. */
static void
wantmax(struct wl_resource *r, int on)
{
	Surf *s = wl_resource_get_user_data(r);

	if(s == NULL)
		return;
	s->wantmax = on;
	ask(r, on ? "max 1" : "max 0");
	if(s->configured)
		conftop(s);
}

static void t_max(struct wl_client *c, struct wl_resource *r) { (void)c; wantmax(r, 1); }
static void t_unmax(struct wl_client *c, struct wl_resource *r) { (void)c; wantmax(r, 0); }

/* ---- idle-inhibit: what is watched (a film) keeps the screen from
 * locking, while p9wm shows it ---- */

static int
watched(Surf *s)
{
	Surf *k;
	int n;

	n = s->watched;
	wl_list_for_each(k, &s->kids, klink)
		n += watched(k);
	return n;
}

/* s, or what is in it, changed. */
static void
tellawake(Surf *s)
{
	int on;

	s = rootof(s);
	on = watched(s) > 0;
	if(!s->sentnew)
		s->awake = 0;
	else if(on != s->awake)
		tell("awake %d %d", s->id, s->awake = on);
}

static void
inhgone(struct wl_resource *r)
{
	Surf *s = wl_resource_get_user_data(r);

	unlinkres(r);
	if(s){
		s->watched--;
		tellawake(s);
	}
}

static const struct zwp_idle_inhibitor_v1_interface inh_impl = { destroyreq };

static void
inh_new(struct wl_client *c, struct wl_resource *r, uint32_t id, struct wl_resource *sr)
{
	Surf *s = wl_resource_get_user_data(sr);

	r = mkres(c, &zwp_idle_inhibitor_v1_interface, wl_resource_get_version(r), id, &inh_impl, s, inhgone);
	if(r == NULL)
		return;
	wl_list_insert(&inhibitors, wl_resource_get_link(r));
	s->watched++;
	tellawake(s);
}

static const struct zwp_idle_inhibit_manager_v1_interface inhmgr_impl = { destroyreq, inh_new };

/* The window's size and state come back with "full" and "size". */
static void
wantfull(Surf *s, int on)
{
	if(s == NULL)
		return;
	s->wantfull = on;
	if(s->sentnew)
		tell("full %d %d", s->id, on);
}

static void
t_full(struct wl_client *c, struct wl_resource *r, struct wl_resource *o)
{
	(void)c; (void)o;	/* the monitor is p9wm's to choose */
	wantfull(wl_resource_get_user_data(r), 1);
}

static void
t_unfull(struct wl_client *c, struct wl_resource *r)
{
	(void)c;
	wantfull(wl_resource_get_user_data(r), 0);
}

static const struct xdg_toplevel_interface top_impl = {
	.destroy = destroyreq, .set_parent = t_parent, .set_title = t_title, .set_app_id = t_appid,
	.show_window_menu = t_menu, .move = t_move, .resize = t_resize,
	.set_max_size = t_size, .set_min_size = t_size,
	.set_maximized = t_max, .unset_maximized = t_unmax,
	.set_fullscreen = t_full, .unset_fullscreen = t_unfull, .set_minimized = t_min,
};

static void
popgone(struct wl_resource *r)
{
	Surf *s = wl_resource_get_user_data(r);

	if(s == NULL)
		return;
	s->pop = NULL;
	unmap(s);
}

static void
pop_grab(struct wl_client *c, struct wl_resource *r, struct wl_resource *seat, uint32_t n)
{
	Surf *s = wl_resource_get_user_data(r);

	(void)c; (void)seat; (void)n;
	if(s)
		s->grab = 1;
}

/* Where the positioner puts the popup, relative to its parent. */
static void
position(Surf *s, Pos *p)
{
	int x, y;

	x = p->ax + p->aw/2;
	y = p->ay + p->ah/2;
	switch(p->anchor){
	case XDG_POSITIONER_ANCHOR_LEFT: case XDG_POSITIONER_ANCHOR_TOP_LEFT:
	case XDG_POSITIONER_ANCHOR_BOTTOM_LEFT: x = p->ax; break;
	case XDG_POSITIONER_ANCHOR_RIGHT: case XDG_POSITIONER_ANCHOR_TOP_RIGHT:
	case XDG_POSITIONER_ANCHOR_BOTTOM_RIGHT: x = p->ax + p->aw; break;
	}
	switch(p->anchor){
	case XDG_POSITIONER_ANCHOR_TOP: case XDG_POSITIONER_ANCHOR_TOP_LEFT:
	case XDG_POSITIONER_ANCHOR_TOP_RIGHT: y = p->ay; break;
	case XDG_POSITIONER_ANCHOR_BOTTOM: case XDG_POSITIONER_ANCHOR_BOTTOM_LEFT:
	case XDG_POSITIONER_ANCHOR_BOTTOM_RIGHT: y = p->ay + p->ah; break;
	}
	switch(p->gravity){
	case XDG_POSITIONER_GRAVITY_LEFT: case XDG_POSITIONER_GRAVITY_TOP_LEFT:
	case XDG_POSITIONER_GRAVITY_BOTTOM_LEFT: x -= p->w; break;
	case XDG_POSITIONER_GRAVITY_RIGHT: case XDG_POSITIONER_GRAVITY_TOP_RIGHT:
	case XDG_POSITIONER_GRAVITY_BOTTOM_RIGHT: break;
	default: x -= p->w/2;
	}
	switch(p->gravity){
	case XDG_POSITIONER_GRAVITY_TOP: case XDG_POSITIONER_GRAVITY_TOP_LEFT:
	case XDG_POSITIONER_GRAVITY_TOP_RIGHT: y -= p->h; break;
	case XDG_POSITIONER_GRAVITY_BOTTOM: case XDG_POSITIONER_GRAVITY_BOTTOM_LEFT:
	case XDG_POSITIONER_GRAVITY_BOTTOM_RIGHT: break;
	default: y -= p->h/2;
	}
	s->ox = x + p->dx;
	s->oy = y + p->dy;
	s->ow = p->w;
	s->oh = p->h;
}

static void
pop_repos(struct wl_client *c, struct wl_resource *r, struct wl_resource *pr, uint32_t token)
{
	(void)c; (void)r; (void)pr; (void)token;	/* version 3; we offer 2 */
}

static const struct xdg_popup_interface pop_impl = { destroyreq, pop_grab, pop_repos };

static int
takerole(Surf *s, int role, struct wl_resource *r, uint32_t err)
{
	if(s == NULL || s->role != None && s->role != role || s->top || s->pop || s->layer){
		wl_resource_post_error(r, err, "the surface has another role");
		return -1;
	}
	s->role = role;
	return 0;
}

static void
x_top(struct wl_client *c, struct wl_resource *r, uint32_t id)
{
	Surf *s = wl_resource_get_user_data(r);

	if(takerole(s, Toplevel, r, XDG_SURFACE_ERROR_ALREADY_CONSTRUCTED) == 0)
		s->top = mkres(c, &xdg_toplevel_interface, wl_resource_get_version(r), id, &top_impl, s, topgone);
}

static void
x_popup(struct wl_client *c, struct wl_resource *r, uint32_t id, struct wl_resource *par, struct wl_resource *pos)
{
	Surf *s = wl_resource_get_user_data(r);

	if(takerole(s, Popup, r, XDG_SURFACE_ERROR_ALREADY_CONSTRUCTED) < 0)
		return;
	s->pparent = par ? wl_resource_get_user_data(par) : NULL;	/* else: layer get_popup */
	position(s, wl_resource_get_user_data(pos));
	s->pop = mkres(c, &xdg_popup_interface, wl_resource_get_version(r), id, &pop_impl, s, popgone);
}

static void
x_geom(struct wl_client *c, struct wl_resource *r, int32_t x, int32_t y, int32_t w, int32_t h)
{
	Surf *s = wl_resource_get_user_data(r);

	(void)c;
	if(s && w > 0 && h > 0)
		s->geom = (Box){clampadd(x, 0), clampadd(y, 0), clampadd(x, w), clampadd(y, h)};
}

static void
x_ack(struct wl_client *c, struct wl_resource *r, uint32_t n)
{
	Surf *s = wl_resource_get_user_data(r);

	(void)c;
	if(s)
		s->acked = n;
}

static const struct xdg_surface_interface xdg_impl = { destroyreq, x_top, x_popup, x_geom, x_ack };

static void
xdggone(struct wl_resource *r)
{
	Surf *s = wl_resource_get_user_data(r);

	if(s)
		s->xdg = NULL;
}

static void pos_size(struct wl_client *c, struct wl_resource *r, int32_t w, int32_t h)
{ Pos *p = wl_resource_get_user_data(r); (void)c; p->w = clampadd(w, 0); p->h = clampadd(h, 0); }
static void pos_rect(struct wl_client *c, struct wl_resource *r, int32_t x, int32_t y, int32_t w, int32_t h)
{ Pos *p = wl_resource_get_user_data(r); (void)c; p->ax = clampadd(x, 0); p->ay = clampadd(y, 0); p->aw = clampadd(w, 0); p->ah = clampadd(h, 0); }
static void pos_anchor(struct wl_client *c, struct wl_resource *r, uint32_t a)
{ Pos *p = wl_resource_get_user_data(r); (void)c; p->anchor = a; }
static void pos_grav(struct wl_client *c, struct wl_resource *r, uint32_t g)
{ Pos *p = wl_resource_get_user_data(r); (void)c; p->gravity = g; }
static void pos_adj(struct wl_client *c, struct wl_resource *r, uint32_t a) { (void)c; (void)r; (void)a; }
static void pos_off(struct wl_client *c, struct wl_resource *r, int32_t x, int32_t y)
{ Pos *p = wl_resource_get_user_data(r); (void)c; p->dx = clampadd(x, 0); p->dy = clampadd(y, 0); }

static const struct xdg_positioner_interface pos_impl = {
	.destroy = destroyreq, .set_size = pos_size, .set_anchor_rect = pos_rect,
	.set_anchor = pos_anchor, .set_gravity = pos_grav,
	.set_constraint_adjustment = pos_adj, .set_offset = pos_off,
};

static void posgone(struct wl_resource *r) { free(wl_resource_get_user_data(r)); }

static void
wb_pos(struct wl_client *c, struct wl_resource *r, uint32_t id)
{
	Pos *p;

	NEW(p);
	if(mkres(c, &xdg_positioner_interface, wl_resource_get_version(r), id, &pos_impl, p, posgone) == NULL)
		free(p);
}

static void
wb_surface(struct wl_client *c, struct wl_resource *r, uint32_t id, struct wl_resource *sr)
{
	Surf *s = wl_resource_get_user_data(sr);

	if(s->xdg || s->role == Sub || s->role == Layer || s->role == Cursorrole){
		wl_resource_post_error(r, XDG_WM_BASE_ERROR_ROLE, "the surface has another role");
		return;
	}
	s->xdg = mkres(c, &xdg_surface_interface, wl_resource_get_version(r), id, &xdg_impl, s, xdggone);
}

static const struct xdg_wm_base_interface wmbase_impl = { destroyreq, wb_pos, wb_surface, x_ack };

/* ---- xdg-decoration: p9wm draws the borders, but no title bars: on a
 * desktop, where those are wanted, programs draw them ---- */

static void
deco_mode(struct wl_client *c, struct wl_resource *r, uint32_t m)
{
	(void)c; (void)m;
	zxdg_toplevel_decoration_v1_send_configure(r, desks ? ZXDG_TOPLEVEL_DECORATION_V1_MODE_CLIENT_SIDE :
		ZXDG_TOPLEVEL_DECORATION_V1_MODE_SERVER_SIDE);
}

static void deco_unset(struct wl_client *c, struct wl_resource *r) { deco_mode(c, r, 0); }

static const struct zxdg_toplevel_decoration_v1_interface deco_impl = { destroyreq, deco_mode, deco_unset };

static void
dm_get(struct wl_client *c, struct wl_resource *r, uint32_t id, struct wl_resource *top)
{
	struct wl_resource *d;

	(void)top;
	d = mkres(c, &zxdg_toplevel_decoration_v1_interface, wl_resource_get_version(r), id, &deco_impl, NULL, NULL);
	if(d)
		deco_mode(c, d, 0);
}

static const struct zxdg_decoration_manager_v1_interface decomgr_impl = { destroyreq, dm_get };

/* ---- layer-shell ---- */

static void
layergone(struct wl_resource *r)
{
	Surf *s = wl_resource_get_user_data(r);

	if(s == NULL)
		return;
	s->layer = NULL;
	unmap(s);
}

#define LSURF Surf *s = wl_resource_get_user_data(r); (void)c; if(s == NULL) return

/* A change after the first configure needs another one. Only a change: a client
 * that says the same again at each configure would never see the last. */
static void
relayer(Surf *s)
{
	if(!s->configured)
		return;
	conflayer(s);
	if(s->mapped)
		tellover(s);
}

static void ls_size(struct wl_client *c, struct wl_resource *r, uint32_t w, uint32_t h)
{
	LSURF;
	w = w > 16384 ? 16384 : w;
	h = h > 16384 ? 16384 : h;
	if(w == s->lw && h == s->lh)
		return;
	s->lw = w;
	s->lh = h;
	relayer(s);
}
static void ls_anchor(struct wl_client *c, struct wl_resource *r, uint32_t a)
{ LSURF; if(a != s->anchor){ s->anchor = a; relayer(s); } }
static void ls_zone(struct wl_client *c, struct wl_resource *r, int32_t z)
{ LSURF; z = z < -1 ? -1 : z > 16384 ? 16384 : z; if(z != s->zone){ s->zone = z; relayer(s); } }
static void ls_margin(struct wl_client *c, struct wl_resource *r, int32_t t, int32_t rt, int32_t b, int32_t l)
{
	LSURF;
	t = clampadd(t, 0);
	rt = clampadd(rt, 0);
	b = clampadd(b, 0);
	l = clampadd(l, 0);
	if(t == s->mt && rt == s->mr && b == s->mb && l == s->ml)
		return;
	s->mt = t;
	s->mr = rt;
	s->mb = b;
	s->ml = l;
	relayer(s);
}
static void ls_kbd(struct wl_client *c, struct wl_resource *r, uint32_t k)
{ LSURF; if(k != s->kbd){ s->kbd = k; relayer(s); } }
static void ls_layer(struct wl_client *c, struct wl_resource *r, uint32_t l)
{
	int u = l <= ZWLR_LAYER_SHELL_V1_LAYER_BOTTOM;
	LSURF;
	if(u != s->under){
		s->under = u;
		relayer(s);
	}
}
static void ls_edge(struct wl_client *c, struct wl_resource *r, uint32_t e)
{ LSURF; if(e != s->edge){ s->edge = e; relayer(s); } }

static void
ls_popup(struct wl_client *c, struct wl_resource *r, struct wl_resource *pop)
{
	Surf *p;
	LSURF;
	p = wl_resource_get_user_data(pop);
	if(p)
		p->pparent = s;
}

static const struct zwlr_layer_surface_v1_interface layer_impl = {
	.set_size = ls_size, .set_anchor = ls_anchor, .set_exclusive_zone = ls_zone,
	.set_margin = ls_margin, .set_keyboard_interactivity = ls_kbd, .get_popup = ls_popup,
	.ack_configure = x_ack, .destroy = destroyreq, .set_layer = ls_layer,
	.set_exclusive_edge = ls_edge,
};

static void
lsh_get(struct wl_client *c, struct wl_resource *r, uint32_t id, struct wl_resource *sr,
	struct wl_resource *o, uint32_t layer, const char *ns)
{
	Surf *s = wl_resource_get_user_data(sr);
	Out *w;
	int i;

	(void)ns;
	if(s->xdg || takerole(s, Layer, r, ZWLR_LAYER_SHELL_V1_ERROR_ROLE) < 0)
		return;
	s->lout = curout;
	s->under = layer <= ZWLR_LAYER_SHELL_V1_LAYER_BOTTOM;
	w = o ? wl_resource_get_user_data(o) : NULL;
	for(i = 0; w && i < nout; i++)
		if(outs[i] == w)
			s->lout = i;
	s->layer = mkres(c, &zwlr_layer_surface_v1_interface, wl_resource_get_version(r), id, &layer_impl, s, layergone);
}

static const struct zwlr_layer_shell_v1_interface layershell_impl = { lsh_get, destroyreq };

/* ---- xdg-activation: a program wants its window in front ----
 * Not whenever it likes, only if the user did something for it: the token is of
 * the program that had the keyboard or was just clicked, or of p9wm ("token",
 * for a click on a notification). After one of p9wm's the first who asks may,
 * too: not all programs know that they got a token. The policy does it. */

enum { Tokenlife = 10000, Clicklife = 5000, Grantlife = 3000 };	/* ms */

static struct { char t[40]; uint32_t ms; } tokens[16];
static int granted;		/* p9wm gave one, */
static uint32_t grantms;	/* then */

static void
addtoken(const char *t)
{
	static int n;

	if(strlen(t) >= sizeof tokens[n].t)
		return;
	strcpy(tokens[n].t, t);
	tokens[n].ms = msec();
	n = (n+1) % nelem(tokens);
}

static int
usetoken(const char *t)
{
	int i;

	for(i = 0; i < nelem(tokens); i++)
		if(tokens[i].t[0] && strcmp(tokens[i].t, t) == 0){
			tokens[i].t[0] = 0;
			return msec() - tokens[i].ms < Tokenlife;
		}
	return 0;
}

static void ac_serial(struct wl_client *c, struct wl_resource *r, uint32_t n, struct wl_resource *s) { (void)c; (void)r; (void)n; (void)s; }
static void
ac_commit(struct wl_client *c, struct wl_resource *r)
{
	uint64_t n[2] = {0, 0};
	char t[40];

	getrandom(n, sizeof n, 0);
	snprintf(t, sizeof t, "%016llx%016llx", (unsigned long long)n[0], (unsigned long long)n[1]);
	if(kfocus && clientof(kfocus) == c || clicked == c && msec() - clickms < Clicklife)
		addtoken(t);
	xdg_activation_token_v1_send_done(r, t);
}
static const struct xdg_activation_token_v1_interface token_impl = {
	.set_serial = ac_serial, .set_app_id = t_appid, .set_surface = t_parent, .commit = ac_commit, .destroy = destroyreq,
};
static void
ac_token(struct wl_client *c, struct wl_resource *r, uint32_t id)
{
	mkres(c, &xdg_activation_token_v1_interface, wl_resource_get_version(r), id, &token_impl, NULL, NULL);
}
static void
ac_activate(struct wl_client *c, struct wl_resource *r, const char *t, struct wl_resource *sr)
{
	Surf *s = wl_resource_get_user_data(sr);

	(void)c; (void)r;
	if(s == NULL || s->top == NULL || !s->sentnew)
		return;
	if(!usetoken(t) && !(granted && msec() - grantms < Grantlife))
		return;
	granted = 0;
	tell("ask %d 0 activate", s->id);
}
static const struct xdg_activation_v1_interface activation_impl = { destroyreq, ac_token, ac_activate };

/* ---- seat ---- */

static void
ptr_cursor(struct wl_client *c, struct wl_resource *r, uint32_t n, struct wl_resource *sr, int32_t hx, int32_t hy)
{
	Surf *s;

	(void)r; (void)n;
	if(msub == NULL || clientof(msub) != c)
		return;
	s = sr ? wl_resource_get_user_data(sr) : NULL;
	if(s && s->role != None && s->role != Cursorrole)
		return;
	if(s)
		s->role = Cursorrole;
	cursurf = sr;
	curhx = hx < 0 || hx > 63 ? 0 : hx;
	curhy = hy < 0 || hy > 63 ? 0 : hy;
	if(s)
		tellscale(s);
	sendcursor(s);
}

static const struct wl_pointer_interface ptr_impl = { ptr_cursor, destroyreq };
static const struct wl_keyboard_interface kbd_impl = { destroyreq };
static const struct wl_touch_interface touch_impl = { destroyreq };

static void
seat_ptr(struct wl_client *c, struct wl_resource *r, uint32_t id)
{
	struct wl_resource *p;

	p = mkres(c, &wl_pointer_interface, wl_resource_get_version(r), id, &ptr_impl, NULL, unlinkres);
	if(p)
		wl_list_insert(&pointers, wl_resource_get_link(p));
}

static void
seat_kbd(struct wl_client *c, struct wl_resource *r, uint32_t id)
{
	struct wl_resource *k;

	k = mkres(c, &wl_keyboard_interface, wl_resource_get_version(r), id, &kbd_impl, NULL, unlinkres);
	if(k == NULL)
		return;
	wl_list_insert(&keyboards, wl_resource_get_link(k));
	if(kmfd >= 0)
		wl_keyboard_send_keymap(k, WL_KEYBOARD_KEYMAP_FORMAT_XKB_V1, kmfd, kmsize);
	if(wl_resource_get_version(k) >= WL_KEYBOARD_REPEAT_INFO_SINCE_VERSION)
		wl_keyboard_send_repeat_info(k, 30, 500);	/* as gui/p9wm/wm/kms.c */
	if(kfocus && clientof(kfocus) == c){
		kbdenter(k);
		sendmods();
	}
}

static void
seat_touch(struct wl_client *c, struct wl_resource *r, uint32_t id)
{
	mkres(c, &wl_touch_interface, wl_resource_get_version(r), id, &touch_impl, NULL, NULL);
}

static const struct wl_seat_interface seat_impl = { seat_ptr, seat_kbd, seat_touch, destroyreq };

/* ---- the selection: text, shared with p9wm's snarf ---- */

static const char *textmime[] = { "text/plain;charset=utf-8", "UTF8_STRING", "text/plain", "STRING", "TEXT" };

static char *image;		/* a png that is the selection, in place of the text */
static size_t imagelen;

static void
noimage(void)
{
	free(image);
	image = NULL;
}

/* It may be more than a pipe takes: a process of its own waits for the reader. */
static void
giveimage(int fd)
{
	size_t w;
	ssize_t k;
	pid_t pid;

	if((pid = fork()) == 0){
		if(fork() != 0)
			_exit(0);
		signal(SIGPIPE, SIG_DFL);
		signal(SIGALRM, SIG_DFL);
		alarm(60);
		fcntl(fd, F_SETFL, 0);
		for(w = 0; w < imagelen; w += k)
			if((k = write(fd, image+w, imagelen-w)) <= 0)
				break;
		_exit(0);
	}
	if(pid > 0)
		waitpid(pid, NULL, 0);
}

static void
off_receive(struct wl_client *c, struct wl_resource *r, const char *mime, int32_t fd)
{
	size_t n, w;
	ssize_t k;

	(void)c; (void)r;
	if(strcmp(mime, "image/png") == 0){
		if(image)
			giveimage(fd);
		close(fd);
		return;
	}
	/* at most Maxsel bytes: that fits a pipe, so no need to wait */
	fcntl(fd, F_SETFL, O_NONBLOCK);
	n = snarf ? strlen(snarf) : 0;
	for(w = 0; w < n; w += k)
		if((k = write(fd, snarf+w, n-w)) <= 0)
			break;
	close(fd);
}

static void off_accept(struct wl_client *c, struct wl_resource *r, uint32_t n, const char *m) { (void)c; (void)r; (void)n; (void)m; }
static void off_actions(struct wl_client *c, struct wl_resource *r, uint32_t a, uint32_t b) { (void)c; (void)r; (void)a; (void)b; }

static const struct wl_data_offer_interface offer_impl = { off_accept, off_receive, destroyreq, nop, off_actions };

/* Offer the snarf text to a client's data devices (or only to dev). */
static void
sendselection(struct wl_client *c, struct wl_resource *dev)
{
	struct wl_resource *d, *o;
	int i;

	wl_resource_for_each(d, &datadevs){
		if(wl_resource_get_client(d) != c || dev && d != dev)
			continue;
		if(image == NULL && (snarf == NULL || snarf[0] == 0)){
			wl_data_device_send_selection(d, NULL);
			continue;
		}
		o = mkres(c, &wl_data_offer_interface, wl_resource_get_version(d), 0, &offer_impl, NULL, NULL);
		if(o == NULL)
			return;
		wl_data_device_send_data_offer(d, o);
		if(image)
			wl_data_offer_send_offer(o, "image/png");
		else for(i = 0; i < nelem(textmime); i++)
			wl_data_offer_send_offer(o, textmime[i]);
		wl_data_device_send_selection(d, o);
	}
}

static int secret;		/* what is read is a password manager's */
static int selfd = -1;		/* selev's */

static void
endsel(void)
{
	if(selev)
		wl_event_source_remove(selev);
	selev = NULL;
	if(selfd >= 0)
		close(selfd);
	selfd = -1;
	free(selbuf);
	selbuf = NULL;
}

static int
onsel(int fd, uint32_t mask, void *data)
{
	int n;

	(void)mask; (void)data;
	n = read(fd, selbuf+nsel, Maxsel-nsel);
	if(n < 0 && (errno == EAGAIN || errno == EINTR))
		return 0;
	if(n > 0)
		nsel += n;
	if(n > 0 && nsel < Maxsel)
		return 0;
	if(nsel == 0){		/* it gave nothing: what was there stays */
		endsel();
		return 0;
	}
	selbuf[nsel] = 0;
	free(snarf);
	snarf = strdup(selbuf);
	noimage();
	if(secret)
		tell("secret");
	tell("snarf %s", snarf);
	endsel();
	if(kfocus)
		sendselection(clientof(kfocus), NULL);
	return 0;
}

/* Read a client's new selection at once: it stays after the client exits. */
static void
readsel(Source *s)
{
	int i, p[2];

	if(s->mime == NULL || pipe2(p, O_CLOEXEC|O_NONBLOCK) < 0)
		return;
	endsel();
	secret = 0;
	for(i = 0; i < s->nmime; i++)
		if(strcmp(s->mimes[i], "x-kde-passwordManagerHint") == 0)
			secret = 1;
	wl_data_source_send_send(s->res, s->mime, p[1]);
	close(p[1]);
	selbuf = xcalloc(Maxsel+1);
	nsel = 0;
	selfd = p[0];
	selev = wl_event_loop_add_fd(loop, p[0], WL_EVENT_READABLE, onsel, NULL);
}

static void
src_offer(struct wl_client *c, struct wl_resource *r, const char *mime)
{
	Source *s = wl_resource_get_user_data(r);
	int i;

	(void)c;
	if(s->nmime == Maxmime)
		return;
	s->mimes = realloc(s->mimes, (s->nmime+1)*sizeof s->mimes[0]);
	if(s->mimes == NULL || (s->mimes[s->nmime++] = strdup(mime)) == NULL)
		exit(1);
	for(i = 0; i < nelem(textmime); i++)
		if(strcmp(mime, textmime[i]) == 0 && (s->mime == NULL || i < s->rank)){
			free(s->mime);
			s->mime = strdup(mime);
			s->rank = i;
		}
}

static void
src_actions(struct wl_client *c, struct wl_resource *r, uint32_t a)
{
	(void)c;
	((Source*)wl_resource_get_user_data(r))->actions = a;
}

static const struct wl_data_source_interface src_impl = { src_offer, destroyreq, src_actions };

/* s's offers aren't good any more. */
static void
orphan(Source *s)
{
	struct wl_resource *o, *n;

	wl_resource_for_each_safe(o, n, &s->offers){
		wl_resource_set_user_data(o, NULL);
		unlinkres(o);
		wl_list_init(wl_resource_get_link(o));
	}
}

static void
srcgone(struct wl_resource *r)
{
	Source *s = wl_resource_get_user_data(r);
	int i;

	if(selsrc == s)
		selsrc = NULL;
	if(drag.src == s){
		drag.src = NULL;
		enddrag();
	}
	orphan(s);
	if(primsrc == s){
		primsrc = NULL;
		if(kfocus)
			sendprimary(clientof(kfocus), NULL);
	}
	for(i = 0; i < s->nmime; i++)
		free(s->mimes[i]);
	free(s->mimes);
	free(s->mime);
	free(s);
}

static Source*
newsource(struct wl_client *c, const struct wl_interface *i, int v, uint32_t id, const void *impl)
{
	Source *s;

	NEW(s);
	wl_list_init(&s->offers);
	s->res = mkres(c, i, v, id, impl, s, srcgone);
	if(s->res == NULL){
		free(s);
		return NULL;
	}
	return s;
}

/* ---- drag and drop ----
 * p9wm says what surface the pointer is on, and when the buttons are up. The
 * data goes from one program to the other by a pipe: we only pass it on. */

static void
doff_accept(struct wl_client *c, struct wl_resource *r, uint32_t n, const char *mime)
{
	Source *s = wl_resource_get_user_data(r);

	(void)c; (void)n;
	if(s == NULL || drag.src != s)
		return;
	drag.accepted = mime != NULL;
	wl_data_source_send_target(s->res, mime);
}

static void
doff_receive(struct wl_client *c, struct wl_resource *r, const char *mime, int32_t fd)
{
	Source *s = wl_resource_get_user_data(r);

	(void)c;
	if(s)
		wl_data_source_send_send(s->res, mime, fd);
	close(fd);
}

static void
doff_finish(struct wl_client *c, struct wl_resource *r)
{
	Source *s = wl_resource_get_user_data(r);

	(void)c;
	if(s == NULL || !s->dropped)
		return;
	s->dropped = 0;
	if(wl_resource_get_version(s->res) >= WL_DATA_SOURCE_DND_FINISHED_SINCE_VERSION)
		wl_data_source_send_dnd_finished(s->res);
}

/* The taker says what it could do; the giver has said it already. */
static void
doff_actions(struct wl_client *c, struct wl_resource *r, uint32_t can, uint32_t likes)
{
	Source *s = wl_resource_get_user_data(r);
	uint32_t a;

	(void)c;
	if(s == NULL || drag.src != s)
		return;
	a = can & s->actions;
	if(a & likes)
		a &= likes;
	a &= -a;		/* one of them: copy, before move, before ask */
	if(a == drag.action)
		return;
	drag.action = a;
	wl_data_offer_send_action(r, a);
	if(wl_resource_get_version(s->res) >= WL_DATA_SOURCE_ACTION_SINCE_VERSION)
		wl_data_source_send_action(s->res, a);
}

static const struct wl_data_offer_interface dragoffer_impl = {
	doff_accept, doff_receive, destroyreq, doff_finish, doff_actions
};

static void
doffgone(struct wl_resource *r)
{
	Source *s = wl_resource_get_user_data(r);

	unlinkres(r);
	if(s && s->dropped && wl_resource_get_version(r) >= WL_DATA_OFFER_FINISH_SINCE_VERSION){
		s->dropped = 0;		/* it didn't finish */
		wl_data_source_send_cancelled(s->res);
	}
}

static struct wl_resource*
dragoffer(struct wl_resource *dev, Source *s)
{
	struct wl_resource *o;
	int i;

	o = mkres(wl_resource_get_client(dev), &wl_data_offer_interface, wl_resource_get_version(dev), 0,
		&dragoffer_impl, s, doffgone);
	if(o == NULL)
		return NULL;
	wl_list_insert(&s->offers, wl_resource_get_link(o));
	wl_data_device_send_data_offer(dev, o);
	for(i = 0; i < s->nmime; i++)
		wl_data_offer_send_offer(o, s->mimes[i]);
	if(wl_resource_get_version(o) >= WL_DATA_OFFER_SOURCE_ACTIONS_SINCE_VERSION)
		wl_data_offer_send_source_actions(o, s->actions);
	return o;
}

/* It is on t now, or nowhere, at x y of it. */
static void
dragto(Surf *t, double x, double y, uint32_t ms)
{
	struct wl_resource *d;
	uint32_t n;

	if(!drag.on)
		return;
	if(t && drag.src == NULL && clientof(t) != drag.c)
		t = NULL;
	if(t == drag.over){
		if(t)
			wl_resource_for_each(d, &datadevs)
				if(wl_resource_get_client(d) == clientof(t))
					wl_data_device_send_motion(d, ms, wl_fixed_from_double(x), wl_fixed_from_double(y));
		return;
	}
	if(drag.over){
		wl_resource_for_each(d, &datadevs)
			if(wl_resource_get_client(d) == clientof(drag.over))
				wl_data_device_send_leave(d);
		if(drag.src){
			orphan(drag.src);
			wl_data_source_send_target(drag.src->res, NULL);
		}
	}
	drag.over = t;
	drag.accepted = 0;
	drag.action = 0;
	if(t == NULL)
		return;
	n = wl_display_next_serial(dpy);
	wl_resource_for_each(d, &datadevs)
		if(wl_resource_get_client(d) == clientof(t))
			wl_data_device_send_enter(d, n, t->res, wl_fixed_from_double(x), wl_fixed_from_double(y),
				drag.src ? dragoffer(d, drag.src) : NULL);
}

static void
enddrag(void)
{
	Surf *i;

	dragto(NULL, 0, 0, 0);
	i = drag.icon;
	memset(&drag, 0, sizeof drag);
	if(i)
		unmap(i);
}

static void
drop(int ok)
{
	struct wl_resource *d, *o;
	Source *s;

	if(!drag.on)
		return;
	s = drag.src;
	ok = ok && drag.over;
	if(ok && s){
		ok = drag.accepted;
		wl_resource_for_each(o, &s->offers)
			if(wl_resource_get_version(o) >= WL_DATA_OFFER_ACTION_SINCE_VERSION && drag.action == 0)
				ok = 0;
	}
	if(ok){
		wl_resource_for_each(d, &datadevs)
			if(wl_resource_get_client(d) == clientof(drag.over)){
				wl_data_device_send_drop(d);
				break;
			}
		drag.over = NULL;	/* it keeps the offer */
		if(s){
			s->dropped = 1;
			if(wl_resource_get_version(s->res) >= WL_DATA_SOURCE_DND_DROP_PERFORMED_SINCE_VERSION)
				wl_data_source_send_dnd_drop_performed(s->res);
		}
	}else if(s)
		wl_data_source_send_cancelled(s->res);
	enddrag();
}

static void
dd_drag(struct wl_client *c, struct wl_resource *r, struct wl_resource *src, struct wl_resource *o, struct wl_resource *i, uint32_t n)
{
	Surf *s;

	(void)o; (void)n;
	if(drag.on || (buttons & 7) == 0 || msub == NULL || clientof(msub) != c){
		if(src)
			wl_data_source_send_cancelled(src);
		return;
	}
	s = i ? wl_resource_get_user_data(i) : NULL;
	if(s && takerole(s, Icon, r, WL_DATA_DEVICE_ERROR_ROLE) < 0)
		return;
	setmsub(NULL, 0, 0);	/* no more mouse for anybody */
	drag.on = 1;
	drag.c = c;
	drag.src = src ? wl_resource_get_user_data(src) : NULL;
	if(drag.src && wl_resource_get_version(src) < WL_DATA_SOURCE_SET_ACTIONS_SINCE_VERSION)
		drag.src->actions = WL_DATA_DEVICE_MANAGER_DND_ACTION_COPY;
	drag.icon = s;
	if(s){
		s->ox = s->oy = 0;
		s->mapped = 0;
		if(hascontent(s)){	/* it was drawn before */
			rolecommit(s);
			composeall(s);
		}
	}
	tell("drag");
}

static void
dd_sel(struct wl_client *c, struct wl_resource *r, struct wl_resource *src, uint32_t n)
{
	Source *s = src ? wl_resource_get_user_data(src) : NULL;

	(void)c; (void)r; (void)n;
	if(selsrc && selsrc != s)
		wl_data_source_send_cancelled(selsrc->res);
	selsrc = s;
	if(s)
		readsel(s);
}

static const struct wl_data_device_interface dd_impl = { dd_drag, dd_sel, destroyreq };

static void
ddm_source(struct wl_client *c, struct wl_resource *r, uint32_t id)
{
	newsource(c, &wl_data_source_interface, wl_resource_get_version(r), id, &src_impl);
}

static void
ddm_dev(struct wl_client *c, struct wl_resource *r, uint32_t id, struct wl_resource *seat)
{
	struct wl_resource *d;

	(void)seat;
	d = mkres(c, &wl_data_device_interface, wl_resource_get_version(r), id, &dd_impl, NULL, unlinkres);
	if(d == NULL)
		return;
	wl_list_insert(&datadevs, wl_resource_get_link(d));
	if(kfocus && clientof(kfocus) == c)
		sendselection(c, d);
}

static const struct wl_data_device_manager_interface ddm_impl = { ddm_source, ddm_dev };

/* ---- the primary selection: what is marked, for button 2 to paste ----
 * It is between Wayland programs, and gone with the one it is from; Plan 9
 * ones have only the snarf buffer. */

static void
poff_receive(struct wl_client *c, struct wl_resource *r, const char *mime, int32_t fd)
{
	Source *s = wl_resource_get_user_data(r);

	(void)c;
	if(s)
		zwp_primary_selection_source_v1_send_send(s->res, mime, fd);
	close(fd);
}

static const struct zwp_primary_selection_offer_v1_interface primoffer_impl = { poff_receive, destroyreq };

static void
sendprimary(struct wl_client *c, struct wl_resource *dev)
{
	struct wl_resource *d, *o;
	int i;

	wl_resource_for_each(d, &primdevs){
		if(wl_resource_get_client(d) != c || dev && d != dev)
			continue;
		if(primsrc == NULL){
			zwp_primary_selection_device_v1_send_selection(d, NULL);
			continue;
		}
		o = mkres(c, &zwp_primary_selection_offer_v1_interface, 1, 0, &primoffer_impl, primsrc, unlinkres);
		if(o == NULL)
			return;
		wl_list_insert(&primsrc->offers, wl_resource_get_link(o));
		zwp_primary_selection_device_v1_send_data_offer(d, o);
		for(i = 0; i < primsrc->nmime; i++)
			zwp_primary_selection_offer_v1_send_offer(o, primsrc->mimes[i]);
		zwp_primary_selection_device_v1_send_selection(d, o);
	}
}

static const struct zwp_primary_selection_source_v1_interface primsrc_impl = { src_offer, destroyreq };

static void
pd_sel(struct wl_client *c, struct wl_resource *r, struct wl_resource *src, uint32_t n)
{
	Source *s = src ? wl_resource_get_user_data(src) : NULL;

	(void)c; (void)r; (void)n;
	if(primsrc == s)
		return;
	if(primsrc){
		orphan(primsrc);
		zwp_primary_selection_source_v1_send_cancelled(primsrc->res);
	}
	primsrc = s;
	if(kfocus)
		sendprimary(clientof(kfocus), NULL);
}

static const struct zwp_primary_selection_device_v1_interface primdev_impl = { pd_sel, destroyreq };

static void
pm_source(struct wl_client *c, struct wl_resource *r, uint32_t id)
{
	(void)r;
	newsource(c, &zwp_primary_selection_source_v1_interface, 1, id, &primsrc_impl);
}

static void
pm_dev(struct wl_client *c, struct wl_resource *r, uint32_t id, struct wl_resource *seat)
{
	struct wl_resource *d;

	(void)r; (void)seat;
	d = mkres(c, &zwp_primary_selection_device_v1_interface, 1, id, &primdev_impl, NULL, unlinkres);
	if(d == NULL)
		return;
	wl_list_insert(&primdevs, wl_resource_get_link(d));
	if(kfocus && clientof(kfocus) == c)
		sendprimary(c, d);
}

static const struct zwp_primary_selection_device_manager_v1_interface primmgr_impl = { pm_source, pm_dev, destroyreq };

/* ---- scales ---- */

static void
onout(Surf *s, Out *o, int enter)
{
	struct wl_resource *r;

	wl_resource_for_each(r, &o->res)
		if(wl_resource_get_client(r) == clientof(s)){
			if(enter)
				wl_surface_send_enter(s->res, r);
			else
				wl_surface_send_leave(s->res, r);
		}
}

/* Tell s and what is in it which monitor it is on, and how large to draw. */
static void
tellscale(Surf *s)
{
	Surf *kid;
	Out *o;
	int k;

	k = kof(s);
	o = outofsurf(s);
	if(s->role != None && o && o != s->on){
		if(s->on)
			onout(s, s->on, 0);
		onout(s, o, 1);
		s->on = o;
	}
	if(k != s->toldk){
		s->toldk = k;
		if(s->fracres)
			wp_fractional_scale_v1_send_preferred_scale(s->fracres, k);
		if(wl_resource_get_version(s->res) >= WL_SURFACE_PREFERRED_BUFFER_SCALE_SINCE_VERSION)
			wl_surface_send_preferred_buffer_scale(s->res, (k + One-1)/One);
	}
	wl_list_for_each(kid, &s->kids, klink)
		tellscale(kid);
}

/* s's scale is another: until its program draws again, show what there is. */
static void
rescaled(Surf *s)
{
	Surf *p;

	tellscale(s);
	composeall(s);
	wl_list_for_each(p, &surfs, link)
		if(p->role == Popup && p->pparent && rootof(p->pparent) == s && p != s){
			if(p->mapped)
				tellover(p);
			rescaled(p);
		}
}

static const struct wp_fractional_scale_v1_interface frac_impl = { destroyreq };

static void
fracgone(struct wl_resource *r)
{
	Surf *s = wl_resource_get_user_data(r);

	if(s)
		s->fracres = NULL;
}

static void
frac_get(struct wl_client *c, struct wl_resource *r, uint32_t id, struct wl_resource *sr)
{
	Surf *s = wl_resource_get_user_data(sr);

	if(s->fracres){
		wl_resource_post_error(r, WP_FRACTIONAL_SCALE_MANAGER_V1_ERROR_FRACTIONAL_SCALE_EXISTS, "it has one already");
		return;
	}
	s->fracres = mkres(c, &wp_fractional_scale_v1_interface, 1, id, &frac_impl, s, fracgone);
	if(s->fracres)
		wp_fractional_scale_v1_send_preferred_scale(s->fracres, kof(s));
}

static const struct wp_fractional_scale_manager_v1_interface fracmgr_impl = { destroyreq, frac_get };

/* ---- viewports ---- */

#define VIEWSURF Surf *s = wl_resource_get_user_data(r); (void)c; \
	if(s == NULL){ wl_resource_post_error(r, WP_VIEWPORT_ERROR_NO_SURFACE, "no surface"); return; }

static void
vp_source(struct wl_client *c, struct wl_resource *r, wl_fixed_t x, wl_fixed_t y, wl_fixed_t w, wl_fixed_t h)
{
	const wl_fixed_t none = wl_fixed_from_int(-1);
	VIEWSURF;

	if(x == none && y == none && w == none && h == none){
		s->pview.x = s->pview.y = 0;
		s->pview.w = s->pview.h = -1;
		return;
	}
	if(x < 0 || y < 0 || w <= 0 || h <= 0){
		wl_resource_post_error(r, WP_VIEWPORT_ERROR_BAD_VALUE, "bad source");
		return;
	}
	s->pview.x = wl_fixed_to_double(x);
	s->pview.y = wl_fixed_to_double(y);
	s->pview.w = wl_fixed_to_double(w);
	s->pview.h = wl_fixed_to_double(h);
}

static void
vp_dest(struct wl_client *c, struct wl_resource *r, int32_t w, int32_t h)
{
	VIEWSURF;

	if(!(w == -1 && h == -1) && (w <= 0 || h <= 0 || w > 16384 || h > 16384)){
		wl_resource_post_error(r, WP_VIEWPORT_ERROR_BAD_VALUE, "bad destination");
		return;
	}
	s->pview.dw = w;
	s->pview.dh = h;
}

static const struct wp_viewport_interface viewport_impl = { destroyreq, vp_source, vp_dest };

static void
viewgone(struct wl_resource *r)
{
	Surf *s = wl_resource_get_user_data(r);

	if(s == NULL)
		return;
	s->viewres = NULL;
	s->pview = (View){0, 0, -1, -1, -1, -1};
}

static void
vr_get(struct wl_client *c, struct wl_resource *r, uint32_t id, struct wl_resource *sr)
{
	Surf *s = wl_resource_get_user_data(sr);

	if(s->viewres){
		wl_resource_post_error(r, WP_VIEWPORTER_ERROR_VIEWPORT_EXISTS, "it has a viewport already");
		return;
	}
	s->viewres = mkres(c, &wp_viewport_interface, 1, id, &viewport_impl, s, viewgone);
}

static const struct wp_viewporter_interface viewporter_impl = { destroyreq, vr_get };

/* ---- dmabufs ---- */

static int
goodformat(uint32_t format, uint64_t mod)
{
	int i;

	for(i = 0; i < nformats; i++)
		if(formats[i].format == format && formats[i].mod == mod)
			return 1;
	return 0;
}

static void
dbufgone(struct wl_resource *r)
{
	Dbuf *d = wl_resource_get_user_data(r);

	d->res = NULL;
	dbcheck(d);
}

static void
par_add(struct wl_client *c, struct wl_resource *r, int32_t fd, uint32_t i, uint32_t off, uint32_t stride,
	uint32_t hi, uint32_t lo)
{
	Dbuf *d = wl_resource_get_user_data(r);

	(void)c;
	if(d == NULL || i >= 4 || d->fd[i] >= 0){
		close(fd);
		if(d == NULL)
			wl_resource_post_error(r, ZWP_LINUX_BUFFER_PARAMS_V1_ERROR_ALREADY_USED, "params used already");
		else if(i >= 4)
			wl_resource_post_error(r, ZWP_LINUX_BUFFER_PARAMS_V1_ERROR_PLANE_IDX, "plane %u", i);
		else
			wl_resource_post_error(r, ZWP_LINUX_BUFFER_PARAMS_V1_ERROR_PLANE_SET, "plane %u again", i);
		return;
	}
	d->fd[i] = fd;
	d->off[i] = off;
	d->stride[i] = stride;
	d->mod = (uint64_t)hi<<32 | lo;
	d->n++;
}

/* The buffer the params describe; id 0: create, which may fail politely. */
static void
mkdbuf(struct wl_client *c, struct wl_resource *r, uint32_t id, int w, int h, uint32_t format, uint32_t flags)
{
	Dbuf *d = wl_resource_get_user_data(r);
	off_t size;
	int i, err;
	const char *why;

	if(d == NULL){
		wl_resource_post_error(r, ZWP_LINUX_BUFFER_PARAMS_V1_ERROR_ALREADY_USED, "params used already");
		return;
	}
	err = -1;
	why = NULL;
	for(i = 0; i < 4; i++)
		if((d->fd[i] >= 0) != (i < d->n)){
			err = ZWP_LINUX_BUFFER_PARAMS_V1_ERROR_INCOMPLETE;
			why = "planes missing";
		}
	if(why == NULL && d->n == 0){
		err = ZWP_LINUX_BUFFER_PARAMS_V1_ERROR_INCOMPLETE;
		why = "no planes";
	}else if(why == NULL && (w <= 0 || h <= 0 || w > 16384 || h > 16384)){
		err = ZWP_LINUX_BUFFER_PARAMS_V1_ERROR_INVALID_DIMENSIONS;
		why = "bad size";
	}
	for(i = 0; why == NULL && i < d->n; i++){
		size = lseek(d->fd[i], 0, SEEK_END);
		if(size >= 0 && ((off_t)d->off[i] >= size || i == 0 && (off_t)d->off[i] + d->stride[i] > size)){
			err = ZWP_LINUX_BUFFER_PARAMS_V1_ERROR_OUT_OF_BOUNDS;
			why = "plane outside its buffer";
		}
	}
	if(why){
		wl_resource_post_error(r, err, "%s", why);
		return;
	}
	if(dmaglobal == NULL || flags != 0 || !goodformat(format, d->mod)){
		if(id)
			wl_resource_post_error(r, ZWP_LINUX_BUFFER_PARAMS_V1_ERROR_INVALID_WL_BUFFER,
				"format, modifier or flags not supported");
		else
			zwp_linux_buffer_params_v1_send_failed(r);
		return;
	}
	d->res = mkres(c, &wl_buffer_interface, 1, id, &dbuf_impl, d, dbufgone);
	if(d->res == NULL)
		return;
	wl_resource_set_user_data(r, NULL);	/* it is the buffer's now */
	d->id = nextid++;
	d->w = w;
	d->h = h;
	d->format = format;
	wl_list_insert(&dbufs, &d->link);
	if(id == 0)
		zwp_linux_buffer_params_v1_send_created(r, d->res);
}

static void
par_create(struct wl_client *c, struct wl_resource *r, int32_t w, int32_t h, uint32_t format, uint32_t flags)
{
	mkdbuf(c, r, 0, w, h, format, flags);
}

static void
par_immed(struct wl_client *c, struct wl_resource *r, uint32_t id, int32_t w, int32_t h, uint32_t format, uint32_t flags)
{
	mkdbuf(c, r, id, w, h, format, flags);
}

static const struct zwp_linux_buffer_params_v1_interface params_impl = {
	destroyreq, par_add, par_create, par_immed,
};

static void
paramsgone(struct wl_resource *r)
{
	Dbuf *d = wl_resource_get_user_data(r);
	int i;

	if(d == NULL)
		return;
	for(i = 0; i < 4; i++)
		if(d->fd[i] >= 0)
			close(d->fd[i]);
	free(d);
}

static void
dma_params(struct wl_client *c, struct wl_resource *r, uint32_t id)
{
	Dbuf *d;
	int i;

	NEW(d);
	for(i = 0; i < 4; i++)
		d->fd[i] = -1;
	d->fence = -1;
	if(mkres(c, &zwp_linux_buffer_params_v1_interface, wl_resource_get_version(r), id, &params_impl, d, paramsgone) == NULL)
		free(d);
}

static const struct zwp_linux_dmabuf_feedback_v1_interface feedback_impl = { destroyreq };

/* What we take, and on which device: the same for every surface. */
static void
tranche(struct wl_resource *f, struct wl_array *idx, uint32_t flags)
{
	struct wl_array dev;
	dev_t d = gpudev;

	dev = (struct wl_array){ sizeof d, sizeof d, &d };
	zwp_linux_dmabuf_feedback_v1_send_tranche_target_device(f, &dev);
	zwp_linux_dmabuf_feedback_v1_send_tranche_flags(f, flags);
	zwp_linux_dmabuf_feedback_v1_send_tranche_formats(f, idx);
	zwp_linux_dmabuf_feedback_v1_send_tranche_done(f);
}

/* What buffers to make. For a fullscreen window best those that the display
 * can show itself: others may be faster to draw in, but need composing. */
static void
sendfeedback(struct wl_resource *f, int full)
{
	struct wl_array idx, dev;
	dev_t d = gpudev;
	uint16_t *p;
	int i;

	if(nformats == 0)
		return;
	dev = (struct wl_array){ sizeof d, sizeof d, &d };
	zwp_linux_dmabuf_feedback_v1_send_format_table(f, formatfd, nformats*sizeof formats[0]);
	zwp_linux_dmabuf_feedback_v1_send_main_device(f, &dev);
	if(full && nscans > 0){
		idx = (struct wl_array){ nscans*sizeof *p, nscans*sizeof *p, scans };
		tranche(f, &idx, ZWP_LINUX_DMABUF_FEEDBACK_V1_TRANCHE_FLAGS_SCANOUT);
	}
	wl_array_init(&idx);
	if((p = wl_array_add(&idx, nformats*sizeof *p)) != NULL)
		for(i = 0; i < nformats; i++)
			p[i] = i;
	tranche(f, &idx, 0);
	zwp_linux_dmabuf_feedback_v1_send_done(f);
	wl_array_release(&idx);
}

static struct wl_resource*
mkfeedback(struct wl_client *c, struct wl_resource *r, uint32_t id)
{
	struct wl_resource *f;

	f = mkres(c, &zwp_linux_dmabuf_feedback_v1_interface, wl_resource_get_version(r), id, &feedback_impl, NULL, unlinkres);
	if(f)
		wl_list_init(wl_resource_get_link(f));
	return f;
}

static void
dma_feedback(struct wl_client *c, struct wl_resource *r, uint32_t id)
{
	struct wl_resource *f;

	if((f = mkfeedback(c, r, id)) != NULL)
		sendfeedback(f, 0);
}

static void
dma_surffeedback(struct wl_client *c, struct wl_resource *r, uint32_t id, struct wl_resource *sr)
{
	Surf *s = wl_resource_get_user_data(sr);
	struct wl_resource *f;

	if((f = mkfeedback(c, r, id)) == NULL)
		return;
	wl_list_insert(&s->feedbacks, wl_resource_get_link(f));
	sendfeedback(f, s->full);
}

static const struct zwp_linux_dmabuf_v1_interface dmabuf_impl = {
	destroyreq, dma_params, dma_feedback, dma_surffeedback,
};

static void
binddmabuf(struct wl_client *c, void *data, uint32_t v, uint32_t id)
{
	struct wl_resource *r;
	int i;

	(void)data;
	r = mkres(c, &zwp_linux_dmabuf_v1_interface, v, id, &dmabuf_impl, NULL, NULL);
	if(r == NULL || v >= ZWP_LINUX_DMABUF_V1_GET_DEFAULT_FEEDBACK_SINCE_VERSION)
		return;
	for(i = 0; i < nformats; i++){
		if(formats[i].mod == ~0ULL>>8)
			zwp_linux_dmabuf_v1_send_format(r, formats[i].format);
		if(v >= ZWP_LINUX_DMABUF_V1_MODIFIER_SINCE_VERSION)
			zwp_linux_dmabuf_v1_send_modifier(r, formats[i].format, formats[i].mod>>32, formats[i].mod);
	}
}

/* ---- explicit sync ---- */

#ifdef SYNCOBJ
#define SYNCSURF Surf *s = wl_resource_get_user_data(r); (void)c; \
	if(s == NULL){ wl_resource_post_error(r, WP_LINUX_DRM_SYNCOBJ_SURFACE_V1_ERROR_NO_SURFACE, "no surface"); return; }

static void
setpoint(Point *p, struct wl_resource *tr, uint32_t hi, uint32_t lo)
{
	freepoint(p);
	p->t = wl_resource_get_user_data(tr);
	p->t->refs++;
	p->n = (uint64_t)hi<<32 | lo;
}

static void ss_acquire(struct wl_client *c, struct wl_resource *r, struct wl_resource *t, uint32_t hi, uint32_t lo)
{ SYNCSURF; setpoint(&s->acq, t, hi, lo); }
static void ss_release(struct wl_client *c, struct wl_resource *r, struct wl_resource *t, uint32_t hi, uint32_t lo)
{ SYNCSURF; setpoint(&s->rel, t, hi, lo); }

static const struct wp_linux_drm_syncobj_surface_v1_interface syncsurf_impl = { destroyreq, ss_acquire, ss_release };
static const struct wp_linux_drm_syncobj_timeline_v1_interface timeline_impl = { destroyreq };

static void
syncsurfgone(struct wl_resource *r)
{
	Surf *s = wl_resource_get_user_data(r);

	if(s == NULL)
		return;
	s->syncres = NULL;
	freepoint(&s->acq);
	freepoint(&s->rel);
}

static void
timelinegone(struct wl_resource *r)
{
	Point p = { wl_resource_get_user_data(r), 0 };

	freepoint(&p);
}

static void
sm_surface(struct wl_client *c, struct wl_resource *r, uint32_t id, struct wl_resource *sr)
{
	Surf *s = wl_resource_get_user_data(sr);

	if(s->syncres){
		wl_resource_post_error(r, WP_LINUX_DRM_SYNCOBJ_MANAGER_V1_ERROR_SURFACE_EXISTS, "it has explicit sync already");
		return;
	}
	s->syncres = mkres(c, &wp_linux_drm_syncobj_surface_v1_interface, 1, id, &syncsurf_impl, s, syncsurfgone);
}

static void
sm_timeline(struct wl_client *c, struct wl_resource *r, uint32_t id, int32_t fd)
{
	Timeline *t;
	uint32_t h;
	int bad;

	bad = drmSyncobjFDToHandle(drmfd, fd, &h);
	close(fd);
	if(bad){
		wl_resource_post_error(r, WP_LINUX_DRM_SYNCOBJ_MANAGER_V1_ERROR_INVALID_TIMELINE, "not a drm_syncobj");
		return;
	}
	NEW(t);
	t->handle = h;
	t->refs = 1;
	if(mkres(c, &wp_linux_drm_syncobj_timeline_v1_interface, 1, id, &timeline_impl, t, timelinegone) == NULL){
		drmSyncobjDestroy(drmfd, h);
		free(t);
	}
}

static const struct wp_linux_drm_syncobj_manager_v1_interface syncmgr_impl = { destroyreq, sm_surface, sm_timeline };

static void
bindsync(struct wl_client *c, void *data, uint32_t v, uint32_t id)
{
	(void)data;
	mkres(c, &wp_linux_drm_syncobj_manager_v1_interface, v, id, &syncmgr_impl, NULL, NULL);
}

/* Offer it, if the kernel can tell us of points through eventfds. */
static void
startsync(void)
{
	drmDevice *d;
	uint64_t cap;
	uint32_t h;
	int e, ok;

	if(drmGetDeviceFromDevId(gpudev, 0, &d) != 0)
		return;
	if(drmfd < 0 && (d->available_nodes & 1<<DRM_NODE_RENDER))
		drmfd = open(d->nodes[DRM_NODE_RENDER], O_RDWR|O_CLOEXEC);
	drmFreeDevice(&d);
	if(drmfd < 0 || drmGetCap(drmfd, DRM_CAP_SYNCOBJ_TIMELINE, &cap) != 0 || !cap
	|| drmSyncobjCreate(drmfd, 0, &h) != 0)
		return;
	e = eventfd(0, EFD_CLOEXEC);
	ok = drmSyncobjEventfd(drmfd, h, 1, e, 0) == 0;
	close(e);
	drmSyncobjDestroy(drmfd, h);
	if(ok)
		syncglobal = wl_global_create(dpy, &wp_linux_drm_syncobj_manager_v1_interface, 1, NULL, bindsync);
}
#else
static void startsync(void) { }
#endif

/* p9wm has a GPU: its table of n formats is in fd. */
static void
setformats(int n, unsigned maj, unsigned min, int fd)
{
	struct stat st;
	void *p;

	if(dmaglobal || n <= 0 || n > 65535 || fstat(fd, &st) < 0 || st.st_size < (off_t)(n*sizeof formats[0]))
		return;
	p = mmap(NULL, n*sizeof formats[0], PROT_READ, MAP_PRIVATE, fd, 0);
	if(p == MAP_FAILED)
		return;
	formats = p;
	nformats = n;
	formatfd = fcntl(fd, F_DUPFD_CLOEXEC, 0);
	gpudev = makedev(maj, min);
	dmaglobal = wl_global_create(dpy, &zwp_linux_dmabuf_v1_interface, 4, NULL, binddmabuf);
	startsync();
}

/* p9wm said rel: no tree of its has buffer id, once fence is done. */
static void
released(int id, int fence)
{
	Dbuf *d;

	wl_list_for_each(d, &dbufs, link)
		if(d->id == id){
			if(d->held > 0)
				d->held--;
			if(d->fence >= 0)
				close(d->fence);
			d->fence = fence >= 0 ? fcntl(fence, F_DUPFD_CLOEXEC, 0) : -1;
			dbcheck(d);
			return;
		}
}

/* ---- outputs and globals ---- */

static const struct wl_output_interface output_impl = { destroyreq };

static void
bindout(struct wl_client *c, void *data, uint32_t v, uint32_t id)
{
	Out *o = data;
	struct wl_resource *r;
	Surf *s;

	r = mkres(c, &wl_output_interface, v, id, &output_impl, o, unlinkres);
	if(r == NULL)
		return;
	wl_list_insert(&o->res, wl_resource_get_link(r));
	wl_output_send_geometry(r, o->lx, o->ly, 0, 0, WL_OUTPUT_SUBPIXEL_UNKNOWN, "p9wm", o->name, 0);
	wl_output_send_mode(r, WL_OUTPUT_MODE_CURRENT, o->w, o->h, 60000);
	if(v >= WL_OUTPUT_SCALE_SINCE_VERSION)
		wl_output_send_scale(r, (o->k + One-1)/One);	/* finer: wp_fractional_scale */
	if(v >= WL_OUTPUT_NAME_SINCE_VERSION){
		wl_output_send_name(r, o->name);
		wl_output_send_description(r, o->name);	/* xfdesktop crashes without */
	}
	if(v >= WL_OUTPUT_DONE_SINCE_VERSION)
		wl_output_send_done(r);
	deskout(r);
	wl_list_for_each(s, &surfs, link)	/* what is on it already */
		if(s->on == o && clientof(s) == c)
			wl_surface_send_enter(s->res, r);
}

/* Old outputs are withdrawn but kept: clients may still bind or name them. */
static void
clearouts(void)
{
	while(nout > 0)
		wl_global_remove(outs[--nout]->g);
	curout = 0;
}

/* Where programs see the monitors: their sizes are smaller by the scales, and
 * they mustn't overlap (Xwayland would mix them up). */
static void
placeouts(void)
{
	Out *o, *p;
	int i, j, n, same;

	same = 1;
	for(i = 1; i < nout; i++)
		same &= outs[i]->k == outs[0]->k;
	for(i = 0; i < nout; i++){
		o = outs[i];
		o->lx = same ? px(o->x, One*One/o->k) : 0;
		o->ly = same ? px(o->y, One*One/o->k) : 0;
	}
	for(n = 0; !same && n < nout; n++)
		for(i = 0; i < nout; i++)
			for(j = 0; j < nout; j++){
				o = outs[i];
				p = outs[j];
				if(p->x + p->w <= o->x && o->lx < p->lx + p->lw)
					o->lx = p->lx + p->lw;
				if(p->y + p->h <= o->y && o->ly < p->ly + p->lh)
					o->ly = p->ly + p->lh;
			}
}

static void
addout(char *name, int x, int y, int w, int h, int k)
{
	Out *o;
	Surf *s;
	int i;

	if(nout == Maxout)
		return;
	NEW(o);
	snprintf(o->name, sizeof o->name, "%s", name);
	o->x = x; o->y = y; o->w = w; o->h = h; o->k = k;
	o->lw = unpx(w, k); o->lh = unpx(h, k);
	wl_list_init(&o->res);
	o->use.x0 = x; o->use.y0 = y; o->use.x1 = x + w; o->use.y1 = y + h;
	outs[nout++] = o;
	if(nout < wantouts)	/* what follows depends on them all */
		return;
	placeouts();
	for(i = 0; i < nout; i++)
		outs[i]->g = wl_global_create(dpy, &wl_output_interface, 4, outs[i], bindout);
	wl_list_for_each(s, &surfs, link){
		s->on = NULL;	/* the old ones are gone */
		if(s->role == Layer && s->layer){
			relayer(s);
			rescaled(s);
		}
	}
	wl_list_for_each(s, &surfs, link)
		tellscale(s);
}

typedef struct Global Global;
struct Global {
	const struct wl_interface *i;
	int v;
	const void *impl;
};

static const Global globals[] = {
	{ &wl_compositor_interface, 6, &compositor_impl },
	{ &wl_subcompositor_interface, 1, &subcomp_impl },
	{ &wl_data_device_manager_interface, 3, &ddm_impl },
	{ &zwp_primary_selection_device_manager_v1_interface, 1, &primmgr_impl },
	{ &wl_seat_interface, 5, &seat_impl },
	{ &xdg_wm_base_interface, 2, &wmbase_impl },
	{ &zxdg_decoration_manager_v1_interface, 1, &decomgr_impl },
	{ &zwlr_layer_shell_v1_interface, 4, &layershell_impl },
	{ &xdg_activation_v1_interface, 1, &activation_impl },
	{ &wp_viewporter_interface, 1, &viewporter_impl },
	{ &zxdg_output_manager_v1_interface, 3, &xdgoutmgr_impl },
	{ &zwp_idle_inhibit_manager_v1_interface, 1, &inhmgr_impl },
	{ &wp_fractional_scale_manager_v1_interface, 1, &fracmgr_impl },
	{ &zwp_pointer_constraints_v1_interface, 1, &cons_impl },
	{ &zwp_relative_pointer_manager_v1_interface, 1, &relmgr_impl },
};

static void
bindglobal(struct wl_client *c, void *data, uint32_t v, uint32_t id)
{
	const Global *g = data;
	struct wl_resource *r;

	r = mkres(c, g->i, v, id, g->impl, NULL, NULL);
	if(r && g->i == &wl_seat_interface){
		wl_seat_send_capabilities(r, WL_SEAT_CAPABILITY_POINTER|WL_SEAT_CAPABILITY_KEYBOARD);
		if(v >= WL_SEAT_NAME_SINCE_VERSION)
			wl_seat_send_name(r, "seat0");
	}
}

/* ---- from p9wm ---- */

static Surf*
surfid(int id)
{
	Surf *s;

	wl_list_for_each(s, &surfs, link)
		if(s->id == id)
			return s;
	return NULL;
}

const char*
appid(int id)
{
	Surf *s;

	s = surfid(id);
	return s && s->app ? s->app : "";
}

void
setmax(int id, int on)
{
	Surf *s;

	s = surfid(id);
	if(s == NULL || s->max == (on != 0))
		return;
	s->max = s->wantmax = on != 0;
	conftop(s);
}

static void
run(char *m, int fd)
{
	char name[32];
	Surf *s, *t;
	struct stat st;
	int id, a, b, c, d;
	unsigned ms, min;
	char *p;

	if(deskrun(m))
		return;
	if(sscanf(m, "mouse %d %d %d %d %u", &id, &a, &b, &c, &ms) == 5)
		onmouse(id ? surfid(id) : NULL, a, b, c, ms);
	else if(sscanf(m, "scroll %d %d %d %d %u", &id, &a, &b, &c, &ms) == 5 && c >= 0 && c <= 2)
		onscroll(surfid(id), a, b, c, ms);
	else if(sscanf(m, "moved %d %d %d %d %u", &a, &b, &c, &d, &ms) == 5)
		onmoved(a, b, c, d, ms);
	else if(sscanf(m, "key %d %d %d", &a, &b, &c) == 3)
		onkey(a, b, c);
	else if(strcmp(m, "release") == 0){
		for(a = 0; a < nelem(pressed); a++)
			if(pressed[a])
				onkey(a, 0, 1);
	}else if(sscanf(m, "rune %d %d", &a, &b) == 2)
		onrune(a, b);
	else if(sscanf(m, "focus %d %d", &id, &a) == 2){
		curout = a;
		setkfocus(id ? surfid(id) : NULL);
	}else if(sscanf(m, "size %d %d %d %d %d", &id, &a, &b, &c, &d) == 5 && c > 0){
		s = surfid(id);
		if(s && s->top){
			s->cw = unpx(a, c);
			s->ch = unpx(b, c);
			s->aw = s->ah = 0;
			if(s->k != c || s->lout != d){
				s->k = c;
				s->lout = d;
				rescaled(s);
			}
			conftop(s);
		}
	}else if(sscanf(m, "full %d %d", &id, &a) == 2){
		s = surfid(id);
		if(s && s->top){
			if(s->full != a){
				struct wl_resource *f;

				s->full = a;
				wl_resource_for_each(f, &s->feedbacks)
					sendfeedback(f, a);
			}
			s->wantfull = a;
			conftop(s);	/* a size may follow, or not */
		}
	}else if(sscanf(m, "close %d", &id) == 1){
		s = surfid(id);
		if(s && s->top)
			xdg_toplevel_send_close(s->top);
	}else if(sscanf(m, "drop %d", &a) == 1)
		drop(a);
	else if(strncmp(m, "token ", 6) == 0){
		addtoken(m+6);
		granted = 1;
		grantms = msec();
	}else if(strcmp(m, "outside") == 0){
		wl_list_for_each_safe(s, t, &surfs, link)
			if(s->pop && s->grab && s->mapped)
				xdg_popup_send_popup_done(s->pop);
	}else if(sscanf(m, "rel %d", &id) == 1)
		released(id, fd);
	else if(sscanf(m, "dmabuf %d %u %u", &a, &ms, &min) == 3 && fd >= 0)
		setformats(a, ms, min, fd);
	else if(sscanf(m, "scan %d", &a) == 1 && fd >= 0){
		free(scans);
		nscans = 0;
		scans = xcalloc(a*sizeof scans[0]);
		if(pread(fd, scans, a*sizeof scans[0], 0) == (ssize_t)(a*sizeof scans[0]))
			nscans = a;
	}else if(strcmp(m, "nodmabuf") == 0){	/* kept, as old outputs are */
		if(dmaglobal)
			wl_global_remove(dmaglobal);
		if(syncglobal)
			wl_global_remove(syncglobal);
		dmaglobal = syncglobal = NULL;
	}else if(sscanf(m, "outs %d", &a) == 1){
		clearouts();
		gotouts = 1;
		wantouts = a < Maxout ? a : Maxout;
	}
	else if(sscanf(m, "out %31s %d %d %d %d %d", name, &a, &b, &c, &d, &id) == 6 && id > 0)
		addout(name, a, b, c, d, id);
	else if(strncmp(m, "image ", 6) == 0){
		if((a = open(m+6, O_RDONLY|O_CLOEXEC)) < 0 || fstat(a, &st) < 0 || !S_ISREG(st.st_mode)
		|| st.st_size == 0 || st.st_size > 256<<20)
			fprintf(stderr, "p9wl: image %.200s: can't read it\n", m+6);
		else{
			noimage();
			image = xcalloc(st.st_size);
			imagelen = read(a, image, st.st_size);
			if(imagelen != (size_t)st.st_size)
				noimage();
			if(selsrc)
				wl_data_source_send_cancelled(selsrc->res);
			selsrc = NULL;
			if(kfocus)
				sendselection(clientof(kfocus), NULL);
		}
		if(a >= 0)
			close(a);
	}else if(strncmp(m, "snarf ", 6) == 0){
		if(image)
			noimage();
		else if(snarf && strcmp(snarf, m+6) == 0)
			return;		/* our own, coming back */
		free(snarf);
		snarf = strdup(m+6);
		if(selsrc)
			wl_data_source_send_cancelled(selsrc->res);
		selsrc = NULL;
		if(kfocus)
			sendselection(clientof(kfocus), NULL);
	}else if(strcmp(m, "keymap") == 0 && fd >= 0 && fstat(fd, &st) == 0 && st.st_size > 0){
		p = mmap(NULL, st.st_size, PROT_READ, MAP_PRIVATE, fd, 0);
		if(p != MAP_FAILED){
			setkeymap(p);
			munmap(p, st.st_size);
		}
	}else
		fprintf(stderr, "p9wl: from p9wm: %.60s?\n", m);
}

static int
onp9wm(int s, uint32_t mask, void *data)
{
	static char buf[Maxmsg+1];
	struct msghdr m;
	struct iovec v;
	union { struct cmsghdr h; char b[CMSG_SPACE(sizeof(int))]; } c;
	struct cmsghdr *h;
	int n, fd;

	(void)mask; (void)data;
	for(;;){
		memset(&m, 0, sizeof m);
		v.iov_base = buf;
		v.iov_len = Maxmsg;
		m.msg_iov = &v;
		m.msg_iovlen = 1;
		m.msg_control = c.b;
		m.msg_controllen = sizeof c.b;
		n = recvmsg(s, &m, MSG_DONTWAIT|MSG_CMSG_CLOEXEC);
		if(n < 0 && (errno == EAGAIN || errno == EINTR))
			return 0;
		if(n <= 0){
			wl_display_terminate(dpy);
			return 0;
		}
		fd = -1;
		for(h = CMSG_FIRSTHDR(&m); h; h = CMSG_NXTHDR(&m, h))
			if(h->cmsg_level == SOL_SOCKET && h->cmsg_type == SCM_RIGHTS)
				memcpy(&fd, CMSG_DATA(h), sizeof fd);
		buf[n] = 0;
		run(buf, fd);
		if(fd >= 0)
			close(fd);
	}
}

/* ---- our socket ----
 * wl_display_add_socket_auto's would do, but out of fds its accept fails
 * for ever, with the socket still ready: 100% CPU. Ours waits. */

static int lsock = -1;
static struct wl_event_source *lsockev, *lsocktimer;

static int
oncall(int s, uint32_t mask, void *data)
{
	int fd;

	(void)mask; (void)data;
	fd = accept4(s, NULL, NULL, SOCK_CLOEXEC);
	if(fd >= 0){
		if(wl_client_create(dpy, fd) == NULL)
			close(fd);
	}else if(errno != EAGAIN && errno != EINTR && errno != ECONNABORTED){
		fprintf(stderr, "p9wl: accept: %s\n", strerror(errno));
		wl_event_source_fd_update(lsockev, 0);
		wl_event_source_timer_update(lsocktimer, 1000);
	}
	return 0;
}

static int
callagain(void *data)
{
	(void)data;
	wl_event_source_fd_update(lsockev, WL_EVENT_READABLE);
	return 0;
}

/* Listen on the first free wayland-N, locked as libwayland does. */
static const char*
listenauto(void)
{
	static char name[16];
	struct sockaddr_un sa;
	char lock[sizeof sa.sun_path + 8];
	const char *dir;
	int i, fd;

	dir = getenv("XDG_RUNTIME_DIR");
	if(dir == NULL || dir[0] != '/'){
		errno = ENOENT;
		return NULL;
	}
	for(i = 0; i <= 32; i++){
		snprintf(name, sizeof name, "wayland-%d", i);
		memset(&sa, 0, sizeof sa);
		sa.sun_family = AF_UNIX;
		if(snprintf(sa.sun_path, sizeof sa.sun_path, "%s/%s", dir, name) >= (int)sizeof sa.sun_path){
			errno = ENAMETOOLONG;
			return NULL;
		}
		snprintf(lock, sizeof lock, "%s.lock", sa.sun_path);
		fd = open(lock, O_CREAT|O_CLOEXEC|O_RDWR, 0660);
		if(fd < 0)
			return NULL;
		if(flock(fd, LOCK_EX|LOCK_NB) < 0){	/* another compositor's */
			close(fd);
			continue;
		}
		unlink(sa.sun_path);		/* left by a dead one */
		lsock = socket(AF_UNIX, SOCK_STREAM|SOCK_CLOEXEC|SOCK_NONBLOCK, 0);
		if(lsock < 0 || bind(lsock, (struct sockaddr*)&sa, sizeof sa) < 0 || listen(lsock, 128) < 0)
			return NULL;
		lsocktimer = wl_event_loop_add_timer(loop, callagain, NULL);
		lsockev = wl_event_loop_add_fd(loop, lsock, WL_EVENT_READABLE, oncall, NULL);
		return lsockev && lsocktimer ? name : NULL;	/* fd stays open: the lock */
	}
	errno = EADDRINUSE;
	return NULL;
}

int
main(int argc, char **argv)
{
	struct sockaddr_un sa;
	const char *name;
	int i;

	if(argc == 2 && (strcmp(argv[1], "-h") == 0 || strcmp(argv[1], "--help") == 0)){
		printf("usage: p9wl socket\n\n"
			"Wayland programs in p9wm, which starts this for p9wm -wl. It connects to\n"
			"p9wm at socket and prints the display's name, for WAYLAND_DISPLAY.\n");
		return 0;
	}
	if(argc != 2 || strlen(argv[1]) >= sizeof sa.sun_path){
		fprintf(stderr, "usage: p9wl socket (p9wm starts it)\n");
		return 2;
	}
	signal(SIGPIPE, SIG_IGN);
	sock = socket(AF_UNIX, SOCK_SEQPACKET|SOCK_CLOEXEC, 0);
	memset(&sa, 0, sizeof sa);
	sa.sun_family = AF_UNIX;
	strcpy(sa.sun_path, argv[1]);
	if(sock < 0 || connect(sock, (struct sockaddr*)&sa, sizeof sa) < 0){
		fprintf(stderr, "p9wl: %s: %s\n", argv[1], strerror(errno));
		return 1;
	}
	wl_list_init(&surfs);
	wl_list_init(&dbufs);
	wl_list_init(&pointers);
	wl_list_init(&cons);
	wl_list_init(&relptrs);
	wl_list_init(&keyboards);
	wl_list_init(&datadevs);
	wl_list_init(&primdevs);
	wl_list_init(&inhibitors);
	xkb = xkb_context_new(XKB_CONTEXT_NO_FLAGS);
	setkeymap(NULL);
	dpy = wl_display_create();
	loop = wl_display_get_event_loop(dpy);
	frametimer = wl_event_loop_add_timer(loop, onframe, NULL);
	wl_display_init_shm(dpy);
	for(i = 0; i < nelem(globals); i++)
		wl_global_create(dpy, globals[i].i, globals[i].v, (void*)&globals[i], bindglobal);
	/* the outputs, and before them the GPU: any client should find both */
	for(i = 0; i < 30 && !gotouts; i++){
		struct pollfd p = { sock, POLLIN, 0 };
		if(poll(&p, 1, 100) > 0)
			onp9wm(sock, 0, NULL);
	}
	wl_event_loop_add_fd(loop, sock, WL_EVENT_READABLE, onp9wm, NULL);
	name = listenauto();
	if(name == NULL){
		fprintf(stderr, "p9wl: no Wayland socket: %s\n", strerror(errno));
		return 1;
	}
	printf("%s\n", name);
	fflush(stdout);
	wl_display_run(dpy);
	wl_display_destroy_clients(dpy);
	return 0;
}
