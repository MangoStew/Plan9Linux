/*
 * The socket to p9wl, the Wayland bridge: a separate process whose
 * windows p9wm shows (README.org "Wayland bridge"). One peer, SOCK_SEQPACKET,
 * one text message per packet, a file descriptor with some. Plain C.
 *
 * S is p9wl's number for a surface; 0 means none.
 * From p9wl:
 *	new S				a window for S (its size follows)
 *	over S x y w h kbd parent	S is an overlay, above all windows, at
 *					x y of the screen or of window/overlay
 *					parent; kbd 1: it takes the keyboard
 *	buf S w h stride  +memfd	S's pixels (ARGB, sealed against shrinking)
 *	dmg S x0 y0 x1 y1		they changed there
 *	title S text
 *	del S
 *	cursor w h hotx hoty  +memfd	over p9wl's surfaces (w 0: hidden)
 *	cursor				the arrow
 *	snarf text
 * To p9wl:
 *	keymap  +memfd			xkb text; none: p9wl uses the default
 *	outs N / out name x y w h	N monitors
 *	size S w h
 *	focus S out			keyboard focus; current monitor's index
 *	key code down swallowed		every physical key (evdev code)
 *	release				all keys went up (another VT is in front)
 *	rune r mods			a key injected through /wm/ctl
 *	mouse S x y buttons msec	S 0: the pointer left
 *	outside				a press outside all overlays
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
		if(errno == EAGAIN && strncmp(buf, "mouse", 5) == 0)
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

/* Send text as a memfd with a message. */
void
ext_sendtext(const char *msg, const char *text)
{
	int fd;
	size_t n;

	if(cfd < 0 || text == NULL)
		return;
	n = strlen(text) + 1;
	fd = memfd_create("p9wm", MFD_CLOEXEC);
	if(fd < 0)
		return;
	if(write(fd, text, n) == (ssize_t)n){
		va_list none;
		memset(&none, 0, sizeof none);
		vsend(fd, msg, none);
	}
	close(fd);
}

/* Map a w by h image from fd; NULL if it isn't what it claims to be. */
static uint32_t*
mapimg(int fd, int w, int h, int stride, size_t *len)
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

static void
run(char *m, int fd)
{
	int s, a, b, c, d, e, f, n;
	size_t len;
	uint32_t *p;

	n = 0;
	if(sscanf(m, "new %d", &s) == 1)
		core_extnew(s);
	else if(sscanf(m, "over %d %d %d %d %d %d %d", &s, &a, &b, &c, &d, &e, &f) == 7)
		core_extover(s, a, b, c, d, e, f);
	else if(sscanf(m, "buf %d %d %d %d", &s, &a, &b, &c) == 4){
		if((p = mapimg(fd, a, b, c, &len)) == NULL)
			fprintf(stderr, "p9wm: p9wl: bad buffer: %s\n", m);
		else
			core_extbuf(s, p, len, a, b, c);
	}else if(sscanf(m, "dmg %d %d %d %d %d", &s, &a, &b, &c, &d) == 5)
		core_extdamage(s, a, b, c, d);
	else if(sscanf(m, "title %d %n", &s, &n) == 1 && n > 0)
		core_exttitle(s, m+n);
	else if(sscanf(m, "del %d", &s) == 1)
		core_extdel(s);
	else if(sscanf(m, "cursor %d %d %d %d", &a, &b, &c, &d) == 4){
		if(a == 0)
			core_extcursor(NULL, 0, 0, 0, 0);
		else if(a <= 64 && b <= 64 && (p = mapimg(fd, a, b, 4*a, &len)) != NULL){
			core_extcursor(p, a, b, c, d);
			munmap(p, len);
		}
	}else if(strcmp(m, "cursor") == 0)
		core_extcursor(NULL, -1, 0, 0, 0);
	else if(strncmp(m, "snarf ", 6) == 0)
		core_extsnarf(m+6);
	else
		fprintf(stderr, "p9wm: p9wl: bad message: %.60s\n", m);
}

int
ext_pollfds(struct pollfd *p)
{
	p[0].fd = lfd;
	p[1].fd = cfd;		/* poll skips -1 */
	p[0].events = p[1].events = POLLIN;
	p[0].revents = p[1].revents = 0;
	return 2;
}

void
ext_dispatch(struct pollfd *p)
{
	static char buf[Maxmsg+1];
	struct msghdr m;
	struct iovec v;
	union { struct cmsghdr h; char b[CMSG_SPACE(sizeof(int))]; } c;
	struct cmsghdr *h;
	int fd, n, size;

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
			fd = -1;
			for(h = CMSG_FIRSTHDR(&m); h; h = CMSG_NXTHDR(&m, h))
				if(h->cmsg_level == SOL_SOCKET && h->cmsg_type == SCM_RIGHTS)
					memcpy(&fd, CMSG_DATA(h), sizeof fd);
			buf[n] = 0;
			run(buf, fd);
			if(fd >= 0)
				close(fd);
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
		}
	}
}

void
ext_unmap(uint32_t *p, size_t len)
{
	munmap(p, len);
}
