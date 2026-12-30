/*
 * p9wlr: p9wl's work done with wlroots, to see how far that goes.
 * It speaks p9wl's messages (gui/p9wm/wm/ext.c), so p9wm runs it as p9wl.
 *
 * wlroots has the protocols: surfaces, subsurfaces, buffers, xdg-shell, the
 * seat, explicit sync. It gets no renderer and no display: p9wm draws. Here
 * is only what goes between the two: a surface's tree becomes a "tree"
 * message, p9wm's input goes to the seat.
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
#include <sys/mman.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/sysmacros.h>
#include <sys/un.h>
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
#include <wlr/types/wlr_data_device.h>
#include <wlr/types/wlr_linux_dmabuf_v1.h>
#include <wlr/types/wlr_linux_drm_syncobj_v1.h>
#include <wlr/types/wlr_output.h>
#include <wlr/types/wlr_output_layout.h>
#include <wlr/types/wlr_seat.h>
#include <wlr/types/wlr_shm.h>
#include <wlr/types/wlr_subcompositor.h>
#include <wlr/types/wlr_viewporter.h>
#include <wlr/types/wlr_xdg_decoration_v1.h>
#include <wlr/types/wlr_xdg_output_v1.h>
#include <wlr/types/wlr_xdg_shell.h>
#include <wlr/util/edges.h>
#include <wlr/util/log.h>

#define nelem(a) ((int)(sizeof(a)/sizeof(a)[0]))
#define LISTEN(sig, l, f) ((l)->notify = (f), wl_signal_add((sig), (l)))
#define OF(l, type, field) ((type*)((char*)(l) - offsetof(type, field)))

enum { Maxmsg = 65536 + 64, Maxpart = 256 };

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

typedef struct {
	struct wl_list link;
	struct wlr_surface *s;
	struct wlr_xdg_toplevel *top;
	struct wlr_xdg_popup *pop;
	int	id;
	int	cw, ch;		/* the size p9wm gave */
	Dbuf	*db;		/* what it shows: a dmabuf, or */
	uint32_t *pix;		/* our copy, shared with p9wm */
	int	pid, pw, ph;
	Part	*tree;		/* what p9wm shows of it */
	int	ntree, tw, th;
	struct wl_listener commit, destroy, unmap, title, full, topgone, popgone;
} Surf;

static int sock, nextid = 1, nextdb = 1, gotouts, drmfd = -1;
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
static int curhx, curhy, framearmed;
static Surf *kfocus;
static struct { uint32_t format, pad; uint64_t mod; } *formats;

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

	fd = memfd_create("p9wlr", MFD_CLOEXEC|MFD_ALLOW_SEALING);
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
static const struct wlr_addon_interface dbaddon = { "p9wlr", dbgone };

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

struct walk { Part p[Maxpart]; int n, ox, oy; };

static void
part(struct wlr_surface *ws, int x, int y, void *arg)
{
	struct walk *w = arg;
	struct wlr_fbox b;
	Surf *s = ws->data;
	int id;

	id = s->db ? s->db->id : s->pix ? s->pid : 0;
	if(id == 0 || w->n == Maxpart)
		return;
	wlr_surface_get_buffer_source_box(ws, &b);
	w->p[w->n++] = (Part){ id, { x - w->ox, y - w->oy, ws->current.width, ws->current.height,
		b.x*256, b.y*256, b.width*256, b.height*256 }, s->db };
}

static struct wlr_box
geomof(Surf *r)
{
	struct wlr_xdg_surface *x = wlr_xdg_surface_try_from_wlr_surface(r->s);

	if(x && x->geometry.width > 0)
		return x->geometry;
	return (struct wlr_box){ 0, 0, r->s->current.width, r->s->current.height };
}

static Surf*
rootof(struct wlr_surface *s)
{
	return wlr_surface_get_root_surface(s)->data;
}

