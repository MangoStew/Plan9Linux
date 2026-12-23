/* p9wm C core: the interface Go calls (wm.go). */

/*
 * Run the window system on the calling thread until it quits.
 * backend: "kms", "nested" or "headless"; w, h: initial size (headless, nested
 * hint); drawname: devdraw socket name in plan9port's namespace dir
 * (clients use wsysid=drawname/N); arg: backend argument (headless: PPM
 * path written after each frame, or "").
 * Returns 0 on a clean quit.
 */
int wm_main(const char *backend, int w, int h, const char *drawname, const char *arg);

/* Before wm_main: the screen is locked from the first frame on. */
void wm_startlocked(void);

/* Synchronous request to the core thread; malloc'd reply, "!msg" = error. */
char *wm_request(const char *req);

/* Milliseconds, as in mouse events. */
unsigned int wm_msec(void);

/* Next event line from the core (blocks); NULL once the core has quit. */
char *wm_event(void);

/* List the KMS outputs p9wm would use, without taking the display. */
int wm_kmsprobe(void);

/* Add a built-in Lua module (before wm_main): prelude, rio, warren, xfwm. */
void policy_addmodule(const char *name, const char *src);
