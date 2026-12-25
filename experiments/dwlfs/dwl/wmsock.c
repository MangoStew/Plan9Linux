/*
 * p9wm's requests and events for dwl, on a Unix socket: dwlfs (../main.go) makes
 * the files of /wm of them. MIT licence, as all of Plan9Linux; but dwl is GPL,
 * and so is a dwl with this in it.
 *
 * patch.sh has dwl.c include this file after client.h, so that dwl's static
 * functions are at hand, and puts in the calls: WMCHANGED where windows change,
 * wm_start and wm_stop.
 *
 * The socket is $XDG_RUNTIME_DIR/$WAYLAND_DISPLAY.wm. Each message is
 *	length[4] tag[4] text[length]		little-endian
 * From a client: a request, with a tag of its choice, not 0. To it: the answer,
 * with that tag: "=" and what it asked for, or "!" and what is wrong. With tag
 * 0: an event, a line as in /wm/event. Requests, as p9wm's core has them:
 *	info			minx miny maxx maxy current
 *	list			windows' numbers, bottom to top
 *	outputs			a line each: name minx miny maxx maxy, 1 if the pointer is there
 *	wread N			minx miny maxx maxy current|notcurrent visible|hidden
 *	label N, setlabel N TEXT
 *	snarf, setsnarf TEXT
 *	wctl N move X Y | resize X0 Y0 X1 Y1 | top | bottom | current | focus |
 *		hide | unhide | show | full [0|1] | delete
 *	quit
 * Coordinates are dwl's: logical pixels, with the border.
 *
 * Nothing here waits: dwl goes on whatever a client or a program that copies
 * and pastes does. A client that doesn't read is hung up on.
 */
#include <stdarg.h>
#include <stdint.h>
#include <string.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/un.h>
#include <wlr/interfaces/wlr_buffer.h>

enum {
	Wmmax = 16 << 20,	/* a message, or a snarf buffer */
	Wmqueue = 2 * Wmmax,	/* what may wait for a client */
	Wmlabel = 1000,
	Wmdragms = 100,		/* between two geom of a window being dragged */
	Wmsnarfms = 2000,	/* for a program to say what it copied */
};

typedef struct {
	char *p;
	size_t n, max;
} Wmbuf;

typedef struct {
	struct wl_list link;
	int fd;
	struct wl_event_source *src;
	Wmbuf in, out;
	size_t sent;		/* of out */
	int dead;		/* to be freed when nobody uses it */
} Wmclient;

/* A window, as the clients know it: wm_check tells them what differs. */
typedef struct {
	struct wl_list link;
	int id, seen;
	Client *c;		/* only good while c->wmid is id */
	struct wlr_box geom;
	int hidden;
	char *label;		/* as told */
	char *title;		/* the program's, when label was set by setlabel */
	uint32_t tags;		/* hide's: where it was; 0: it isn't hidden by us */
} Wmwin;

typedef struct {
	struct wl_list link;
	int seen;
	char name[64];
	struct wlr_box box;
} Wmout;

/* The snarf buffer on its way from the program that has it. */
typedef struct {
	struct wl_list link;
	Wmclient *cl;		/* nil: it hung up */
	uint32_t tag;
	int fd;
	struct wl_event_source *src, *timer;
	Wmbuf b;
} Wmread;

/* The same on its way to a program: ours, that setsnarf set. */
typedef struct {
	struct wl_list link;
	int fd;
	struct wl_event_source *src;
	char *p;
	size_t n, off;
} Wmwrite;

typedef struct {
	struct wlr_data_source base;
	char *p;
	size_t n;
} Wmsource;

static struct {
	int on, fd, nextid, focus;
	char path[108];
	struct wl_event_source *src, *idle, *timer;
	struct wl_list clients, wins, outs, reads, writes;
	uint32_t dragged;	/* when a drag's geom was told last */
} wmk;

static const char *const wmmimes[] = {"text/plain;charset=utf-8", "text/plain", "UTF8_STRING", "STRING", "TEXT"};

static void wm_check(void);