/* Have p9wm show r's tree as it is now. s changed. */
static void
show(Surf *r, Surf *s)
{
	static char m[Maxmsg];
	static struct walk w;
	struct wlr_box g;
	pixman_region32_t dmg;
	pixman_box32_t *e;
	Part *q;
	int i, j, len, same, x, y;

	if(!r->s->mapped || r->top == NULL && r->pop == NULL)
		return;
	g = geomof(r);
	w.n = 0;
	w.ox = g.x;
	w.oy = g.y;
	wlr_surface_for_each_surface(r->s, part, &w);
	if(w.n == 0)
		return;
	if(r->pop){
		struct wlr_box *b = &r->pop->current.geometry;
		Surf *up = r->pop->parent ? r->pop->parent->data : NULL;
		tell("over %d %d %d %d %d %d %d 0", r->id, b->x, b->y, g.width, g.height, r->pop->seat != NULL, up ? up->id : 0);
	}
	same = w.n == r->ntree && g.width == r->tw && g.height == r->th;
	for(i = 0; same && i < w.n; i++)
		same = w.p[i].id == r->tree[i].id && memcmp(w.p[i].v, r->tree[i].v, sizeof w.p[i].v) == 0;
	if(!same){
		len = snprintf(m, sizeof m, "tree %d %d %d %d", r->id, g.width, g.height, w.n);
		for(i = 0; i < w.n; i++){
			len += snprintf(m+len, sizeof m - len, " %d", w.p[i].id);
			for(j = 0; j < 8; j++)
				len += snprintf(m+len, sizeof m - len, " %d", w.p[i].v[j]);
		}
		tell("%s", m);
		q = xcalloc(w.n*sizeof *q);
		memcpy(q, w.p, w.n*sizeof *q);
		settree(r, q, w.n);
		r->tw = g.width;
		r->th = g.height;
	}
	/* a surface that moved or went changes more than its own damage */
	pixman_region32_init(&dmg);
	wlr_surface_get_effective_damage(s->s, &dmg);
	x = y = 0;
	for(struct wlr_surface *t = s->s; t != r->s; ){
		struct wlr_subsurface *sub = wlr_subsurface_try_from_wlr_surface(t);
		if(sub == NULL || sub->parent == NULL)
			break;
		x += sub->current.x;
		y += sub->current.y;
		t = sub->parent;
	}
	e = pixman_region32_extents(&dmg);
	if(!same && w.n > 1)
		tell("dmg %d 0 0 %d %d", r->id, g.width, g.height);
	else if(e->x2 > e->x1)
		tell("dmg %d %d %d %d %d", r->id, e->x1+x-g.x, e->y1+y-g.y, e->x2+x-g.x, e->y2+y-g.y);
	pixman_region32_fini(&dmg);
}

/* ---- surfaces ---- */

