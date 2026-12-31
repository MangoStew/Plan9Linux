/* p9win.h says what this is. MIT licence. */
#ifndef _GNU_SOURCE
#define _GNU_SOURCE
#endif
#include <errno.h>
#include <fcntl.h>
#include <poll.h>
#include <pthread.h>
#include <sys/epoll.h>
#include <signal.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mman.h>
#include <sys/socket.h>
#include <time.h>
#include <unistd.h>
#include "p9win.h"

/*
 * There are two ways to p9wm. The short one is a pair of sockets that it is given
 * once, at shm or clone ("sock"; p9wm's files.go has the messages): by one come
 * events, by the other go pictures. Then nothing here is a thread, or a 9P message,
 * but for what is rare. Pictures have a socket of their own so that who waits for
 * one takes no event away, and may be another thread.
 *
 * The long one is the files alone, for a p9wm on another machine or an older one.
 * The kernel's 9P client (v9fs) shapes that:
 * - poll says a 9P file is always ready, so each blocking file (mouse, kbd,
 *   event) has a thread that reads it and writes P9events into a pipe,
 *   whole ones: they are smaller than PIPE_BUF.
 * - Such a read can't be interrupted. The threads of the window we were
 *   started in last until the program ends, and p9win_open(0) gives the
 *   same window again.
 * - A write waits for a blocked read of the same open file. Files that are
 *   read and written are opened twice.
 * - After writes, a read of more than there is may block for the rest: read
 *   a record's exact size.
 */
enum { Shmrec = 36, Mouserec = 49, Nkeys = 32 };

/* What kbd said so far. */
typedef struct Kbd Kbd;
struct Kbd {
	uint32_t old[Nkeys];	/* keys down */
	int nold, mods, fresh;
};

struct P9win {
	char dir[256];		/* where its files are, by dfd if that can be */
	int dfd;		/* the directory, open: its path is walked once */
	const char *ctl;	/* its control file's name */
	int id;
	int clone;		/* open while the window should exist; -1: ours */
	int shm;
	int memfd;
	uint32_t *pix;
	int w, h, stride;
	int remote;		/* p9wm can't see our memory: write images, */
	int plain;		/* not compressed: it is an old one, */
	int qoi, noqoi;		/* as it took one; it refused so many, and none was taken */
	int full, before[4];
	int focused, tellfocus;
	/* by files: */
	int ev;			/* the pipe's end we read */
	int cursor;		/* open: closing it brings the arrow back */
	/* by sockets, if sock >= 0: */
	int sock;		/* events, */
	int pics;		/* and pictures */
	int poll;		/* an epoll of sock and, if paced, pics */
	int gone;
	int nw, nh;		/* the size as p9wm said last, */
	int toldw, toldh;	/* and as the program knows it; 0: it doesn't */
	Kbd kbd;
	P9event q[2*Nkeys];	/* read, not yet given */
	int nq, qi;
	int paced;		/* P9frame says when a picture is there */
	int waiting;		/* the last show's hasn't been given yet */
	uint32_t sent;		/* how many messages went by pics, */
	uint32_t show;		/* which was the last show, */
	uint32_t shown, done, bad;	/* and which p9wm named last */
	uint32_t badtold;	/* the program knows of that one */
};

typedef struct Reader Reader;
struct Reader {
	int fd, out, id;
	char dir[256];
	int dfd;
	const char *ctl;
};

static P9win *own;

static const char*
wmdir(void)
{
	const char *d;

	d = getenv("WM");
	return d && *d ? d : "/wm";
}

static int
openin(const char *dir, const char *name, int mode)
{
	char path[512];

	snprintf(path, sizeof path, "%s/%s", dir, name);
	return open(path, mode|O_CLOEXEC);
}

/* Each part of a path is a message or two to p9wm at every opening, so name
 * the directory dir by a descriptor from now on. -1: it stays as it is. */
static int
shorten(char *dir, size_t n)
{
	char s[64];
	int fd;

	if((fd = open(dir, O_PATH|O_DIRECTORY|O_CLOEXEC)) < 0)
		return -1;
	snprintf(s, sizeof s, "/proc/self/fd/%d", fd);
	if(access(s, F_OK) < 0){
		close(fd);
		return -1;
	}
	snprintf(dir, n, "%s", s);
	return fd;
}

static int
writeall(int fd, const void *p, size_t n)
{
	const char *s;
	ssize_t k;

	for(s = p; n > 0; s += k, n -= k){
		k = write(fd, s, n);
		if(k < 0 && errno == EINTR)
			k = 0;
		else if(k <= 0)
			return -1;
	}
	return 0;
}

static int
put(const char *dir, const char *name, const void *p, size_t n)
{
	int fd, r;

	if((fd = openin(dir, name, O_WRONLY)) < 0)
		return -1;
	r = writeall(fd, p, n);
	if(close(fd) < 0)	/* some files act when they are closed */
		r = -1;
	return r;
}

/* All of a file, with a 0 after it. */
static char*
get(const char *dir, const char *name)
{
	char *b, *nb;
	size_t n, max;
	ssize_t k;
	int fd;

	if((fd = openin(dir, name, O_RDONLY)) < 0)
		return NULL;
	n = 0;
	max = 4096;
	b = malloc(max);
	while(b){
		k = read(fd, b+n, max-n-1);
		if(k < 0 && errno == EINTR)
			continue;
		if(k <= 0)
			break;
		n += k;
		if(strcmp(name, "wctl") == 0)
			break;	/* the next read waits for a change */
		if(max-n < 2048){
			if((nb = realloc(b, max *= 2)) == NULL)
				free(b);
			b = nb;
		}
	}
	close(fd);
	if(b)
		b[n] = 0;
	return b;
}

static int
ctl(P9win *w, const char *msg)
{
	return put(w->dir, w->ctl, msg, strlen(msg));
}