static int
wm_append(Wmbuf *b, const void *p, size_t n)
{
	size_t max;
	char *q;

	if (b->n + n > b->max) {
		for (max = b->max ? b->max : 1024; max < b->n + n; max *= 2)
			;
		if (!(q = realloc(b->p, max)))
			return -1;
		b->p = q;
		b->max = max;
	}
	if (n)
		memcpy(b->p + b->n, p, n);
	b->n += n;
	return 0;
}

static void
wm_consume(Wmbuf *b, size_t n)
{
	b->n -= n;
	memmove(b->p, b->p + n, b->n);
	if (b->n == 0 && b->max > 1 << 16) {	/* a picture's worth of text went by */
		free(b->p);
		*b = (Wmbuf){0};
	}
}

/* Hang up. The memory goes when no caller has it any more: wm_reap. */
static void
wm_hangup(Wmclient *cl)
{
	Wmread *r;

	if (cl->dead)
		return;
	cl->dead = 1;
	wl_event_source_remove(cl->src);
	close(cl->fd);
	wl_list_for_each(r, &wmk.reads, link)
		if (r->cl == cl)
			r->cl = NULL;
}

static void
wm_reap(void)
{
	Wmclient *cl, *tmp;

	wl_list_for_each_safe(cl, tmp, &wmk.clients, link)
		if (cl->dead) {
			wl_list_remove(&cl->link);
			free(cl->in.p);
			free(cl->out.p);
			free(cl);
		}
}

static void
wm_flush(Wmclient *cl)
{
	ssize_t n;

	while (!cl->dead && cl->sent < cl->out.n) {
		n = send(cl->fd, cl->out.p + cl->sent, cl->out.n - cl->sent, MSG_DONTWAIT | MSG_NOSIGNAL);
		if (n > 0)
			cl->sent += n;
		else if (n < 0 && errno == EINTR)
			continue;
		else if (n < 0 && errno == EAGAIN)
			break;
		else
			wm_hangup(cl);
	}
	if (cl->sent == cl->out.n || cl->sent > Wmqueue / 4) {
		wm_consume(&cl->out, cl->sent);
		cl->sent = 0;
	}
	if (!cl->dead)
		wl_event_source_fd_update(cl->src, WL_EVENT_READABLE | (cl->out.n ? WL_EVENT_WRITABLE : 0));
}

/* kind: '=' or '!'; none for an event, whose tag is 0. */
static void
wm_send(Wmclient *cl, uint32_t tag, char kind, const char *p, size_t n)
{
	unsigned char h[9];
	size_t k = tag != 0;
	int i;

	if (cl->dead)
		return;
	for (i = 0; i < 4; i++) {
		h[i] = (n + k) >> 8 * i;
		h[4 + i] = tag >> 8 * i;
	}
	h[8] = kind;
	if (cl->out.n + n > Wmqueue || wm_append(&cl->out, h, 8 + k) < 0 || wm_append(&cl->out, p, n) < 0) {
		wm_hangup(cl);
		return;
	}
	wm_flush(cl);
}

static void
wm_error(Wmclient *cl, uint32_t tag, const char *s)
{
	wm_send(cl, tag, '!', s, strlen(s));
}

__attribute__((format(printf, 3, 4))) static void
wm_answer(Wmclient *cl, uint32_t tag, const char *fmt, ...)
{
	char s[Wmlabel + 256];
	va_list a;
	int n;

	va_start(a, fmt);
	n = vsnprintf(s, sizeof s, fmt, a);
	va_end(a);
	wm_send(cl, tag, '=', s, MIN((size_t)MAX(n, 0), sizeof s - 1));
}

__attribute__((format(printf, 1, 2))) static void
wm_event(const char *fmt, ...)
{
	char s[Wmlabel + 256];
	Wmclient *cl;
	va_list a;
	int n;

	va_start(a, fmt);
	n = vsnprintf(s, sizeof s, fmt, a);
	va_end(a);
	wl_list_for_each(cl, &wmk.clients, link)
		wm_send(cl, 0, 0, s, MIN((size_t)MAX(n, 0), sizeof s - 1));
}

