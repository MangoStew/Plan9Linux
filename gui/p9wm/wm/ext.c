/*
 * The socket to p9wl, the Wayland bridge: a separate process whose
 * windows p9wm shows (README.md "Wayland bridge"). One peer, SOCK_SEQPACKET,
 * one text message per packet, a file descriptor with some. Plain C.
 *
 * S is p9wl's number for a surface; 0 means none.
 * From p9wl:
 *	new S				a window for S (its size follows)
 *	over S x y w h kbd parent under	S is an overlay, above all windows, at
 *					x y of the screen or of window/overlay
 *					parent; kbd 1: it takes the keyboard,
 *					2: when it is clicked; under 1: below all
 *					windows, and it gets no input (a
 *					wallpaper), but after "desk"; under 2:
 *					above all, x y from the pointer, which it
 *					follows, and it gets no input (what is
 *					being dragged)
 *	takes S n x0 y0 x1 y1 ...	overlay S takes the mouse only there, from its
 *					corner; beside that it is for what is below.
 *					n -1: everywhere, as at first
 *	drag				a program drags something: until the buttons
 *					are up the mouse goes to the surface that is
 *					under it, not to where they went down. Ends
 *					with a drop
 *	use N x0 y0 x1 y1		what bars leave of monitor N
 *	buf S w h stride  +memfd	S's pixels (ARGB, sealed against shrinking)
 *	dmg S x0 y0 x1 y1		they changed there, or the tree's did
 * With dmabufs (GPU clients) p9wm composes a surface and its subsurfaces;
 * B is p9wl's number for a buffer:
 *	dbuf B w h format modifier n off stride ...  +n dmabufs
 *	sbuf B w h stride  +memfd	as buf, for the parts in shared memory
 *	sdmg B x0 y0 x1 y1		it changed there
 *	free B				p9wl won't name it again
 *	tree S w h n B x y w h sx sy sw sh ...
 *					instead of buf: S is w by h, and shows
 *					these n buffers, bottom to top: of each
 *					the part sx sy sw sh, in 1/256 of a
 *					pixel, scaled to x y w h
 *	full S on			it wants to be fullscreen, or not to be
 *	awake S on			it is watched: no idling while it shows
 *	title S text
 *	del S
 *	cursor w h hotx hoty  +memfd	over p9wl's surfaces (w 0: hidden)
 *	cursor				the arrow
 *	lock S mode x0 y0 x1 y1		while S's window is current and has the
 *					pointer, mode 1: it stays where it is; 2: it
 *					stays in that box, from the window's corner;
 *					S 0: it is free
 *	warp S x y			the pointer goes there, in S's window
 *	relative on			a program wants "moved"
 *	secret				the next snarf is a password manager's
 *	snarf text
 *	ask S N WHAT			after "desk", or if WHAT is activate, for the
 *					policy: a program with
 *					window S, or a taskbar with window N, wants
 *					max 0|1, min 0|1, full 0|1, move, resize, size W H,
 *					activate, close; or (N 0) workspace I
 * To p9wl:
 *	desk N I			the policy is a desktop's: it has N workspaces
 *					and shows the Ith. From here on there are lists
 *					for taskbars and pagers, windows come in the
 *					size they like, and programs draw title bars
 *	task N S state out label	window N (surface S or 0) as taskbars show it;
 *					state: 1 maximized, 2 minimized, 4 current, 8
 *					full; out: its monitor's index
 *	untask N			it is gone
 *	keymap  +memfd			xkb text; none: p9wl uses the default
 *	dmabuf n major minor  +memfd	there is a GPU: the formats it reads, as
 *					zwp_linux_dmabuf's table; its device
 *	nodmabuf			not any more
 *	scan n  +memfd			after dmabuf: the display can show these
 *					entries (uint16s) of the table itself
 *	rel B  [+sync file]		no tree has B now: its client may draw in it
 *					(after that)
 *	full S on			it is fullscreen, or not (size follows)
 *	outs N / out name x y w h k	N monitors; k: their scale, in 1/120
 *	size S w h k out		in pixels, as all here; k: the scale it is to
 *					be drawn at, that of monitor out
 *	focus S out			keyboard focus; current monitor's index
 *	key code down swallowed		every physical key (evdev code)
 *	release				all keys went up (another VT is in front)
 *	rune r mods			a key injected through /wm/ctl
 *	mouse S x y buttons msec	S 0: the pointer left
 *	moved dx dy ux uy msec		the mouse did, in 1/256 of a pixel; ux uy:
 *					without acceleration. After "relative 1", or
 *					with the pointer locked
 *	scroll S dx dy source msec	in 1/256 of wl_pointer's units, of which a
 *					wheel's notch is 15; source as there; 0 0:
 *					the fingers are off. A wheel may come as
 *					mouse's buttons 8 and 16 too
 *	drop ok				a drag's buttons are up; ok 0: it is called off
 *	outside				a press outside all overlays
 *	image FILE			it is the selection, a png
 *	token T				the user wants a program to come to the front:
 *					one that shows this xdg-activation token may
 *	close S
 *	snarf text
 */
