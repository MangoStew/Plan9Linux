/*
 * What no step tests: taskbars, workspaces, asks of windows on a desktop, a
 * picture as the selection, a drag without a source, monitors that change,
 * cursors by name. It is p9wm and a Wayland program at once: desktest P9WL
 * starts that one, and prints what each side hears, for desktest.sh to compare.
 */
#define _GNU_SOURCE
#include <errno.h>
#include <fcntl.h>
#include <poll.h>
#include <signal.h>
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mman.h>
#include <sys/socket.h>
#include <sys/un.h>
#include <unistd.h>
#include <wayland-client.h>
#include "xdg.h"
#include "deco.h"
#include "task.h"
#include "space.h"
#include "shape.h"

static int sock, win, quiet;
static struct wl_display *dpy;
static struct wl_compositor *comp;
static struct wl_shm *shm;
static struct wl_seat *seat;
static struct wl_pointer *ptr;
static struct wl_keyboard *kbd;
static struct wl_data_device_manager *ddm;
static struct wl_data_device *dev;
static struct wl_data_offer *offer;
static struct xdg_wm_base *wm;
static struct zxdg_decoration_manager_v1 *decos;
static struct wp_cursor_shape_manager_v1 *shapes;
static struct zwlr_foreign_toplevel_manager_v1 *tasks;
static struct ext_workspace_manager_v1 *spaces;
static struct zwlr_foreign_toplevel_handle_v1 *task[8];
static struct ext_workspace_handle_v1 *space[8];
static int ntask, nspace, hastext, haspng;
static uint32_t serial, enterserial;
static struct wl_surface *surf;
static struct xdg_surface *xs;
static struct xdg_toplevel *top;

static void
say(const char *fmt, ...)
{
	va_list a;

	if(quiet)
		return;
	va_start(a, fmt);
	vprintf(fmt, a);
	va_end(a);
	putchar('\n');
	fflush(stdout);
}

static void
p9wm(const char *fmt, ...)
{
	char b[1024];
	va_list a;

	va_start(a, fmt);
	vsnprintf(b, sizeof b, fmt, a);
	va_end(a);
	send(sock, b, strlen(b), 0);
}

/* From p9wl. Pictures differ in how they come: of those only that they do. */
static void
hear(void)
{
	static char b[70000];
	union { struct cmsghdr h; char b[CMSG_SPACE(4*sizeof(int))]; } c;
	struct iovec v = { b, sizeof b - 1 };
	struct msghdr m = { .msg_iov = &v, .msg_iovlen = 1, .msg_control = c.b, .msg_controllen = sizeof c.b };
	struct cmsghdr *h;
	int fd[4], i, n, w;

	n = recvmsg(sock, &m, MSG_CMSG_CLOEXEC);
	if(n <= 0){
		printf("p9wl is gone\n");
		exit(1);
	}
	b[n] = 0;
	if((h = CMSG_FIRSTHDR(&m)) != NULL){
		n = (h->cmsg_len - CMSG_LEN(0))/sizeof(int);
		memcpy(fd, CMSG_DATA(h), n*sizeof(int));
		for(i = 0; i < n; i++)
			close(fd[i]);
	}
	if(strncmp(b, "buf ", 4) == 0 || strncmp(b, "sbuf ", 5) == 0 || strncmp(b, "tree ", 5) == 0
	|| strncmp(b, "dmg ", 4) == 0 || strncmp(b, "sdmg ", 5) == 0 || strncmp(b, "free ", 5) == 0)
		return;
	if(sscanf(b, "new %d", &w) == 1){
		win = w;
		p9wm("size %d 400 300 120 0", w);
	}
	say("p9wm hears: %s", b);
}

/* Until nothing has come for a while. */
static void
settle(void)
{
	for(;;){
		struct pollfd p[2] = { { sock, POLLIN }, { wl_display_get_fd(dpy), POLLIN } };
		while(wl_display_prepare_read(dpy) != 0)
			wl_display_dispatch_pending(dpy);
		wl_display_flush(dpy);
		if(poll(p, 2, 150) <= 0){
			wl_display_cancel_read(dpy);
			return;
		}
		if(p[1].revents)
			wl_display_read_events(dpy);
		else
			wl_display_cancel_read(dpy);
		if(wl_display_dispatch_pending(dpy) < 0){
			printf("the program is gone: %s\n", strerror(errno));
			exit(1);
		}
		if(p[0].revents)
			hear();
	}
}

