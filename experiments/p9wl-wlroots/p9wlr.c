/*
 * p9wlr: p9wl's work done with wlroots.
 * It speaks p9wl's messages (gui/p9wm/wm/ext.c), so p9wm runs it as p9wl.
 *
 * wlroots has the protocols: surfaces, subsurfaces, buffers, xdg-shell, the
 * seat, explicit sync. It gets no renderer and no display: p9wm draws. Here
 * is what goes between the two: a surface's tree becomes a "tree" message,
 * p9wm's input goes to the seat, and where things go is as in p9wl.
 */
#define _GNU_SOURCE
#include <errno.h>
#include <fcntl.h>
#include <math.h>
#include <signal.h>
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <poll.h>
#include <sys/file.h>
#include <sys/mman.h>
#include <sys/random.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/sysmacros.h>
#include <sys/un.h>
#include <sys/wait.h>
#include <time.h>
#include <unistd.h>
#include <linux/input-event-codes.h>
#include <drm_fourcc.h>
#include <xf86drm.h>
#include <wlr/backend/headless.h>
#include <wlr/interfaces/wlr_keyboard.h>
#include <wlr/render/drm_format_set.h>
#include <wlr/render/drm_syncobj.h>
#include <wlr/types/wlr_buffer.h>
#include <wlr/types/wlr_compositor.h>
#include <wlr/types/wlr_cursor_shape_v1.h>
#include <wlr/types/wlr_data_device.h>
#include <wlr/types/wlr_ext_workspace_v1.h>
#include <wlr/types/wlr_foreign_toplevel_management_v1.h>
#include <wlr/types/wlr_fractional_scale_v1.h>
#include <wlr/types/wlr_idle_inhibit_v1.h>
#include <wlr/types/wlr_layer_shell_v1.h>
#include <wlr/types/wlr_linux_dmabuf_v1.h>
#include <wlr/types/wlr_linux_drm_syncobj_v1.h>
#include <wlr/types/wlr_output.h>
#include <wlr/types/wlr_output_layout.h>
#include <wlr/types/wlr_pointer_constraints_v1.h>
#include <wlr/types/wlr_primary_selection.h>
#include <wlr/types/wlr_primary_selection_v1.h>
#include <wlr/types/wlr_relative_pointer_v1.h>
#include <wlr/types/wlr_seat.h>
#include <wlr/types/wlr_shm.h>
#include <wlr/types/wlr_subcompositor.h>
#include <wlr/types/wlr_viewporter.h>
#include <wlr/types/wlr_xdg_decoration_v1.h>
#include <wlr/types/wlr_xdg_output_v1.h>
#include <wlr/types/wlr_xdg_shell.h>
#include <wlr/util/edges.h>
#include <wlr/util/log.h>
#include <wlr/xcursor.h>
#include "linux-dmabuf-v1-protocol.h"
#include "xdg-activation-v1-protocol.h"

#define nelem(a) ((int)(sizeof(a)/sizeof(a)[0]))
#define LISTEN(sig, l, f) ((l)->notify = (f), wl_signal_add((sig), (l)))
#define OF(l, type, field) ((type*)((char*)(l) - offsetof(type, field)))

enum { Maxmsg = 65536 + 64, Maxsel = 65535, Maxpart = 256, Maxout = 8 };
enum { One = 120 };	/* a scale of 1, as wp_fractional_scale counts */

typedef struct Box Box;
struct Box { int x0, y0, x1, y1; };

typedef struct Out Out;
struct Out {
	char	name[32];
	int	x, y, w, h;	/* in pixels */
	int	k;		/* how large things are on it: One is 1 */
	int	lx, ly, lw, lh;	/* as programs see it: smaller by that */
	Box	use;		/* what bars leave for windows */
	struct wlr_output *o;
};

/* A client's dmabuf that p9wm knows; as long as wlroots has it. */
typedef struct Dbuf Dbuf;
struct Dbuf {
	struct wlr_addon addon;
	struct wlr_buffer *b;
	struct wl_list link;
	int	id;
	int	uses;		/* in our trees, and as a surface's buffer */
	int	intree;
	int	held;		/* by p9wm: up as intree leaves 0, down with rel */
	int	locked;
	int	fence;		/* p9wm's, that came with rel */
	uint64_t	point;	/* on rel: signalled as the client gets it back */
	struct wlr_drm_syncobj_timeline *rel;
};

typedef struct {
	int	id;
	int	v[8];
	Dbuf	*d;
} Part;

/* What a program says of a layer surface: compared, to see changes. */
typedef struct Layer Layer;
struct Layer {
	int	w, h, zone, t, r, b, l, kbd, under;	/* under: below the windows */
	uint32_t anchor, edge;
};

typedef struct Surf Surf;
struct Surf {
	struct wl_list link;
	struct wlr_surface *s;
	struct wlr_xdg_toplevel *top;
	struct wlr_xdg_popup *pop;
	struct wlr_layer_surface_v1 *lay;
	int	id;
	int	sent;		/* p9wm knows this window, or overlay */
	int	mapped;		/* and shows it */
	int	awake;		/* p9wm was told that it is watched: see tellawake */
	int	cw, ch;		/* the size p9wm gave */
	int	aw, ah;		/* the size it chose itself, as p9wm was told */
	int	full, max;
	uint32_t conf;		/* the last configure */
	int	k;		/* toplevel: its window's scale */
	int	lout;		/* its monitor's number; -1: the current one */
	Out	*on;		/* the monitor it was told it is on */
	int	ox, oy, ow, oh;	/* popup and layer: where p9wm was told it is */
	Layer	l;
	int	configured, reconf;
	char	*takes;		/* where p9wm was told it takes the mouse; NULL: everywhere */
	Dbuf	*db;		/* what it shows: a dmabuf, or */
	uint32_t *pix;		/* our copy, shared with p9wm */
	int	pid, pw, ph;
	Part	*tree;		/* what p9wm shows of it */
	int	ntree, tw, th;
	struct wl_listener commit, destroy, unmap, title, fulls, maxim, minim, move, resize, topgone, popgone, laygone;
};

static int sock, nextid = 1, nextdb = 1, gotouts, wantouts, drmfd = -1;
static Out *outs[Maxout];
static int nout, curout;
static int desks;			/* workspaces; 0: the policy isn't a desktop's */
static int desk;			/* the one shown, from 1 */
static struct wl_display *dpy;
static struct wl_event_loop *loop;
static struct wl_event_source *frametimer;
static struct wlr_backend *backend;
static struct wlr_output_layout *layout;
static struct wlr_seat *seat;
static struct wlr_keyboard kbd;
static struct wlr_linux_dmabuf_v1 *dmabuf;
static struct wl_list surfs, dbufs;
static struct wlr_surface *cursor;
static struct wlr_drag *drag;		/* what is dragged, */
static Surf *icon;			/* and what it looks like */
static int buttons;
static int curhx, curhy, framearmed;
static Surf *kfocus;
static uint32_t down[64];		/* keys the focused client has down */
static int ndown;
static unsigned char pressed[768];	/* as kbd knows */
static struct xkb_context *xkb;
static char *basemap;			/* the keymap's text, before addkey */
static struct { uint32_t format, pad; uint64_t mod; } *formats;	/* what p9wm's GPU reads */
static uint16_t *scans;			/* those the display can show itself */
static int nformats, nscans;
static dev_t gpudev;
static struct wlr_linux_drm_syncobj_manager_v1 *syncobj;

static uint32_t
msec(void)
{
	struct timespec t;

	clock_gettime(CLOCK_MONOTONIC, &t);
	return t.tv_sec*1000 + t.tv_nsec/1000000;
}

static void*
xcalloc(size_t n)
{
	void *p;

	if((p = calloc(1, n)) == NULL)
		abort();
	return p;
}

static void
sendfds(const int *fd, int nfd, const char *fmt, ...)
{
	static char buf[Maxmsg];
	union { struct cmsghdr h; char b[CMSG_SPACE(4*sizeof(int))]; } c;
	struct iovec v = { buf };
	struct msghdr m = { .msg_iov = &v, .msg_iovlen = 1 };
	va_list arg;

	va_start(arg, fmt);
	v.iov_len = vsnprintf(buf, sizeof buf, fmt, arg);
	va_end(arg);
	if(v.iov_len >= sizeof buf)
		v.iov_len = sizeof buf - 1;
	if(nfd > 0){
		memset(&c, 0, sizeof c);
		m.msg_control = c.b;
		m.msg_controllen = CMSG_SPACE(nfd*sizeof(int));
		c.h.cmsg_level = SOL_SOCKET;
		c.h.cmsg_type = SCM_RIGHTS;
		c.h.cmsg_len = CMSG_LEN(nfd*sizeof(int));
		memcpy(CMSG_DATA(&c.h), fd, nfd*sizeof(int));
	}
	while(sendmsg(sock, &m, MSG_NOSIGNAL) < 0)
		if(errno != EINTR)
			exit(1);
}
#define tell(...) sendfds(NULL, 0, __VA_ARGS__)

static int
mkmem(size_t len, void **p)
{
	int fd;

	fd = memfd_create("p9wl", MFD_CLOEXEC|MFD_ALLOW_SEALING);
	if(fd < 0 || ftruncate(fd, len) < 0 || fcntl(fd, F_ADD_SEALS, F_SEAL_SHRINK) < 0
	|| (*p = mmap(NULL, len, PROT_READ|PROT_WRITE, MAP_SHARED, fd, 0)) == MAP_FAILED)
		abort();
	return fd;
}

/* ---- buffers ---- */

static void
dbgone(struct wlr_addon *a)
{
	Dbuf *d = OF(a, Dbuf, addon);

	tell("free %d", d->id);
	wlr_addon_finish(a);
	wl_list_remove(&d->link);
	if(d->rel)
		wlr_drm_syncobj_timeline_unref(d->rel);
	if(d->fence >= 0)
		close(d->fence);
	free(d);
}
static const struct wlr_addon_interface dbaddon = { "p9wl", dbgone };

static Dbuf*
dbof(struct wlr_buffer *b, struct wlr_dmabuf_attributes *a)
{
	struct wlr_addon *ad;
	char m[256];
	Dbuf *d;
	int i, n;

	if((ad = wlr_addon_find(&b->addons, NULL, &dbaddon)) != NULL)
		return OF(ad, Dbuf, addon);
	d = xcalloc(sizeof *d);
	d->b = b;
	d->fence = -1;
	d->id = nextdb++;
	wlr_addon_init(&d->addon, &b->addons, NULL, &dbaddon);
	wl_list_insert(&dbufs, &d->link);
	n = snprintf(m, sizeof m, "dbuf %d %d %d %u %llx %d", d->id, a->width, a->height, a->format,
		(unsigned long long)a->modifier, a->n_planes);
	for(i = 0; i < a->n_planes; i++)
		n += snprintf(m+n, sizeof m - n, " %u %u", a->offset[i], a->stride[i]);
	sendfds(a->fd, a->n_planes, "%s", m);
	return d;
}

/* The client gets it back once neither we nor p9wm show it. */
static void
dbuse(Dbuf *d, int n)
{
	if(d == NULL)
		return;
	d->uses += n;
	if(d->uses > 0 || d->held > 0){
		if(!d->locked)
			wlr_buffer_lock(d->b);
		d->locked = 1;
	}else if(d->locked){
		d->locked = 0;
		if(d->rel && (d->fence < 0 || !wlr_drm_syncobj_timeline_import_sync_file(d->rel, d->point, d->fence)))
			wlr_drm_syncobj_timeline_signal(d->rel, d->point);
		if(d->fence >= 0)
			close(d->fence);
		d->fence = -1;
		wlr_buffer_unlock(d->b);	/* d may be gone now */
	}
}

static void
freepix(Surf *s)
{
	if(s->pix == NULL)
		return;
	tell("free %d", s->pid);
	munmap(s->pix, (size_t)4*s->pw*s->ph);
	s->pix = NULL;
}

