/*
 * What desktops such as XFCE need beyond windows and bars: xdg-output (always
 * there), and, once p9wm's policy says that it is a desktop's ("desk"), a list
 * of all windows for taskbars (wlr-foreign-toplevel-management) and one of the
 * workspaces for pagers (ext-workspace). Plan 9 windows are in them too.
 * What a taskbar wants done goes to p9wm as "ask"; the policy decides.
 */
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <wayland-server.h>
#include "xdg-output.h"
#include "foreign-toplevel.h"
#include "ext-workspace.h"
#include "p9wl.h"

int desks;
static int desk;		/* the one shown, from 1 */

typedef struct Task Task;
struct Task {
	int id;			/* p9wm's window */
	int state;		/* bits: 1<<ZWLR_FOREIGN_TOPLEVEL_HANDLE_V1_STATE_* */
	Out *out;
	char *title, *app;
	struct wl_list link, handles;
};

#define LIST(l) static struct wl_list l = { &l, &l }
LIST(tasks);
LIST(taskmgrs);			/* resources, as the rest */
LIST(deskmgrs);
LIST(groups);			/* data: the manager */
LIST(spaces);			/* data: the number */

/* ---- xdg-output ---- */

static const struct zxdg_output_v1_interface xdgout_impl = { destroyreq };

static void
xo_get(struct wl_client *c, struct wl_resource *r, uint32_t id, struct wl_resource *out)
{
	Out *o = wl_resource_get_user_data(out);
	int v = wl_resource_get_version(r);

	r = mkres(c, &zxdg_output_v1_interface, v, id, &xdgout_impl, NULL, NULL);
	if(r == NULL)
		return;
	zxdg_output_v1_send_logical_position(r, o->lx, o->ly);
	zxdg_output_v1_send_logical_size(r, o->lw, o->lh);
	if(v >= ZXDG_OUTPUT_V1_NAME_SINCE_VERSION)
		zxdg_output_v1_send_name(r, o->name);
	if(v < 3)
		zxdg_output_v1_send_done(r);
	else if(wl_resource_get_version(out) >= WL_OUTPUT_DONE_SINCE_VERSION)
		wl_output_send_done(out);
}

const struct zxdg_output_manager_v1_interface xdgoutmgr_impl = { destroyreq, xo_get };

/* ---- windows ---- */

#define ASK(fn, what) \
	static void fn(struct wl_client *c, struct wl_resource *r) \
	{ Task *t = wl_resource_get_user_data(r); (void)c; if(t) tell("ask 0 %d " what, t->id); }
ASK(h_max, "max 1")
ASK(h_unmax, "max 0")
ASK(h_min, "min 1")
ASK(h_unmin, "min 0")
ASK(h_close, "close")
ASK(h_unfull, "full 0")
ASK(activate, "activate")
ASK(full, "full 1")
static void h_activate(struct wl_client *c, struct wl_resource *r, struct wl_resource *seat) { (void)seat; activate(c, r); }
static void h_full(struct wl_client *c, struct wl_resource *r, struct wl_resource *out) { (void)out; full(c, r); }
static void h_rect(struct wl_client *c, struct wl_resource *r, struct wl_resource *s, int32_t x, int32_t y, int32_t w, int32_t h)
{ (void)c; (void)r; (void)s; (void)x; (void)y; (void)w; (void)h; }

static const struct zwlr_foreign_toplevel_handle_v1_interface handle_impl = {
	.set_maximized = h_max, .unset_maximized = h_unmax, .set_minimized = h_min, .unset_minimized = h_unmin,
	.activate = h_activate, .close = h_close, .set_rectangle = h_rect, .destroy = destroyreq,
	.set_fullscreen = h_full, .unset_fullscreen = h_unfull,
};

static void
enter(struct wl_resource *h, Out *o, int in)
{
	struct wl_resource *r;

	if(o)
		wl_resource_for_each(r, &o->res)
			if(wl_resource_get_client(r) == wl_resource_get_client(h))
				(in ? zwlr_foreign_toplevel_handle_v1_send_output_enter :
					zwlr_foreign_toplevel_handle_v1_send_output_leave)(h, r);
}

static void
tellhandle(struct wl_resource *h, Task *t)
{
	struct wl_array a;
	uint32_t i, *p;

	zwlr_foreign_toplevel_handle_v1_send_title(h, t->title);
	zwlr_foreign_toplevel_handle_v1_send_app_id(h, t->app);
	wl_array_init(&a);
	for(i = 0; i < 4; i++)
		if((t->state & 1<<i) && (i < 3 || wl_resource_get_version(h) >= 2)
		&& (p = wl_array_add(&a, sizeof *p)) != NULL)
			*p = i;
	zwlr_foreign_toplevel_handle_v1_send_state(h, &a);
	wl_array_release(&a);
	zwlr_foreign_toplevel_handle_v1_send_done(h);
}