/* s as a label: one line, not too long, no character cut in two. */
static char *
wm_line(const char *s)
{
	size_t i, n;
	char *l;

	n = strlen(s ? s : "");
	if (n > Wmlabel)
		for (n = Wmlabel; n > 0 && (s[n] & 0xC0) == 0x80; n--)
			;
	if (!(l = malloc(n + 1)))
		die("wmsock: out of memory");
	for (i = 0; i < n; i++)
		l[i] = (unsigned char)s[i] < ' ' || s[i] == 0x7f ? ' ' : s[i];
	l[n] = 0;
	return l;
}

static int
wm_hidden(Client *c)
{
	return !c->mon || !VISIBLEON(c, c->mon);
}

/* The window that has the keyboard: not a menu's or a lock screen's program. */
static Client *
wm_current(void)
{
	struct wlr_surface *s = seat->keyboard_state.focused_surface;
	Client *c;

	if (s)
		wl_list_for_each(c, &clients, link)
			if (client_surface(c) == s)
				return c;
	return NULL;
}

static Wmwin *
wm_win(int id)
{
	Wmwin *w;

	wl_list_for_each(w, &wmk.wins, link)
		if (w->id == id)
			return w;
	return NULL;
}

static int
wm_later(void *data)
{
	(void)data;
	wm_check();
	return 0;
}

static void
wm_idle(void *data)
{
	(void)data;
	wmk.idle = NULL;
	wm_check();
	wm_reap();
}

/* Something may have changed: look, once dwl is done with what it is doing.
 * The value is for WMCHANGED only. */
static int
wm_changed(void)
{
	if (wmk.on && !wmk.idle)
		wmk.idle = wl_event_loop_add_idle(event_loop, wm_idle, NULL);
	return 0;
}

/* A declaration, as it goes before a function's others. */
#define WMCHANGED int wmchanged __attribute__((unused)) = wm_changed();

static uint32_t
wm_msec(void)
{
	struct timespec t;

	clock_gettime(CLOCK_MONOTONIC, &t);
	return t.tv_sec * 1000u + t.tv_nsec / 1000000;
}

static void
wm_freewin(Wmwin *w)
{
	wl_list_remove(&w->link);
	free(w->label);
	free(w->title);
	free(w);
}

/* Tell what is new since the last time. */
static void
wm_check(void)
{
	struct wlr_box b;
	Wmout *o, *otmp;
	Wmwin *w, *tmp;
	Client *c;
	Monitor *m;
	char *l;
	int id, isnew;

	if (!wmk.on)
		return;

	wl_list_for_each(o, &wmk.outs, link)
		o->seen = 0;
	wl_list_for_each(m, &mons, link) {
		if (!m->wlr_output->enabled || wlr_box_empty(&m->m))
			continue;
		isnew = 1;
		wl_list_for_each(o, &wmk.outs, link)
			if (strcmp(o->name, m->wlr_output->name) == 0) {
				isnew = 0;
				break;
			}
		if (isnew) {
			if (!(o = calloc(1, sizeof *o)))
				die("wmsock: out of memory");
			snprintf(o->name, sizeof o->name, "%s", m->wlr_output->name);
			wl_list_insert(wmk.outs.prev, &o->link);
		}
		o->seen = 1;
		if (isnew || !wlr_box_equal(&o->box, &m->m)) {
			o->box = m->m;
			wm_event("output %s %s %dx%d %d %d", isnew ? "add" : "change", o->name,
				m->m.width, m->m.height, m->m.x, m->m.y);
		}
	}
	wl_list_for_each_safe(o, otmp, &wmk.outs, link)
		if (!o->seen) {
			wm_event("output del %s %dx%d %d %d", o->name, o->box.width, o->box.height, o->box.x, o->box.y);
			wl_list_remove(&o->link);
			free(o);
		}

	wl_list_for_each(w, &wmk.wins, link)
		w->seen = 0;
	wl_list_for_each(c, &clients, link)
		if (c->wmid && (w = wm_win(c->wmid)))
			w->seen = 1;
	wl_list_for_each_safe(w, tmp, &wmk.wins, link)
		if (!w->seen) {
			wm_event("close %d", w->id);
			wm_freewin(w);
		}

	wl_list_for_each_reverse(c, &clients, link) {
		w = c->wmid ? wm_win(c->wmid) : NULL;
		if ((isnew = !w)) {
			if (!(w = calloc(1, sizeof *w)))
				die("wmsock: out of memory");
			c->wmid = w->id = ++wmk.nextid;
			w->c = c;
			wl_list_insert(wmk.wins.prev, &w->link);
			wm_event("new %d", w->id);
		}
		l = wm_line(client_get_title(c));
		if (w->title && strcmp(w->title, l) == 0)
			free(l);	/* setlabel's stays */
		else {
			free(w->title);
			w->title = NULL;
			if (w->label && strcmp(w->label, l) == 0)
				free(l);
			else {
				free(w->label);
				w->label = l;
				wm_event("label %d %s", w->id, l);
			}
		}
		b = c->geom;
		if (isnew || !wlr_box_equal(&b, &w->geom)) {
			if (!isnew && c == grabc && wm_msec() - wmk.dragged < Wmdragms)
				wl_event_source_timer_update(wmk.timer, Wmdragms);
			else {
				if (c == grabc)
					wmk.dragged = wm_msec();
				w->geom = b;
				wm_event("geom %d %d %d %d %d", w->id, b.x, b.y, b.x + b.width, b.y + b.height);
			}
		}
		if (c->tags)	/* dwl, or its user, gave it a place again */
			w->tags = 0;
		if (w->hidden != wm_hidden(c)) {
			w->hidden = !w->hidden;
			wm_event("%s %d", w->hidden ? "hide" : "unhide", w->id);
		}
	}

	c = wm_current();
	id = c ? c->wmid : 0;
	if (id != wmk.focus) {
		wmk.focus = id;
		wm_event("focus %d", id);
	}
}

