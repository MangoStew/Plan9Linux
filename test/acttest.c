/* For step38-activate.sh: a window that wants to come to the front.
 * acttest NAME: on stdin, a line each:
 *	use T		it asks with token T
 *	own		it gets a token of its own, and asks with that
 *	get		it gets one, and prints it */
#define _GNU_SOURCE
#include <poll.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mman.h>
#include <unistd.h>
#include <wayland-client.h>
#include "xdg.h"
#include "act.h"

static struct wl_compositor *comp;
static struct wl_shm *shm;
static struct xdg_wm_base *base;
static struct xdg_activation_v1 *act;
static int ready;
static char token[256];

#define BIND(var, iface, v) if(strcmp(i, iface.name) == 0) var = wl_registry_bind(r, name, &iface, v)
static void
global(void *u, struct wl_registry *r, uint32_t name, const char *i, uint32_t v)
{
	BIND(comp, wl_compositor_interface, 4);
	BIND(shm, wl_shm_interface, 1);
	BIND(base, xdg_wm_base_interface, 1);
	BIND(act, xdg_activation_v1_interface, 1);
}
static void gone(void *u, struct wl_registry *r, uint32_t name) { }
static const struct wl_registry_listener reg = { global, gone };
static void conf(void *u, struct xdg_surface *x, uint32_t n) { xdg_surface_ack_configure(x, n); ready = 1; }
static const struct xdg_surface_listener xl = { conf };
static void tconf(void *u, struct xdg_toplevel *t, int32_t w, int32_t h, struct wl_array *a) { }
static void tclose(void *u, struct xdg_toplevel *t) { exit(0); }
static const struct xdg_toplevel_listener tl = { tconf, tclose };
static void done(void *u, struct xdg_activation_token_v1 *t, const char *s) { snprintf(token, sizeof token, "%s", s); }
static const struct xdg_activation_token_v1_listener al = { done };

int
main(int argc, char **argv)
{
	struct wl_display *d = wl_display_connect(NULL);
	struct wl_surface *s;
	struct xdg_surface *x;
	struct xdg_toplevel *t;
	struct xdg_activation_token_v1 *k;
	struct wl_shm_pool *p;
	struct pollfd fds[2];
	char buf[300];
	int fd;

	if(d == NULL || argc != 2)
		return 1;
	wl_registry_add_listener(wl_display_get_registry(d), &reg, NULL);
	wl_display_roundtrip(d);
	if(!comp || !shm || !base || !act)
		return 1;
	s = wl_compositor_create_surface(comp);
	x = xdg_wm_base_get_xdg_surface(base, s);
	xdg_surface_add_listener(x, &xl, NULL);
	t = xdg_surface_get_toplevel(x);
	xdg_toplevel_add_listener(t, &tl, NULL);
	xdg_toplevel_set_title(t, argv[1]);
	wl_surface_commit(s);
	while(!ready && wl_display_dispatch(d) >= 0)
		;
	fd = memfd_create("act", MFD_CLOEXEC);
	ftruncate(fd, 4*100*100);
	p = wl_shm_create_pool(shm, fd, 4*100*100);
	wl_surface_attach(s, wl_shm_pool_create_buffer(p, 0, 100, 100, 400, WL_SHM_FORMAT_XRGB8888), 0, 0);
	wl_surface_commit(s);
	fds[0] = (struct pollfd){ wl_display_get_fd(d), POLLIN, 0 };
	fds[1] = (struct pollfd){ 0, POLLIN, 0 };
	for(;;){
		wl_display_dispatch_pending(d);
		wl_display_flush(d);
		if(poll(fds, 2, -1) < 0)
			return 1;
		if(fds[0].revents && wl_display_dispatch(d) < 0)
			return 1;
		if(!fds[1].revents)
			continue;
		if(fgets(buf, sizeof buf, stdin) == NULL)	/* one line at a time, please */
			return 0;
		buf[strcspn(buf, "\n")] = 0;
		if(strncmp(buf, "use ", 4) == 0)
			snprintf(token, sizeof token, "%s", buf+4);
		else{
			token[0] = 0;
			k = xdg_activation_v1_get_activation_token(act);
			xdg_activation_token_v1_add_listener(k, &al, NULL);
			xdg_activation_token_v1_commit(k);
			while(token[0] == 0 && wl_display_dispatch(d) >= 0)
				;
			xdg_activation_token_v1_destroy(k);
		}
		if(strcmp(buf, "get") != 0)
			xdg_activation_v1_activate(act, token, s);
		wl_display_roundtrip(d);
		printf("%s\n", strcmp(buf, "get") == 0 ? token : "asked");
		fflush(stdout);
	}
}