static int id(void *a, void *of, int n) { void **p = of; int i; for(i = 0; i < n; i++) if(p[i] == a) return i; return -1; }

#define N (void)
static void ttitle(void *d, struct zwlr_foreign_toplevel_handle_v1 *h, const char *s) { if(*s) say("task %d title %s", id(h, task, ntask), s); }
static void tapp(void *d, struct zwlr_foreign_toplevel_handle_v1 *h, const char *s) { if(*s) say("task %d app %s", id(h, task, ntask), s); }
static void tenter(void *d, struct zwlr_foreign_toplevel_handle_v1 *h, struct wl_output *o) { say("task %d on a monitor", id(h, task, ntask)); }
static void tleave(void *d, struct zwlr_foreign_toplevel_handle_v1 *h, struct wl_output *o) { say("task %d leaves it", id(h, task, ntask)); }
static int state[8];
static void tstate(void *d, struct zwlr_foreign_toplevel_handle_v1 *h, struct wl_array *a) { uint32_t *p; int s = 0; wl_array_for_each(p, a) s |= 1<<*p; state[id(h, task, ntask)] = s; }
static void tdone(void *d, struct zwlr_foreign_toplevel_handle_v1 *h) { say("task %d done, state %d", id(h, task, ntask), state[id(h, task, ntask)]); }
static void tclosed(void *d, struct zwlr_foreign_toplevel_handle_v1 *h) { say("task %d closed", id(h, task, ntask)); }
static void tparent(void *d, struct zwlr_foreign_toplevel_handle_v1 *h, struct zwlr_foreign_toplevel_handle_v1 *p) { }
static const struct zwlr_foreign_toplevel_handle_v1_listener tl = { ttitle, tapp, tenter, tleave, tstate, tdone, tclosed, tparent };
static void mtask(void *d, struct zwlr_foreign_toplevel_manager_v1 *m, struct zwlr_foreign_toplevel_handle_v1 *h) { task[ntask++] = h; zwlr_foreign_toplevel_handle_v1_add_listener(h, &tl, NULL); }
static void mfin(void *d, struct zwlr_foreign_toplevel_manager_v1 *m) { }
static const struct zwlr_foreign_toplevel_manager_v1_listener ml = { mtask, mfin };

static void wid(void *d, struct ext_workspace_handle_v1 *h, const char *s) { say("space %d id %s", id(h, space, nspace), s); }
static void wname(void *d, struct ext_workspace_handle_v1 *h, const char *s) { say("space %d name %s", id(h, space, nspace), s); }
static void wat(void *d, struct ext_workspace_handle_v1 *h, struct wl_array *a) { say("space %d at %d", id(h, space, nspace), a->size ? *(int*)a->data : -1); }
static void wstate(void *d, struct ext_workspace_handle_v1 *h, uint32_t s) { say("space %d state %d", id(h, space, nspace), s); }
static void wcaps(void *d, struct ext_workspace_handle_v1 *h, uint32_t s) { say("space %d may %d", id(h, space, nspace), s); }
static void wgone(void *d, struct ext_workspace_handle_v1 *h) { say("space removed"); }
static const struct ext_workspace_handle_v1_listener wl = { wid, wname, wat, wstate, wcaps, wgone };
static void gcaps(void *d, struct ext_workspace_group_handle_v1 *g, uint32_t c) { }
static void genter(void *d, struct ext_workspace_group_handle_v1 *g, struct wl_output *o) { say("group on a monitor"); }
static void gleave(void *d, struct ext_workspace_group_handle_v1 *g, struct wl_output *o) { say("group leaves it"); }
static void gwin(void *d, struct ext_workspace_group_handle_v1 *g, struct ext_workspace_handle_v1 *w) { say("group has space %d", id(w, space, nspace)); }
static void gwout(void *d, struct ext_workspace_group_handle_v1 *g, struct ext_workspace_handle_v1 *w) { }
static void ggone(void *d, struct ext_workspace_group_handle_v1 *g) { }
static const struct ext_workspace_group_handle_v1_listener gl = { gcaps, genter, gleave, gwin, gwout, ggone };
static void sgroup(void *d, struct ext_workspace_manager_v1 *m, struct ext_workspace_group_handle_v1 *g) { ext_workspace_group_handle_v1_add_listener(g, &gl, NULL); }
static void sspace(void *d, struct ext_workspace_manager_v1 *m, struct ext_workspace_handle_v1 *w) { space[nspace++] = w; ext_workspace_handle_v1_add_listener(w, &wl, NULL); }
static void sdone(void *d, struct ext_workspace_manager_v1 *m) { }
static void sfin(void *d, struct ext_workspace_manager_v1 *m) { }
static const struct ext_workspace_manager_v1_listener sl = { sgroup, sspace, sdone, sfin };