#define _GNU_SOURCE
#include <errno.h>
#include <fcntl.h>
#include <poll.h>
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mman.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/un.h>
#include <unistd.h>
#include "p9wm.h"

enum { Maxmsg = 65536 + 64 };

static int lfd = -1, cfd = -1;

int
ext_listen(const char *path)
{
	struct sockaddr_un sa;

	memset(&sa, 0, sizeof sa);
	sa.sun_family = AF_UNIX;
	if(strlen(path) >= sizeof sa.sun_path)
		return -1;
	strcpy(sa.sun_path, path);
	unlink(path);
	lfd = socket(AF_UNIX, SOCK_SEQPACKET|SOCK_CLOEXEC|SOCK_NONBLOCK, 0);
	if(lfd < 0)
		return -1;
	if(bind(lfd, (struct sockaddr*)&sa, sizeof sa) < 0 || listen(lfd, 1) < 0){
		close(lfd);
		lfd = -1;
		return -1;
	}
	chmod(path, 0600);
	return 0;
}

int
ext_up(void)
{
	return cfd >= 0;
}

static void
hangup(void)
{
	if(cfd < 0)
		return;
	close(cfd);
	cfd = -1;
	core_extgone();
}

static void
vsend(int fd, const char *fmt, va_list arg)
{
	static char buf[Maxmsg];
	struct msghdr m;
	struct iovec v;
	union { struct cmsghdr h; char b[CMSG_SPACE(sizeof(int))]; } c;
	int n;

	if(cfd < 0)
		return;
	n = vsnprintf(buf, sizeof buf, fmt, arg);
	if(n >= (int)sizeof buf)
		n = sizeof buf - 1;
	memset(&m, 0, sizeof m);
	v.iov_base = buf;
	v.iov_len = n;
	m.msg_iov = &v;
	m.msg_iovlen = 1;
	if(fd >= 0){
		memset(&c, 0, sizeof c);
		m.msg_control = c.b;
		m.msg_controllen = sizeof c.b;
		c.h.cmsg_level = SOL_SOCKET;
		c.h.cmsg_type = SCM_RIGHTS;
		c.h.cmsg_len = CMSG_LEN(sizeof(int));
		memcpy(CMSG_DATA(&c.h), &fd, sizeof(int));
	}
	if(sendmsg(cfd, &m, MSG_DONTWAIT|MSG_NOSIGNAL) < 0){
		if(errno == EAGAIN && (strncmp(buf, "mouse", 5) == 0 || strncmp(buf, "moved", 5) == 0 || strncmp(buf, "scroll", 6) == 0))
			return;		/* it is behind: the next one will do */
		fprintf(stderr, "p9wm: p9wl: %s; hanging up\n", strerror(errno));
		shutdown(cfd, SHUT_RDWR);	/* ext_dispatch cleans up */
	}
}

void
ext_send(const char *fmt, ...)
{
	va_list arg;

	va_start(arg, fmt);
	vsend(-1, fmt, arg);
	va_end(arg);
}

void
ext_sendfd(int fd, const char *fmt, ...)
{
	va_list arg;

	va_start(arg, fmt);
	vsend(fd, fmt, arg);
	va_end(arg);
}

/* Send text as a memfd with a message. */
void
ext_sendtext(const char *msg, const char *text)
{
	int fd;

	if(cfd < 0 || text == NULL || (fd = ext_memfd(text, strlen(text) + 1)) < 0)
		return;
	ext_sendfd(fd, "%s", msg);
	close(fd);
}

/* Map a w by h image from fd; NULL if it isn't what it claims to be. */
uint32_t*
ext_map(int fd, int w, int h, int stride, size_t *len)
{
	struct stat st;
	void *p;
	int seals;

	if(fd < 0 || w <= 0 || h <= 0 || w > 16384 || h > 16384 || stride < 4*w || stride > 4*16384 || stride%4)
		return NULL;
	seals = fcntl(fd, F_GET_SEALS);
	if(seals < 0 || !(seals & F_SEAL_SHRINK) || fstat(fd, &st) < 0 || st.st_size < (off_t)stride*h)
		return NULL;
	*len = (size_t)stride*h;
	p = mmap(NULL, *len, PROT_READ, MAP_SHARED, fd, 0);
	return p == MAP_FAILED ? NULL : p;
}