/* Tell the client of m about t. */
static void
mkhandle(struct wl_resource *m, Task *t)
{
	struct wl_resource *h;

	h = mkres(wl_resource_get_client(m), &zwlr_foreign_toplevel_handle_v1_interface,
		wl_resource_get_version(m), 0, &handle_impl, t, unlinkres);
	if(h == NULL)
		return;
	wl_list_insert(&t->handles, wl_resource_get_link(h));
	zwlr_foreign_toplevel_manager_v1_send_toplevel(m, h);
	enter(h, t->out, 1);
	tellhandle(h, t);
}

static Task*
taskof(int id)
{
	Task *t;

	wl_list_for_each(t, &tasks, link)
		if(t->id == id)
			return t;
	return NULL;
}

static void
settask(int id, int state, Out *out, const char *title, const char *app)
{
	struct wl_resource *r;
	Task *t;
	int new;

	t = taskof(id);
	new = t == NULL;
	if(new){
		t = xcalloc(sizeof *t);
		t->id = id;
		wl_list_init(&t->handles);
		wl_list_insert(tasks.prev, &t->link);
	}else if(t->state == state && t->out == out && strcmp(t->title, title) == 0 && strcmp(t->app, app) == 0)
		return;
	wl_resource_for_each(r, &t->handles)
		if(t->out != out){
			enter(r, t->out, 0);
			enter(r, out, 1);
		}
	free(t->title);
	free(t->app);
	t->state = state;
	t->out = out;
	t->title = strdup(title);
	t->app = strdup(app);
	wl_resource_for_each(r, &t->handles)
		tellhandle(r, t);
	if(new)
		wl_resource_for_each(r, &taskmgrs)
			mkhandle(r, t);
}

static void
deltask(Task *t)
{
	struct wl_resource *h, *n;

	wl_resource_for_each_safe(h, n, &t->handles){
		zwlr_foreign_toplevel_handle_v1_send_closed(h);
		wl_resource_set_user_data(h, NULL);
		wl_list_remove(wl_resource_get_link(h));
		wl_list_init(wl_resource_get_link(h));
	}
	wl_list_remove(&t->link);
	free(t->title);
	free(t->app);
	free(t);
}

static void
tm_stop(struct wl_client *c, struct wl_resource *r)
{
	(void)c;
	zwlr_foreign_toplevel_manager_v1_send_finished(r);
	wl_resource_destroy(r);
}

static const struct zwlr_foreign_toplevel_manager_v1_interface taskmgr_impl = { tm_stop };

static void
bindtasks(struct wl_client *c, void *data, uint32_t v, uint32_t id)
{
	struct wl_resource *r;
	Task *t;

	(void)data;
	r = mkres(c, &zwlr_foreign_toplevel_manager_v1_interface, v, id, &taskmgr_impl, NULL, unlinkres);
	if(r == NULL)
		return;
	wl_list_insert(&taskmgrs, wl_resource_get_link(r));
	wl_list_for_each(t, &tasks, link)
		mkhandle(r, t);
}

/* ---- workspaces: one group of them, on all monitors ---- */

static void g_create(struct wl_client *c, struct wl_resource *r, const char *name) { (void)c; (void)r; (void)name; }
static void w_assign(struct wl_client *c, struct wl_resource *r, struct wl_resource *g) { (void)c; (void)r; (void)g; }

/* At once: a commit follows, and nothing else that could wait for it. */
static void
w_activate(struct wl_client *c, struct wl_resource *r)
{
	(void)c;
	tell("ask 0 0 workspace %d", (int)(intptr_t)wl_resource_get_user_data(r));
}

static const struct ext_workspace_group_handle_v1_interface group_impl = { g_create, destroyreq };
static const struct ext_workspace_handle_v1_interface space_impl = {
	.destroy = destroyreq, .activate = w_activate, .deactivate = nop, .assign = w_assign, .remove = nop,
};

static void
dm_stop(struct wl_client *c, struct wl_resource *r)
{
	struct wl_resource *g;

	(void)c;
	wl_resource_for_each(g, &groups)
		if(wl_resource_get_user_data(g) == r)
			wl_resource_set_user_data(g, NULL);
	ext_workspace_manager_v1_send_finished(r);
	wl_resource_destroy(r);
}

static const struct ext_workspace_manager_v1_interface deskmgr_impl = { .commit = nop, .stop = dm_stop };