/* ---- the snarf buffer ---- */

static void
wm_readdone(Wmread *r, const char *err)
{
	if (r->cl && err)
		wm_error(r->cl, r->tag, err);
	else if (r->cl)
		wm_send(r->cl, r->tag, '=', r->b.p, r->b.n);
	wl_event_source_remove(r->src);
	wl_event_source_remove(r->timer);
	close(r->fd);
	free(r->b.p);
	wl_list_remove(&r->link);
	free(r);
	wm_changed();	/* for wm_reap */
}

static int
wm_readsome(int fd, uint32_t mask, void *data)
{
	Wmread *r = data;
	char buf[16384];
	ssize_t n;

	(void)mask;
	n = read(fd, buf, sizeof buf);
	if (n < 0 && (errno == EAGAIN || errno == EINTR))
		return 0;
	if (n < 0)
		wm_readdone(r, "can't read the snarf buffer");
	else if (n == 0)
		wm_readdone(r, NULL);
	else if (!r->cl)
		wm_readdone(r, NULL);
	else if (r->b.n + n > Wmmax)
		wm_readdone(r, "the snarf buffer is too large");
	else if (wm_append(&r->b, buf, n) < 0)
		wm_readdone(r, "out of memory");
	else	/* it goes on: another while */
		wl_event_source_timer_update(r->timer, Wmsnarfms);
	return 0;
}

static int
wm_readlate(void *data)
{
	wm_readdone(data, "the program that has the snarf buffer doesn't answer");
	return 0;
}

static void
wm_getsnarf(Wmclient *cl, uint32_t tag)
{
	struct wlr_data_source *s = seat->selection_source;
	const char *mime = NULL;
	char **p;
	Wmread *r;
	size_t i;
	int fd[2];

	for (i = 0; s && !mime && i < LENGTH(wmmimes); i++)
		wl_array_for_each(p, &s->mime_types)
			if (strcmp(*p, wmmimes[i]) == 0)
				mime = wmmimes[i];
	if (!mime) {	/* nothing, or no text */
		wm_answer(cl, tag, "%s", "");
		return;
	}
	if (!(r = calloc(1, sizeof *r)) || pipe(fd) < 0) {
		free(r);
		wm_error(cl, tag, "no pipe for the snarf buffer");
		return;
	}
	fcntl(fd[0], F_SETFD, FD_CLOEXEC);
	fcntl(fd[1], F_SETFD, FD_CLOEXEC);
	fcntl(fd[0], F_SETFL, O_NONBLOCK);
	r->cl = cl;
	r->tag = tag;
	r->fd = fd[0];
	r->src = wl_event_loop_add_fd(event_loop, r->fd, WL_EVENT_READABLE, wm_readsome, r);
	r->timer = wl_event_loop_add_timer(event_loop, wm_readlate, r);
	wl_event_source_timer_update(r->timer, Wmsnarfms);
	wl_list_insert(&wmk.reads, &r->link);
	wlr_data_source_send(s, mime, fd[1]);	/* closes it */
}