static void penter(void *d, struct wl_pointer *p, uint32_t n, struct wl_surface *s, wl_fixed_t x, wl_fixed_t y) { enterserial = n; say("enter %d %d", x>>8, y>>8); }
static void pleave(void *d, struct wl_pointer *p, uint32_t n, struct wl_surface *s) { say("leave"); }
static void pmotion(void *d, struct wl_pointer *p, uint32_t t, wl_fixed_t x, wl_fixed_t y) { say("at %d %d", x>>8, y>>8); }
static void pbutton(void *d, struct wl_pointer *p, uint32_t n, uint32_t t, uint32_t b, uint32_t s) { serial = n; say("button %d %d", b, s); }
static void paxis(void *d, struct wl_pointer *p, uint32_t t, uint32_t a, wl_fixed_t v) { }
static const struct wl_pointer_listener pl = { penter, pleave, pmotion, pbutton, paxis };
static void kmap(void *d, struct wl_keyboard *k, uint32_t f, int fd, uint32_t n) { close(fd); }
static void kenter(void *d, struct wl_keyboard *k, uint32_t n, struct wl_surface *s, struct wl_array *a) { say("keyboard"); }
static void kleave(void *d, struct wl_keyboard *k, uint32_t n, struct wl_surface *s) { say("no keyboard"); }
static void kkey(void *d, struct wl_keyboard *k, uint32_t n, uint32_t t, uint32_t c, uint32_t s) { }
static void kmods(void *d, struct wl_keyboard *k, uint32_t n, uint32_t a, uint32_t b, uint32_t c, uint32_t g) { }
static const struct wl_keyboard_listener kl = { kmap, kenter, kleave, kkey, kmods };

static void omime(void *d, struct wl_data_offer *o, const char *m) { if(strcmp(m, "text/plain") == 0) hastext = 1; if(strcmp(m, "image/png") == 0) haspng = 1; }
static const struct wl_data_offer_listener ol = { omime };
static void dsoffer(void *d, struct wl_data_device *v, struct wl_data_offer *o) { hastext = haspng = 0; wl_data_offer_add_listener(o, &ol, NULL); }
static void denter(void *d, struct wl_data_device *v, uint32_t n, struct wl_surface *s, wl_fixed_t x, wl_fixed_t y, struct wl_data_offer *o) { say("drag enters at %d %d%s", x>>8, y>>8, o ? ", an offer" : ""); }
static void dleave(void *d, struct wl_data_device *v) { if(!quiet) printf("(drag leaves)\n"); }
static void dmotion(void *d, struct wl_data_device *v, uint32_t t, wl_fixed_t x, wl_fixed_t y) { say("drag at %d %d", x>>8, y>>8); }
static void ddrop(void *d, struct wl_data_device *v) { say("dropped"); }
static void dsel(void *d, struct wl_data_device *v, struct wl_data_offer *o) { offer = o; }
static const struct wl_data_device_listener dl = { dsoffer, denter, dleave, dmotion, ddrop, dsel };
static void starget(void *d, struct wl_data_source *s, const char *m) { }
static void ssend(void *d, struct wl_data_source *s, const char *m, int fd) { if(write(fd, d, strlen(d)) < 0) perror("write"); close(fd); }
static void scancel(void *d, struct wl_data_source *s) { say("copy of \"%s\" is old", (char*)d); wl_data_source_destroy(s); }
static const struct wl_data_source_listener srcl = { starget, ssend, scancel };