/* s has a new buffer, or none. */
static void
attach(Surf *s)
{
	struct wlr_buffer *b = s->s->current.buffer;
	struct wlr_linux_drm_syncobj_surface_v1_state *sync;
	struct wlr_dmabuf_attributes a;
	pixman_box32_t *r, all;
	Dbuf *old, *d;
	void *p, *q;
	uint32_t format;
	size_t stride;
	int fd, i, n, x, y;

	old = s->db;
	d = NULL;
	if(b && wlr_buffer_get_dmabuf(b, &a)){
		d = dbof(b, &a);
		if((sync = wlr_linux_drm_syncobj_v1_get_surface_state(s->s)) != NULL
		&& (d->rel || (d->rel = wlr_drm_syncobj_timeline_create(drmfd)) != NULL))
			wlr_linux_drm_syncobj_v1_state_add_release_point(sync, d->rel, ++d->point, loop);
	}
	s->db = d;
	dbuse(d, 1);
	dbuse(old, -1);
	if(d || b == NULL){
		freepix(s);
		return;
	}
	if(!wlr_buffer_begin_data_ptr_access(b, WLR_BUFFER_DATA_PTR_ACCESS_READ, &p, &format, &stride))
		return;
	fd = -1;
	r = pixman_region32_rectangles(&s->s->buffer_damage, &n);
	if(s->pix == NULL || s->pw != b->width || s->ph != b->height){
		freepix(s);
		s->pw = b->width;
		s->ph = b->height;
		s->pid = nextdb++;
		fd = mkmem((size_t)4*s->pw*s->ph, &q);
		s->pix = q;
		all = (pixman_box32_t){0, 0, s->pw, s->ph};
		r = &all;
		n = 1;
	}
	for(i = 0; i < n; i++)
		for(y = r[i].y1; y < r[i].y2; y++){
			uint32_t *to = s->pix + (size_t)y*s->pw + r[i].x1;
			memcpy(to, (char*)p + y*stride + 4*r[i].x1, 4*(r[i].x2 - r[i].x1));
			if(format == DRM_FORMAT_XRGB8888)
				for(x = r[i].x1; x < r[i].x2; x++)
					*to++ |= 0xff000000;
		}
	wlr_buffer_end_data_ptr_access(b);
	if(fd >= 0){
		sendfds(&fd, 1, "sbuf %d %d %d %d", s->pid, s->pw, s->ph, 4*s->pw);
		close(fd);
	}else for(i = 0; i < n; i++)
		tell("sdmg %d %d %d %d %d", s->pid, r[i].x1, r[i].y1, r[i].x2, r[i].y2);
}

/* p9wm shows it no more, after fence. */
static void
released(int id, int fence)
{
	Dbuf *d;

	wl_list_for_each(d, &dbufs, link)
		if(d->id == id){
			if(d->fence >= 0)
				close(d->fence);
			d->fence = fence >= 0 ? fcntl(fence, F_DUPFD_CLOEXEC, 0) : -1;
			if(d->held > 0)
				d->held--;
			dbuse(d, 0);
			return;
		}
}

/* ---- trees ---- */

static void
settree(Surf *r, Part *p, int n)
{
	Part *old = r->tree;
	int i, nold = r->ntree;

	for(i = 0; i < n; i++)
		if(p[i].d){
			if(p[i].d->intree++ == 0)
				p[i].d->held++;
			dbuse(p[i].d, 1);
		}
	r->tree = p;
	r->ntree = n;
	for(i = 0; i < nold; i++)
		if(old[i].d){
			old[i].d->intree--;
			dbuse(old[i].d, -1);
		}
	free(old);
}

