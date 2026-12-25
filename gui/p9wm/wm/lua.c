/*
 * The policy: Lua 5.4 in the core thread.
 *
 * Loads the embedded prelude (the wm.* helpers), then the user's
 * init.lua ($P9WM_INIT, else ~/.config/p9wm/init.lua), else the built-in
 * warren with its keys. Modules come from ~/.config/p9wm/ first, then the ones
 * built into p9wm (warren).
 *
 * The C side of the `wm` table:
 *	wm.req(s)		a core request (as /wm files use); reply or nil, err
 *	wm.menu(items, fn)	menu under the pointer while the button is held;
 *				fn(i) with the item number, or nil
 *	wm.sweep(fn, box)	sweep a rectangle; fn(x0, y0, x1, y1) or fn(nil)
 *	wm.pick(fn, onpress)	choose a window by clicking; fn(id) or fn(nil)
 *	wm.move(id), wm.edge(id)	drag-move / drag-resize while buttons stay down
 *	wm.log(s)
 *	wm.msec()		a clock, in milliseconds
 *	wm._wake(ms)		have wm._tick called then, or sooner
 * and the core calls wm._button, wm._key, wm._swipe, wm._place, wm._event, wm._tick (prelude.lua).
 */
#define _GNU_SOURCE
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>
#include <lua.h>
#include <lauxlib.h>
#include <lualib.h>
#include "p9wm.h"
#include "policy.h"

static lua_State *L;
static int builtinonly;		/* the user's init.lua failed at startup */
static int depth;		/* > 0 while Lua runs: no reload then */
static int reloadwanted;

static struct { char *name, *src; } mods[16];
static int nmods;

static char *evq[1024];
static int nev;

static int waking;		/* wm._tick is due */
static uint32_t wakeat;		/* then */

void
policy_addmodule(const char *name, const char *src)
{
	if(nmods == sizeof mods/sizeof mods[0])
		return;
	mods[nmods].name = strdup(name);
	mods[nmods].src = strdup(src);
	nmods++;
}

static const char*
module(const char *name)
{
	int i;

	for(i = 0; i < nmods; i++)
		if(strcmp(mods[i].name, name) == 0)
			return mods[i].src;
	return NULL;
}

/* ---- calling Lua ---- */

static int
traceback(lua_State *l)
{
	luaL_traceback(l, l, lua_tostring(l, 1), 1);
	return 1;
}

/* Call the function on top of the stack (below it: nothing of ours) with
 * nargs arguments, keeping nres results. 0 ok, -1 error (logged). */
static int
call(lua_State *l, int nargs, int nres)
{
	int base, r;

	base = lua_gettop(l) - nargs;
	lua_pushcfunction(l, traceback);
	lua_insert(l, base);
	depth++;
	r = lua_pcall(l, nargs, nres, base);
	depth--;
	lua_remove(l, base);
	if(r != LUA_OK){
		fprintf(stderr, "p9wm: lua: %s\n", lua_tostring(l, -1));
		lua_pop(l, 1);
		return -1;
	}
	return 0;
}

/* Push wm[name]; 0 if it isn't a function (stack unchanged). */
static int
hook(const char *name)
{
	if(L == NULL)
		return 0;
	lua_getglobal(L, "wm");
	if(!lua_istable(L, -1)){
		lua_pop(L, 1);
		return 0;
	}
	lua_getfield(L, -1, name);
	lua_remove(L, -2);
	if(!lua_isfunction(L, -1)){
		lua_pop(L, 1);
		return 0;
	}
	return 1;
}

int
policy_button(int id, char *where, int buttons, int mods, int x, int y)
{
	int r;

	if(!hook("_button"))
		return 0;
	lua_pushinteger(L, id);
	lua_pushstring(L, where);
	lua_pushinteger(L, buttons);
	lua_pushinteger(L, mods);
	lua_pushinteger(L, x);
	lua_pushinteger(L, y);
	if(call(L, 6, 1) < 0)
		return 0;
	r = lua_toboolean(L, -1);
	lua_pop(L, 1);
	return r;
}

int
policy_key(int rune, int base, int mods)
{
	int r;

	if(!hook("_key"))
		return 0;
	lua_pushinteger(L, rune);
	lua_pushinteger(L, base);
	lua_pushinteger(L, mods);
	if(call(L, 3, 1) < 0)
		return 0;
	r = lua_toboolean(L, -1);
	lua_pop(L, 1);
	return r;
}

int
policy_swipe(int fingers, char *way, int mods)
{
	int r;

	if(!hook("_swipe"))
		return 0;
	lua_pushinteger(L, fingers);
	lua_pushstring(L, way);
	lua_pushinteger(L, mods);
	if(call(L, 3, 1) < 0)
		return 0;
	r = lua_toboolean(L, -1);
	lua_pop(L, 1);
	return r;
}

