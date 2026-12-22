/*
 * devdraw for plan9port clients: the socket server.
 *
 * libdraw with wsysid=NAME/ID dials unix!$NS/NAME (plan9port's getns()),
 * sends Tctxt ID and then speaks the drawfcall protocol. The protocol and
 * the draw messages are plan9port's own code (p9p-srv.c, p9p-devdraw.c);
 * this file reads whole messages off non-blocking sockets in the core's
 * poll loop and implements the ClientImpl hooks by calling core.c.
 */
#include <errno.h>
#include <poll.h>
#include <sys/socket.h>
#include <unistd.h>
#include "p9wm.h"
#include "core.h"

int unixlisten(const char*);
int unixaccept(int);

static int lfd = -1;
static Conn *conns;
static char *snarf;

static void
impl_resizeimg(Client *c)
{
	core_resizeimg((Conn*)c);
}

static void
impl_resizewindow(Client *c, Rectangle r)
{
	core_resizewin((Conn*)c, r);
}

static void
impl_setcursor(Client *c, Cursor *cur, Cursor2 *cur2)
{
	USED(cur2);
	core_setcursor((Conn*)c, cur);
}

static void
impl_setlabel(Client *c, char *label)
{
	core_setlabel((Conn*)c, label);
}

static void
impl_setmouse(Client *c, Point p)
{
	core_warp(((Conn*)c)->win, p);
}

static void
impl_topwin(Client *c)
{
	core_topwin((Conn*)c);
}

static void
impl_bouncemouse(Client *c, Mouse m)
{
	USED(c);
	USED(m);
}

static void
impl_flush(Client *c, Rectangle r)
{
	core_flush((Conn*)c, r);
}

static ClientImpl impl = {
	impl_resizeimg,
	impl_resizewindow,
	impl_setcursor,
	impl_setlabel,
	impl_setmouse,
	impl_topwin,
	impl_bouncemouse,
	impl_flush,
};

/* Called by p9p-srv.c on the core thread. */
Memimage*
rpc_attach(Client *c, char *label, char *winsize)
{
	return core_attach((Conn*)c, label, winsize);
}

char*
rpc_getsnarf(void)
{
	return core_getsnarf();
}

void
rpc_putsnarf(char *s)
{
	core_putsnarf(s);
}

void
rpc_shutdown(void)
{
}

void
rpc_gfxdrawlock(void)
{
}

void
rpc_gfxdrawunlock(void)
{
}

/* The snarf buffer: the host clipboard if the backend has one, else ours. */
char*
core_getsnarf(void)
{
	char *s;

	if(backend->getsnarf && (s = backend->getsnarf()) != nil){
		free(snarf);
		snarf = strdup(s);
		free(s);
	}
	return strdup(snarf ? snarf : "");
}

void
core_putsnarf(char *s)
{
	free(snarf);
	snarf = strdup(s);
	if(strlen(s) < 65536)
		ext_send("snarf %s", s);
	if(backend->putsnarf)
		backend->putsnarf(s);
}

int
draw_listen(const char *name)
{
	char *ns, *path;

	memimageinit();
	fmtinstall('W', drawfcallfmt);
	fmtinstall('H', encodefmt);
	if((ns = getns()) == nil){
		fprint(2, "p9wm: no namespace dir: %r\n");
		return -1;
	}
	path = smprint("%s/%s", ns, name);
	free(ns);
	lfd = unixlisten(path);
	if(lfd < 0){
		fprint(2, "p9wm: devdraw socket %s: %r\n", path);
		free(path);
		return -1;
	}
	fprint(2, "p9wm: devdraw on %s\n", path);
	ns = smprint("%s.wl", path);
	if(ext_listen(ns) < 0)
		fprint(2, "p9wm: %s: no socket for p9wl\n", ns);
	free(ns);
	free(path);
	return 0;
}

int
draw_pollfds(struct pollfd *p, int max)
{
	Conn *c;
	int n;

	n = 0;
	if(lfd >= 0 && n < max){
		p[n].fd = lfd;
		p[n++].events = wm_acceptwait() > 0 ? 0 : POLLIN;
	}
	for(c = conns; c && n < max; c = c->next){
		p[n].fd = c->fd;
		p[n++].events = POLLIN | (c->olen > 0 ? POLLOUT : 0);
	}
	return n;
}