static void ping(void *d, struct xdg_wm_base *w, uint32_t n) { xdg_wm_base_pong(w, n); }
static const struct xdg_wm_base_listener wml = { ping };
static int cw, ch, max, act, full;
static void tconf(void *d, struct xdg_toplevel *t, int32_t w, int32_t h, struct wl_array *a) { uint32_t *p; max = act = full = 0; wl_array_for_each(p, a) { max |= *p == 1; full |= *p == 2; act |= *p == 4; } cw = w; ch = h; }
static void tclose(void *d, struct xdg_toplevel *t) { say("close"); }
static const struct xdg_toplevel_listener topl = { tconf, tclose };
static void xconf(void *d, struct xdg_surface *x, uint32_t n) { say("size %d %d max %d full %d active %d", cw, ch, max, full, act); xdg_surface_ack_configure(x, n); }
static const struct xdg_surface_listener xl = { xconf };
static void decomode(void *d, struct zxdg_toplevel_decoration_v1 *o, uint32_t m) { static uint32_t old; if(m != old) say("title bar: %s", m == 1 ? "ours" : "p9wm's"); old = m; }
static const struct zxdg_toplevel_decoration_v1_listener decol = { decomode };

static void
global(void *d, struct wl_registry *r, uint32_t n, const char *i, uint32_t v)
{
	if(strcmp(i, "wl_compositor") == 0) comp = wl_registry_bind(r, n, &wl_compositor_interface, 4);
	if(strcmp(i, "wl_output") == 0){ wl_registry_bind(r, n, &wl_output_interface, 2); say("a monitor"); }
	if(strcmp(i, "wl_shm") == 0) shm = wl_registry_bind(r, n, &wl_shm_interface, 1);
	if(strcmp(i, "wl_seat") == 0) seat = wl_registry_bind(r, n, &wl_seat_interface, 1);
	if(strcmp(i, "wl_data_device_manager") == 0) ddm = wl_registry_bind(r, n, &wl_data_device_manager_interface, 1);
	if(strcmp(i, "xdg_wm_base") == 0){ wm = wl_registry_bind(r, n, &xdg_wm_base_interface, 2); xdg_wm_base_add_listener(wm, &wml, NULL); }
	if(strcmp(i, "zxdg_decoration_manager_v1") == 0) decos = wl_registry_bind(r, n, &zxdg_decoration_manager_v1_interface, 1);
	if(strcmp(i, "wp_cursor_shape_manager_v1") == 0) shapes = wl_registry_bind(r, n, &wp_cursor_shape_manager_v1_interface, 1);
	if(strcmp(i, "zwlr_foreign_toplevel_manager_v1") == 0){ tasks = wl_registry_bind(r, n, &zwlr_foreign_toplevel_manager_v1_interface, 3); zwlr_foreign_toplevel_manager_v1_add_listener(tasks, &ml, NULL); }
	if(strcmp(i, "ext_workspace_manager_v1") == 0){ spaces = wl_registry_bind(r, n, &ext_workspace_manager_v1_interface, 1); ext_workspace_manager_v1_add_listener(spaces, &sl, NULL); }
}
static void gone(void *d, struct wl_registry *r, uint32_t n) { say("a global goes"); }
static const struct wl_registry_listener rl = { global, gone };

static void
draw(int w, int h)
{
	struct wl_shm_pool *p;
	struct wl_buffer *b;
	int fd;

	fd = memfd_create("desktest", MFD_CLOEXEC);
	if(ftruncate(fd, 4*w*h) < 0)
		exit(1);
	p = wl_shm_create_pool(shm, fd, 4*w*h);
	b = wl_shm_pool_create_buffer(p, 0, w, h, 4*w, WL_SHM_FORMAT_XRGB8888);
	wl_shm_pool_destroy(p);
	close(fd);
	wl_surface_attach(surf, b, 0, 0);
	wl_surface_damage(surf, 0, 0, w, h);
	wl_surface_commit(surf);
}

static void
paste(const char *mime)
{
	static char b[1<<20];
	unsigned sum;
	int p[2], n, k, i;

	settle();
	say("offered:%s%s%s", offer == NULL ? " nothing" : "", offer && hastext ? " text" : "", offer && haspng ? " png" : "");
	if(offer == NULL || pipe2(p, O_CLOEXEC) < 0)
		return;
	wl_data_offer_receive(offer, mime, p[1]);
	close(p[1]);
	wl_display_flush(dpy);
	for(n = 0; n < (int)sizeof b; n += k){
		struct pollfd f = { p[0], POLLIN };
		if(poll(&f, 1, 2000) <= 0 || (k = read(p[0], b+n, sizeof b - n)) <= 0)
			break;
	}
	close(p[0]);
	for(sum = i = 0; i < n; i++)
		sum = sum*31 + (unsigned char)b[i];
	say("pasted %d bytes, sum %u%s%.*s", n, sum, n < 99 ? ": " : "", n < 99 ? n : 0, b);
}

