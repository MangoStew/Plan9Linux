/*
 * The policy (lua.c) and the gestures the core offers it (core.c).
 * Plain C. All of it runs on the core thread.
 */

/* Hooks into the policy; with no policy loaded they return 0. */
void	policy_start(void);		/* first load; falls back to the built-in warren */
int	policy_load(char **err);	/* (re)load init.lua; on error the old one stays */
int	policy_button(int id, char *where, int buttons, int mods, int x, int y);	/* 1: handled */
int	policy_key(int rune, int base, int mods);	/* 1: swallowed */
int	policy_swipe(int fingers, char *way, int mods);	/* 1: handled */
int	policy_place(int dx, int dy, int *x0, int *y0, int *x1, int *y1);	/* 1: placed */
void	policy_event(char *line);	/* queued; run by policy_pump */
void	policy_pump(void);
int	policy_wait(void);	/* ms until its next timer, or -1 */
void	policy_done(int ref, char *result);	/* a gesture ended; result nil: cancelled */

/* Gestures; ref is the policy's callback, handed back to policy_done. 0: refused. */
int	core_menu(char **items, int n, int ref);	/* needs a button held */
int	core_sweep(int ref, int box);
int	core_pick(int ref, int onpress);
int	core_move(int id);		/* follow the buttons now held */
int	core_edge(int id);
void	core_cancelgesture(void);

/* For Go: embedded Lua modules (prelude, warren). */
void	policy_addmodule(const char *name, const char *src);