/* dbuf's arguments; the fds are checked by who imports them (gpu.c). */
static void
dbuf(char *m, int *fd, int nfd)
{
	Dmabuf d;
	unsigned long long mod;
	int i, id, n;

	memset(&d, 0, sizeof d);
	if(sscanf(m, "dbuf %d %d %d %u %llx %d%n", &id, &d.w, &d.h, &d.format, &mod, &d.n, &n) != 6
	|| d.n < 1 || d.n > 4 || d.n != nfd || d.w <= 0 || d.h <= 0 || d.w > 16384 || d.h > 16384)
		goto bad;
	d.mod = mod;
	for(i = 0; i < d.n; i++){
		m += n;
		if(sscanf(m, "%u %u%n", &d.off[i], &d.stride[i], &n) != 2)
			goto bad;
		d.fd[i] = fd[i];
	}
	core_extdmabuf(id, &d);
	return;
bad:
	fprintf(stderr, "p9wm: p9wl: bad dmabuf\n");
}

static void
tree(char *m)
{
	enum { Maxpart = 256 };
	static int v[Partn*Maxpart];
	int i, s, w, h, n, k;

	if(sscanf(m, "tree %d %d %d %d%n", &s, &w, &h, &n, &k) != 4
	|| n < 0 || n > Maxpart || w <= 0 || h <= 0 || w > 16384 || h > 16384)
		goto bad;
	m += k;
	for(i = 0; i < Partn*n; i++, m += k)
		if(sscanf(m, "%d%n", &v[i], &k) != 1)
			goto bad;
	core_exttree(s, w, h, n, v);
	return;
bad:
	fprintf(stderr, "p9wm: p9wl: bad tree\n");
}

static void
takes(char *m)
{
	enum { Most = 256 };
	int s, n, i, k, r[4*Most];

	if(sscanf(m, "%d %d%n", &s, &n, &k) != 2 || n > Most)
		return;
	m += k;
	for(i = 0; i < 4*n; i += 4){
		if(sscanf(m, "%d %d %d %d%n", r+i, r+i+1, r+i+2, r+i+3, &k) != 4)
			return;
		m += k;
	}
	core_exttakes(s, n, r);
}

static void
run(char *m, int *fds, int nfd)
{
	int s, a, b, c, d, e, f, g, n, fd;
	size_t len;
	uint32_t *p;

	n = 0;
	fd = nfd > 0 ? fds[0] : -1;
	if(sscanf(m, "new %d", &s) == 1)
		core_extnew(s);
	else if(sscanf(m, "over %d %d %d %d %d %d %d %d", &s, &a, &b, &c, &d, &e, &f, &g) == 8)
		core_extover(s, a, b, c, d, e, f, g);
	else if(strncmp(m, "takes ", 6) == 0)
		takes(m+6);
	else if(sscanf(m, "use %d %d %d %d %d", &s, &a, &b, &c, &d) == 5)
		core_extuse(s, a, b, c, d);
	else if(sscanf(m, "buf %d %d %d %d", &s, &a, &b, &c) == 4){
		if((p = ext_map(fd, a, b, c, &len)) == NULL)
			fprintf(stderr, "p9wm: p9wl: bad buffer: %s\n", m);
		else
			core_extbuf(s, p, len, a, b, c);
	}else if(sscanf(m, "dmg %d %d %d %d %d", &s, &a, &b, &c, &d) == 5)
		core_extdamage(s, a, b, c, d);
	else if(strncmp(m, "dbuf ", 5) == 0)
		dbuf(m, fds, nfd);
	else if(strncmp(m, "tree ", 5) == 0)
		tree(m);
	else if(sscanf(m, "sbuf %d %d %d %d", &s, &a, &b, &c) == 4){
		if((p = ext_map(fd, a, b, c, &len)) == NULL)
			fprintf(stderr, "p9wm: p9wl: bad buffer: %s\n", m);
		else
			core_extshm(s, p, len, a, b, c);
	}else if(sscanf(m, "sdmg %d %d %d %d %d", &s, &a, &b, &c, &d) == 5)
		core_extshmdamage(s, a, b, c, d);
	else if(sscanf(m, "full %d %d", &s, &a) == 2)
		core_extfull(s, a);
	else if(sscanf(m, "awake %d %d", &s, &a) == 2)
		core_extawake(s, a);
	else if(sscanf(m, "free %d", &s) == 1)
		core_extfree(s);
	else if(sscanf(m, "title %d %n", &s, &n) == 1 && n > 0)
		core_exttitle(s, m+n);
	else if(sscanf(m, "del %d", &s) == 1)
		core_extdel(s);
	else if(sscanf(m, "cursor %d %d %d %d", &a, &b, &c, &d) == 4){
		if(a == 0)
			core_extcursor(NULL, 0, 0, 0, 0);
		else if(a <= 64 && b <= 64 && (p = ext_map(fd, a, b, 4*a, &len)) != NULL){
			core_extcursor(p, a, b, c, d);
			munmap(p, len);
		}
	}else if(strcmp(m, "drag") == 0)
		core_extdrag();
	else if(sscanf(m, "lock %d %d %d %d %d %d", &s, &a, &b, &c, &d, &e) == 6)
		core_extlock(s, a, b, c, d, e);
	else if(sscanf(m, "warp %d %d %d", &s, &a, &b) == 3)
		core_extwarp(s, a, b);
	else if(sscanf(m, "relative %d", &a) == 1)
		core_extrelative(a);
	else if(strcmp(m, "cursor") == 0)
		core_extcursor(NULL, -1, 0, 0, 0);
	else if(strcmp(m, "secret") == 0)
		core_extsecret();
	else if(strncmp(m, "snarf ", 6) == 0)
		core_extsnarf(m+6);
	else if(sscanf(m, "ask %d %d %n", &s, &a, &n) == 2 && n > 0)
		core_extask(s, a, m+n);
	else
		fprintf(stderr, "p9wm: p9wl: bad message: %.60s\n", m);
}

