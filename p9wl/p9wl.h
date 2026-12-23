/* What p9wl.c and desktop.c share. After wayland-server.h. */
enum { Maxout = 8 };

typedef struct Box Box;
struct Box { int x0, y0, x1, y1; };

typedef struct Out Out;
struct Out {
	char name[32];
	int x, y, w, h;		/* in pixels */
	int k;			/* how large things are on it: 120 is 1 */
	int lx, ly, lw, lh;	/* as programs see it: smaller by that */
	Box use;		/* what bars leave for windows */
	struct wl_global *g;
	struct wl_list res;	/* clients' wl_outputs */
};

/* p9wl.c */
extern struct wl_display *dpy;
extern Out *outs[Maxout];
extern int nout;
void *xcalloc(size_t n);
void sendfd(int fd, const char *fmt, ...) __attribute__((format(printf, 2, 3)));
#define tell(...) sendfd(-1, __VA_ARGS__)
struct wl_resource *mkres(struct wl_client *c, const struct wl_interface *i, int v, uint32_t id,
	const void *impl, void *data, wl_resource_destroy_func_t gone);
void destroyreq(struct wl_client *c, struct wl_resource *r);
void unlinkres(struct wl_resource *r);
void nop(struct wl_client *c, struct wl_resource *r);
const char *appid(int s);		/* of surface s; "" */
void setmax(int s, int on);

/* desktop.c */
extern int desks;			/* workspaces; 0: the policy isn't a desktop's */
extern const struct zxdg_output_manager_v1_interface xdgoutmgr_impl;
int deskrun(char *m);			/* a message of p9wm's: 1 if it was for here */
void deskout(struct wl_resource *out);	/* a client has bound this wl_output */