int
policy_place(int dx, int dy, int *x0, int *y0, int *x1, int *y1)
{
	int ok;

	if(!hook("_place"))
		return 0;
	lua_pushinteger(L, dx);
	lua_pushinteger(L, dy);
	if(call(L, 2, 4) < 0)
		return 0;
	ok = lua_isnumber(L, -4) && lua_isnumber(L, -3) && lua_isnumber(L, -2) && lua_isnumber(L, -1);
	if(ok){
		*x0 = lua_tonumber(L, -4);
		*y0 = lua_tonumber(L, -3);
		*x1 = lua_tonumber(L, -2);
		*y1 = lua_tonumber(L, -1);
	}
	lua_pop(L, 4);
	return ok;
}

void
policy_event(char *line)
{
	if(L == NULL)
		return;
	if(nev == sizeof evq/sizeof evq[0]){
		fprintf(stderr, "p9wm: lua: event queue full, dropping %s\n", line);
		return;
	}
	evq[nev++] = strdup(line);
}

int
policy_wait(void)
{
	int32_t d;

	if(!waking)
		return -1;
	d = wakeat - wm_msec();
	return d > 0 ? d : 0;
}

void
policy_pump(void)
{
	char *e, *err;
	int n;

	if(reloadwanted && depth == 0){
		reloadwanted = 0;
		if(policy_load(&err) < 0){
			fprintf(stderr, "p9wm: reload: %s\n", err);
			free(err);
		}
	}
	if(policy_wait() == 0){
		waking = 0;	/* _tick asks for the next */
		if(hook("_tick"))
			call(L, 0, 0);
	}
	/* events may cause events; stop a runaway policy */
	for(n = 0; nev > 0 && n < 1000; n++){
		e = evq[0];
		memmove(evq, evq+1, (nev-1)*sizeof evq[0]);
		nev--;
		if(hook("_event")){
			lua_pushstring(L, e);
			call(L, 1, 0);
		}
		free(e);
	}
}

void
policy_done(int ref, char *result)
{
	if(L == NULL || ref == 0)
		return;
	lua_rawgeti(L, LUA_REGISTRYINDEX, ref);
	luaL_unref(L, LUA_REGISTRYINDEX, ref);
	if(!lua_isfunction(L, -1)){
		lua_pop(L, 1);
		return;
	}
	if(result)
		lua_pushstring(L, result);
	else
		lua_pushnil(L);
	call(L, 1, 0);
}

/* ---- the C side of wm ---- */

static int
l_req(lua_State *l)
{
	char *r;

	r = core_request(luaL_checkstring(l, 1));
	if(r[0] == '!'){
		lua_pushnil(l);
		lua_pushstring(l, r+1);
		free(r);
		return 2;
	}
	lua_pushstring(l, r);
	free(r);
	return 1;
}

static int
ref(lua_State *l, int arg)
{
	luaL_checktype(l, arg, LUA_TFUNCTION);
	lua_pushvalue(l, arg);
	return luaL_ref(l, LUA_REGISTRYINDEX);
}

static int
l_menu(lua_State *l)
{
	char *items[64];
	int i, n, r, ok;

	luaL_checktype(l, 1, LUA_TTABLE);
	luaL_checktype(l, 2, LUA_TFUNCTION);
	n = luaL_len(l, 1);
	if(n > 64)
		n = 64;
	for(i = 0; i < n; i++){
		lua_geti(l, 1, i+1);
		items[i] = strdup(luaL_tolstring(l, -1, NULL));
		lua_pop(l, 2);
	}
	r = ref(l, 2);
	ok = core_menu(items, n, r);
	for(i = 0; i < n; i++)
		free(items[i]);
	if(!ok)
		luaL_unref(l, LUA_REGISTRYINDEX, r);
	lua_pushboolean(l, ok);
	return 1;
}

static int
l_sweep(lua_State *l)
{
	int r, ok;

	r = ref(l, 1);
	ok = core_sweep(r, lua_toboolean(l, 2));
	if(!ok)
		luaL_unref(l, LUA_REGISTRYINDEX, r);
	lua_pushboolean(l, ok);
	return 1;
}

static int
l_pick(lua_State *l)
{
	int r, ok;

	r = ref(l, 1);
	ok = core_pick(r, lua_toboolean(l, 2));
	if(!ok)
		luaL_unref(l, LUA_REGISTRYINDEX, r);
	lua_pushboolean(l, ok);
	return 1;
}

static int
l_move(lua_State *l)
{
	lua_pushboolean(l, core_move(luaL_checkinteger(l, 1)));
	return 1;
}

static int
l_edge(lua_State *l)
{
	lua_pushboolean(l, core_edge(luaL_checkinteger(l, 1)));
	return 1;
}

static int
l_log(lua_State *l)
{
	fprintf(stderr, "p9wm: %s\n", luaL_checkstring(l, 1));
	return 0;
}

static int
l_msec(lua_State *l)
{
	static uint32_t last;
	static lua_Integer t;	/* wm_msec starts again after 49 days */
	uint32_t now;

	now = wm_msec();
	t += (uint32_t)(now - last);
	last = now;
	lua_pushinteger(l, t);
	return 1;
}

/* A new policy, or one that couldn't be loaded, may have left an earlier
 * time than the one that runs has asked for: a _tick too many does nothing. */