static void
wm_writedone(Wmwrite *w)
{
	wl_event_source_remove(w->src);
	close(w->fd);
	free(w->p);
	wl_list_remove(&w->link);
	free(w);
}

static int
wm_writesome(int fd, uint32_t mask, void *data)
{
	Wmwrite *w = data;
	ssize_t n;

	(void)mask;
	n = write(fd, w->p + w->off, w->n - w->off);	/* SIGPIPE: dwl has a handler */
	if (n < 0 && (errno == EAGAIN || errno == EINTR))
		return 0;
	if (n > 0)
		w->off += n;
	if (n < 0 || w->off == w->n)
		wm_writedone(w);
	return 0;
}

static void
wm_srcsend(struct wlr_data_source *base, const char *mime, int32_t fd)
{
	Wmsource *s = wl_container_of(base, s, base);
	Wmwrite *w;

	(void)mime;
	if (s->n == 0 || !(w = calloc(1, sizeof *w))) {
		close(fd);
		return;
	}
	if (!(w->p = malloc(s->n))) {
		free(w);
		close(fd);
		return;
	}
	memcpy(w->p, s->p, w->n = s->n);
	w->fd = fd;
	fcntl(fd, F_SETFL, fcntl(fd, F_GETFL) | O_NONBLOCK);
	if (!(w->src = wl_event_loop_add_fd(event_loop, fd, WL_EVENT_WRITABLE, wm_writesome, w))) {
		free(w->p);
		free(w);
		close(fd);
		return;
	}
	wl_list_insert(&wmk.writes, &w->link);
}

static void
wm_srcdestroy(struct wlr_data_source *base)
{
	Wmsource *s = wl_container_of(base, s, base);

	free(s->p);
	free(s);
}

static const struct wlr_data_source_impl wmsourceimpl = {.send = wm_srcsend, .destroy = wm_srcdestroy};

static void
wm_setsnarf(Wmclient *cl, uint32_t tag, const char *p, size_t n)
{
	Wmsource *s;
	char **m;
	size_t i;

	if (!(s = calloc(1, sizeof *s)) || !(s->p = malloc(n + 1))) {
		free(s);
		wm_error(cl, tag, "out of memory");
		return;
	}
	memcpy(s->p, p, n);
	s->n = n;
	wlr_data_source_init(&s->base, &wmsourceimpl);
	for (i = 0; i < LENGTH(wmmimes); i++)
		if ((m = wl_array_add(&s->base.mime_types, sizeof *m)))
			*m = strdup(wmmimes[i]);
	wlr_seat_set_selection(seat, &s->base, wl_display_next_serial(dpy));
	wm_answer(cl, tag, "%s", "");
}

/* ---- requests ---- */

/* c on the screen: from where hide put it, or by showing the tags it is on. */
static void
wm_unhide(Client *c, Wmwin *w)
{
	if (!c->mon)
		return;
	if (!c->tags) {
		c->tags = w->tags ? w->tags : c->mon->tagset[c->mon->seltags];
		w->tags = 0;
	}
	if (!VISIBLEON(c, c->mon)) {
		selmon = c->mon;
		view(&(Arg){.ui = c->tags});
	}
	arrange(c->mon);
	printstatus();
}

/* Give c this place. A tiled window floats from then on: else the layout would
 * have it back at once. */