int
p9win_utf8(uint32_t r, char *b)
{
	int n;

	n = 0;
	if(r < 0x80)
		b[n++] = r;
	else if(r < 0x800){
		b[n++] = 0xC0 | r>>6;
		b[n++] = 0x80 | (r&0x3F);
	}else if(r < 0x10000){
		b[n++] = 0xE0 | r>>12;
		b[n++] = 0x80 | (r>>6&0x3F);
		b[n++] = 0x80 | (r&0x3F);
	}else{
		b[n++] = 0xF0 | (r>>18&7);
		b[n++] = 0x80 | (r>>12&0x3F);
		b[n++] = 0x80 | (r>>6&0x3F);
		b[n++] = 0x80 | (r&0x3F);
	}
	b[n] = 0;
	return n;
}

/* The rune at *s, which moves on; 0 at the end. p9wm sends good UTF-8. */
static uint32_t
rune(const char **s)
{
	const unsigned char *p;
	uint32_t r;
	int n;

	p = (const unsigned char*)*s;
	r = *p;
	if(r == 0)
		return 0;
	n = r < 0x80 ? 0 : r < 0xE0 ? 1 : r < 0xF0 ? 2 : 3;
	if(n)
		r &= 0x3F >> n;
	for(p++; n > 0 && (*p & 0xC0) == 0x80; n--)
		r = r<<6 | (*p++ & 0x3F);
	*s = (const char*)p;
	return r;
}

/* ---- the threads ---- */

static ssize_t
readsome(int fd, char *b, size_t n)
{
	ssize_t k;

	do
		k = read(fd, b, n);
	while(k < 0 && errno == EINTR);
	if(k >= 0)
		b[k] = 0;
	return k;
}

static int
give(Reader *r, P9event *e)
{
	ssize_t k;

	do
		k = write(r->out, e, sizeof *e);
	while(k < 0 && errno == EINTR);
	return k == sizeof *e ? 0 : -1;
}

static void*
done(Reader *r)
{
	if(r->fd >= 0)
		close(r->fd);
	if(r->dfd >= 0)
		close(r->dfd);
	close(r->out);
	free(r);
	return NULL;
}

static void*
mousethread(void *a)
{
	Reader *r;
	P9event e;
	char b[Mouserec+1];
	int x, y, bt;
	unsigned ms;

	r = a;
	r->fd = openin(r->dir, "mouse", O_RDONLY);
	while(r->fd >= 0 && readsome(r->fd, b, Mouserec) == Mouserec){
		if(sscanf(b+1, "%d %d %d %u", &x, &y, &bt, &ms) != 4)
			continue;
		if(b[0] == 'r'){
			memset(&e, 0, sizeof e);
			e.type = P9resize;
			if(give(r, &e) < 0)
				return done(r);
		}
		memset(&e, 0, sizeof e);
		e.type = P9mouse;
		e.x = x;
		e.y = y;
		e.buttons = bt;
		e.msec = ms;
		if(give(r, &e) < 0)
			return done(r);
	}
	memset(&e, 0, sizeof e);
	e.type = P9gone;
	give(r, &e);
	return done(r);
}

static int
modof(uint32_t r)
{
	switch(r){
	case P9Kshift:	return P9shift;
	case P9Kctl:	return P9ctrl;
	case P9Kalt:	return P9alt;
	case P9Kaltgr:	return P9altgr;
	case P9Ksuper:	return P9super;
	}
	return 0;
}

static int
has(const uint32_t *k, int n, uint32_t r)
{
	while(n > 0)
		if(k[--n] == r)
			return 1;
	return 0;
}

/* The events of one of kbd's messages, at most 2*Nkeys. */
static int
kbdmsg(Kbd *k, const char *m, P9event *e)
{
	const char *s;
	uint32_t now[Nkeys], c;
	int i, n, ne;

	s = m+1;
	ne = 0;
	if(*m == 'c'){
		memset(e, 0, sizeof *e);
		e->type = P9text;
		e->rune = rune(&s);
		e->mods = k->mods;
		e->repeat = k->nold > 0 && !k->fresh;
		k->fresh = 0;
		return e->rune != 0;
	}
	if(*m != 'k' && *m != 'K')
		return 0;
	k->mods = n = 0;
	while(n < Nkeys && (c = rune(&s)) != 0){
		now[n++] = c;
		k->mods |= modof(c);
	}
	for(i = 0; i < k->nold + n; i++){
		c = i < k->nold ? k->old[i] : now[i-k->nold];
		if(i < k->nold ? has(now, n, c) : has(k->old, k->nold, c))
			continue;
		memset(&e[ne], 0, sizeof e[ne]);
		e[ne].type = P9key;
		e[ne].mods = k->mods;
		e[ne].rune = c;
		e[ne++].down = i >= k->nold;
		if(i >= k->nold)
			k->fresh = 1;
	}
	memcpy(k->old, now, n*sizeof now[0]);
	k->nold = n;
	return ne;
}

static void*
kbdthread(void *a)
{
	Reader *r;
	Kbd kbd;
	P9event e[2*Nkeys];
	char b[1024], *m;
	int i, n;
	ssize_t k;

	r = a;
	memset(&kbd, 0, sizeof kbd);
	while((k = readsome(r->fd, b, sizeof b - 1)) > 0)
		for(m = b; m < b+k; m += strlen(m)+1){
			n = kbdmsg(&kbd, m, e);
			for(i = 0; i < n; i++)
				if(give(r, &e[i]) < 0)
					return done(r);
		}
	return done(r);
}

/* The monitor, of n, that has r's middle; as p9wm sees it, else the first. */
static int
monof(int (*o)[4], int n, const int *r)
{
	int i, x, y;

	x = (r[0]+r[2])/2;
	y = (r[1]+r[3])/2;
	for(i = n-1; i > 0; i--)
		if(x >= o[i][0] && x < o[i][2] && y >= o[i][1] && y < o[i][3])
			break;
	return i > 0 ? i : 0;
}

/* /wm/event says whose the keyboard is, and when a window or a monitor changes. */
/* scale has a line for each monitor in outputs, in the same order. */
static double
scaleof(int i)
{
	double k;
	char *s, *l;

	if((s = get(wmdir(), "scale")) == NULL)
		return 1;
	for(l = s; l && i > 0; i--)
		if((l = strchr(l, '\n')) != NULL)
			l++;
	if(l == NULL || sscanf(l, "%*s %lf", &k) != 1 || !(k >= 0.5 && k <= 4))
		k = 1;
	free(s);
	return k;
}