static void
freetree(Surf *s)
{
	settree(s, NULL, 0);
	s->tw = s->th = 0;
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

/* A box of size w h that a program gave, in pixels: its size doesn't depend
 * on where it is. */
static Box
pxbox(int x, int y, int w, int h, int k)
{
	Box b;

	b.x0 = px(x, k);
	b.y0 = px(y, k);
	b.x1 = b.x0 + px(w, k);
	b.y1 = b.y0 + px(h, k);
	return b;
}

static Surf*
rootof(struct wlr_surface *s)
{
	return wlr_surface_get_root_surface(s)->data;
}

/* What s is a popup of, in the end. */
static Surf*
ownerof(Surf *s)
{
	Surf *p;
	int i;

	s = rootof(s->s);
	for(i = 0; i < 100 && s && s->pop && s->pop->parent && (p = rootof(s->pop->parent)) != NULL; i++)
		s = p;
	return s;
}

static Out*
outofsurf(Surf *s)
{
	int i;

	s = ownerof(s);
	i = s && s->lout >= 0 ? s->lout : curout;
	return i >= 0 && i < nout ? outs[i] : nout > 0 ? outs[0] : NULL;
}

/* The scale of what is drawn with s. */
static int
kof(Surf *s)
{
	struct wlr_surface *m = seat->pointer_state.focused_surface;
	Out *o;

	s = ownerof(s);
	if(s && s->top && s->k)
		return s->k;
	if(s && s->s == cursor && m && m != cursor && m->data)
		return kof(m->data);
	o = s ? outofsurf(s) : NULL;
	return o ? o->k : One;
}

/* s's origin inside its root surface */
static void
origin(struct wlr_surface *s, int *x, int *y)
{
	struct wlr_subsurface *sub;

	*x = *y = 0;
	for(; (sub = wlr_subsurface_try_from_wlr_surface(s)) != NULL && sub->parent; s = sub->parent){
		*x = clampadd(*x, sub->current.x);
		*y = clampadd(*y, sub->current.y);
	}
}

static struct wlr_box
geomof(Surf *r)
{
	struct wlr_xdg_surface *x = wlr_xdg_surface_try_from_wlr_surface(r->s);

	if(x && x->geometry.width > 0)
		return x->geometry;
	return (struct wlr_box){ 0, 0, r->s->current.width, r->s->current.height };
}

static Box
pxgeom(Surf *r)
{
	struct wlr_box g = geomof(r);

	return pxbox(g.x, g.y, g.width, g.height, kof(r));
}

struct walk { Part p[Maxpart]; int n, ox, oy, k; };

static void
part(struct wlr_surface *ws, int x, int y, void *arg)
{
	struct walk *w = arg;
	struct wlr_fbox b;
	Surf *s = ws->data;
	int id;

	if(s == NULL || w->n == Maxpart)
		return;
	id = s->db ? s->db->id : s->pix ? s->pid : 0;
	if(id == 0)
		return;
	wlr_surface_get_buffer_source_box(ws, &b);
	w->p[w->n++] = (Part){ id, { px(x, w->k) - w->ox, px(y, w->k) - w->oy,
		px(ws->current.width, w->k), px(ws->current.height, w->k),
		b.x*256, b.y*256, b.width*256, b.height*256 }, s->db };
}

/* Have p9wm show r's tree as it is now. s changed, or, if NULL, anything. */
static void
show(Surf *r, Surf *s)
{
	static char m[Maxmsg];
	static struct walk w;
	pixman_region32_t dmg;
	pixman_box32_t *e;
	Box g, b;
	Part *q;
	int i, j, k, len, same, moved, x, y;

	if(!r->mapped)
		return;
	k = kof(r);
	g = pxgeom(r);
	b = (Box){ 0, 0, g.x1 - g.x0, g.y1 - g.y0 };
	w.n = 0;
	w.ox = g.x0;
	w.oy = g.y0;
	w.k = k;
	wlr_surface_for_each_surface(r->s, part, &w);
	if(w.n == 0)
		return;
	moved = w.n != r->ntree || b.x1 != r->tw || b.y1 != r->th;
	same = !moved;
	for(i = 0; !moved && i < w.n; i++){
		moved = memcmp(w.p[i].v, r->tree[i].v, sizeof w.p[i].v) != 0;
		same &= w.p[i].id == r->tree[i].id;
	}
	same &= !moved;
	if(!same){
		len = snprintf(m, sizeof m, "tree %d %d %d %d", r->id, b.x1, b.y1, w.n);
		for(i = 0; i < w.n; i++){
			len += snprintf(m+len, sizeof m - len, " %d", w.p[i].id);
			for(j = 0; j < 8; j++)
				len += snprintf(m+len, sizeof m - len, " %d", w.p[i].v[j]);
		}
		tell("%s", m);
		q = xcalloc(w.n*sizeof *q);
		memcpy(q, w.p, w.n*sizeof *q);
		settree(r, q, w.n);
		r->tw = b.x1;
		r->th = b.y1;
	}
	/* what a surface that moved, went or shrank uncovers changes too */
	if(s && !moved){
		pixman_region32_init(&dmg);
		wlr_surface_get_effective_damage(s->s, &dmg);
		origin(s->s, &x, &y);
		e = pixman_region32_extents(&dmg);
		i = k != One;		/* the pixels beside it mix with it */
		if(e->x2 <= e->x1)
			b.x1 = 0;
		else{
			x = px(x, k) - g.x0;
			y = px(y, k) - g.y0;
			if(px(e->x1, k)+x-i > b.x0) b.x0 = px(e->x1, k)+x-i;
			if(px(e->y1, k)+y-i > b.y0) b.y0 = px(e->y1, k)+y-i;
			if(px(e->x2, k)+x+i < b.x1) b.x1 = px(e->x2, k)+x+i;
			if(px(e->y2, k)+y+i < b.y1) b.y1 = px(e->y2, k)+y+i;
		}
		pixman_region32_fini(&dmg);
	}
	if(b.x1 > b.x0 && b.y1 > b.y0)
		tell("dmg %d %d %d %d %d", r->id, b.x0, b.y0, b.x1, b.y1);
}

/* ---- roles ---- */

/* Tell a toplevel its size and state. */
static void
conftop(Surf *s)
{
	int v;

	if(s->top == NULL || !s->top->base->initialized || s->cw == 0)
		return;
	wlr_xdg_toplevel_set_activated(s->top, s == kfocus);
	v = wl_resource_get_version(s->top->resource);
	wlr_xdg_toplevel_set_fullscreen(s->top, s->full);
	wlr_xdg_toplevel_set_maximized(s->top, s->max || v < XDG_TOPLEVEL_STATE_TILED_LEFT_SINCE_VERSION);
	wlr_xdg_toplevel_set_tiled(s->top, WLR_EDGE_TOP|WLR_EDGE_BOTTOM|WLR_EDGE_LEFT|WLR_EDGE_RIGHT);	/* fill it exactly */
	/* on a desktop a new window has the size it likes: see ownsize */
	v = desks && !s->mapped && !s->max && !s->full;
	s->conf = wlr_xdg_toplevel_set_size(s->top, v ? 0 : s->cw, v ? 0 : s->ch);
}

/* On a desktop: the client knows what size we want, and yet has another. */
static void
ownsize(Surf *s)
{
	struct wlr_box g;
	int w, h;

	g = geomof(s);
	w = g.width;
	h = g.height;
	if(!desks || s->top->base->current.configure_serial != s->conf
	|| w == s->cw && h == s->ch || w == s->aw && h == s->ah)
		return;
	s->aw = w;
	s->ah = h;
	tell("ask %d 0 size %d %d", s->id, px(w, kof(s)), px(h, kof(s)));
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

	if(s->l.zone <= 0)
		return 0;
	a = s->l.anchor;
	if(s->l.edge && (a & s->l.edge))
		return s->l.edge;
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

	b = pxbox(s->ox, s->oy, s->ow, s->oh, kof(s));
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
	Surf *up;
	Box b;

	b = s->lay ? layerbox(s) : pxbox(s->ox, s->oy, s->ow, s->oh, kof(s));
	up = s->pop && s->pop->parent ? s->pop->parent->data : NULL;
	tell("over %d %d %d %d %d %d %d %d", s->id, b.x0, b.y0, b.x1-b.x0, b.y1-b.y0,
		s->lay ? s->l.kbd : s->pop && s->pop->seat, up ? up->id : 0,
		s == icon ? 2 : s->lay && s->l.under);
}

struct region { pixman_region32_t g; };

/* Where a surface of a tree takes the mouse, into the region. */
static void
takes(struct wlr_surface *ws, int x, int y, void *arg)
{
	struct region *g = arg;
	pixman_region32_t r;

	pixman_region32_init(&r);
	pixman_region32_intersect_rect(&r, &ws->input_region, 0, 0, ws->current.width, ws->current.height);
	pixman_region32_translate(&r, x, y);
	pixman_region32_union(&g->g, &g->g, &r);
	pixman_region32_fini(&r);
}

/* Tell p9wm where overlay s takes the mouse, if that is new: a click beside
 * it is for what is below. */
static void
telltakes(Surf *s)
{
	enum { Most = 256 };
	struct wlr_box o;
	struct region g;
	pixman_box32_t *b;
	char *m;
	int i, n, k, len;

	if(s->pop == NULL && s->lay == NULL || !s->mapped)
		return;
	o = geomof(s);
	k = kof(s);
	pixman_region32_init(&g.g);
	wlr_surface_for_each_surface(s->s, takes, &g);
	pixman_region32_translate(&g.g, -o.x, -o.y);
	pixman_region32_intersect_rect(&g.g, &g.g, 0, 0, s->ow, s->oh);
	b = pixman_region32_rectangles(&g.g, &n);
	if(n > Most){		/* too fine: all round them */
		b = pixman_region32_extents(&g.g);
		n = 1;
	}
	m = NULL;
	if(n != 1 || b->x1 > 0 || b->y1 > 0 || b->x2 < s->ow || b->y2 < s->oh){
		m = xcalloc(16 + 48*n);
		len = sprintf(m, "%d", n);
		for(i = 0; i < n; i++)
			len += sprintf(m+len, " %d %d %d %d", px(b[i].x1, k), px(b[i].y1, k),
				b[i].x2 < s->ow ? px(b[i].x2, k) : 1<<20,	/* the last pixels: see layerbox */
				b[i].y2 < s->oh ? px(b[i].y2, k) : 1<<20);
	}
	pixman_region32_fini(&g.g);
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
	Layer *l = &s->l;
	int x, y, w, h;
	uint32_t a;

	a = l->anchor;
	w = l->w ? l->w : b.x1-b.x0 - l->l - l->r;
	h = l->h ? l->h : b.y1-b.y0 - l->t - l->b;
	if(w < 1) w = 1;
	if(h < 1) h = 1;
	if((a & (L|R)) == L)
		x = b.x0 + l->l;
	else if((a & (L|R)) == R)
		x = b.x1 - w - l->r;
	else
		x = b.x0 + (b.x1-b.x0 - w)/2;
	if((a & (T|B)) == T)
		y = b.y0 + l->t;
	else if((a & (T|B)) == B)
		y = b.y1 - h - l->b;
	else
		y = b.y0 + (b.y1-b.y0 - h)/2;
	if(s->reconf || w != s->ow || h != s->oh){
		wlr_layer_surface_v1_configure(s->lay, w, h);
		s->reconf = 0;
	}
	a = x != s->ox || y != s->oy || w != s->ow || h != s->oh;
	s->ox = x; s->oy = y; s->ow = w; s->oh = h;
	if(a && s->mapped)
		tellover(s);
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
		if(s->lay == NULL || !s->configured || s->lout != n || zoneedge(s) == 0)
			continue;
		placelayer(s, b);
		d = s->l.zone;
		switch(zoneedge(s)){
		case L:	b.x0 += d + s->l.l; break;
		case R:	b.x1 -= d + s->l.r; break;
		case T:	b.y0 += d + s->l.t; break;
		case B:	b.y1 -= d + s->l.b; break;
		}
		if(b.x1 - b.x0 < 100 || b.y1 - b.y0 < 100)
			b = full;	/* nonsense: leave room for windows */
	}
	wl_list_for_each_reverse(s, &surfs, link)
		if(s->lay && s->configured && s->lout == n && zoneedge(s) == 0)
			placelayer(s, s->l.zone < 0 ? full : b);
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

static void
relayer(Surf *s)
{
	if(!s->configured)
		return;
	conflayer(s);
	if(s->mapped)
		tellover(s);
}

static int
clamp(int v, int lo, int hi)
{
	return v < lo ? lo : v > hi ? hi : v;
}

/* A layer surface's commit. A change after the first configure needs another
 * one. Only a change: a client that says the same again at each configure
 * would never see the last. */
static void
layercommit(Surf *s)
{
	struct wlr_layer_surface_v1_state *c = &s->lay->current;
	Layer l;

	memset(&l, 0, sizeof l);
	l.w = c->desired_width > 16384 ? 16384 : c->desired_width;
	l.h = c->desired_height > 16384 ? 16384 : c->desired_height;
	l.zone = clamp(c->exclusive_zone, -1, 16384);
	l.t = clampadd(c->margin.top, 0);
	l.r = clampadd(c->margin.right, 0);
	l.b = clampadd(c->margin.bottom, 0);
	l.l = clampadd(c->margin.left, 0);
	l.kbd = c->keyboard_interactive;
	l.under = c->layer <= ZWLR_LAYER_SHELL_V1_LAYER_BOTTOM;
	l.anchor = c->anchor;
	l.edge = c->exclusive_edge;
	if(memcmp(&l, &s->l, sizeof l) != 0){
		s->l = l;
		relayer(s);
	}
	if(s->lay->initial_commit)
		conflayer(s);
}

/* ---- idle-inhibit: what is watched (a film) keeps the screen from
 * locking, while p9wm shows it ---- */

static struct wlr_idle_inhibit_manager_v1 *idle;

typedef struct Inhibitor Inhibitor;
struct Inhibitor {
	struct wl_listener gone;
	struct wlr_surface *s;
};

/* r's tree may have changed; not counting gone. */
static void
tellawake(Surf *r, struct wlr_idle_inhibitor_v1 *gone)
{
	struct wlr_idle_inhibitor_v1 *i;
	int on;

	if(!r->sent || r->top == NULL)
		return;
	on = 0;
	wl_list_for_each(i, &idle->inhibitors, link)
		on |= i != gone && rootof(i->surface) == r;
	if(on != r->awake)
		tell("awake %d %d", r->id, r->awake = on);
}

static void
oninhgone(struct wl_listener *l, void *data)
{
	Inhibitor *h = OF(l, Inhibitor, gone);
	struct wlr_idle_inhibitor_v1 *i;
	Surf *r;

	(void)data;
	wl_list_for_each(i, &idle->inhibitors, link)
		if(i->data == h){
			if((r = rootof(i->surface)) != NULL)
				tellawake(r, i);
			break;
		}
	wl_list_remove(&h->gone.link);
	free(h);
}

static void
oninhibit(struct wl_listener *l, void *data)
{
	struct wlr_idle_inhibitor_v1 *i = data;
	Inhibitor *h;
	Surf *r;

	(void)l;
	i->data = h = xcalloc(sizeof *h);
	LISTEN(&i->events.destroy, &h->gone, oninhgone);
	if((r = rootof(i->surface)) != NULL)
		tellawake(r, NULL);
}

/* ---- scales ---- */

/* Tell s which monitor it is on, and how large to draw. */
static void
tellscale(Surf *s)
{
	Out *o;
	int k;

	k = kof(s);
	o = outofsurf(s);
	if(s->s->role && o && o != s->on){
		if(s->on)
			wlr_surface_send_leave(s->s, s->on->o);
		wlr_surface_send_enter(s->s, o->o);
		s->on = o;
	}
	wlr_fractional_scale_v1_notify_scale(s->s, (double)k/One);	/* only what is new is sent */
	wlr_surface_set_preferred_buffer_scale(s->s, (k + One-1)/One);
}

/* r's scale is another: until its program draws again, show what there is. */
static void
rescaled(Surf *r)
{
	Surf *s;

	wl_list_for_each(s, &surfs, link){
		if(ownerof(s) != r)
			continue;
		tellscale(s);
		if(rootof(s->s) != s)
			continue;
		if(s->pop && s->mapped)
			tellover(s);
		show(s, NULL);
	}
}

/* ---- surfaces ---- */

/* The cursor's picture as p9wm wants it: in pixels, at most 64 of them. */
static void
showcursor(void)
{
	pixman_image_t *from, *to;
	pixman_transform_t t;
	struct wlr_fbox v;
	Surf *s;
	double f;
	void *p;
	int fd, w, h, k;

	s = cursor ? cursor->data : NULL;
	if(s && s->db){		/* we can't read it: the arrow */
		tell("cursor");
		return;
	}
	if(s == NULL || s->pix == NULL){
		tell("cursor 0 0 0 0");
		return;
	}
	k = kof(s);
	w = px(cursor->current.width, k);
	h = px(cursor->current.height, k);
	wlr_surface_get_buffer_source_box(cursor, &v);
	if(w == s->pw && h == s->ph && v.width == w && v.height == h){	/* cut, if too large */
		if(w > 64) w = 64;
		if(h > 64) h = 64;
	}else if((f = 64./(w > h ? w : h)) < 1){
		k *= f;
		w = px(cursor->current.width, k);
		h = px(cursor->current.height, k);
	}
	if(w < 1) w = 1;
	if(h < 1) h = 1;
	fd = mkmem(4*w*h, &p);
	from = pixman_image_create_bits(PIXMAN_a8r8g8b8, s->pw, s->ph, s->pix, 4*s->pw);
	to = pixman_image_create_bits(PIXMAN_a8r8g8b8, w, h, p, 4*w);
	if(v.width != px(cursor->current.width, k) || v.height != px(cursor->current.height, k)){
		pixman_transform_init_scale(&t, pixman_double_to_fixed(v.width/w), pixman_double_to_fixed(v.height/h));
		t.matrix[0][2] = pixman_double_to_fixed(v.x);
		t.matrix[1][2] = pixman_double_to_fixed(v.y);
		pixman_image_set_transform(from, &t);
		pixman_image_set_filter(from, PIXMAN_FILTER_BILINEAR, NULL, 0);
		pixman_image_set_repeat(from, PIXMAN_REPEAT_PAD);
	}
	pixman_image_composite32(PIXMAN_OP_SRC, from, NULL, to, 0, 0, 0, 0, 0, 0, w, h);
	pixman_image_unref(from);
	pixman_image_unref(to);
	munmap(p, 4*w*h);
	sendfds(&fd, 1, "cursor %d %d %d %d", w, h, px(curhx, k), px(curhy, k));
	close(fd);
}

static int
onframe(void *arg)
{
	struct timespec t;
	Surf *s;

	(void)arg;
	framearmed = 0;
	clock_gettime(CLOCK_MONOTONIC, &t);
	wl_list_for_each(s, &surfs, link)
		wlr_surface_send_frame_done(s->s, &t);
	return 0;
}

/* Its name says that the program isn't a native one. */
static void
telltitle(Surf *s)
{
	if(s->top->title && s->top->title[0])
		tell("title %d p9wl %.1000s", s->id, s->top->title);
	else
		tell("title %d p9wl", s->id);
}

static void
rolecommit(Surf *s)
{
	struct wlr_box g;
	int x, y;

	if(s->top){
		if(s->top->base->initial_commit && !s->sent){	/* get a window; its size comes back */
			s->sent = 1;
			tell("new %d", s->id);
			telltitle(s);
			tellawake(s, NULL);
			if(s->top->requested.fullscreen)
				tell("full %d 1", s->id);
			if(s->top->requested.maximized && desks)
				tell("ask %d 0 max 1", s->id);
		}
		s->mapped = s->sent && s->s->mapped;
		if(s->mapped)
			ownsize(s);
		return;
	}
	if(s->lay)
		layercommit(s);
	if(s->pop && s->pop->base->initial_commit)
		wlr_xdg_surface_schedule_configure(s->pop->base);
	if(s->pop == NULL && s->lay == NULL && s != icon || !s->s->mapped)
		return;
	g = geomof(s);
	x = s->pop ? s->pop->current.geometry.x : s->ox;
	y = s->pop ? s->pop->current.geometry.y : s->oy;
	if(s == icon && (s->s->current.committed & WLR_SURFACE_STATE_OFFSET)){	/* only what is dragged moves so */
		x = clampadd(x, s->s->current.dx);
		y = clampadd(y, s->s->current.dy);
	}
	if(!s->mapped || g.width != s->ow || g.height != s->oh || x != s->ox || y != s->oy){
		s->mapped = s->sent = 1;
		s->ox = x;
		s->oy = y;
		s->ow = g.width;
		s->oh = g.height;
		tellover(s);
	}
}

static void
oncommit(struct wl_listener *l, void *data)
{
	Surf *s = OF(l, Surf, commit), *r;

	(void)data;
	if(s->s->current.committed & WLR_SURFACE_STATE_BUFFER)
		attach(s);
	if(!framearmed)
		wl_event_source_timer_update(frametimer, 16);
	framearmed = 1;
	tellscale(s);
	if(s->s == cursor){
		showcursor();
		return;
	}
	rolecommit(s);
	if((r = rootof(s->s)) == NULL)
		return;
	tellawake(r, NULL);
	telltakes(r);
	show(r, s);
}

static void focus(Surf*);

/* p9wm shows s no more. */
static void
hide(Surf *s)
{
	struct wlr_surface *m;

	if(s->sent)
		tell("del %d", s->id);
	free(s->takes);
	s->takes = NULL;
	freetree(s);
	s->sent = s->mapped = s->configured = s->awake = 0;
	if(s->lay)
		arrange(s->lout);
	if(kfocus == s)
		focus(NULL);
	if((m = seat->pointer_state.focused_surface) != NULL && rootof(m) == s)
		wlr_seat_pointer_clear_focus(seat);
}

static void
onunmap(struct wl_listener *l, void *data)
{
	Surf *s = OF(l, Surf, unmap), *r;

	(void)data;
	if((r = rootof(s->s)) == s)
		hide(s);
	else if(r)
		show(r, NULL);
}

static void
onsurfgone(struct wl_listener *l, void *data)
{
	Surf *s = OF(l, Surf, destroy);

	(void)data;
	if(s->s == cursor)
		cursor = NULL;
	hide(s);
	if(s == icon)
		icon = NULL;
	dbuse(s->db, -1);
	freepix(s);
	wl_list_remove(&s->link);
	wl_list_remove(&s->commit.link);
	wl_list_remove(&s->unmap.link);
	wl_list_remove(&s->destroy.link);
	s->s->data = NULL;
	free(s);
}

static void
onsurface(struct wl_listener *l, void *data)
{
	Surf *s;

	(void)l;
	s = xcalloc(sizeof *s);
	s->s = data;
	s->s->data = s;
	s->id = nextid++;
	s->lout = -1;
	wl_list_insert(&surfs, &s->link);
	LISTEN(&s->s->events.commit, &s->commit, oncommit);
	LISTEN(&s->s->events.unmap, &s->unmap, onunmap);
	LISTEN(&s->s->events.destroy, &s->destroy, onsurfgone);
	tellscale(s);
}

/* ---- xdg-shell ---- */

static void
ontitle(struct wl_listener *l, void *data)
{
	Surf *s = OF(l, Surf, title);

	(void)data;
	if(s->sent)
		telltitle(s);
}

static void
onfull(struct wl_listener *l, void *data)
{
	Surf *s = OF(l, Surf, fulls);

	(void)data;
	if(s->sent)		/* the window's size and state come back with "full" and "size" */
		tell("full %d %d", s->id, s->top->requested.fullscreen);
}

/* What only a desktop's policy does; the others hear nothing of it. */
static void
ask(Surf *s, const char *what)
{
	if(s->sent && desks)
		tell("ask %d 0 %s", s->id, what);
}

/* A configure must follow; p9wm's, with the size, comes later if it agrees. */
static void
onmax(struct wl_listener *l, void *data)
{
	Surf *s = OF(l, Surf, maxim);

	(void)data;
	ask(s, s->top->requested.maximized ? "max 1" : "max 0");
	conftop(s);
}

static void onmin(struct wl_listener *l, void *data) { (void)data; ask(OF(l, Surf, minim), "min 1"); }
static void onmove(struct wl_listener *l, void *data) { (void)data; ask(OF(l, Surf, move), "move"); }
static void onresize(struct wl_listener *l, void *data) { (void)data; ask(OF(l, Surf, resize), "resize"); }

static void
ontopgone(struct wl_listener *l, void *data)
{
	Surf *s = OF(l, Surf, topgone);

	(void)data;
	hide(s);
	wl_list_remove(&s->title.link);
	wl_list_remove(&s->fulls.link);
	wl_list_remove(&s->maxim.link);
	wl_list_remove(&s->minim.link);
	wl_list_remove(&s->move.link);
	wl_list_remove(&s->resize.link);
	wl_list_remove(&s->topgone.link);
	s->top = NULL;
}

static void
ontoplevel(struct wl_listener *l, void *data)
{
	struct wlr_xdg_toplevel *t = data;
	Surf *s = t->base->surface->data;

	(void)l;
	s->top = t;
	LISTEN(&t->events.set_title, &s->title, ontitle);
	LISTEN(&t->events.request_fullscreen, &s->fulls, onfull);
	LISTEN(&t->events.request_maximize, &s->maxim, onmax);
	LISTEN(&t->events.request_minimize, &s->minim, onmin);
	LISTEN(&t->events.request_move, &s->move, onmove);
	LISTEN(&t->events.request_resize, &s->resize, onresize);
	LISTEN(&t->events.destroy, &s->topgone, ontopgone);
}

static void
onpopgone(struct wl_listener *l, void *data)
{
	Surf *s = OF(l, Surf, popgone);

	(void)data;
	hide(s);
	wl_list_remove(&s->popgone.link);
	s->pop = NULL;
}

static void
onpopup(struct wl_listener *l, void *data)
{
	struct wlr_xdg_popup *p = data;
	Surf *s = p->base->surface->data;

	(void)l;
	s->pop = p;
	LISTEN(&p->events.destroy, &s->popgone, onpopgone);
}

/* ---- layer-shell ---- */

static void
onlaygone(struct wl_listener *l, void *data)
{
	Surf *s = OF(l, Surf, laygone);

	(void)data;
	hide(s);
	wl_list_remove(&s->laygone.link);
	s->lay = NULL;
}

static void
onlayer(struct wl_listener *l, void *data)
{
	struct wlr_layer_surface_v1 *y = data;
	Surf *s = y->surface->data;
	int i;

	(void)l;
	s->lay = y;
	s->lout = curout;
	for(i = 0; i < nout; i++)
		if(outs[i]->o == y->output)
			s->lout = i;
	LISTEN(&y->events.destroy, &s->laygone, onlaygone);
}

/* ---- xdg-decoration: p9wm draws the borders, but no title bars: on a
 * desktop, where those are wanted, programs draw them ---- */

typedef struct Deco Deco;
struct Deco {
	struct wlr_xdg_toplevel_decoration_v1 *d;
	struct wl_listener mode, gone;
};

static void
ondecomode(struct wl_listener *l, void *data)
{
	Deco *d = OF(l, Deco, mode);

	(void)data;
	d->d->scheduled_mode = desks ? WLR_XDG_TOPLEVEL_DECORATION_V1_MODE_CLIENT_SIDE :
		WLR_XDG_TOPLEVEL_DECORATION_V1_MODE_SERVER_SIDE;
	if(d->d->toplevel->base->initialized)
		wlr_xdg_surface_schedule_configure(d->d->toplevel->base);
}

static void
ondecogone(struct wl_listener *l, void *data)
{
	Deco *d = OF(l, Deco, gone);

	(void)data;
	wl_list_remove(&d->mode.link);
	wl_list_remove(&d->gone.link);
	free(d);
}

static void
ondeco(struct wl_listener *l, void *data)
{
	Deco *d;

	(void)l;
	d = xcalloc(sizeof *d);
	d->d = data;
	LISTEN(&d->d->events.request_mode, &d->mode, ondecomode);
	LISTEN(&d->d->events.destroy, &d->gone, ondecogone);
	ondecomode(&d->mode, NULL);
}

/* ---- xdg-activation: a program wants its window in front ----
 * Not wlroots': it knows only tokens that itself gave, or was told of, and
 * drops a request with another before we hear of it.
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

static struct wl_client *clicked;	/* the last one a button went down in; only to compare */
static uint32_t clickms;

static void ac_destroy(struct wl_client *c, struct wl_resource *r) { (void)c; wl_resource_destroy(r); }
static void ac_string(struct wl_client *c, struct wl_resource *r, const char *s) { (void)c; (void)r; (void)s; }
static void ac_surface(struct wl_client *c, struct wl_resource *r, struct wl_resource *s) { (void)c; (void)r; (void)s; }
static void ac_serial(struct wl_client *c, struct wl_resource *r, uint32_t n, struct wl_resource *s) { (void)c; (void)r; (void)n; (void)s; }
static void
ac_commit(struct wl_client *c, struct wl_resource *r)
{
	uint64_t n[2] = {0, 0};
	char t[40];

	getrandom(n, sizeof n, 0);
	snprintf(t, sizeof t, "%016llx%016llx", (unsigned long long)n[0], (unsigned long long)n[1]);
	if(kfocus && wl_resource_get_client(kfocus->s->resource) == c || clicked == c && msec() - clickms < Clicklife)
		addtoken(t);
	xdg_activation_token_v1_send_done(r, t);
}
static const struct xdg_activation_token_v1_interface token_impl = {
	.set_serial = ac_serial, .set_app_id = ac_string, .set_surface = ac_surface, .commit = ac_commit, .destroy = ac_destroy,
};
static void
ac_token(struct wl_client *c, struct wl_resource *r, uint32_t id)
{
	if((r = wl_resource_create(c, &xdg_activation_token_v1_interface, wl_resource_get_version(r), id)) == NULL)
		wl_client_post_no_memory(c);
	else
		wl_resource_set_implementation(r, &token_impl, NULL, NULL);
}
static void
ac_activate(struct wl_client *c, struct wl_resource *r, const char *t, struct wl_resource *sr)
{
	Surf *s = wlr_surface_from_resource(sr)->data;

	(void)c; (void)r;
	if(s == NULL || s->top == NULL || !s->sent)
		return;
	if(!usetoken(t) && !(granted && msec() - grantms < Grantlife))
		return;
	granted = 0;
	tell("ask %d 0 activate", s->id);
}
static const struct xdg_activation_v1_interface activation_impl = { ac_destroy, ac_token, ac_activate };

static void
bindactivation(struct wl_client *c, void *data, uint32_t v, uint32_t id)
{
	struct wl_resource *r;

	(void)data;
	if((r = wl_resource_create(c, &xdg_activation_v1_interface, v, id)) == NULL)
		wl_client_post_no_memory(c);
	else
		wl_resource_set_implementation(r, &activation_impl, NULL, NULL);
}


/* ---- input ---- */

static void
onsetcursor(struct wl_listener *l, void *data)
{
	struct wlr_seat_pointer_request_set_cursor_event *e = data;

	(void)l;
	if(e->seat_client != seat->pointer_state.focused_client)
		return;
	cursor = e->surface;
	curhx = e->hotspot_x < 0 || e->hotspot_x > 63 ? 0 : e->hotspot_x;
	curhy = e->hotspot_y < 0 || e->hotspot_y > 63 ? 0 : e->hotspot_y;
	if(cursor)
		tellscale(cursor->data);
	showcursor();
}

/* The program wants one of the usual shapes: the arrow is p9wm's, the others
 * are the Xcursor theme's, as it is ($XCURSOR_THEME, $XCURSOR_SIZE). */
static void
onshape(struct wl_listener *l, void *data)
{
	static struct wlr_xcursor_theme *theme;
	struct wlr_cursor_shape_manager_v1_request_set_shape_event *e = data;
	struct wlr_surface *m = seat->pointer_state.focused_surface;
	struct wlr_xcursor_image *i;
	struct wlr_xcursor *c;
	const char *s;
	void *p;
	int fd, size;

	(void)l;
	if(m == NULL || m->data == NULL || e->seat_client != seat->pointer_state.focused_client
	|| e->device_type != WLR_CURSOR_SHAPE_MANAGER_V1_DEVICE_TYPE_POINTER)
		return;
	cursor = NULL;
	c = NULL;
	if(e->shape != WP_CURSOR_SHAPE_DEVICE_V1_SHAPE_DEFAULT){
		size = (s = getenv("XCURSOR_SIZE")) != NULL ? atoi(s) : 0;
		size = clamp(px(size > 0 && size < 256 ? size : 24, kof(m->data)), 8, 64);
		if(theme == NULL || theme->size != size){
			if(theme)
				wlr_xcursor_theme_destroy(theme);
			theme = wlr_xcursor_theme_load(getenv("XCURSOR_THEME"), size);
		}
		if(theme)
			c = wlr_xcursor_theme_get_cursor(theme, wlr_cursor_shape_v1_name(e->shape));
	}
	if(c == NULL || (i = c->images[0])->width > 64 || i->height > 64){
		tell("cursor");
		return;
	}
	fd = mkmem((size_t)4*i->width*i->height, &p);
	memcpy(p, i->buffer, (size_t)4*i->width*i->height);
	munmap(p, (size_t)4*i->width*i->height);
	sendfds(&fd, 1, "cursor %d %d %d %d", i->width, i->height, i->hotspot_x, i->hotspot_y);
	close(fd);
}

/* ---- the selection: text, shared with p9wm's snarf ----
 * A program's own source stays as long as it is good: others may want what
 * isn't text of it. Then, or if p9wm has something newer, ours takes its place. */

static const char *textmime[] = { "text/plain;charset=utf-8", "UTF8_STRING", "text/plain", "STRING", "TEXT" };

static char *snarf;
static char *image;		/* a png that is the selection, in place of the text */
static size_t imagelen;
static struct wl_event_source *offering;	/* offer is to be called, soon */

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
oursend(struct wlr_data_source *src, const char *mime, int32_t fd)
{
	size_t n, w;
	ssize_t k;

	(void)src;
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

static void
ourgone(struct wlr_data_source *src)
{
	free(src);
}

static const struct wlr_data_source_impl oursrc = { .send = oursend, .destroy = ourgone };

static void
addmime(struct wl_array *a, const char *mime)
{
	char **p;

	if((p = wl_array_add(a, sizeof *p)) != NULL)
		*p = strdup(mime);
}

/* The selection is ours: the snarf text, or an image. */
static void
offer(void)
{
	struct wlr_data_source *src;
	int i;

	if(offering)
		wl_event_source_remove(offering);
	offering = NULL;
	src = NULL;
	if(image || snarf && snarf[0]){
		src = xcalloc(sizeof *src);
		wlr_data_source_init(src, &oursrc);
		if(image)
			addmime(&src->mime_types, "image/png");
		else for(i = 0; i < nelem(textmime); i++)
			addmime(&src->mime_types, textmime[i]);
	}
	/* the old serial: with a new one wlroots would take a program's next copy,
	 * by an event from before, for one that came too late */
	wlr_seat_set_selection(seat, src, seat->selection_serial);
}

static void
onoffer(void *arg)
{
	(void)arg;
	offering = NULL;		/* an idle source goes by itself */
	offer();
}

static char *selbuf;		/* being read from a program */
static int nsel;
static int secret;		/* it is a password manager's */
static int selfd = -1;
static struct wl_event_source *selev;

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
onseltext(int fd, uint32_t mask, void *data)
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
		offer();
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
	return 0;
}

static int
hasmime(struct wl_array *a, const char *mime)
{
	char **p;

	wl_array_for_each(p, a)
		if(strcmp(*p, mime) == 0)
			return 1;
	return 0;
}

/* A program copied. Read it at once: it stays after the program exits. */
static void
onsel(struct wl_listener *l, void *data)
{
	struct wlr_seat_request_set_selection_event *e = data;
	int i, p[2];

	(void)l;
	wlr_seat_set_selection(seat, e->source, e->serial);
	if(e->source == NULL)
		return;
	for(i = 0; i < nelem(textmime) && !hasmime(&e->source->mime_types, textmime[i]); i++)
		;
	if(i == nelem(textmime) || pipe2(p, O_CLOEXEC|O_NONBLOCK) < 0)
		return;
	endsel();
	secret = hasmime(&e->source->mime_types, "x-kde-passwordManagerHint");
	wlr_data_source_send(e->source, textmime[i], p[1]);	/* and closes it */
	selbuf = xcalloc(Maxsel+1);
	nsel = 0;
	selfd = p[0];
	selev = wl_event_loop_add_fd(loop, p[0], WL_EVENT_READABLE, onseltext, NULL);
}

/* Nobody has the selection: we do, but not from inside wlroots' own change. */
static void
onselset(struct wl_listener *l, void *data)
{
	(void)l; (void)data;
	if(seat->selection_source == NULL && offering == NULL && (image || snarf && snarf[0]))
		offering = wl_event_loop_add_idle(loop, onoffer, NULL);
}

static void
setsnarf(const char *text)
{
	if(image)
		noimage();
	else if(snarf && strcmp(snarf, text) == 0)
		return;		/* our own, coming back */
	free(snarf);
	snarf = strdup(text);
	offer();
}

static void
setimage(const char *file)
{
	struct stat st;
	int fd;

	if((fd = open(file, O_RDONLY|O_CLOEXEC)) < 0 || fstat(fd, &st) < 0 || !S_ISREG(st.st_mode)
	|| st.st_size == 0 || st.st_size > 256<<20)
		fprintf(stderr, "p9wl: image %.200s: can't read it\n", file);
	else{
		noimage();
		image = xcalloc(st.st_size);
		imagelen = read(fd, image, st.st_size);
		if(imagelen != (size_t)st.st_size)
			noimage();
		offer();
	}
	if(fd >= 0)
		close(fd);
}

/* What is marked, for button 2 to paste: it is between Wayland programs, and
 * gone with the one it is from; Plan 9 ones have only the snarf buffer. */
static void
onprimary(struct wl_listener *l, void *data)
{
	struct wlr_seat_request_set_primary_selection_event *e = data;

	(void)l;
	wlr_seat_set_primary_selection(seat, e->source, e->serial);
}

/* ---- drag and drop ----
 * p9wm says what surface the pointer is on, and when the buttons are up. */

static double msx, msy;			/* the pointer, in the surface it is on */

/* wlroots does nothing for a drag without a source, the program's own business. */
static void
ondragfocus(struct wl_listener *l, void *data)
{
	struct wl_resource *d;
	uint32_t n;

	(void)l; (void)data;
	if(drag->source || drag->focus_client == NULL)
		return;
	n = wlr_seat_client_next_serial(drag->focus_client);
	wl_resource_for_each(d, &drag->focus_client->data_devices)
		wl_data_device_send_enter(d, n, drag->focus->resource,
			wl_fixed_from_double(msx), wl_fixed_from_double(msy), NULL);
}

static struct wl_listener dragfocus, draggone;

static void
ondraggone(struct wl_listener *l, void *data)
{
	(void)l; (void)data;
	wl_list_remove(&dragfocus.link);
	wl_list_remove(&draggone.link);
	drag = NULL;
	if(icon)
		hide(icon);
	icon = NULL;
}

static void
ondrag(struct wl_listener *l, void *data)
{
	struct wlr_seat_request_start_drag_event *e = data;

	(void)l;
	if(drag || (buttons & 7) == 0 || seat->pointer_state.focused_client != e->drag->seat_client){
		if(e->drag->source)
			wlr_data_source_destroy(e->drag->source);
		return;
	}
	drag = e->drag;
	LISTEN(&drag->events.focus, &dragfocus, ondragfocus);
	LISTEN(&drag->events.destroy, &draggone, ondraggone);
	wlr_seat_start_pointer_drag(seat, drag, e->serial);	/* no more mouse for anybody */
	if(drag->icon && (icon = drag->icon->surface->data) != NULL){
		icon->ox = icon->oy = 0;
		if(icon->s->mapped){	/* it was drawn before */
			rolecommit(icon);
			show(icon, NULL);
		}
	}
	tell("drag");
}

/* The buttons are up: the last thing wlroots' drag wants to know. */
static void
drop(int ok)
{
	struct wlr_seat_pointer_state *p = &seat->pointer_state;
	struct wl_resource *d;

	if(drag && drag->source && !(ok && drag->focus_client && drag->source->accepted && drag->source->current_dnd_action))
		wlr_data_source_destroy(drag->source);	/* and with it the drag */
	else if(drag && drag->source == NULL && ok && drag->focus_client)
		wl_resource_for_each(d, &drag->focus_client->data_devices)
			wl_data_device_send_drop(d);
	if(p->button_count > 0)
		wlr_seat_pointer_notify_button(seat, msec(), p->grab_button, WL_POINTER_BUTTON_STATE_RELEASED);
	while(p->button_count > 0)
		wlr_seat_pointer_notify_button(seat, msec(), p->buttons[0].button, WL_POINTER_BUTTON_STATE_RELEASED);
}

/* ---- the pointer held by a program, and how far the mouse moves ----
 * Only while the pointer is in its window and that has the keyboard: with
 * another window current the pointer is free. p9wm holds it ("lock"). */

typedef struct Con Con;
struct Con {
	struct wlr_pointer_constraint_v1 *c;
	int	dead;
	struct wl_listener region, gone;
};
static struct wlr_pointer_constraints_v1 *cons;
static Con *con;			/* the one in force */
static struct wlr_relative_pointer_manager_v1 *relmgr;
static int nrel;

static void
freecon(void)
{
	con = NULL;
	tell("lock 0 0 0 0 0 0");
}

/* c's region is new, or it is in force now. */
static void
tellcon(Con *n)
{
	struct wlr_pointer_constraint_v1 *c = n->c;
	int k, ox, oy, in;
	pixman_box32_t *e;
	Surf *r;
	Box g, b;

	r = rootof(c->surface);
	b = (Box){0, 0, 1<<20, 1<<20};		/* p9wm cuts it to the window */
	in = pixman_region32_not_empty(&c->current.region);
	if(in || c->surface != r->s){
		k = kof(r);
		g = pxgeom(r);
		origin(c->surface, &ox, &oy);
		b = (Box){0, 0, c->surface->current.width, c->surface->current.height};
		if(in){
			e = pixman_region32_extents(&c->current.region);
			if(e->x1 > b.x0) b.x0 = e->x1;
			if(e->y1 > b.y0) b.y0 = e->y1;
			if(e->x2 < b.x1) b.x1 = e->x2;
			if(e->y2 < b.y1) b.y1 = e->y2;
		}
		b.x0 = px(b.x0 + ox, k) - g.x0;
		b.x1 = px(b.x1 + ox, k) - g.x0;
		b.y0 = px(b.y0 + oy, k) - g.y0;
		b.y1 = px(b.y1 + oy, k) - g.y0;
	}
	tell("lock %d %d %d %d %d %d", r->id, c->type == WLR_POINTER_CONSTRAINT_V1_CONFINED ? 2 : 1, b.x0, b.y0, b.x1, b.y1);
}

static int
mayhold(Con *n)
{
	struct wlr_pointer_constraint_v1 *c = n->c;

	if(n->dead || c->surface != seat->pointer_state.focused_surface || kfocus == NULL || kfocus->top == NULL
	|| rootof(c->surface) != kfocus)
		return 0;
	if(n == con && c->type == WLR_POINTER_CONSTRAINT_V1_LOCKED)
		return 1;
	return !pixman_region32_not_empty(&c->current.region)
		|| pixman_region32_contains_point(&c->current.region, floor(msx), floor(msy), NULL);
}

static void
checkcon(void)
{
	struct wlr_pointer_constraint_v1 *c;
	Con *old;

	if(con && !mayhold(con)){
		old = con;
		freecon();
		wlr_pointer_constraint_v1_send_deactivated(old->c);	/* the end of it, if for once only */
	}
	if(con)
		return;
	wl_list_for_each(c, &cons->constraints, link)
		if(c->data && mayhold(c->data)){
			con = c->data;
			tellcon(con);
			wlr_pointer_constraint_v1_send_activated(c);
			return;
		}
}

static void
onconregion(struct wl_listener *l, void *data)
{
	Con *n = OF(l, Con, region);

	(void)data;
	checkcon();
	if(n == con)
		tellcon(n);
}

static void
oncongone(struct wl_listener *l, void *data)
{
	Con *n = OF(l, Con, gone);
	struct wlr_pointer_constraint_v1_state *h;
	struct wlr_surface *s = n->c->surface;
	int k, ox, oy;
	Surf *r;
	Box g;

	(void)data;
	n->dead = 1;
	if(n == con){
		freecon();
		/* where the program shows a pointer of its own: at once, though it
		 * should wait for the surface's commit */
		h = n->c->pending.committed & WLR_POINTER_CONSTRAINT_V1_STATE_CURSOR_HINT ? &n->c->pending : &n->c->current;
		if(h->cursor_hint.enabled && h->cursor_hint.x >= 0 && h->cursor_hint.y >= 0
		&& h->cursor_hint.x < s->current.width && h->cursor_hint.y < s->current.height && (r = rootof(s)) != NULL){
			k = kof(r);
			g = pxgeom(r);
			origin(s, &ox, &oy);
			tell("warp %d %d %d", r->id, (int)floor((h->cursor_hint.x + ox)*k/One) - g.x0,
				(int)floor((h->cursor_hint.y + oy)*k/One) - g.y0);
		}
	}
	wl_list_remove(&n->region.link);
	wl_list_remove(&n->gone.link);
	n->c->data = NULL;
	free(n);
	checkcon();
}

static void
oncon(struct wl_listener *l, void *data)
{
	struct wlr_pointer_constraint_v1 *c = data;
	Con *n;

	(void)l;
	c->data = n = xcalloc(sizeof *n);
	n->c = c;
	LISTEN(&c->events.set_region, &n->region, onconregion);
	LISTEN(&c->events.destroy, &n->gone, oncongone);
	checkcon();
}

static void
onrelgone(struct wl_listener *l, void *data)
{
	(void)data;
	wl_list_remove(&l->link);
	free(l);
	if(--nrel == 0)
		tell("relative 0");
}

static void
onrel(struct wl_listener *l, void *data)
{
	struct wlr_relative_pointer_v1 *p = data;

	l = xcalloc(sizeof *l);
	LISTEN(&p->events.destroy, l, onrelgone);
	if(nrel++ == 0)
		tell("relative 1");
}

/* The mouse moved by dx dy, or ux uy without acceleration, in 1/256. Unless the
 * pointer is locked "mouse" follows, and is of the same frame. */
static void
onmoved(int dx, int dy, int ux, int uy, uint32_t ms)
{
	if(drag)
		return;
	wlr_relative_pointer_manager_v1_send_relative_motion(relmgr, seat, (uint64_t)ms*1000,
		dx/256., dy/256., ux/256., uy/256.);
	if(con && con->c->type == WLR_POINTER_CONSTRAINT_V1_LOCKED)
		wlr_seat_pointer_send_frame(seat);
}

/* ---- keys ---- */

static void
onmods(struct wl_listener *l, void *data)
{
	(void)l; (void)data;
	wlr_seat_keyboard_send_modifiers(seat, &kbd.modifiers);
}

/* Straight to the client, past wlroots' grabs: that a menu or a drag has the
 * keyboard is p9wm's business. */
static void
sendkey(int code, int press)
{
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
	wlr_seat_keyboard_send_key(seat, msec(), code, press);
}

/* A physical key. swallowed: p9wm used it, or a Plan 9 window has it. */
static void
onkey(int code, int press, int swallowed)
{
	struct wlr_keyboard_key_event e = { msec(), code, true, press };

	if(code < 0 || code >= nelem(pressed) || pressed[code] == press)
		return;
	pressed[code] = press;
	if(!press || !swallowed)
		sendkey(code, press);
	wlr_keyboard_notify_key(&kbd, &e);
}

static void
focus(Surf *s)
{
	Surf *old = kfocus;

	if(s == old)
		return;
	ndown = 0;
	kfocus = s;
	if(s)			/* keys already down (super-return's, say) aren't the client's */
		wlr_seat_keyboard_enter(seat, s->s, NULL, 0, &kbd.modifiers);
	else
		wlr_seat_keyboard_clear_focus(seat);
	if(old)			/* the activated state */
		conftop(old);
	if(s)
		conftop(s);
	checkcon();
}

/* The pointer is on another surface, or none: a program's cursor is for its own. */
static void
onptrfocus(struct wl_listener *l, void *data)
{
	static struct wl_client *was;	/* only to compare */
	struct wlr_surface *m = seat->pointer_state.focused_surface;
	struct wl_client *c;

	(void)l; (void)data;
	c = m ? wl_resource_get_client(m->resource) : NULL;
	if(c == NULL || c != was){
		cursor = NULL;
		tell("cursor");
	}
	was = c;
	checkcon();
}

static void
onmouse(Surf *s, int mx, int my, int b, uint32_t ms)
{
	static const int code[] = { BTN_LEFT, BTN_MIDDLE, BTN_RIGHT };
	struct wlr_surface *t;
	Box g;
	double x, y, sx, sy;
	int i, k, ox, oy;

	if(s == NULL){
		if(drag)
			wlr_seat_pointer_notify_clear_focus(seat);
		else{
			wlr_seat_pointer_clear_focus(seat);
			seat->pointer_state.button_count = 0;	/* p9wm says nothing of them now */
		}
		buttons = 0;
		return;
	}
	g = pxgeom(s);
	k = kof(s);
	x = (double)(mx + g.x0)*One/k;
	y = (double)(my + g.y0)*One/k;
	if(drag){
		t = wlr_surface_surface_at(s->s, x, y, &msx, &msy);
		if(t && t == drag->focus)
			wlr_seat_pointer_notify_motion(seat, ms, msx, msy);
		else if(t)
			wlr_seat_pointer_notify_enter(seat, t, msx, msy);
		else
			wlr_seat_pointer_notify_clear_focus(seat);
		buttons = b & 7;
		return;
	}
	t = seat->pointer_state.focused_surface;
	if((buttons & 7) && t && rootof(t) == s){	/* a grab: stay on it */
		origin(t, &ox, &oy);
		sx = x - ox;
		sy = y - oy;
	/* Firefox's picture is a subsurface with an empty input region: the mouse
	 * is for the surface below */
	}else if((t = wlr_surface_surface_at(s->s, x, y, &sx, &sy)) == NULL){
		t = s->s;
		sx = x;
		sy = y;
	}
	msx = sx;
	msy = sy;
	/* straight, not by notify_: a menu's grab is p9wm's business */
	wlr_seat_pointer_enter(seat, t, sx, sy);
	checkcon();
	if((b & ~buttons) & 7){
		clicked = wl_resource_get_client(t->resource);
		clickms = msec();
	}
	/* Not without need: for Xwayland a motion that no relative one goes with is
	 * another device's, and SDL then takes how far for where. wlroots sees to it. */
	if(con == NULL || con->c->type == WLR_POINTER_CONSTRAINT_V1_CONFINED)
		wlr_seat_pointer_send_motion(seat, ms, sx, sy);
	for(i = 0; i < 3; i++)
		if((b ^ buttons) & 1<<i)	/* notify_: it counts them, for drags */
			wlr_seat_pointer_notify_button(seat, ms, code[i], b>>i & 1);
	if(b & (8|16)){
		i = b & 8 ? -1 : 1;
		wlr_seat_pointer_send_axis(seat, ms, WL_POINTER_AXIS_VERTICAL_SCROLL, 15*i, 120*i,
			WL_POINTER_AXIS_SOURCE_WHEEL, WL_POINTER_AXIS_RELATIVE_DIRECTION_IDENTICAL);
	}
	wlr_seat_pointer_send_frame(seat);
	buttons = b & 7;
}

/* The pointer scrolls by dx dy, in 1/256 as wl_fixed_t is: where it is, so
 * a mouse message came before. */
static void
onscroll(int dx, int dy, int source, uint32_t ms)
{
	static int moving[2], part[2];	/* by wl_pointer's axis: down, right */
	struct wlr_seat_client *c = seat->pointer_state.focused_client;
	struct wl_resource *p;
	int a, stop, fine, d[2] = { dy, dx }, n[2] = { 0, 0 };

	stop = dx == 0 && dy == 0;
	fine = 0;		/* it counts parts of notches, too */
	if(c)
		wl_resource_for_each(p, &c->pointers)
			fine |= wl_resource_get_version(p) >= WL_POINTER_AXIS_VALUE120_SINCE_VERSION;
	if(source == WL_POINTER_AXIS_SOURCE_WHEEL)
		for(a = 0; a < 2; a++){
			part[a] += d[a];
			n[a] = part[a]/(15*256);
			part[a] -= n[a]*15*256;
			/* to older programs wlroots says nothing of a part, but we do */
			n[a] = fine ? d[a]*120/(15*256) : n[a]*120;
		}
	for(a = 0; a < 2; a++){
		if(d[a] || stop && moving[a])	/* 0 means that it stops */
			wlr_seat_pointer_send_axis(seat, ms, a, d[a]/256., n[a], source, WL_POINTER_AXIS_RELATIVE_DIRECTION_IDENTICAL);
		moving[a] = !stop && (moving[a] || d[a]) && source != WL_POINTER_AXIS_SOURCE_WHEEL;
	}
	wlr_seat_pointer_send_frame(seat);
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

/* Take m, which is ours. keep: it has the old one's keys, so what is held and
 * locked stays so. */
static void
usekeymap(struct xkb_keymap *m, int keep)
{
	struct wlr_keyboard_modifiers old = kbd.modifiers;

	if(!keep){
		memset(pressed, 0, sizeof pressed);
		kbd.num_keycodes = 0;
	}
	wlr_keyboard_set_keymap(&kbd, m);	/* the clients get it */
	xkb_keymap_unref(m);
	if(keep){
		wlr_keyboard_notify_modifiers(&kbd, old.depressed, old.latched, old.locked, old.group);
		wlr_seat_keyboard_send_modifiers(seat, &kbd.modifiers);
	}
}

static void
setkeymap(const char *text)
{
	struct xkb_keymap *m;

	m = text ? xkb_keymap_new_from_string(xkb, text, XKB_KEYMAP_FORMAT_TEXT_V1, 0) : xkb_keymap_new_from_names(xkb, NULL, 0);
	if(m == NULL){
		fprintf(stderr, "p9wl: bad keymap\n");
		return;
	}
	free(basemap);
	basemap = xkb_keymap_get_as_string(m, XKB_KEYMAP_FORMAT_TEXT_V1);
	usekeymap(m, 0);
}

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
		if(xkb_keymap_key_get_name(kbd.keymap, c) && xkb_keymap_num_layouts_for_key(kbd.keymap, c) == 0)
			break;
	if(c == 8)
		return 0;
	name = xkb_keymap_key_get_name(kbd.keymap, c);
	if((s = xkb_keymap_get_as_string(kbd.keymap, XKB_KEYMAP_FORMAT_TEXT_V1)) == NULL)
		return 0;
	m = NULL;
	n = strlen(s) + sizeof sym + 64;
	if((p = strstr(s, "xkb_symbols")) && (p = strchr(p, '{'))){
		q = p+1;
		t = xcalloc(n);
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
	static const int mk[] = { KEY_LEFTSHIFT, KEY_LEFTCTRL, KEY_LEFTALT, KEY_LEFTMETA };
	const xkb_keysym_t *syms;
	xkb_keysym_t want;
	xkb_keycode_t c;
	int i, l, n, added;

	if(kbd.keymap == NULL)
		return;
	want = runesym(r);
	added = 0;
again:
	/* first the keys X programs can have, up to 255: newer keymaps give
	 * $ a second one, 442 */
	for(n = 0; n < 4; n++)
		for(l = n%2, c = xkb_keymap_min_keycode(kbd.keymap); c <= xkb_keymap_max_keycode(kbd.keymap); c++){
			if(c < 8 || (c > 255) != n/2 || xkb_keymap_key_get_syms_by_level(kbd.keymap, c, 0, l, &syms) < 1 || syms[0] != want)
				continue;
			mods |= l;
			for(i = 0; i < nelem(mk); i++)
				if(mods & 1<<i)
					onkey(mk[i], 1, 0);
			onkey(c-8, 1, 0);
			onkey(c-8, 0, 0);
			for(i = 0; i < nelem(mk); i++)
				if(mods & 1<<i)
					onkey(mk[i], 0, 0);
			return;
		}
	if(!added++){
		if(addkey(want))
			goto again;
		if(basemap){	/* all spare keys taken: start over */
			char *s = strdup(basemap);
			setkeymap(s);
			free(s);
			wlr_seat_keyboard_send_modifiers(seat, &kbd.modifiers);
			if(addkey(want))
				goto again;
		}
	}
	fprintf(stderr, "p9wl: no key types U+%04X\n", r);
}

/* ---- for desktops such as XFCE: a list of all windows for taskbars, and one
 * of the workspaces for pagers, once p9wm's policy says that it is a desktop's
 * ("desk"). Plan 9 windows are in them too. What a taskbar wants done goes to
 * p9wm as "ask"; the policy decides. ---- */

typedef struct Task Task;
struct Task {
	struct wl_list link;
	int	id;			/* p9wm's window */
	Out	*out;
	struct wlr_foreign_toplevel_handle_v1 *h;
	struct wl_listener max, min, act, full, close;
};
static struct wl_list tasks = { &tasks, &tasks };
static struct wlr_foreign_toplevel_manager_v1 *taskmgr;
static struct wlr_ext_workspace_manager_v1 *deskmgr;
static struct wlr_ext_workspace_group_handle_v1 *group;	/* one, on all monitors */
static struct wlr_ext_workspace_handle_v1 *spaces[32];

static void
taskmax(struct wl_listener *l, void *data)
{ struct wlr_foreign_toplevel_handle_v1_maximized_event *e = data; tell("ask 0 %d max %d", OF(l, Task, max)->id, e->maximized); }
static void
taskmin(struct wl_listener *l, void *data)
{ struct wlr_foreign_toplevel_handle_v1_minimized_event *e = data; tell("ask 0 %d min %d", OF(l, Task, min)->id, e->minimized); }
static void
taskfull(struct wl_listener *l, void *data)
{ struct wlr_foreign_toplevel_handle_v1_fullscreen_event *e = data; tell("ask 0 %d full %d", OF(l, Task, full)->id, e->fullscreen); }
static void
taskact(struct wl_listener *l, void *data)
{ (void)data; tell("ask 0 %d activate", OF(l, Task, act)->id); }
static void
taskclose(struct wl_listener *l, void *data)
{ (void)data; tell("ask 0 %d close", OF(l, Task, close)->id); }

static Task*
taskof(int id)
{
	Task *t;

	wl_list_for_each(t, &tasks, link)
		if(t->id == id)
			return t;
	return NULL;
}

/* state has the bits of wlroots, which are the protocol's: maximized,
 * minimized, activated, fullscreen. */
static void
settask(int id, unsigned state, Out *out, const char *title, const char *app)
{
	struct wlr_foreign_toplevel_handle_v1 *h;
	Task *t;

	if((t = taskof(id)) == NULL){
		t = xcalloc(sizeof *t);
		t->id = id;
		t->h = wlr_foreign_toplevel_handle_v1_create(taskmgr);
		LISTEN(&t->h->events.request_maximize, &t->max, taskmax);
		LISTEN(&t->h->events.request_minimize, &t->min, taskmin);
		LISTEN(&t->h->events.request_activate, &t->act, taskact);
		LISTEN(&t->h->events.request_fullscreen, &t->full, taskfull);
		LISTEN(&t->h->events.request_close, &t->close, taskclose);
		wl_list_insert(tasks.prev, &t->link);
	}
	h = t->h;
	if(t->out != out){
		if(t->out)
			wlr_foreign_toplevel_handle_v1_output_leave(h, t->out->o);
		if(out)
			wlr_foreign_toplevel_handle_v1_output_enter(h, out->o);
		t->out = out;
	}
	if(h->title == NULL || strcmp(h->title, title) != 0)
		wlr_foreign_toplevel_handle_v1_set_title(h, title);
	if(h->app_id == NULL || strcmp(h->app_id, app) != 0)
		wlr_foreign_toplevel_handle_v1_set_app_id(h, app);
	if(h->state != state){
		wlr_foreign_toplevel_handle_v1_set_maximized(h, state & WLR_FOREIGN_TOPLEVEL_HANDLE_V1_STATE_MAXIMIZED);
		wlr_foreign_toplevel_handle_v1_set_minimized(h, state & WLR_FOREIGN_TOPLEVEL_HANDLE_V1_STATE_MINIMIZED);
		wlr_foreign_toplevel_handle_v1_set_activated(h, state & WLR_FOREIGN_TOPLEVEL_HANDLE_V1_STATE_ACTIVATED);
		wlr_foreign_toplevel_handle_v1_set_fullscreen(h, state & WLR_FOREIGN_TOPLEVEL_HANDLE_V1_STATE_FULLSCREEN);
	}
}

static void
deltask(Task *t)
{
	wl_list_remove(&t->max.link);
	wl_list_remove(&t->min.link);
	wl_list_remove(&t->act.link);
	wl_list_remove(&t->full.link);
	wl_list_remove(&t->close.link);
	wlr_foreign_toplevel_handle_v1_destroy(t->h);
	wl_list_remove(&t->link);
	free(t);
}

static void
ondeskask(struct wl_listener *l, void *data)
{
	struct wlr_ext_workspace_v1_commit_event *e = data;
	struct wlr_ext_workspace_v1_request *r;

	(void)l;
	wl_list_for_each(r, e->requests, link)
		if(r->type == WLR_EXT_WORKSPACE_V1_REQUEST_ACTIVATE && r->activate.workspace)
			tell("ask 0 0 workspace %s", r->activate.workspace->id);
}

static void
setdesk(int n, int now)
{
	static struct wl_listener want;
	char name[16];
	uint32_t at[2] = { 0, 0 };
	int i;

	if(desks == 0){
		desks = n;	/* and so it stays: clients have their list */
		taskmgr = wlr_foreign_toplevel_manager_v1_create(dpy);
		deskmgr = wlr_ext_workspace_manager_v1_create(dpy, 1);
		LISTEN(&deskmgr->events.commit, &want, ondeskask);
		group = wlr_ext_workspace_group_handle_v1_create(deskmgr, 0);
		for(i = 0; i < nout; i++)
			if(outs[i]->o)
				wlr_ext_workspace_group_handle_v1_output_enter(group, outs[i]->o);
		for(i = 0; i < desks; i++){
			snprintf(name, sizeof name, "%d", i+1);
			spaces[i] = wlr_ext_workspace_handle_v1_create(deskmgr, name, EXT_WORKSPACE_HANDLE_V1_WORKSPACE_CAPABILITIES_ACTIVATE);
			wlr_ext_workspace_handle_v1_set_name(spaces[i], name);
			at[0] = i;
			wlr_ext_workspace_handle_v1_set_coordinates(spaces[i], at, 2);
			wlr_ext_workspace_handle_v1_set_group(spaces[i], group);
		}
	}
	if(now == desk)
		return;
	desk = now;
	for(i = 0; i < desks; i++)
		wlr_ext_workspace_handle_v1_set_active(spaces[i], i+1 == desk);
}

/* ---- outputs ---- */

static void
clearouts(void)
{
	Surf *s;
	Task *t;

	wl_list_for_each(s, &surfs, link)
		s->on = NULL;
	wl_list_for_each(t, &tasks, link)
		t->out = NULL;		/* wlroots has told the others */
	while(nout > 0){
		wlr_output_destroy(outs[--nout]->o);
		free(outs[nout]);
	}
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
	Surf *s;
	Out *o;
	int i;

	if(nout == Maxout)
		return;
	o = xcalloc(sizeof *o);
	snprintf(o->name, sizeof o->name, "%s", name);
	o->x = x; o->y = y; o->w = w; o->h = h; o->k = k;
	o->lw = unpx(w, k); o->lh = unpx(h, k);
	o->use = (Box){ x, y, x + w, y + h };
	outs[nout++] = o;
	if(nout < wantouts)	/* what follows depends on them all */
		return;
	placeouts();
	for(i = 0; i < nout; i++){
		o = outs[i];
		o->o = wlr_headless_add_output(backend, o->w, o->h);
		wlr_output_set_name(o->o, o->name);
		wlr_output_set_description(o->o, o->name);	/* xfdesktop crashes without */
		o->o->scale = (float)o->k/One;	/* wl_output's is the next whole one */
		o->o->refresh = 60000;
		wlr_output_layout_add(layout, o->o, o->lx, o->ly);
		if(group)
			wlr_ext_workspace_group_handle_v1_output_enter(group, o->o);
	}
	wl_list_for_each(s, &surfs, link)
		if(s->lay){
			relayer(s);
			rescaled(s);
		}
	wl_list_for_each(s, &surfs, link)
		tellscale(s);
}

/* ---- from p9wm ---- */

static bool
taken(struct wlr_dmabuf_attributes *a, void *data)
{
	(void)a; (void)data;
	return true;		/* p9wm's import says; p9wl asks no more either */
}

/* What buffers to make. For a fullscreen window best those that the display
 * can show itself: others may be faster to draw in, but need composing. */
static struct wlr_linux_dmabuf_feedback_v1
feedback(int full)
{
	struct wlr_linux_dmabuf_feedback_v1 f = { .main_device = gpudev };
	struct wlr_linux_dmabuf_feedback_v1_tranche *t;
	int i;

	if(full && nscans > 0){
		t = wlr_linux_dmabuf_feedback_add_tranche(&f);
		t->target_device = gpudev;
		t->flags = ZWP_LINUX_DMABUF_FEEDBACK_V1_TRANCHE_FLAGS_SCANOUT;
		for(i = 0; i < nscans; i++)
			if(scans[i] < nformats)
				wlr_drm_format_set_add(&t->formats, formats[scans[i]].format, formats[scans[i]].mod);
	}
	t = wlr_linux_dmabuf_feedback_add_tranche(&f);
	t->target_device = gpudev;
	for(i = 0; i < nformats; i++)
		wlr_drm_format_set_add(&t->formats, formats[i].format, formats[i].mod);
	return f;
}

/* p9wm has a GPU: its table of n formats is in fd. */
static void
setformats(int n, unsigned maj, unsigned min, int fd)
{
	struct wlr_linux_dmabuf_feedback_v1 f;
	uint64_t cap;
	drmDevice *dev;
	struct stat st;
	void *p;

	if(dmabuf || n <= 0 || n > 65535 || fstat(fd, &st) < 0 || st.st_size < (off_t)(n*sizeof *formats))
		return;
	p = mmap(NULL, n*sizeof *formats, PROT_READ, MAP_PRIVATE, fd, 0);
	if(p == MAP_FAILED)
		return;
	formats = p;
	nformats = n;
	gpudev = makedev(maj, min);
	f = feedback(0);
	dmabuf = wlr_linux_dmabuf_v1_create(dpy, 4, &f);
	wlr_linux_dmabuf_feedback_v1_finish(&f);
	if(dmabuf == NULL)
		return;
	wlr_linux_dmabuf_v1_set_check_dmabuf_callback(dmabuf, taken, NULL);
	if(drmfd < 0 && drmGetDeviceFromDevId(gpudev, 0, &dev) == 0){
		if(dev->available_nodes & 1<<DRM_NODE_RENDER)
			drmfd = open(dev->nodes[DRM_NODE_RENDER], O_RDWR|O_CLOEXEC);
		drmFreeDevice(&dev);
	}
	if(drmfd >= 0 && drmGetCap(drmfd, DRM_CAP_SYNCOBJ_TIMELINE, &cap) == 0 && cap)
		syncobj = wlr_linux_drm_syncobj_manager_v1_create(dpy, 1, drmfd);
}

static void
setscans(int n, int fd)
{
	free(scans);
	nscans = 0;
	scans = xcalloc(n*sizeof *scans);
	if(pread(fd, scans, n*sizeof *scans, 0) == (ssize_t)(n*sizeof *scans))
		nscans = n;
}

static void
setfull(Surf *s, int on)
{
	struct wlr_linux_dmabuf_feedback_v1 f;

	if(s->full != on && dmabuf && nscans > 0){
		f = feedback(on);
		wlr_linux_dmabuf_v1_set_surface_feedback(dmabuf, s->s, &f);
		wlr_linux_dmabuf_feedback_v1_finish(&f);
	}
	s->full = on;
	conftop(s);	/* a size may follow, or not */
}

static Surf*
surfid(int id)
{
	Surf *s;

	wl_list_for_each(s, &surfs, link)
		if(s->id == id)
			return s;
	return NULL;
}

static void
setmax(Surf *s, int on)
{
	if(s->max == on)
		return;
	s->max = on;
	conftop(s);
}

static int
deskrun(char *m)
{
	Surf *w;
	Task *t;
	int id, s, state, out, n;

	n = 0;
	if(sscanf(m, "desk %d %d", &s, &n) == 2 && s > 0 && s <= nelem(spaces))
		setdesk(s, n);
	else if(sscanf(m, "task %d %d %d %d %n", &id, &s, &state, &out, &n) == 4 && n > 0){
		if(taskmgr == NULL)
			return 1;
		if(s && strncmp(m+n, "p9wl ", 5) == 0)	/* title() put it there */
			n += 5;
		w = s ? surfid(s) : NULL;
		settask(id, state, out >= 0 && out < nout && outs[out]->o ? outs[out] : NULL, m+n,
			s == 0 ? m+n : w && w->top && w->top->app_id ? w->top->app_id : "");
		if(w && w->top)
			setmax(w, (state & WLR_FOREIGN_TOPLEVEL_HANDLE_V1_STATE_MAXIMIZED) != 0);
	}else if(sscanf(m, "untask %d", &id) == 1){
		if((t = taskof(id)) != NULL)
			deltask(t);
	}else
		return 0;
	return 1;
}

static void
run(char *m, int fd)
{
	char name[32];
	struct stat st;
	Surf *s;
	int id, a, b, c, d;
	unsigned ms, min;
	char *p;

	if(deskrun(m))
		return;
	if(sscanf(m, "mouse %d %d %d %d %u", &id, &a, &b, &c, &ms) == 5)
		onmouse(id ? surfid(id) : NULL, a, b, c, ms);
	else if(sscanf(m, "scroll %d %d %d %d %u", &id, &a, &b, &c, &ms) == 5 && c >= 0 && c <= 2)
		onscroll(a, b, c, ms);
	else if(sscanf(m, "moved %d %d %d %d %u", &a, &b, &c, &d, &ms) == 5)
		onmoved(a, b, c, d, ms);
	else if(sscanf(m, "drop %d", &a) == 1)
		drop(a);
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
		focus(id ? surfid(id) : NULL);
	}else if(sscanf(m, "size %d %d %d %d %d", &id, &a, &b, &c, &d) == 5 && c > 0){
		if((s = surfid(id)) != NULL && s->top){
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
		if((s = surfid(id)) != NULL && s->top)
			setfull(s, a != 0);
	}else if(sscanf(m, "close %d", &id) == 1){
		if((s = surfid(id)) != NULL && s->top)
			wlr_xdg_toplevel_send_close(s->top);
	}else if(strcmp(m, "outside") == 0){
	again:
		wl_list_for_each(s, &surfs, link)
			if(s->pop && s->pop->seat && s->mapped){
				wlr_xdg_popup_destroy(s->pop);	/* those on it too: the list is another */
				goto again;
			}
	}else if(sscanf(m, "rel %d", &id) == 1)
		released(id, fd);
	else if(sscanf(m, "dmabuf %d %u %u", &a, &ms, &min) == 3 && fd >= 0)
		setformats(a, ms, min, fd);
	else if(sscanf(m, "scan %d", &a) == 1 && fd >= 0 && a >= 0 && a <= 65535)
		setscans(a, fd);
	else if(strcmp(m, "nodmabuf") == 0){	/* kept: programs may have them */
		if(dmabuf)
			wl_global_remove(dmabuf->global);
		if(syncobj)
			wl_global_remove(syncobj->global);
		dmabuf = NULL;
		syncobj = NULL;
	}else if(strncmp(m, "token ", 6) == 0){
		addtoken(m+6);
		granted = 1;
		grantms = msec();
	}else if(sscanf(m, "outs %d", &a) == 1){
		clearouts();
		gotouts = 1;
		wantouts = a < Maxout ? a : Maxout;
	}
	else if(sscanf(m, "out %31s %d %d %d %d %d", name, &a, &b, &c, &d, &id) == 6 && id > 0)
		addout(name, a, b, c, d, id);
	else if(strncmp(m, "image ", 6) == 0)
		setimage(m+6);
	else if(strncmp(m, "snarf ", 6) == 0)
		setsnarf(m+6);
	else if(strcmp(m, "keymap") == 0 && fd >= 0 && fstat(fd, &st) == 0 && st.st_size > 0){
		p = mmap(NULL, st.st_size, PROT_READ, MAP_PRIVATE, fd, 0);
		if(p != MAP_FAILED){
			setkeymap(p);
			munmap(p, st.st_size);
		}
	}else
		fprintf(stderr, "p9wl: from p9wm: %.60s?\n", m);
}

static int
onp9wm(int fd, uint32_t mask, void *data)
{
	static char buf[Maxmsg+1];
	union { struct cmsghdr h; char b[CMSG_SPACE(sizeof(int))]; } c;
	struct iovec v = { buf, Maxmsg };
	struct msghdr m;
	struct cmsghdr *h;
	int n, got;

	(void)mask; (void)data;
	for(;;){
		m = (struct msghdr){ .msg_iov = &v, .msg_iovlen = 1, .msg_control = c.b, .msg_controllen = sizeof c.b };
		n = recvmsg(fd, &m, MSG_DONTWAIT|MSG_CMSG_CLOEXEC);
		if(n < 0 && (errno == EAGAIN || errno == EINTR))
			return 0;
		if(n <= 0){
			wl_display_terminate(dpy);
			return 0;
		}
		got = -1;
		if((h = CMSG_FIRSTHDR(&m)) != NULL && h->cmsg_type == SCM_RIGHTS)
			memcpy(&got, CMSG_DATA(h), sizeof got);
		buf[n] = 0;
		run(buf, got);
		if(got >= 0)
			close(got);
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
	static const struct wlr_keyboard_impl kbdimpl = { "p9wm" };
	static const uint32_t shmformats[] = { DRM_FORMAT_ARGB8888, DRM_FORMAT_XRGB8888 };
	static struct wl_listener surface, toplevel, popup, layer, deco, setcursor, sel, selset, prim, startdrag, ptrfocus, inhibit, constraint, relative, shape, mods;
	struct wlr_compositor *comp;
	struct wlr_xdg_shell *xdg;
	struct sockaddr_un sa = { AF_UNIX };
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
	strcpy(sa.sun_path, argv[1]);
	sock = socket(AF_UNIX, SOCK_SEQPACKET|SOCK_CLOEXEC, 0);
	if(sock < 0 || connect(sock, (struct sockaddr*)&sa, sizeof sa) < 0){
		fprintf(stderr, "p9wl: %s: %s\n", argv[1], strerror(errno));
		return 1;
	}
	wlr_log_init(WLR_ERROR, NULL);
	wl_list_init(&surfs);
	wl_list_init(&dbufs);
	dpy = wl_display_create();
	loop = wl_display_get_event_loop(dpy);
	frametimer = wl_event_loop_add_timer(loop, onframe, NULL);
	backend = wlr_headless_backend_create(loop);
	wlr_backend_start(backend);
	layout = wlr_output_layout_create(dpy);

	comp = wlr_compositor_create(dpy, 6, NULL);	/* no renderer */
	LISTEN(&comp->events.new_surface, &surface, onsurface);
	wlr_subcompositor_create(dpy);
	wlr_shm_create(dpy, 1, shmformats, nelem(shmformats));
	wlr_viewporter_create(dpy);
	wlr_data_device_manager_create(dpy);
	wlr_primary_selection_v1_device_manager_create(dpy);
	wlr_xdg_output_manager_v1_create(dpy, layout);
	xdg = wlr_xdg_shell_create(dpy, 6);
	LISTEN(&xdg->events.new_toplevel, &toplevel, ontoplevel);
	LISTEN(&xdg->events.new_popup, &popup, onpopup);
	LISTEN(&wlr_layer_shell_v1_create(dpy, 4)->events.new_surface, &layer, onlayer);
	wlr_fractional_scale_manager_v1_create(dpy, 1);
	LISTEN(&wlr_xdg_decoration_manager_v1_create(dpy)->events.new_toplevel_decoration, &deco, ondeco);

	seat = wlr_seat_create(dpy, "seat0");
	wlr_seat_set_capabilities(seat, WL_SEAT_CAPABILITY_POINTER|WL_SEAT_CAPABILITY_KEYBOARD);
	LISTEN(&seat->events.request_set_cursor, &setcursor, onsetcursor);
	LISTEN(&seat->events.request_set_selection, &sel, onsel);
	LISTEN(&seat->events.set_selection, &selset, onselset);
	LISTEN(&seat->events.request_set_primary_selection, &prim, onprimary);
	LISTEN(&seat->events.request_start_drag, &startdrag, ondrag);
	LISTEN(&seat->pointer_state.events.focus_change, &ptrfocus, onptrfocus);
	LISTEN(&wlr_cursor_shape_manager_v1_create(dpy, 2)->events.request_set_shape, &shape, onshape);
	wl_global_create(dpy, &xdg_activation_v1_interface, 1, NULL, bindactivation);
	idle = wlr_idle_inhibit_v1_create(dpy);
	LISTEN(&idle->events.new_inhibitor, &inhibit, oninhibit);
	cons = wlr_pointer_constraints_v1_create(dpy);
	LISTEN(&cons->events.new_constraint, &constraint, oncon);
	relmgr = wlr_relative_pointer_manager_v1_create(dpy);
	LISTEN(&relmgr->events.new_relative_pointer, &relative, onrel);
	wlr_keyboard_init(&kbd, &kbdimpl, "p9wm");
	LISTEN(&kbd.events.modifiers, &mods, onmods);
	wlr_keyboard_set_repeat_info(&kbd, 30, 500);	/* as gui/p9wm/wm/kms.c */
	xkb = xkb_context_new(XKB_CONTEXT_NO_FLAGS);
	setkeymap(NULL);
	wlr_seat_set_keyboard(seat, &kbd);

	for(i = 0; i < 30 && !gotouts; i++){
		struct pollfd p = { sock, POLLIN, 0 };
		if(poll(&p, 1, 100) > 0)
			onp9wm(sock, 0, NULL);
	}
	wl_event_loop_add_fd(loop, sock, WL_EVENT_READABLE, onp9wm, NULL);
	if((name = listenauto()) == NULL){
		fprintf(stderr, "p9wl: no Wayland socket: %s\n", strerror(errno));
		return 1;
	}
	printf("%s\n", name);
	fflush(stdout);
	wl_display_run(dpy);
	wl_display_destroy_clients(dpy);
	return 0;
}