static const char *
wm_place(Client *c, struct wlr_box b)
{
	struct wlr_box in;
	Monitor *m;

	if (b.width <= 0 || b.height <= 0 || b.width > 16384 || b.height > 16384)
		return "bad rectangle";
	if (!wlr_box_intersection(&in, &b, &sgeom))
		return "window off screen";
	if (c->isfullscreen)
		setfullscreen(c, 0);
	if (!c->isfloating)
		setfloating(c, 1);
	/* the monitor that has its middle, or its corner; else it stays with its own */
	if ((m = xytomon(b.x + b.width / 2, b.y + b.height / 2)) || (m = xytomon(b.x, b.y)))
		if (m != c->mon)
			setmon(c, m, 0);
	resize(c, b, 1);
	return NULL;
}

static const char *
wm_wctl(Client *c, Wmwin *w, char *s)
{
	struct wlr_box b = c->geom;
	int x0, y0, x1, y1, n = 0, on;

	if (locked)
		return "the screen is locked";
	if (sscanf(s, "move %d %d %n", &x0, &y0, &n) == 2 && n && !s[n]) {
		b.x = x0;
		b.y = y0;
		return wm_place(c, b);
	}
	n = 0;
	if (sscanf(s, "resize %d %d %d %d %n", &x0, &y0, &x1, &y1, &n) == 4 && n && !s[n]) {
		if (MAX(MAX(abs(x0 / 2), abs(y0 / 2)), MAX(abs(x1 / 2), abs(y1 / 2))) > 1 << 20)
			return "bad rectangle";
		b = (struct wlr_box){MIN(x0, x1), MIN(y0, y1), abs(x1 - x0), abs(y1 - y0)};
		return wm_place(c, b);
	}
	n = 0;
	if (sscanf(s, "full %d %n", &on, &n) == 1 && n && !s[n])
		setfullscreen(c, on != 0);
	else if (strcmp(s, "full") == 0)
		setfullscreen(c, !c->isfullscreen);
	else if (strcmp(s, "top") == 0)
		wlr_scene_node_raise_to_top(&c->scene->node);
	else if (strcmp(s, "bottom") == 0)
		wlr_scene_node_lower_to_bottom(&c->scene->node);
	else if (strcmp(s, "current") == 0) {
		if (wm_hidden(c))
			wm_unhide(c, w);
		focusclient(c, NULL, 1);
	} else if (strcmp(s, "focus") == 0) {
		if (!wm_hidden(c))
			focusclient(c, NULL, 0);
	} else if (strcmp(s, "unhide") == 0) {
		if (wm_hidden(c)) {
			wm_unhide(c, w);
			focusclient(c, NULL, 1);
		}
	} else if (strcmp(s, "show") == 0) {
		if (wm_hidden(c))
			wm_unhide(c, w);
	} else if (strcmp(s, "hide") == 0) {
		/* On no tag it is nowhere. dwl has no other way to hide one. */
		if (!c->mon || !c->tags)
			return NULL;
		w->tags = c->tags;
		c->tags = 0;
		if (VISIBLEON(c, c->mon)) {
			c->tags = w->tags;
			w->tags = 0;
			return "a sticky window can't be hidden";
		}
		focusclient(focustop(selmon), NULL, 1);
		arrange(c->mon);
		printstatus();
	} else if (strcmp(s, "delete") == 0)
		client_send_close(c);	/* it may ask to save, say */
	else
		return "bad wctl message";
	return NULL;
}

static void
wm_list(Wmclient *cl, uint32_t tag)
{
	struct wlr_scene_node *node;
	Wmbuf b = {0};
	char s[16];
	Client *c;
	size_t i;

	for (i = 0; i < LENGTH(layers); i++)
		wl_list_for_each(node, &layers[i]->children, link)
			wl_list_for_each(c, &clients, link)
				if (&c->scene->node == node) {
					snprintf(s, sizeof s, "%s%d", b.n ? " " : "", c->wmid);
					wm_append(&b, s, strlen(s));
				}
	wm_send(cl, tag, '=', b.p ? b.p : "", b.n);
	free(b.p);
}

static void
wm_outputs(Wmclient *cl, uint32_t tag)
{
	Monitor *m, *at = xytomon(cursor->x, cursor->y);
	Wmbuf b = {0};
	char s[256];

	wl_list_for_each(m, &mons, link) {
		if (!m->wlr_output->enabled || wlr_box_empty(&m->m))
			continue;
		snprintf(s, sizeof s, "%s %d %d %d %d %d\n", m->wlr_output->name, m->m.x, m->m.y,
			m->m.x + m->m.width, m->m.y + m->m.height, m == at);
		wm_append(&b, s, strlen(s));
	}
	wm_send(cl, tag, '=', b.p ? b.p : "", b.n);
	free(b.p);
}