static void*
eventthread(void *a)
{
	Reader *r;
	P9event e;
	char b[8192], *l, *nl;
	int n, id, was, o[8][4], no, g[4], at[4], placed, mon, m;
	ssize_t k;
	struct pollfd p;

	r = a;
	n = 0;
	was = mon = -1;
	placed = 0;
	r->fd = openin(wmdir(), "event", O_RDONLY);
	if((l = get(r->dir, r->ctl)) != NULL){	/* after the opening: no change is lost */
		memset(&e, 0, sizeof e);
		e.type = P9focus;
		e.down = was = strstr(l, "notcurrent") == NULL;
		placed = sscanf(l, "%d %d %d %d", &at[0], &at[1], &at[2], &at[3]) == 4;
		free(l);
		if(give(r, &e) < 0)
			return done(r);
		no = p9win_outputs(o, 8);
		mon = placed ? monof(o, no, at) : 0;
		memset(&e, 0, sizeof e);
		e.type = P9scale;
		e.scale = scaleof(mon);
		if(give(r, &e) < 0)
			return done(r);
	}else
		no = p9win_outputs(o, 8);
	if(r->fd < 0)
		return done(r);
	while((k = readsome(r->fd, b+n, sizeof b - n - 1)) > 0){
		/* this file goes on without the window: is anyone reading us? */
		p.fd = r->out;
		p.events = 0;
		if(poll(&p, 1, 0) > 0)
			return done(r);
		n += k;
		for(l = b; (nl = strchr(l, '\n')) != NULL; l = nl+1){
			*nl = 0;
			memset(&e, 0, sizeof e);
			if(strncmp(l, "output ", 7) == 0){
				no = p9win_outputs(o, 8);
				mon = placed ? monof(o, no, at) : 0;
				e.type = P9scale;
				e.scale = scaleof(mon);
			}else if(sscanf(l, "geom %d %d %d %d %d", &id, &g[0], &g[1], &g[2], &g[3]) == 5){
				if(id != r->id)
					continue;
				memcpy(at, g, sizeof at);
				placed = 1;
				if((m = monof(o, no, g)) == mon)
					continue;
				mon = m;
				e.type = P9scale;
				e.scale = scaleof(mon);
			}else{
				if(sscanf(l, "focus %d", &id) != 1 || (id == r->id) == was)
					continue;
				was = id == r->id;
				e.type = P9focus;
				e.down = was;
			}
			if(give(r, &e) < 0)
				return done(r);
		}
		n = strlen(l);
		memmove(b, l, n+1);
		if(n == sizeof b - 1)
			n = 0;		/* a line too long for us */
	}
	return done(r);
}

/* fd -1: f opens its file, while the program goes on. */
static int
reader(void *(*f)(void*), int fd, int out, P9win *w)
{
	Reader *r;
	pthread_t t;
	sigset_t all, was;
	int bad;

	r = malloc(sizeof *r);
	if(r == NULL || (r->out = fcntl(out, F_DUPFD_CLOEXEC, 0)) < 0){
		free(r);
		if(fd >= 0)
			close(fd);
		return -1;
	}
	r->fd = fd;
	r->id = w->id;
	r->ctl = w->ctl;
	memcpy(r->dir, w->dir, sizeof r->dir);
	r->dfd = -1;
	if(w->dfd >= 0 && (r->dfd = fcntl(w->dfd, F_DUPFD_CLOEXEC, 0)) >= 0)	/* w may go first */
		snprintf(r->dir, sizeof r->dir, "/proc/self/fd/%d", r->dfd);
	sigfillset(&all);	/* signals are the program's */
	pthread_sigmask(SIG_SETMASK, &all, &was);
	bad = pthread_create(&t, NULL, f, r);
	pthread_sigmask(SIG_SETMASK, &was, NULL);
	if(bad){
		done(r);
		errno = bad;
		return -1;
	}
	pthread_detach(t);
	return 0;
}

/* ---- windows ---- */

int
p9win_new(void)
{
	char path[512];

	snprintf(path, sizeof path, "%s/clone", wmdir());
	return access(path, F_OK) == 0;
}

int
p9win_here(void)
{
	static const char *const files[] = { "window", "mouse", "kbd", "wctl", "winid" };
	char path[512];
	unsigned i;

	for(i = 0; i < sizeof files/sizeof files[0]; i++){
		snprintf(path, sizeof path, "%s/%s", wmdir(), files[i]);
		if(access(path, F_OK) < 0)
			return 0;
	}
	return 1;
}

static int
openshm(P9win *w)
{
	char b[Shmrec+1];

	if((w->shm = openin(w->dir, "shm", O_RDWR)) < 0)	/* another machine's window has none */
		return errno == ENOENT ? 0 : -1;
	/* the first read returns at once; those after p9win_show wait */
	if(readsome(w->shm, b, Shmrec) <= 0)
		return -1;
	if(sscanf(b, "%d %d", &w->nw, &w->nh) != 2)
		w->nw = 0;
	return 0;
}

static int
watch(P9win *w, int op, int fd)
{
	struct epoll_event e;

	memset(&e, 0, sizeof e);
	e.events = EPOLLIN;
	return epoll_ctl(w->poll, op, fd, &e);
}

static void
unsock(P9win *w)
{
	if(w->poll >= 0)
		close(w->poll);
	if(w->sock >= 0)
		close(w->sock);
	if(w->pics >= 0)
		close(w->pics);
	w->poll = w->sock = w->pics = -1;
}