static struct wl_data_source*
copy(char *text)
{
	struct wl_data_source *s;

	s = wl_data_device_manager_create_data_source(ddm);
	wl_data_source_add_listener(s, &srcl, text);
	wl_data_source_offer(s, "text/plain");
	wl_data_device_set_selection(dev, s, serial);
	return s;
}

static void step(const char *s) { settle(); say("-- %s", s); }

int
main(int argc, char **argv)
{
	struct sockaddr_un a = { AF_UNIX };
	struct zxdg_toplevel_decoration_v1 *deco;
	struct wp_cursor_shape_device_v1 *shape;
	struct wl_data_source *s;
	char name[64], file[128];
	int l, p[2], n, i;
	pid_t pid;
	FILE *f;

	if(argc != 3){
		fprintf(stderr, "usage: desktest P9WL DIR\n");
		return 2;
	}
	signal(SIGPIPE, SIG_IGN);
	snprintf(a.sun_path, sizeof a.sun_path, "%s/sock", argv[2]);
	unlink(a.sun_path);
	l = socket(AF_UNIX, SOCK_SEQPACKET|SOCK_CLOEXEC, 0);
	if(bind(l, (struct sockaddr*)&a, sizeof a) < 0 || listen(l, 1) < 0 || pipe(p) < 0)
		return 1;
	if((pid = fork()) == 0){
		dup2(p[1], 1);
		close(p[0]);
		close(p[1]);
		execl(argv[1], "p9wl", a.sun_path, NULL);
		_exit(1);
	}
	close(p[1]);
	sock = accept4(l, NULL, NULL, SOCK_CLOEXEC);
	p9wm("outs 1");
	p9wm("out one 0 0 800 600 120");
	if((n = read(p[0], name, sizeof name - 1)) <= 1)
		return 1;
	name[n-1] = 0;
	if((dpy = wl_display_connect(name)) == NULL)
		return 1;
	wl_registry_add_listener(wl_display_get_registry(dpy), &rl, NULL);
	settle();
	ptr = wl_seat_get_pointer(seat);
	wl_pointer_add_listener(ptr, &pl, NULL);
	kbd = wl_seat_get_keyboard(seat);
	wl_keyboard_add_listener(kbd, &kl, NULL);
	dev = wl_data_device_manager_get_data_device(ddm, seat);
	wl_data_device_add_listener(dev, &dl, NULL);

	step("a desktop of 3");
	p9wm("desk 3 1");
	step("a window that wants to be large");
	surf = wl_compositor_create_surface(comp);
	xs = xdg_wm_base_get_xdg_surface(wm, surf);
	xdg_surface_add_listener(xs, &xl, NULL);
	top = xdg_surface_get_toplevel(xs);
	xdg_toplevel_add_listener(top, &topl, NULL);
	xdg_toplevel_set_title(top, "a window");
	xdg_toplevel_set_app_id(top, "org.test");
	xdg_toplevel_set_maximized(top);
	deco = zxdg_decoration_manager_v1_get_toplevel_decoration(decos, top);
	zxdg_toplevel_decoration_v1_add_listener(deco, &decol, NULL);
	wl_surface_commit(surf);
	step("its own size");
	draw(320, 240);
	step("asks");
	p9wm("focus %d 0", win);
	xdg_toplevel_set_minimized(top); settle();
	xdg_toplevel_move(top, seat, 1); settle();
	xdg_toplevel_resize(top, seat, 1, 1); settle();
	xdg_toplevel_unset_maximized(top); settle();
	xdg_toplevel_set_fullscreen(top, NULL); settle();
	p9wm("full %d 1", win); settle();
	p9wm("full %d 0", win);

	step("a taskbar");
	p9wm("task 5 0 4 0 a term");
	p9wm("task 6 %d 1 0 p9wl a window", win);
	settle();
	step("a taskbar's list changes");
	p9wm("task 5 0 2 0 a term"); settle();
	p9wm("task 5 0 2 0 a term"); settle();
	p9wm("task 5 0 2 -1 another"); settle();
	p9wm("task 6 %d 0 0 p9wl a window", win);
	step("what it asks");
	for(i = 0; i < ntask; i++){
		zwlr_foreign_toplevel_handle_v1_activate(task[i], seat); settle();
		zwlr_foreign_toplevel_handle_v1_set_maximized(task[i]); settle();
		zwlr_foreign_toplevel_handle_v1_unset_maximized(task[i]); settle();
		zwlr_foreign_toplevel_handle_v1_set_minimized(task[i]); settle();
		zwlr_foreign_toplevel_handle_v1_unset_minimized(task[i]); settle();
		zwlr_foreign_toplevel_handle_v1_set_fullscreen(task[i], NULL); settle();
		zwlr_foreign_toplevel_handle_v1_unset_fullscreen(task[i]); settle();
		zwlr_foreign_toplevel_handle_v1_close(task[i]); settle();
	}
	p9wm("untask 5");
	step("a pager");
	ext_workspace_handle_v1_activate(space[2]);
	ext_workspace_manager_v1_commit(spaces); settle();
	p9wm("desk 3 3");

	step("the snarf");
	p9wm("snarf from p9wm");
	paste("text/plain");
	step("a picture");
	snprintf(file, sizeof file, "%s/pic", argv[2]);
	f = fopen(file, "w");
	for(i = 0; i < 300000; i++)
		putc(i*7 ^ i>>8, f);
	fclose(f);
	p9wm("image %s", file);
	paste("image/png");
	p9wm("snarf after it");
	paste("text/plain");
	step("copied");
	p9wm("mouse %d 50 60 0 1", win); settle();
	p9wm("mouse %d 50 60 1 2", win);
	p9wm("mouse %d 50 60 0 3", win); settle();
	s = copy("mine"); settle();
	p9wm("snarf mine"); settle();
	step("again, by the same click");
	s = copy("mine too");
	step("its source goes");
	wl_data_source_destroy(s);
	paste("text/plain");
	copy("the last");
	step("p9wm has another");
	p9wm("snarf newer");
	paste("text/plain");

	step("a drag, the program's own business");
	p9wm("mouse %d 50 60 1 4", win); settle();
	wl_data_device_start_drag(dev, NULL, surf, NULL, serial); settle();
	p9wm("mouse %d 70 80 1 5", win); settle();
	p9wm("mouse %d 71 81 1 6", win); settle();
	p9wm("drop 1"); settle();
	p9wm("mouse %d 72 82 0 7", win); settle();
	step("another, dropped nowhere");
	p9wm("mouse %d 72 82 1 8", win); settle();
	wl_data_device_start_drag(dev, NULL, surf, NULL, serial); settle();
	p9wm("mouse %d 70 80 1 9", win); settle();
	p9wm("mouse 0 0 0 0 10"); settle();
	p9wm("drop 0"); settle();
	p9wm("mouse %d 10 10 0 11", win);

	step("other monitors");
	p9wm("outs 2");
	p9wm("out one 0 0 800 600 120");
	p9wm("out two 800 0 800 600 180");
	settle();
	p9wm("task 6 %d 0 1 p9wl a window", win);
	step("a window ends");
	p9wm("untask 6"); settle();
	zxdg_toplevel_decoration_v1_destroy(deco);
	xdg_toplevel_destroy(top);
	xdg_surface_destroy(xs);
	wl_surface_destroy(surf);
	settle();
	if(shapes){		/* p9wl has none of this */
		printf("== cursors by name\n");
		surf = wl_compositor_create_surface(comp);
		xs = xdg_wm_base_get_xdg_surface(wm, surf);
		xdg_surface_add_listener(xs, &xl, NULL);
		top = xdg_surface_get_toplevel(xs);
		xdg_toplevel_add_listener(top, &topl, NULL);
		quiet = 1;
		wl_surface_commit(surf); settle();
		draw(400, 300); settle();
		p9wm("mouse %d 10 10 0 12", win); settle();
		quiet = 0;
		shape = wp_cursor_shape_manager_v1_get_pointer(shapes, ptr);
		wp_cursor_shape_device_v1_set_shape(shape, enterserial, WP_CURSOR_SHAPE_DEVICE_V1_SHAPE_TEXT); settle();
		wp_cursor_shape_device_v1_set_shape(shape, enterserial, WP_CURSOR_SHAPE_DEVICE_V1_SHAPE_COL_RESIZE); settle();
		wp_cursor_shape_device_v1_set_shape(shape, enterserial, WP_CURSOR_SHAPE_DEVICE_V1_SHAPE_DEFAULT); settle();
		if(wl_display_get_error(dpy) != 0)
			printf("an error\n");
	}
	kill(pid, SIGTERM);
	return 0;
}