/* Do request s, n long with a 0 after it. */
static void
wm_request(Wmclient *cl, uint32_t tag, char *s, size_t n)
{
	char verb[16];
	const char *e;
	struct wlr_box *g;
	Wmwin *w;
	Client *c;
	int id, at = 0;

	wm_check();	/* so that every window has its number */
	if (strcmp(s, "info") == 0) {
		c = wm_current();
		wm_answer(cl, tag, "%11d %11d %11d %11d %11d ", sgeom.x, sgeom.y,
			sgeom.x + sgeom.width, sgeom.y + sgeom.height, c ? c->wmid : 0);
	} else if (strcmp(s, "list") == 0)
		wm_list(cl, tag);
	else if (strcmp(s, "outputs") == 0)
		wm_outputs(cl, tag);
	else if (strcmp(s, "snarf") == 0)
		wm_getsnarf(cl, tag);
	else if (strncmp(s, "setsnarf ", 9) == 0) {
		if (locked)
			wm_error(cl, tag, "the screen is locked");
		else
			wm_setsnarf(cl, tag, s + 9, n - 9);
	} else if (strcmp(s, "quit") == 0) {
		if (locked)	/* it would open what is behind */
			wm_error(cl, tag, "the screen is locked");
		else {
			wm_answer(cl, tag, "%s", "");
			quit(NULL);
		}
	} else if (sscanf(s, "%15s %d%n", verb, &id, &at) < 2 || !at)
		wm_error(cl, tag, "bad request");
	else if (!(w = wm_win(id)))
		wm_error(cl, tag, "no such window");
	else {
		c = w->c;
		s += at;
		if (*s == ' ')
			s++;
		if (strcmp(verb, "wread") == 0) {
			g = &c->geom;
			wm_answer(cl, tag, "%11d %11d %11d %11d %s %s ", g->x, g->y, g->x + g->width, g->y + g->height,
				c == wm_current() ? "current" : "notcurrent", wm_hidden(c) ? "hidden" : "visible");
		} else if (strcmp(verb, "label") == 0)
			wm_answer(cl, tag, "%s", w->label);
		else if (strcmp(verb, "setlabel") == 0) {
			/* until the program says another */
			free(w->title);
			w->title = wm_line(client_get_title(c));
			free(w->label);
			w->label = wm_line(s);
			wm_event("label %d %s", w->id, w->label);
			wm_answer(cl, tag, "%s", "");
		} else if (strcmp(verb, "wctl") == 0) {
			e = wm_wctl(c, w, s);
			wm_check();	/* its events come before the answer */
			if (e)
				wm_error(cl, tag, e);
			else
				wm_answer(cl, tag, "%s", "");
		} else
			wm_error(cl, tag, "bad request");
	}
}

static int
wm_clientready(int fd, uint32_t mask, void *data)
{
	Wmclient *cl = data;
	char buf[16384], *s;
	uint32_t len, tag;
	unsigned char *h;
	size_t off;
	ssize_t n;
	int i;

	if (mask & WL_EVENT_WRITABLE)
		wm_flush(cl);
	if (!cl->dead && mask & (WL_EVENT_READABLE | WL_EVENT_HANGUP | WL_EVENT_ERROR)) {
		n = recv(fd, buf, sizeof buf, MSG_DONTWAIT);
		if (n == 0 || (n < 0 && errno != EAGAIN && errno != EINTR) || (n > 0 && wm_append(&cl->in, buf, n) < 0))
			wm_hangup(cl);
		for (off = 0; !cl->dead && cl->in.n - off >= 8; off += 8 + len) {
			h = (unsigned char *)cl->in.p + off;
			for (len = tag = i = 0; i < 4; i++) {
				len |= (uint32_t)h[i] << 8 * i;
				tag |= (uint32_t)h[4 + i] << 8 * i;
			}
			if (len > Wmmax || tag == 0) {
				wm_hangup(cl);
				break;
			}
			if (cl->in.n - off - 8 < len)
				break;
			if (!(s = malloc(len + 1))) {
				wm_hangup(cl);
				break;
			}
			memcpy(s, h + 8, len);
			s[len] = 0;
			wm_request(cl, tag, s, len);
			free(s);
		}
		if (!cl->dead && off)
			wm_consume(&cl->in, off);
	}
	wm_changed();	/* for wm_reap: cl may be in use further up */
	return 0;
}