/* Give p9wm sockets by fd, shm or clone. */
static int
mksock(P9win *w, int fd)
{
	char b[64];
	int s[2], t[2], ok;

	if(fd < 0 || getenv("P9NOSOCK") != NULL || getenv("P9NOSHM") != NULL)
		return -1;
	if(socketpair(AF_UNIX, SOCK_SEQPACKET|SOCK_CLOEXEC, 0, s) < 0)
		return -1;
	if(socketpair(AF_UNIX, SOCK_SEQPACKET|SOCK_CLOEXEC, 0, t) < 0){
		close(s[0]);
		close(s[1]);
		return -1;
	}
	w->sock = s[0];
	w->pics = t[0];
	w->poll = epoll_create1(EPOLL_CLOEXEC);
	ok = w->poll >= 0 && watch(w, EPOLL_CTL_ADD, w->sock) == 0
		&& writeall(fd, b, snprintf(b, sizeof b, "sock %d %d %d", (int)getpid(), s[1], t[1])) == 0;
	close(s[1]);	/* p9wm has its own */
	close(t[1]);
	if(!ok)
		unsock(w);
	return ok ? 0 : -1;
}

/* Send p9wm a message, with nfd descriptors. */
static int
tell(int sock, const char *b, size_t n, const int *fd, int nfd)
{
	union { struct cmsghdr h; char b[CMSG_SPACE(4*sizeof(int))]; } ctl;
	struct msghdr m;
	struct iovec v;
	ssize_t k;

	if(sock < 0){
		errno = EINVAL;
		return -1;
	}
	v.iov_base = (void*)b;
	v.iov_len = n;
	memset(&m, 0, sizeof m);
	m.msg_iov = &v;
	m.msg_iovlen = 1;
	if(nfd > 0){
		memset(&ctl, 0, sizeof ctl);
		m.msg_control = &ctl;
		m.msg_controllen = CMSG_SPACE(nfd*sizeof(int));
		ctl.h.cmsg_level = SOL_SOCKET;
		ctl.h.cmsg_type = SCM_RIGHTS;
		ctl.h.cmsg_len = CMSG_LEN(nfd*sizeof(int));
		memcpy(CMSG_DATA(&ctl.h), fd, nfd*sizeof(int));
	}
	do
		k = sendmsg(sock, &m, MSG_NOSIGNAL);
	while(k < 0 && errno == EINTR);
	return k == (ssize_t)n ? 0 : -1;
}

/* A message about pictures; it becomes number w->sent. */
static int
picture(P9win *w, const char *b, size_t n, const int *fd, int nfd)
{
	if(tell(w->pics, b, n, fd, nfd) < 0)
		return -1;
	w->sent++;
	return 0;
}

/* a is b, or came after it. */
static int
since(uint32_t a, uint32_t b)
{
	return (int32_t)(a-b) >= 0;
}

/* Read one of p9wm's answers, waiting ms for it (-1: as long as it takes).
 * 1: did; 0: there is none; -1: nor will there be. */
static int
answer(P9win *w, int ms)
{
	struct pollfd p;
	char m[64];
	uint32_t n;
	ssize_t k;

	for(;;){
		k = recv(w->pics, m, sizeof m - 1, MSG_DONTWAIT);
		if(k > 0)
			break;
		if(k == 0 || (errno != EAGAIN && errno != EINTR)){
			errno = EPIPE;
			return -1;
		}
		if(errno == EINTR)
			continue;
		if(ms == 0)
			return 0;
		p.fd = w->pics;
		p.events = POLLIN;
		if(poll(&p, 1, ms) == 0)
			return 0;
	}
	m[k] = 0;
	n = strtoul(m+1, NULL, 10);
	switch(m[0]){
	case 'r':
		w->done = n;
		break;
	case 's':
		w->shown = n;
		break;
	case 'e':
		w->bad = n;
		break;
	}
	return 1;
}

/* Wait until p9wm has done our last message. */
static int
await(P9win *w)
{
	/* no more is read than that: a P9frame may be next, and is polled for */
	while(!since(w->done, w->sent) && w->bad != w->sent)
		if(answer(w, -1) < 0)
			return -1;
	w->badtold = w->bad;
	if(w->bad == w->sent){
		errno = EIO;
		return -1;
	}
	return 0;
}

/* Send a show; it is the one that p9win_vsync or a P9frame is about. */
static int
sendshow(P9win *w, const char *b, size_t n)
{
	if(!w->paced)
		while(answer(w, 0) > 0)		/* nobody else reads them */
			;
	if(picture(w, b, n, NULL, 0) < 0)
		return -1;
	w->show = w->sent;
	w->waiting = 1;
	return 0;
}

static void
put1(P9win *w, int type)
{
	memset(&w->q[w->nq], 0, sizeof w->q[0]);
	w->q[w->nq++].type = type;
}

/* Read p9wm's next message that says something into q, which is empty. */
static void
readsock(P9win *w)
{
	char m[256];
	P9event *e;
	ssize_t n;

	w->nq = w->qi = 0;
	while(w->nq == 0 && !w->gone){
		n = recv(w->sock, m, sizeof m - 1, MSG_DONTWAIT);
		if(n < 0 && errno == EINTR)
			continue;
		if(n < 0 && errno == EAGAIN)
			break;
		if(n <= 0){	/* they stay open: another thread may be at pics */
			w->gone = 1;
			watch(w, EPOLL_CTL_DEL, w->sock);
			if(w->paced)
				watch(w, EPOLL_CTL_DEL, w->pics);
			w->paced = 0;
			put1(w, P9gone);
			return;
		}
		m[n] = 0;
		e = w->q;
		switch(m[0]){
		case 'm':
			put1(w, P9mouse);
			if(sscanf(m+1, "%d %d %d %u", &e->x, &e->y, &e->buttons, &e->msec) != 4)
				w->nq = 0;
			break;
		case 'z':
			if(sscanf(m+1, "%d %d", &w->nw, &w->nh) == 2
			&& w->toldw > 0 && (w->nw != w->toldw || w->nh != w->toldh))
				put1(w, P9resize);
			break;
		case 'f':
			put1(w, P9focus);
			e->down = w->focused = m[1] == '1';
			break;
		case 'd':
			put1(w, P9scale);
			e->scale = strtod(m+1, NULL);
			break;
		default:
			w->nq = kbdmsg(&w->kbd, m, w->q);
		}
	}
	while(w->nq == 0 && w->paced){
		if(w->bad != w->badtold){
			w->badtold = w->bad;
			w->waiting = 0;
			put1(w, P9lost);
		}else if(w->waiting && since(w->shown, w->show)){
			w->waiting = 0;
			put1(w, P9frame);
		}else if(answer(w, 0) <= 0)
			break;
	}
}