static int
l_wake(lua_State *l)
{
	lua_Integer ms;
	uint32_t t;

	ms = luaL_checkinteger(l, 1);
	ms = ms < 1 ? 1 : ms > 1<<30 ? 1<<30 : ms;
	t = wm_msec() + ms;
	if(!waking || (int32_t)(t - wakeat) < 0)
		wakeat = t;
	waking = 1;
	return 0;
}

static const luaL_Reg wmlib[] = {
	{"msec", l_msec},
	{"_wake", l_wake},
	{"req", l_req},
	{"menu", l_menu},
	{"sweep", l_sweep},
	{"pick", l_pick},
	{"move", l_move},
	{"edge", l_edge},
	{"log", l_log},
	{NULL, NULL},
};

/* package.searchers entry: modules built into p9wm */
static int
searcher(lua_State *l)
{
	const char *name, *src;

	name = luaL_checkstring(l, 1);
	src = module(name);
	if(src == NULL){
		lua_pushfstring(l, "no built-in module '%s'", name);
		return 1;
	}
	if(luaL_loadbuffer(l, src, strlen(src), name) != LUA_OK)
		return lua_error(l);
	lua_pushstring(l, name);
	return 2;
}

static char*
configdir(void)
{
	char *h, *s;

	if((h = getenv("XDG_CONFIG_HOME")) != NULL && h[0]){
		if(asprintf(&s, "%s/p9wm", h) < 0)
			return NULL;
		return s;
	}
	if((h = getenv("HOME")) == NULL)
		return NULL;
	if(asprintf(&s, "%s/.config/p9wm", h) < 0)
		return NULL;
	return s;
}

/* Run the prelude and the config in a new state. */
static int
setup(lua_State *n)
{
	const char *src, *init;
	char *dir, *path;
	int r;

	luaL_openlibs(n);
	luaL_newlib(n, wmlib);
	lua_setglobal(n, "wm");

	/* modules: ~/.config/p9wm/?.lua, then the built-in ones */
	dir = configdir();
	lua_getglobal(n, "package");
	if(dir){
		lua_pushfstring(n, "%s/?.lua;", dir);
		lua_getfield(n, -2, "path");
		lua_concat(n, 2);
		lua_setfield(n, -2, "path");
	}
	lua_getfield(n, -1, "searchers");
	lua_pushcfunction(n, searcher);
	lua_rawseti(n, -2, luaL_len(n, -2)+1);
	lua_pop(n, 2);

	src = module("prelude");
	if(src == NULL){
		free(dir);
		lua_pushstring(n, "no prelude built in");
		return -1;
	}
	if(luaL_loadbuffer(n, src, strlen(src), "=prelude") != LUA_OK || call(n, 0, 0) < 0){
		free(dir);
		if(lua_gettop(n) == 0)
			lua_pushstring(n, "prelude failed (see log)");
		return -1;
	}

	init = builtinonly ? NULL : getenv("P9WM_INIT");
	path = NULL;
	if(!builtinonly && (init == NULL || init[0] == 0)){
		if(dir && asprintf(&path, "%s/init.lua", dir) >= 0 && access(path, R_OK) == 0)
			init = path;
		else
			init = NULL;
	}
	free(dir);
	if(init){
		r = luaL_loadfile(n, init);
		fprintf(stderr, "p9wm: policy %s\n", init);
	}else{
		r = luaL_loadstring(n, "local e = require('warren'); e.keys(); e.start()");
		fprintf(stderr, "p9wm: policy warren (built in)\n");
	}
	free(path);
	if(r != LUA_OK)
		return -1;	/* message on the stack */
	if(call(n, 0, 0) < 0){
		lua_pushstring(n, "init failed (see log)");
		return -1;
	}
	return 0;
}

void
policy_start(void)
{
	char *err, *init;

	init = getenv("P9WM_INIT");
	if(init && strcmp(init, "none") == 0){
		fprintf(stderr, "p9wm: no policy\n");
		return;
	}
	if(policy_load(&err) == 0)
		return;
	fprintf(stderr, "p9wm: policy: %s; using the built-in warren\n", err);
	free(err);
	builtinonly = 1;
	if(policy_load(&err) < 0){
		fprintf(stderr, "p9wm: built-in policy: %s\n", err);
		free(err);
	}
	builtinonly = 0;	/* a reload tries init.lua again */
}

int
policy_load(char **err)
{
	lua_State *n;
	int i;

	char *init;

	init = getenv("P9WM_INIT");
	if(init && strcmp(init, "none") == 0)
		return 0;
	if(depth > 0){	/* called from Lua (wm.req "ctl reload"): later */
		reloadwanted = 1;
		return 0;
	}
	n = luaL_newstate();
	if(n == NULL){
		*err = strdup("out of memory");
		return -1;
	}
	if(setup(n) < 0){
		*err = strdup(lua_tostring(n, -1) ? lua_tostring(n, -1) : "error");
		lua_close(n);
		return -1;
	}
	/* pending events belonged to the old state */
	for(i = 0; i < nev; i++)
		free(evq[i]);
	nev = 0;
	if(L){
		lua_State *o = L;
		L = n;
		core_cancelgesture();	/* its callback lived in the old state */
		lua_close(o);
	}else
		L = n;
	return 0;
}