static int
wm_accept(int fd, uint32_t mask, void *data)
{
	Wmclient *cl;
	int s;

	(void)mask;
	(void)data;
	if ((s = accept(fd, NULL, NULL)) < 0)
		return 0;
	fcntl(s, F_SETFD, FD_CLOEXEC);
	if (!(cl = calloc(1, sizeof *cl))) {
		close(s);
		return 0;
	}
	cl->fd = s;
	if (!(cl->src = wl_event_loop_add_fd(event_loop, s, WL_EVENT_READABLE, wm_clientready, cl))) {
		close(s);
		free(cl);
		return 0;
	}
	wm_check();	/* what was before it isn't news to it */
	wl_list_insert(&wmk.clients, &cl->link);
	return 0;
}

/* WAYLAND_DISPLAY is set. Without the socket dwl goes on as ever. */
static void
wm_start(void)
{
	struct sockaddr_un a = {.sun_family = AF_UNIX};
	mode_t old;
	int n, r;

	wl_list_init(&wmk.clients);
	wl_list_init(&wmk.wins);
	wl_list_init(&wmk.outs);
	wl_list_init(&wmk.reads);
	wl_list_init(&wmk.writes);
	n = snprintf(wmk.path, sizeof wmk.path, "%s/%s.wm", getenv("XDG_RUNTIME_DIR"), getenv("WAYLAND_DISPLAY"));
	if (n < 0 || (size_t)n >= sizeof wmk.path || (wmk.fd = socket(AF_UNIX, SOCK_STREAM, 0)) < 0) {
		fprintf(stderr, "wmsock: no socket\n");
		return;
	}
	fcntl(wmk.fd, F_SETFD, FD_CLOEXEC);
	fcntl(wmk.fd, F_SETFL, O_NONBLOCK);
	memcpy(a.sun_path, wmk.path, n + 1);
	unlink(wmk.path);	/* the display's name is ours, so this is a dead one's */
	old = umask(0177);
	r = bind(wmk.fd, (struct sockaddr *)&a, sizeof a);
	umask(old);
	if (r < 0 || listen(wmk.fd, 8) < 0) {
		fprintf(stderr, "wmsock: %s: %s\n", wmk.path, strerror(errno));
		close(wmk.fd);
		return;
	}
	wmk.src = wl_event_loop_add_fd(event_loop, wmk.fd, WL_EVENT_READABLE, wm_accept, NULL);
	wmk.timer = wl_event_loop_add_timer(event_loop, wm_later, NULL);
	wmk.on = 1;
}

/* Before dwl frees its own. */
static void
wm_stop(void)
{
	Wmclient *cl;
	Wmwin *w, *wtmp;
	Wmout *o, *otmp;
	Wmread *r, *rtmp;
	Wmwrite *p, *ptmp;

	if (!wmk.on)
		return;
	wmk.on = 0;
	if (wmk.idle)
		wl_event_source_remove(wmk.idle);
	wmk.idle = NULL;
	wl_event_source_remove(wmk.src);
	wl_event_source_remove(wmk.timer);
	close(wmk.fd);
	unlink(wmk.path);
	wl_list_for_each(cl, &wmk.clients, link)
		wm_hangup(cl);
	wm_reap();
	wl_list_for_each_safe(r, rtmp, &wmk.reads, link)
		wm_readdone(r, NULL);
	wl_list_for_each_safe(p, ptmp, &wmk.writes, link)
		wm_writedone(p);
	wl_list_for_each_safe(w, wtmp, &wmk.wins, link)
		wm_freewin(w);
	wl_list_for_each_safe(o, otmp, &wmk.outs, link) {
		wl_list_remove(&o->link);
		free(o);
	}
}