static P9win*
winopen(int another, void (*sized)(void*, int, int), void *arg)
{
	P9win *w;
	P9event e;
	char *s, b[40];
	int p[2], kbd, err, x, y;

	if(!another && own){
		own->tellfocus = 0;
		while(p9win_event(own, &e))
			;
		if(own->shm < 0 && openshm(own) < 0)
			return NULL;
		own->tellfocus = 1;
		return own;
	}
	if((w = calloc(1, sizeof *w)) == NULL)
		return NULL;
	w->clone = w->shm = w->memfd = w->ev = w->dfd = w->cursor = -1;
	w->poll = w->sock = w->pics = -1;
	p[0] = p[1] = -1;
	x = y = 0;
	if(another){
		/* for writing too: then it says the size, if p9wm isn't an older one */
		if((w->clone = openin(wmdir(), "clone", O_RDWR)) < 0)
			w->clone = openin(wmdir(), "clone", O_RDONLY);
		if(w->clone < 0 || readsome(w->clone, b, 36) <= 0)
			goto bad;
		sscanf(b, "%d %d %d", &w->id, &x, &y);
		if(sized && x > 0 && y > 0){
			sized(arg, x, y);
			w->toldw = x;
			w->toldh = y;
		}
		snprintf(w->dir, sizeof w->dir, "%s/win/%d", wmdir(), w->id);
		w->ctl = "ctl";
		if(mksock(w, w->clone) == 0)
			return w;
	}else{
		snprintf(w->dir, sizeof w->dir, "%s", wmdir());
		w->ctl = "wctl";
		if((w->shm = openin(w->dir, "shm", O_RDWR)) >= 0){
			if(mksock(w, w->shm) == 0)
				return own = w;
			close(w->shm);
			w->shm = -1;
		}
		if((s = get(w->dir, "winid")) == NULL)
			goto bad;
		w->id = atoi(s);
		free(s);
	}
	w->dfd = shorten(w->dir, sizeof w->dir);
	/* one program at a time has kbd */
	if((kbd = openin(w->dir, "kbd", O_RDONLY)) < 0)
		goto bad;
	if(pipe2(p, O_CLOEXEC) < 0){
		close(kbd);
		goto bad;
	}
	w->ev = p[0];
	fcntl(p[0], F_SETFL, O_NONBLOCK);
	/* from here on the window's files are ours, and cover a terminal */
	if(reader(kbdthread, kbd, p[1], w) < 0 || openshm(w) < 0)
		goto bad;
	/* last, as they can wait: p9wm keeps a change of size for mouse */
	if(reader(mousethread, -1, p[1], w) < 0 || reader(eventthread, -1, p[1], w) < 0)
		goto bad;
	if(w->toldw > 0){		/* it won't ask */
		if(w->nw > 0 && (w->nw != w->toldw || w->nh != w->toldh)){
			memset(&e, 0, sizeof e);
			e.type = P9resize;
			if(write(p[1], &e, sizeof e) < 0)
				goto bad;
		}
		w->nw = 0;
	}
	close(p[1]);
	if(!another)
		own = w;
	return w;
bad:
	err = errno;
	if(p[1] >= 0)
		close(p[1]);
	if(w->ev >= 0)
		close(w->ev);
	if(w->shm >= 0)
		close(w->shm);
	if(w->clone >= 0)
		close(w->clone);
	if(w->dfd >= 0)
		close(w->dfd);
	free(w);
	errno = err;
	return NULL;
}

P9win*
p9win_open(int another)
{
	return winopen(another, NULL, NULL);
}

P9win*
p9win_opensized(void (*sized)(void*, int, int), void *arg)
{
	return winopen(1, sized, arg);
}

static void
freepix(P9win *w)
{
	if(w->pix == NULL)
		return;
	munmap(w->pix, (size_t)w->stride*w->h);
	close(w->memfd);
	w->pix = NULL;
	w->memfd = -1;
}

/* Not to be paced any more. */
static void
unpace(P9win *w)
{
	if(w->paced)
		watch(w, EPOLL_CTL_DEL, w->pics);
	w->paced = w->waiting = 0;
}

void
p9win_close(P9win *w)
{
	if(w == NULL)
		return;
	if(w->full)
		p9win_full(w, 0);
	freepix(w);
	if(w == own){		/* we keep it, and what is under it stays covered */
		p9win_arrow(w);
		if(w->sock >= 0){
			unpace(w);
			p9win_awake(w, 0);
			picture(w, "drop", 4, NULL, 0);
		}else if(w->shm >= 0){
			close(w->shm);
			w->shm = -1;
		}
		return;
	}
	if(w->shm >= 0)
		close(w->shm);
	if(w->cursor >= 0)
		close(w->cursor);
	if(w->ev >= 0)
		close(w->ev);
	if(w->dfd >= 0)
		close(w->dfd);
	close(w->clone);	/* the window goes, and its mouse and kbd hang up; see eventthread */
	unsock(w);		/* after it: p9wm needn't draw what is left */
	free(w);
}

int
p9win_fd(P9win *w)
{
	return w->sock >= 0 ? w->poll : w->ev;
}

int
p9win_event(P9win *w, P9event *e)
{
	ssize_t n;

	if(w->tellfocus){	/* opened once more: the event was read before */
		w->tellfocus = 0;
		memset(e, 0, sizeof *e);
		e->type = P9focus;
		e->down = w->focused;
		return 1;
	}
	if(w->sock >= 0){
		if(w->qi == w->nq)
			readsock(w);
		if(w->qi == w->nq)
			return 0;
		*e = w->q[w->qi++];
		return 1;
	}
	do
		n = read(w->ev, e, sizeof *e);
	while(n < 0 && errno == EINTR);
	if(n != sizeof *e)
		return 0;
	if(e->type == P9focus)
		w->focused = e->down;
	return 1;
}