int
ext_pollfds(struct pollfd *p)
{
	p[0].fd = lfd;
	p[1].fd = cfd;		/* poll skips -1 */
	p[0].events = wm_acceptwait() > 0 ? 0 : POLLIN;
	p[1].events = POLLIN;
	p[0].revents = p[1].revents = 0;
	return 2;
}

void
ext_dispatch(struct pollfd *p)
{
	static char buf[Maxmsg+1];
	struct msghdr m;
	struct iovec v;
	union { struct cmsghdr h; char b[CMSG_SPACE(4*sizeof(int))]; } c;
	struct cmsghdr *h;
	int fd, fds[4], nfd, n, size;

	if(p[1].revents && p[1].fd == cfd)
		for(;;){
			memset(&m, 0, sizeof m);
			v.iov_base = buf;
			v.iov_len = Maxmsg;
			m.msg_iov = &v;
			m.msg_iovlen = 1;
			m.msg_control = c.b;
			m.msg_controllen = sizeof c.b;
			n = recvmsg(cfd, &m, MSG_DONTWAIT|MSG_CMSG_CLOEXEC);
			if(n < 0 && (errno == EAGAIN || errno == EINTR))
				break;
			if(n <= 0){
				hangup();
				break;
			}
			nfd = 0;
			for(h = CMSG_FIRSTHDR(&m); h; h = CMSG_NXTHDR(&m, h))
				if(h->cmsg_level == SOL_SOCKET && h->cmsg_type == SCM_RIGHTS){
					nfd = (h->cmsg_len - CMSG_LEN(0))/sizeof(int);
					memcpy(fds, CMSG_DATA(h), nfd*sizeof(int));
				}
			buf[n] = 0;
			run(buf, fds, nfd);
			while(nfd > 0)
				close(fds[--nfd]);
		}
	if(p[0].revents & POLLIN){
		fd = accept4(lfd, NULL, NULL, SOCK_CLOEXEC);
		if(fd >= 0 && cfd >= 0)
			close(fd);	/* one at a time */
		else if(fd >= 0){
			cfd = fd;
			size = 1<<20;
			setsockopt(cfd, SOL_SOCKET, SO_SNDBUF, &size, sizeof size);
			core_exthello();
		}else if(errno != EAGAIN && errno != EINTR && errno != ECONNABORTED)
			wm_acceptfail();
	}
}

int
ext_memfd(const void *p, int n)
{
	int fd;

	fd = memfd_create("p9wm", MFD_CLOEXEC);
	if(fd >= 0 && write(fd, p, n) != n){
		close(fd);
		return -1;
	}
	return fd;
}

void
ext_unmap(uint32_t *p, size_t len)
{
	munmap(p, len);
}