static void
newconn(void)
{
	int fd;
	Conn *c;

	while((fd = unixaccept(lfd)) >= 0){
		c = mallocz(sizeof *c, 1);
		c->c.rfd = c->c.wfd = fd;
		c->c.displaydpi = 100;
		c->c.impl = &impl;
		c->c.flushrect = Rect(10000, 10000, -10000, -10000);
		c->fd = fd;
		c->next = conns;
		conns = c;
	}
	if(errno != EAGAIN && errno != EINTR && errno != ECONNABORTED)
		wm_acceptfail();
}

static void
freeconn(Conn *c)
{
	Conn **l;

	for(l = &conns; *l; l = &(*l)->next)
		if(*l == c){
			*l = c->next;
			break;
		}
	c->hungup = 1;
	core_detach(c);
	draw_freeclient(&c->c);
	close(c->fd);
	free(c->buf);
	free(c->obuf);
	free(c->c.mbuf);
	free(c->c.wsysid);
	free(c);
}

void
draw_hangup(Conn *c)
{
	c->hungup = 1;
	shutdown(c->fd, SHUT_RDWR);
}

enum { Maxqueue = 16*1024*1024 };

/* Write what the socket takes now. -1: the client is gone. */
static int
writeconn(Conn *c)
{
	int n;

	while(c->olen > 0){
		n = send(c->fd, c->obuf, c->olen, MSG_DONTWAIT|MSG_NOSIGNAL);
		if(n < 0)
			return errno == EAGAIN || errno == EINTR ? 0 : -1;
		memmove(c->obuf, c->obuf+n, c->olen-n);
		c->olen -= n;
	}
	return 0;
}

/*
 * Called by p9p-srv.c's replymsg for every reply and event: queue it and
 * write what fits, so a client that stops reading can't stall the core.
 * One that lets Maxqueue pile up is hung up.
 */
void
draw_send(Client *cl, uchar *p, int n)
{
	Conn *c;

	c = (Conn*)cl;
	if(c->hungup)
		return;
	if(c->olen + n > Maxqueue){
		fprint(2, "p9wm: client not reading; hanging up\n");
		draw_hangup(c);
		return;
	}
	if(c->olen + n > c->nobuf){
		c->nobuf = c->olen + n + 4096;
		c->obuf = realloc(c->obuf, c->nobuf);
	}
	memmove(c->obuf + c->olen, p, n);
	c->olen += n;
	if(writeconn(c) < 0)
		draw_hangup(c);
}

/* Read what is there; run every complete message. 0 = keep, -1 = close. */
static int
readconn(Conn *c)
{
	int n, m;
	u32int len;
	Wsysmsg w;

	if(c->hungup)
		return -1;
	if(c->nbuf - c->len < 4096){
		c->nbuf = c->nbuf ? 2*c->nbuf : 65536;
		c->buf = realloc(c->buf, c->nbuf);
	}
	n = recv(c->fd, c->buf+c->len, c->nbuf-c->len, MSG_DONTWAIT);
	if(n == 0)
		return -1;
	if(n < 0)
		return errno == EAGAIN || errno == EINTR ? 0 : -1;
	c->len += n;
	while(c->len >= 4){
		GET(c->buf, len);
		if(len < 4 || len > 64*1024*1024){
			fprint(2, "p9wm: bad message length %ud\n", len);
			return -1;
		}
		if(c->len < len){
			if(len > c->nbuf){
				c->nbuf = len;
				c->buf = realloc(c->buf, c->nbuf);
			}
			break;
		}
		if(convM2W(c->buf, len, &w) <= 0){
			fprint(2, "p9wm: cannot convert message\n");
			return -1;
		}
		srv_runmsg(&c->c, &w);
		if(c->hungup)
			return -1;
		m = len;
		memmove(c->buf, c->buf+m, c->len-m);
		c->len -= m;
	}
	return 0;
}

void
draw_dispatch(struct pollfd *p, int n)
{
	Conn *c, *next;
	int i;

	/* conns may change while running messages: match by fd. */
	for(i = 0; i < n; i++){
		if(p[i].revents == 0)
			continue;
		if(p[i].fd == lfd){
			newconn();
			continue;
		}
		for(c = conns; c; c = next){
			next = c->next;
			if(c->fd == p[i].fd){
				if((p[i].revents & POLLOUT) && writeconn(c) < 0
				|| (p[i].revents & (POLLIN|POLLHUP|POLLERR)) && readconn(c) < 0)
					freeconn(c);
				break;
			}
		}
	}
}