/* The size by the files: as it is now, whatever events are still to come. */
static int
sizenow(P9win *w, int *wid, int *hgt)
{
	char b[61];
	int fd, r[4];
	ssize_t n;

	if(w->shm < 0 && w->sock < 0){	/* the header of its picture says it too */
		if((fd = openin(w->dir, "window", O_RDONLY)) < 0)
			return -1;
		n = readsome(fd, b, 60);
		close(fd);
		if(n != 60 || sscanf(b, "%*s %d %d %d %d", &r[0], &r[1], &r[2], &r[3]) != 4
		|| r[2] <= r[0] || r[3] <= r[1]){
			errno = EIO;
			return -1;
		}
		*wid = r[2]-r[0];
		*hgt = r[3]-r[1];
		return 0;
	}
	if((fd = openin(w->dir, "shm", O_RDWR)) < 0)
		return -1;
	n = readsome(fd, b, Shmrec);
	close(fd);
	if(n <= 0 || sscanf(b, "%d %d", wid, hgt) != 2 || *wid <= 0 || *hgt <= 0){
		errno = EIO;
		return -1;
	}
	return 0;
}

int
p9win_size(P9win *w, int *wid, int *hgt)
{
	if(w->sock >= 0 && w->nw == 0 && w->qi == w->nq)
		readsock(w);	/* it is the first message, and here since the opening */
	if(w->nw > 0 && w->nh > 0){	/* a change since then is a P9resize, and another call */
		*wid = w->toldw = w->nw;
		*hgt = w->toldh = w->nh;
		if(w->sock < 0)
			w->nw = 0;
		return 0;
	}
	return sizenow(w, wid, hgt);
}

static int
rect(P9win *w, int r[4])
{
	char *s;
	int n;

	if((s = get(w->dir, w->ctl)) == NULL)
		return -1;
	n = sscanf(s, "%d %d %d %d", &r[0], &r[1], &r[2], &r[3]);
	free(s);
	return n == 4 ? 0 : -1;
}

static int
resize(P9win *w, int x0, int y0, int x1, int y1)
{
	char b[128];

	snprintf(b, sizeof b, "resize %d %d %d %d", x0, y0, x1, y1);
	return ctl(w, b);
}

void
p9win_ask(P9win *w, int wid, int hgt)
{
	int r[4], cw, ch;

	if(w->full || wid <= 0 || hgt <= 0 || rect(w, r) < 0 || sizenow(w, &cw, &ch) < 0)
		return;
	if(cw != wid || ch != hgt)	/* the border keeps its width */
		resize(w, r[0], r[1], r[2]+wid-cw, r[3]+hgt-ch);
}

uint32_t*
p9win_pixels(P9win *w, int wid, int hgt, int *stride)
{
	char b[128];
	void *p;
	size_t len;
	int fd, st;

	if(w->pix && w->w == wid && w->h == hgt){
		*stride = w->stride;
		return w->pix;
	}
	if(wid <= 0 || hgt <= 0 || wid > 16384-16 || hgt > 16384){
		errno = EINVAL;
		return NULL;
	}
	st = (4*wid + 63) & ~63;	/* as SIMD code likes it */
	len = (size_t)st*hgt;
	if((fd = memfd_create("p9win", MFD_CLOEXEC|MFD_ALLOW_SEALING)) < 0)
		return NULL;
	if(ftruncate(fd, len) < 0 || fcntl(fd, F_ADD_SEALS, F_SEAL_SHRINK) < 0
	|| (p = mmap(NULL, len, PROT_READ|PROT_WRITE, MAP_SHARED, fd, 0)) == MAP_FAILED){
		close(fd);
		return NULL;
	}
	freepix(w);
	w->memfd = fd;
	w->pix = p;
	w->w = wid;
	w->h = hgt;
	w->stride = *stride = st;
	if(w->sock >= 0){
		w->remote = picture(w, b, snprintf(b, sizeof b, "buf %d %d %d", wid, hgt, st), &fd, 1) < 0
			|| await(w) < 0;
		return w->pix;
	}
	snprintf(b, sizeof b, "buf %d %d %d %d %d", (int)getpid(), fd, wid, hgt, st);
	w->remote = getenv("P9NOSHM") != NULL || w->shm < 0 || writeall(w->shm, b, strlen(b)) < 0;	/* $P9NOSHM: to test this */
	return w->pix;
}

/*
 * A part of the pixels, compressed without loss as qoiformat.org says (p9wm's
 * end is gui/qoi). At most 4 bytes for each. Returns where it ends.
 */
static char*
squeeze(P9win *w, int x0, int y0, int x1, int y1, char *to)
{
	uint32_t seen[64], p, last;
	unsigned char *q;
	const uint32_t *s;
	int x, y, k, run, r, g, b;

	memset(seen, 0, sizeof seen);
	q = (unsigned char*)to;
	last = 0xFF000000;
	run = 0;
	for(y = y0; y < y1; y++){
		s = (const uint32_t*)((char*)w->pix + (size_t)y*w->stride);
		for(x = x0; x < x1; x++){
			p = s[x] | 0xFF000000;
			if(p == last){
				if(++run == 62){
					*q++ = 0xC0 | 61;
					run = 0;
				}
				continue;
			}
			if(run > 0)
				*q++ = 0xC0 | (run-1);
			run = 0;
			k = ((p>>16&255)*3 + (p>>8&255)*5 + (p&255)*7 + 255*11) % 64;
			if(seen[k] == p)	/* one of the last colours */
				*q++ = k;
			else{
				seen[k] = p;
				g = (int8_t)((p>>8) - (last>>8));
				r = (int8_t)((p>>16) - (last>>16));
				b = (int8_t)(p - last);
				if(r >= -2 && r < 2 && g >= -2 && g < 2 && b >= -2 && b < 2)
					*q++ = 0x40 | (r+2)<<4 | (g+2)<<2 | (b+2);
				else{
					r = (int8_t)(r-g);
					b = (int8_t)(b-g);
					if(g >= -32 && g < 32 && r >= -8 && r < 8 && b >= -8 && b < 8){
						*q++ = 0x80 | (g+32);
						*q++ = (r+8)<<4 | (b+8);
					}else{
						*q++ = 0xFE;
						*q++ = p>>16;
						*q++ = p>>8;
						*q++ = p;
					}
				}
			}
			last = p;
		}
	}
	if(run > 0)
		*q++ = 0xC0 | (run-1);
	return (char*)q;
}

