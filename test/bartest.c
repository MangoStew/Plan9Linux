/* For step7-wayland.sh: a bar or wallpaper of one colour, or a
 * menu: at the top, with the keyboard; k, i, return end it with 0, escape with 1.
 * half: a bar at the top that takes the mouse in its left half only.
 * bartest top|half|bottom|left|right|wall|menu SIZE ZONE RRGGBB */
#define _GNU_SOURCE
#include <stdint.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mman.h>
#include <unistd.h>
#include <wayland-client.h>
#define namespace name_space
#include "layer.h"
#undef namespace

static struct wl_compositor *comp;
static struct wl_shm *shm;
static struct zwlr_layer_shell_v1 *shell;
static struct wl_surface *surf;
static struct wl_seat *seat;
static uint32_t color;
static int half;

static void
global(void *d, struct wl_registry *r, uint32_t name, const char *i, uint32_t v)
{
	if(strcmp(i, "wl_compositor") == 0)
		comp = wl_registry_bind(r, name, &wl_compositor_interface, 4);
	if(strcmp(i, "wl_shm") == 0)
		shm = wl_registry_bind(r, name, &wl_shm_interface, 1);
	if(strcmp(i, "zwlr_layer_shell_v1") == 0)
		shell = wl_registry_bind(r, name, &zwlr_layer_shell_v1_interface, 4);
	if(strcmp(i, "wl_seat") == 0)
		seat = wl_registry_bind(r, name, &wl_seat_interface, 1);
}
static void gone(void *d, struct wl_registry *r, uint32_t name) { }
static const struct wl_registry_listener reg = { global, gone };

static void
configure(void *d, struct zwlr_layer_surface_v1 *l, uint32_t serial, uint32_t w, uint32_t h)
{
	int fd, i;
	uint32_t *p;
	struct wl_shm_pool *pool;

	zwlr_layer_surface_v1_ack_configure(l, serial);
	fd = memfd_create("bar", MFD_CLOEXEC);
	ftruncate(fd, 4*w*h);
	p = mmap(NULL, 4*w*h, PROT_READ|PROT_WRITE, MAP_SHARED, fd, 0);
	for(i = 0; i < (int)(w*h); i++)
		p[i] = 0xFF000000 | color;
	munmap(p, 4*w*h);
	pool = wl_shm_create_pool(shm, fd, 4*w*h);
	wl_surface_attach(surf, wl_shm_pool_create_buffer(pool, 0, w, h, 4*w, WL_SHM_FORMAT_ARGB8888), 0, 0);
	wl_surface_damage(surf, 0, 0, w, h);
	if(half){
		struct wl_region *g = wl_compositor_create_region(comp);
		wl_region_add(g, 0, 0, w/2, h);
		wl_surface_set_input_region(surf, g);
		wl_region_destroy(g);
	}
	wl_surface_commit(surf);
	wl_shm_pool_destroy(pool);
	close(fd);
}
static void closed(void *d, struct zwlr_layer_surface_v1 *l) { exit(0); }
static const struct zwlr_layer_surface_v1_listener lst = { configure, closed };

static void
key(void *d, struct wl_keyboard *k, uint32_t serial, uint32_t t, uint32_t code, uint32_t down)
{
	static int n;	/* of "ki" typed */

	if(!down)
		return;
	switch(code){	/* evdev's */
	case 1: exit(1);
	case 28: if(n == 2) exit(0); break;
	case 37: n = 1; break;
	case 23: n = n == 1 ? 2 : 0; break;
	}
}
static void keymap(void *d, struct wl_keyboard *k, uint32_t f, int fd, uint32_t n) { close(fd); }
static void enter(void *d, struct wl_keyboard *k, uint32_t s, struct wl_surface *w, struct wl_array *a) { }
static void leave(void *d, struct wl_keyboard *k, uint32_t s, struct wl_surface *w) { }
static void mods(void *d, struct wl_keyboard *k, uint32_t s, uint32_t a, uint32_t b, uint32_t c, uint32_t g) { }
static const struct wl_keyboard_listener kbd = { keymap, enter, leave, key, mods };

int
main(int argc, char **argv)
{
	struct wl_display *dpy;
	struct zwlr_layer_surface_v1 *l;
	int size, wall;
	uint32_t a;

	if(argc != 5 || (dpy = wl_display_connect(NULL)) == NULL)
		return 1;
	wl_registry_add_listener(wl_display_get_registry(dpy), &reg, NULL);
	wl_display_roundtrip(dpy);
	size = atoi(argv[2]);
	color = strtoul(argv[4], NULL, 16);
	wall = strcmp(argv[1], "wall") == 0;
	half = strcmp(argv[1], "half") == 0;
	surf = wl_compositor_create_surface(comp);
	l = zwlr_layer_shell_v1_get_layer_surface(shell, surf, NULL,
		wall ? ZWLR_LAYER_SHELL_V1_LAYER_BACKGROUND : ZWLR_LAYER_SHELL_V1_LAYER_TOP, "bartest");
	/* all edges but the one opposite; top 1 bottom 2 left 4 right 8 */
	a = 15;
	if(half || strcmp(argv[1], "top") == 0 || strcmp(argv[1], "menu") == 0) a &= ~2;
	if(strcmp(argv[1], "bottom") == 0) a &= ~1;
	if(strcmp(argv[1], "left") == 0) a &= ~8;
	if(strcmp(argv[1], "right") == 0) a &= ~4;
	zwlr_layer_surface_v1_set_anchor(l, a);
	if(!wall)
		zwlr_layer_surface_v1_set_size(l, a == 13 || a == 14 ? 0 : size, a == 13 || a == 14 ? size : 0);
	zwlr_layer_surface_v1_set_exclusive_zone(l, atoi(argv[3]));
	if(strcmp(argv[1], "menu") == 0){
		zwlr_layer_surface_v1_set_keyboard_interactivity(l, 1);
		wl_keyboard_add_listener(wl_seat_get_keyboard(seat), &kbd, NULL);
	}
	zwlr_layer_surface_v1_add_listener(l, &lst, NULL);
	wl_surface_commit(surf);
	while(wl_display_dispatch(dpy) >= 0)
		;
	return 0;
}