static void
binddesks(struct wl_client *c, void *data, uint32_t v, uint32_t id)
{
	struct wl_resource *r, *g, *w, *o;
	struct wl_array at;
	uint32_t *p;
	char name[16];
	intptr_t i;

	(void)data;
	r = mkres(c, &ext_workspace_manager_v1_interface, v, id, &deskmgr_impl, NULL, unlinkres);
	if(r == NULL)
		return;
	wl_list_insert(&deskmgrs, wl_resource_get_link(r));
	g = mkres(c, &ext_workspace_group_handle_v1_interface, v, 0, &group_impl, r, unlinkres);
	if(g == NULL)
		return;
	wl_list_insert(&groups, wl_resource_get_link(g));
	ext_workspace_manager_v1_send_workspace_group(r, g);
	ext_workspace_group_handle_v1_send_capabilities(g, 0);
	for(i = 0; i < nout; i++)
		wl_resource_for_each(o, &outs[i]->res)
			if(wl_resource_get_client(o) == c)
				ext_workspace_group_handle_v1_send_output_enter(g, o);
	for(i = 1; i <= desks; i++){
		w = mkres(c, &ext_workspace_handle_v1_interface, v, 0, &space_impl, (void*)i, unlinkres);
		if(w == NULL)
			return;
		wl_list_insert(&spaces, wl_resource_get_link(w));
		ext_workspace_manager_v1_send_workspace(r, w);
		snprintf(name, sizeof name, "%d", (int)i);
		ext_workspace_handle_v1_send_id(w, name);
		ext_workspace_handle_v1_send_name(w, name);
		wl_array_init(&at);
		if((p = wl_array_add(&at, 2*sizeof *p)) != NULL){
			p[0] = i-1;
			p[1] = 0;
			ext_workspace_handle_v1_send_coordinates(w, &at);
		}
		wl_array_release(&at);
		ext_workspace_handle_v1_send_capabilities(w, EXT_WORKSPACE_HANDLE_V1_WORKSPACE_CAPABILITIES_ACTIVATE);
		ext_workspace_group_handle_v1_send_workspace_enter(g, w);
		ext_workspace_handle_v1_send_state(w, i == desk ? EXT_WORKSPACE_HANDLE_V1_STATE_ACTIVE : 0);
	}
	ext_workspace_manager_v1_send_done(r);
}

void
deskout(struct wl_resource *out)
{
	struct wl_client *c = wl_resource_get_client(out);
	struct wl_resource *g, *m, *h;
	Task *t;

	wl_list_for_each(t, &tasks, link)
		if(t->out == wl_resource_get_user_data(out))
			wl_resource_for_each(h, &t->handles)
				if(wl_resource_get_client(h) == c){
					zwlr_foreign_toplevel_handle_v1_send_output_enter(h, out);
					zwlr_foreign_toplevel_handle_v1_send_done(h);
				}
	wl_resource_for_each(g, &groups)
		if(wl_resource_get_client(g) == c
		&& (m = wl_resource_get_user_data(g)) != NULL){
			ext_workspace_group_handle_v1_send_output_enter(g, out);
			ext_workspace_manager_v1_send_done(m);
		}
}

static void
setdesk(int n, int now)
{
	struct wl_resource *r;

	if(desks == 0){
		desks = n;	/* and so it stays: clients have their list */
		wl_global_create(dpy, &zwlr_foreign_toplevel_manager_v1_interface, 3, NULL, bindtasks);
		wl_global_create(dpy, &ext_workspace_manager_v1_interface, 1, NULL, binddesks);
	}
	if(now == desk)
		return;
	desk = now;
	wl_resource_for_each(r, &spaces)
		ext_workspace_handle_v1_send_state(r, (intptr_t)wl_resource_get_user_data(r) == desk ?
			EXT_WORKSPACE_HANDLE_V1_STATE_ACTIVE : 0);
	wl_resource_for_each(r, &deskmgrs)
		ext_workspace_manager_v1_send_done(r);
}

int
deskrun(char *m)
{
	Task *t;
	int id, s, state, out, n;

	n = 0;
	if(sscanf(m, "desk %d %d", &s, &n) == 2 && s > 0 && s <= 32)
		setdesk(s, n);
	else if(sscanf(m, "task %d %d %d %d %n", &id, &s, &state, &out, &n) == 4 && n > 0){
		if(s && strncmp(m+n, "p9wl ", 5) == 0)	/* title() put it there */
			n += 5;
		settask(id, state, out >= 0 && out < nout ? outs[out] : NULL, m+n, s ? appid(s) : m+n);
		if(s)
			setmax(s, state & 1<<ZWLR_FOREIGN_TOPLEVEL_HANDLE_V1_STATE_MAXIMIZED);
	}else if(sscanf(m, "untask %d", &id) == 1){
		if((t = taskof(id)) != NULL)
			deltask(t);
	}else
		return 0;
	return 1;
}