int
p9win_show(P9win *w, int x0, int y0, int x1, int y1)
{
	char b[128], *m, *q;
	size_t n;
	int y, r;

	if(w->pix == NULL){
		errno = EINVAL;
		return -1;
	}
	if(x0 < 0) x0 = 0;
	if(y0 < 0) y0 = 0;
	if(x1 > w->w) x1 = w->w;
	if(y1 > w->h) y1 = w->h;
	if(x1 <= x0 || y1 <= y0)
		return 0;
	if(!w->remote){
		n = snprintf(b, sizeof b, "show %d %d %d %d", x0, y0, x1, y1);
		if(w->sock >= 0)
			return sendshow(w, b, n) < 0 || await(w) < 0 ? -1 : 0;
		return writeall(w->shm, b, n);
	}
	/* an image(6): five 12-byte fields, then the rows */
	n = (size_t)4*(x1-x0);
	if((m = malloc(61 + n*(y1-y0))) == NULL)
		return -1;
	r = -1;
	if(!w->plain){
		snprintf(m, 61, "%11s %11d %11d %11d %11d ", "qoi", x0, y0, x1, y1);
		q = squeeze(w, x0, y0, x1, y1, m+60);
		r = put(w->dir, "window", m, q-m);
		if(r == 0)
			w->qoi = 1;
	}
	if(r < 0){
		snprintf(m, 61, "%11s %11d %11d %11d %11d ", "x8r8g8b8", x0, y0, x1, y1);
		q = m+60;
		for(y = y0; y < y1; y++, q += n)
			memcpy(q, (char*)w->pix + (size_t)y*w->stride + 4*x0, n);
		r = put(w->dir, "window", m, q-m);
		/* an old one refuses each; a new one may fail now and then */
		if(r == 0 && !w->qoi && ++w->noqoi == 3)
			w->plain = 1;
	}
	free(m);
	if(r == 0 && w->sock >= 0)
		sendshow(w, "sync", 4);		/* a P9frame is due */
	return r;
}

int
p9win_far(P9win *w)
{
	return w->pix != NULL && w->remote && !w->plain;
}

int
p9win_showfar(P9win *w, const int (*part)[4], int n, const void *more, size_t nmore)
{
	char *m, *q;
	size_t size;
	int i, r;
	const int *p;

	if(!p9win_far(w)){
		errno = EINVAL;
		return -1;
	}
	size = nmore + 1;
	for(i = 0; i < n; i++){
		p = part[i];
		if(p[0] < 0 || p[1] < 0 || p[2] > w->w || p[3] > w->h || p[0] >= p[2] || p[1] >= p[3]){
			errno = EINVAL;
			return -1;
		}
		size += 61 + (size_t)4*(p[2]-p[0])*(p[3]-p[1]);
	}
	if((m = malloc(size)) == NULL)
		return -1;
	q = m;
	for(i = 0; i < n; i++){
		p = part[i];
		snprintf(q, 61, "%11s %11d %11d %11d %11d ", "qoi", p[0], p[1], p[2], p[3]);
		q = squeeze(w, p[0], p[1], p[2], p[3], q+60);
	}
	if(nmore > 0)
		memcpy(q, more, nmore);
	r = put(w->dir, "window", m, q-m+nmore);
	if(r == 0)
		w->qoi = 1;
	free(m);
	if(r == 0 && w->sock >= 0)
		sendshow(w, "sync", 4);
	return r;
}

int
p9win_dmabuf(P9win *w, int slot, int wid, int hgt, uint32_t format, uint64_t modifier,
	int n, const int *fd, const int *off, const int *stride)
{
	char b[512];
	int i, k;

	if(n < 1 || n > 4 || (w->sock < 0 && (w->shm < 0 || getenv("P9NOSHM") != NULL))){
		errno = EINVAL;
		return -1;
	}
	if(w->sock >= 0){
		k = snprintf(b, sizeof b, "dmabuf %d %d %d %u %llu %d", slot, wid, hgt, format, (unsigned long long)modifier, n);
		for(i = 0; i < n; i++)
			k += snprintf(b+k, sizeof b - k, " %d %d", off[i], stride[i]);
		/* paced, a P9lost will say if it fails */
		if(picture(w, b, k, fd, n) < 0 || (!w->paced && await(w) < 0))
			return -1;
		freepix(w);	/* p9win_pixels begins anew */
		w->remote = 0;
		return 0;
	}
	k = snprintf(b, sizeof b, "dmabuf %d %d %d %d %u %llu %d", slot, (int)getpid(), wid, hgt,
		format, (unsigned long long)modifier, n);
	for(i = 0; i < n; i++)
		k += snprintf(b+k, sizeof b - k, " %d %d %d", fd[i], off[i], stride[i]);
	if(writeall(w->shm, b, k) < 0)
		return -1;
	freepix(w);	/* p9win_pixels begins anew */
	w->remote = 0;
	return 0;
}

int
p9win_showbuf(P9win *w, int slot)
{
	char b[32];
	int n;

	n = snprintf(b, sizeof b, "show %d", slot);
	if(w->sock < 0)
		return writeall(w->shm, b, n);
	if(sendshow(w, b, n) < 0)
		return -1;
	if(!w->paced && w->bad != w->badtold){	/* one before: this one won't do better */
		w->badtold = w->bad;
		errno = EIO;
		return -1;
	}
	return 0;
}

int
p9win_pace(P9win *w)
{
	if(w->sock < 0 || w->gone || (!w->paced && watch(w, EPOLL_CTL_ADD, w->pics) < 0))
		return -1;
	w->paced = 1;
	return 0;
}

static long
msec(void)
{
	struct timespec t;

	clock_gettime(CLOCK_MONOTONIC, &t);
	return t.tv_sec*1000L + t.tv_nsec/1000000;
}