static void
showcursor(void)
{
	Surf *s;
	int fd;

	if(cursor == NULL || (s = cursor->data) == NULL || s->pix == NULL){
		tell(cursor ? "cursor 0 0 0 0" : "cursor");
		return;
	}
	void *p;
	fd = mkmem((size_t)4*s->pw*s->ph, &p);
	memcpy(p, s->pix, (size_t)4*s->pw*s->ph);
	munmap(p, (size_t)4*s->pw*s->ph);
	sendfds(&fd, 1, "cursor %d %d %d %d", s->pw, s->ph, curhx, curhy);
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

static void
oncommit(struct wl_listener *l, void *data)
{
	Surf *s = OF(l, Surf, commit);

	(void)data;
	if(s->s->current.committed & WLR_SURFACE_STATE_BUFFER)
		attach(s);
	if(!framearmed)
		wl_event_source_timer_update(frametimer, 16);
	framearmed = 1;
	if(s->top && s->top->base->initial_commit){
		tell("new %d", s->id);		/* its size comes back */
		tell("title %d p9wl %.1000s", s->id, s->top->title ? s->top->title : "");
	}
	if(s->pop && s->pop->base->initial_commit)
		wlr_xdg_surface_schedule_configure(s->pop->base);
	if(s->s == cursor)
		showcursor();
	else if(rootof(s->s))
		show(rootof(s->s), s);
}

static void
hide(Surf *s)
{
	if(s->top || s->pop)
		tell("del %d", s->id);
	settree(s, NULL, 0);
	s->tw = s->th = 0;
	if(kfocus == s)
		kfocus = NULL;
}

static void
onunmap(struct wl_listener *l, void *data)
{
	Surf *s = OF(l, Surf, unmap);

	(void)data;
	hide(s);
}

static void
onsurfgone(struct wl_listener *l, void *data)
{
	Surf *s = OF(l, Surf, destroy);

	(void)data;
	if(s->s == cursor)
		cursor = NULL;
	hide(s);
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
	wl_list_insert(&surfs, &s->link);
	LISTEN(&s->s->events.commit, &s->commit, oncommit);
	LISTEN(&s->s->events.unmap, &s->unmap, onunmap);
	LISTEN(&s->s->events.destroy, &s->destroy, onsurfgone);
}

/* ---- xdg-shell ---- */

static void
ontitle(struct wl_listener *l, void *data)
{
	Surf *s = OF(l, Surf, title);

	(void)data;
	if(s->top->base->initialized)
		tell("title %d p9wl %.1000s", s->id, s->top->title);
}

static void
onfull(struct wl_listener *l, void *data)
{
	Surf *s = OF(l, Surf, full);

	(void)data;
	if(s->top->base->initialized)
		tell("full %d %d", s->id, s->top->requested.fullscreen);
}

static void
ontopgone(struct wl_listener *l, void *data)
{
	Surf *s = OF(l, Surf, topgone);

	(void)data;
	hide(s);
	wl_list_remove(&s->title.link);
	wl_list_remove(&s->full.link);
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
	LISTEN(&t->events.request_fullscreen, &s->full, onfull);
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

static void
ondeco(struct wl_listener *l, void *data)
{
	struct wlr_xdg_toplevel_decoration_v1 *d = data;

	(void)l;
	d->scheduled_mode = WLR_XDG_TOPLEVEL_DECORATION_V1_MODE_SERVER_SIDE;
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
	curhx = e->hotspot_x;
	curhy = e->hotspot_y;
	if(cursor)
		showcursor();
	else
		tell("cursor 0 0 0 0");
}

static void
onsel(struct wl_listener *l, void *data)
{
	struct wlr_seat_request_set_selection_event *e = data;

	(void)l;
	wlr_seat_set_selection(seat, e->source, e->serial);
}

static void
onmods(struct wl_listener *l, void *data)
{
	(void)l; (void)data;
	wlr_seat_keyboard_notify_modifiers(seat, &kbd.modifiers);
}

static void
onkey(int code, int down, int swallowed)
{
	static char sent[768];
	struct wlr_keyboard_key_event e = { msec(), code, true, down };

	if(code < 0 || code >= nelem(sent))
		return;
	if(down ? !swallowed : sent[code])
		wlr_seat_keyboard_notify_key(seat, e.time_msec, code, down);
	sent[code] = down && !swallowed;
	wlr_keyboard_notify_key(&kbd, &e);
}

static void
focus(Surf *s)
{
	Surf *old = kfocus;

	if(s == old)
		return;
	kfocus = s;
	if(old && old->top)
		wlr_xdg_toplevel_set_activated(old->top, false);
	if(s == NULL){
		wlr_seat_keyboard_notify_clear_focus(seat);
		return;
	}
	if(s->top && s->top->base->initialized)
		wlr_xdg_toplevel_set_activated(s->top, true);
	wlr_seat_keyboard_notify_enter(seat, s->s, NULL, 0, &kbd.modifiers);
}

static void
onmouse(Surf *s, int mx, int my, int b, uint32_t ms)
{
	static const int code[] = { BTN_LEFT, BTN_MIDDLE, BTN_RIGHT };
	static int buttons;
	struct wlr_surface *t;
	struct wlr_subsurface *sub;
	struct wlr_box g;
	double sx, sy;
	int i;

	if(s == NULL){
		wlr_seat_pointer_notify_clear_focus(seat);
		buttons = 0;
		cursor = NULL;
		return;
	}
	g = geomof(s);
	mx += g.x;
	my += g.y;
	t = seat->pointer_state.focused_surface;
	if((buttons & 7) && t && rootof(t) == s){	/* a grab: stay on it */
		sx = mx;
		sy = my;
		for(struct wlr_surface *u = t; (sub = wlr_subsurface_try_from_wlr_surface(u)) != NULL && sub->parent; u = sub->parent){
			sx -= sub->current.x;
			sy -= sub->current.y;
		}
	}else if((t = wlr_surface_surface_at(s->s, mx, my, &sx, &sy)) == NULL){
		t = s->s;
		sx = mx;
		sy = my;
	}
	if(t != seat->pointer_state.focused_surface)
		cursor = NULL;
	wlr_seat_pointer_notify_enter(seat, t, sx, sy);
	wlr_seat_pointer_notify_motion(seat, ms, sx, sy);
	for(i = 0; i < 3; i++)
		if((b ^ buttons) & 1<<i)
			wlr_seat_pointer_notify_button(seat, ms, code[i], b>>i & 1);
	if(b & (8|16)){
		i = b & 8 ? -1 : 1;
		wlr_seat_pointer_notify_axis(seat, ms, WL_POINTER_AXIS_VERTICAL_SCROLL, 15*i, 120*i,
			WL_POINTER_AXIS_SOURCE_WHEEL, WL_POINTER_AXIS_RELATIVE_DIRECTION_IDENTICAL);
	}
	wlr_seat_pointer_notify_frame(seat);
	buttons = b & 7;
}

static void
onscroll(int dx, int dy, int source, uint32_t ms)
{
	int i, d[2] = { dy, dx };

	for(i = 0; i < 2; i++)
		if(d[i] || dx == 0 && dy == 0)
			wlr_seat_pointer_notify_axis(seat, ms, i, d[i]/256.0,
				source == WL_POINTER_AXIS_SOURCE_WHEEL ? d[i]*8/256 : 0,
				source, WL_POINTER_AXIS_RELATIVE_DIRECTION_IDENTICAL);
	wlr_seat_pointer_notify_frame(seat);
}

static void
setkeymap(const char *text)
{
	struct xkb_context *c;
	struct xkb_keymap *m;

	c = xkb_context_new(0);
	m = text ? xkb_keymap_new_from_string(c, text, XKB_KEYMAP_FORMAT_TEXT_V1, 0) : xkb_keymap_new_from_names(c, NULL, 0);
	if(m)
		wlr_keyboard_set_keymap(&kbd, m);
	xkb_keymap_unref(m);
	xkb_context_unref(c);
}

/* As p9wl's, without letters that are on no key. */
static void
onrune(int r, int mods)
{
	static const int mk[] = { KEY_LEFTSHIFT, KEY_LEFTCTRL, KEY_LEFTALT, KEY_LEFTMETA };
	const xkb_keysym_t *y;
	xkb_keysym_t want;
	int i, l, c;

	want = r == 10 ? XKB_KEY_Return : r == 8 ? XKB_KEY_BackSpace : r == 9 ? XKB_KEY_Tab : r == 27 ? XKB_KEY_Escape : xkb_utf32_to_keysym(r);
	for(l = 0; l < 2; l++)
		for(c = 9; c < 256; c++){
			if(xkb_keymap_key_get_syms_by_level(kbd.keymap, c, 0, l, &y) < 1 || y[0] != want)
				continue;
			mods |= l;
			for(i = 0; i < 4; i++)
				if(mods & 1<<i)
					onkey(mk[i], 1, 0);
			onkey(c-8, 1, 0);
			onkey(c-8, 0, 0);
			for(i = 0; i < 4; i++)
				if(mods & 1<<i)
					onkey(mk[i], 0, 0);
			return;
		}
}

/* ---- from p9wm ---- */

static bool
taken(struct wlr_dmabuf_attributes *a, void *data)
{
	(void)a; (void)data;
	return true;		/* p9wm's import says; p9wl asks no more either */
}

static void
setformats(int n, unsigned maj, unsigned min, int fd)
{
	struct wlr_linux_dmabuf_feedback_v1 f = { .main_device = makedev(maj, min) };
	struct wlr_linux_dmabuf_feedback_v1_tranche *t;
	uint64_t cap;
	drmDevice *dev;
	int i;

	if(dmabuf || n <= 0)
		return;
	formats = mmap(NULL, n*sizeof *formats, PROT_READ, MAP_PRIVATE, fd, 0);
	if(formats == MAP_FAILED)
		return;
	t = wlr_linux_dmabuf_feedback_add_tranche(&f);
	t->target_device = f.main_device;
	for(i = 0; i < n; i++)
		wlr_drm_format_set_add(&t->formats, formats[i].format, formats[i].mod);
	dmabuf = wlr_linux_dmabuf_v1_create(dpy, 4, &f);
	wlr_linux_dmabuf_feedback_v1_finish(&f);
	if(dmabuf == NULL)
		return;
	wlr_linux_dmabuf_v1_set_check_dmabuf_callback(dmabuf, taken, NULL);
	if(drmGetDeviceFromDevId(makedev(maj, min), 0, &dev) == 0){
		drmfd = open(dev->nodes[DRM_NODE_RENDER], O_RDWR|O_CLOEXEC);
		drmFreeDevice(&dev);
	}
	if(drmfd >= 0 && drmGetCap(drmfd, DRM_CAP_SYNCOBJ_TIMELINE, &cap) == 0 && cap)
		wlr_linux_drm_syncobj_manager_v1_create(dpy, 1, drmfd);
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
run(char *m, int fd)
{
	char name[32];
	struct wlr_output *o;
	struct stat st;
	Surf *s;
	int id, a, b, c, d;
	unsigned ms, min;
	char *p;

	if(sscanf(m, "mouse %d %d %d %d %u", &id, &a, &b, &c, &ms) == 5)
		onmouse(id ? surfid(id) : NULL, a, b, c, ms);
	else if(sscanf(m, "scroll %d %d %d %d %u", &id, &a, &b, &c, &ms) == 5)
		onscroll(a, b, c, ms);
	else if(sscanf(m, "key %d %d %d", &a, &b, &c) == 3)
		onkey(a, b, c);
	else if(sscanf(m, "rune %d %d", &a, &b) == 2)
		onrune(a, b);
	else if(sscanf(m, "focus %d %d", &id, &a) == 2)
		focus(id ? surfid(id) : NULL);
	else if(sscanf(m, "size %d %d %d %d %d", &id, &a, &b, &c, &d) == 5){
		if((s = surfid(id)) != NULL && s->top){
			wlr_xdg_toplevel_set_size(s->top, a, b);
			wlr_xdg_toplevel_set_tiled(s->top, WLR_EDGE_TOP|WLR_EDGE_BOTTOM|WLR_EDGE_LEFT|WLR_EDGE_RIGHT);
			wlr_xdg_toplevel_set_activated(s->top, s == kfocus);
		}
	}else if(sscanf(m, "full %d %d", &id, &a) == 2){
		if((s = surfid(id)) != NULL && s->top)
			wlr_xdg_toplevel_set_fullscreen(s->top, a);
	}else if(sscanf(m, "close %d", &id) == 1){
		if((s = surfid(id)) != NULL && s->top)
			wlr_xdg_toplevel_send_close(s->top);
	}else if(strcmp(m, "outside") == 0){
		wl_list_for_each(s, &surfs, link)
			if(s->pop && s->pop->seat){
				wlr_seat_pointer_end_grab(seat);
				wlr_xdg_popup_destroy(s->pop);
				break;
			}
	}else if(sscanf(m, "rel %d", &id) == 1)
		released(id, fd);
	else if(sscanf(m, "dmabuf %d %u %u", &a, &ms, &min) == 3 && fd >= 0)
		setformats(a, ms, min, fd);
	else if(sscanf(m, "outs %d", &a) == 1)
		gotouts = 1;
	else if(sscanf(m, "out %31s %d %d %d %d %d", name, &a, &b, &c, &d, &id) == 6){
		o = wlr_headless_add_output(backend, c, d);
		wlr_output_set_name(o, name);
		wlr_output_layout_add(layout, o, a, b);
	}else if(strcmp(m, "keymap") == 0 && fd >= 0 && fstat(fd, &st) == 0 && st.st_size > 0){
		p = mmap(NULL, st.st_size, PROT_READ, MAP_PRIVATE, fd, 0);
		if(p != MAP_FAILED){
			setkeymap(p);
			munmap(p, st.st_size);
		}
	}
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

int
main(int argc, char **argv)
{
	static const struct wlr_keyboard_impl kbdimpl = { "p9wm" };
	static const uint32_t shmformats[] = { DRM_FORMAT_ARGB8888, DRM_FORMAT_XRGB8888 };
	static struct wl_listener surface, toplevel, popup, deco, setcursor, sel, mods;
	struct wlr_compositor *comp;
	struct wlr_xdg_shell *xdg;
	struct sockaddr_un sa = { AF_UNIX };
	const char *name;
	int i;

	if(argc != 2 || strlen(argv[1]) >= sizeof sa.sun_path){
		fprintf(stderr, "usage: p9wlr socket (p9wm starts it)\n");
		return 2;
	}
	signal(SIGPIPE, SIG_IGN);
	strcpy(sa.sun_path, argv[1]);
	sock = socket(AF_UNIX, SOCK_SEQPACKET|SOCK_CLOEXEC, 0);
	if(sock < 0 || connect(sock, (struct sockaddr*)&sa, sizeof sa) < 0){
		fprintf(stderr, "p9wlr: %s: %s\n", argv[1], strerror(errno));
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
	wlr_xdg_output_manager_v1_create(dpy, layout);
	xdg = wlr_xdg_shell_create(dpy, 6);
	LISTEN(&xdg->events.new_toplevel, &toplevel, ontoplevel);
	LISTEN(&xdg->events.new_popup, &popup, onpopup);
	LISTEN(&wlr_xdg_decoration_manager_v1_create(dpy)->events.new_toplevel_decoration, &deco, ondeco);

	seat = wlr_seat_create(dpy, "seat0");
	wlr_seat_set_capabilities(seat, WL_SEAT_CAPABILITY_POINTER|WL_SEAT_CAPABILITY_KEYBOARD);
	LISTEN(&seat->events.request_set_cursor, &setcursor, onsetcursor);
	LISTEN(&seat->events.request_set_selection, &sel, onsel);
	wlr_keyboard_init(&kbd, &kbdimpl, "p9wm");
	LISTEN(&kbd.events.modifiers, &mods, onmods);
	wlr_keyboard_set_repeat_info(&kbd, 25, 400);
	setkeymap(NULL);
	wlr_seat_set_keyboard(seat, &kbd);

	for(i = 0; i < 30 && !gotouts; i++){
		struct pollfd p = { sock, POLLIN, 0 };
		if(poll(&p, 1, 100) > 0)
			onp9wm(sock, 0, NULL);
	}
	wl_event_loop_add_fd(loop, sock, WL_EVENT_READABLE, onp9wm, NULL);
	if((name = wl_display_add_socket_auto(dpy)) == NULL)
		return 1;
	printf("%s\n", name);
	fflush(stdout);
	wl_display_run(dpy);
	wl_display_destroy_clients(dpy);
	return 0;
}