int
p9win_vsync(P9win *w)
{
	char b[Shmrec+1];
	long end, left;

	if(w->remote)
		return 0;	/* the write took as long as it took */
	if(w->sock < 0)
		return readsome(w->shm, b, Shmrec) > 0 ? 0 : -1;
	end = msec() + 100;
	while(!since(w->shown, w->show) && w->bad == w->badtold && (left = end - msec()) > 0)
		if(answer(w, left) < 0)
			return -1;
	w->waiting = 0;
	return 0;	/* if it failed, the next p9win_showbuf says so */
}

/* Tell p9wm s by the socket; -1: use the file. */
static int
line(P9win *w, const char *what, const char *s, size_t n)
{
	char b[1000], *p;

	if(strlen(what) + n > sizeof b)
		return -1;
	p = stpcpy(b, what);
	memcpy(p, s, n);
	return tell(w->sock, b, p-b+n, NULL, 0);
}

void
p9win_title(P9win *w, const char *s)
{
	if(s && *s && line(w, "label ", s, strlen(s)) < 0)
		put(w->dir, "label", s, strlen(s));
}

void
p9win_full(P9win *w, int on)
{
	int r[4], o[8][4], cw, ch, bw, i, n;

	on = on != 0;
	if(on == w->full)
		return;
	if(ctl(w, on ? "full 1" : "full 0") == 0){
		w->full = on;
		return;
	}
	/* a p9wm without "full": cover the monitor, borders outside it */
	if(!on){
		w->full = 0;
		resize(w, w->before[0], w->before[1], w->before[2], w->before[3]);
		return;
	}
	if(rect(w, r) < 0 || sizenow(w, &cw, &ch) < 0 || (n = p9win_outputs(o, 8)) <= 0)
		return;
	i = monof(o, n, r);
	bw = (r[2]-r[0] - cw)/2;
	memcpy(w->before, r, sizeof r);
	if(resize(w, o[i][0]-bw, o[i][1]-bw, o[i][2]+bw, o[i][3]+bw) == 0){
		ctl(w, "top");
		w->full = 1;
	}
}

void
p9win_alpha(P9win *w, int on)
{
	if(line(w, "alpha ", on ? "1" : "0", 1) == 0)
		return;
	if(w->shm >= 0)		/* an older p9wm refuses it */
		writeall(w->shm, on ? "alpha 1" : "alpha 0", 7);
}

double
p9win_scale(P9win *w)
{
	int o[8][4], r[4], n;

	if(w && (n = p9win_outputs(o, 8)) > 1 && rect(w, r) == 0)
		return scaleof(monof(o, n, r));
	return scaleof(0);
}

void
p9win_awake(P9win *w, int on)
{
	if(line(w, "awake ", on ? "1" : "0", 1) < 0 && w->shm >= 0)	/* an older p9wm refuses it */
		writeall(w->shm, on ? "awake 1" : "awake 0", 7);
}

void
p9win_allkeys(P9win *w, int on)
{
	ctl(w, on ? "keys 1" : "keys 0");	/* an older p9wm refuses it */
}

void
p9win_hide(P9win *w, int on)
{
	ctl(w, on ? "hide" : "unhide");
}

void
p9win_raise(P9win *w)
{
	ctl(w, "top");
	ctl(w, "current");
}

void
p9win_warp(P9win *w, int x, int y)
{
	char b[64];

	snprintf(b, sizeof b, "m %d %d", x, y);
	if(line(w, "warp", b+1, strlen(b+1)) == 0)
		return;
	put(w->dir, "mouse", b, strlen(b));	/* its own open: see the top */
}

/* c: cursor's 72 bytes; NULL: the arrow. */
void
p9win_setcursor(P9win *w, const uint8_t *c)
{
	char hex[2*72+1];
	int i;

	for(i = 0; c && i < 72; i++)
		sprintf(hex+2*i, "%02x", c[i]);
	if((c ? line(w, "cursor ", hex, 2*72) : line(w, "cursor", "", 0)) == 0)
		return;
	if(w->cursor < 0 && c)
		w->cursor = openin(w->dir, "cursor", O_WRONLY);
	if(w->cursor < 0)
		return;
	if(c)
		writeall(w->cursor, c, 72);
	else{
		close(w->cursor);
		w->cursor = -1;
	}
}

void
p9win_arrow(P9win *w)
{
	p9win_setcursor(w, NULL);
}

void
p9win_cursor(P9win *w, const uint32_t *argb, int wid, int hgt, int hx, int hy)
{
	uint8_t c[72];
	uint32_t p;
	int32_t v;
	int i, size, x, y, sx, sy, lum;

	memset(c, 0, sizeof c);
	size = wid > hgt ? wid : hgt;
	if(size < 16)
		size = 16;
	if(argb){
		for(i = 0; i < 2; i++){		/* offset, little-endian; then clr, set */
			v = -((i ? hy : hx)*16/size);
			c[4*i] = v;
			c[4*i+1] = v>>8;
			c[4*i+2] = v>>16;
			c[4*i+3] = v>>24;
		}
		for(y = 0; y < 16; y++)
			for(x = 0; x < 16; x++){
				sx = x*size/16;
				sy = y*size/16;
				if(sx >= wid || sy >= hgt || (p = argb[sy*wid+sx])>>24 < 128)
					continue;
				lum = (p>>16&255)*2 + (p>>8&255)*5 + (p&255);
				c[8 + 2*y + x/8] |= 0x80 >> x%8;
				if(lum < 8*128)
					c[40 + 2*y + x/8] |= 0x80 >> x%8;
			}
	}
	p9win_setcursor(w, c);
}

/* ---- not of one window ---- */

int
p9win_outputs(int (*r)[4], int max)
{
	char *s, *l;
	int n;

	if((s = get(wmdir(), "outputs")) == NULL)
		return -1;
	n = 0;
	for(l = s; l && *l && n < max; l = strchr(l, '\n')){
		while(*l == '\n')
			l++;
		if(sscanf(l, "%*s %d %d %d %d", &r[n][0], &r[n][1], &r[n][2], &r[n][3]) == 4)
			n++;
	}
	free(s);
	return n;
}

char*
p9win_getsnarf(void)
{
	return get(wmdir(), "snarf");
}

int
p9win_putsnarf(const char *s, long n)
{
	return put(wmdir(), "snarf", s, n);
}
