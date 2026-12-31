/*
 * KMS backend: p9wm owns a VT.
 *
 * libseat (logind or seatd) gives access to the DRM and input devices
 * without root and handles VT switches. Every connected monitor at its
 * preferred mode, side by side (the laptop's own panel first), atomic
 * modesetting, two buffers each, flipped on that monitor's vblank, the
 * cursor on the cursor planes (legacy cursor ioctls), libinput for input
 * with xkbcommon keymaps. udev reports monitors coming and going.
 *
 * The buffers are the GPU's (gpu.c), and the core draws the windows right
 * into them; or, without a GPU or if the display refuses its buffers, dumb
 * ones, into which the core's image is copied. k.gpu says which.
 *
 * Safety: Ctrl-Alt-Backspace quits, unless the screen is locked; Ctrl-Alt-Fn switches VT. If p9wm
 * dies, logind (or seatd) gives the VT back in text mode.
 */
#define _GNU_SOURCE
#include <dirent.h>
#include <errno.h>
#include <fcntl.h>
#include <libinput.h>
#include <libseat.h>
#include <libudev.h>
#include <linux/input-event-codes.h>
#include <poll.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/epoll.h>
#include <sys/mman.h>
#include <sys/stat.h>
#include <unistd.h>
#include <xf86drm.h>
#include <xf86drmMode.h>
#include <drm_fourcc.h>
#include <xkbcommon/xkbcommon.h>
#include "p9wm.h"

typedef struct Dumb Dumb;
struct Dumb {
	uint32_t handle, fb, pitch;
	uint64_t size;
	uint32_t *pix;
	int w, h;
	Damage d;		/* not yet drawn here; from the monitor's corner */
	Target *t;		/* the GPU's, not a dumb buffer */
};

enum { Curw = 64, Curh = 64 };

/* A connected monitor and what drives it. */
typedef struct Out Out;
struct Out {
	char name[32];		/* eDP-1, DP-2, ... */
	int internal;		/* the laptop's panel */
	uint32_t conn, crtc, plane;
	drmModeModeInfo mode;
	uint32_t modeblob;
	struct {
		uint32_t conn_crtc, crtc_mode, crtc_active, fb, plane_crtc;
		uint32_t srcx, srcy, srcw, srch, crtcx, crtcy, crtcw, crtch;
		uint32_t infence;	/* 0: the driver has none */
	} prop;
	Dumb buf[2];
	int back;		/* buffer to draw next */
	int flipping;
	int dirty;		/* damage waiting for a flip */
	int x, y;		/* place on the screen */
	int curon;		/* the cursor is shown here; -1: set it again */
	Scanbuf *scan, *nextscan;	/* a client's buffer: on screen, and with the flip */
	int fence;		/* when the GPU will have drawn the back buffer; -1 */
};

/* k.gpu: whose buffers are shown */
enum { Gpunone, Gpuplain, Gpumod };	/* dumb; the driver's choice; with modifiers */

static struct {
	struct libseat *seat;
	int active;
	int dark;		/* the monitors are off; as if not active, but for input */
	int epfd;
	char path[64];
	int drmfd, drmdev;
	dev_t devnum;		/* of the DRM device, for udev events */
	Out out[Maxout];	/* left to right */
	int nout;
	int gpu;
	int w, h;		/* the screen: all outputs */
	const uint32_t *pix;	/* the core's image, after the first present */
	int stride;
	int needmodeset;
	uint32_t retry;		/* a flip was refused as busy: try again then */
	struct udev_monitor *mon;
	Dumb cursor;
	int curhx, curhy, hascursor;
	/* input */
	struct udev *udev;
	struct libinput *li;
	double x, y;
	double absx, absy;	/* where an absolute pointer was last, if hasabs */
	int hasabs;
	int buttons;
	struct libinput_device *dev[64];
	int ndev;
	struct xkb_context *xkb;
	struct xkb_keymap *keymap;
	struct xkb_state *xstate;
	int altdown;
	uint32_t repkey, repnext;
	int reprune, repbase, repmods;
} k;

enum { Repdelay = 500, Reprate = 30 };

/* ---- DRM ---- */

static uint32_t
propid(uint32_t obj, uint32_t type, const char *name)
{
	drmModeObjectProperties *ps;
	drmModePropertyRes *p;
	uint32_t i, id;

	id = 0;
	ps = drmModeObjectGetProperties(k.drmfd, obj, type);
	if(ps == NULL)
		return 0;
	for(i = 0; i < ps->count_props && id == 0; i++){
		p = drmModeGetProperty(k.drmfd, ps->props[i]);
		if(p && strcmp(p->name, name) == 0)
			id = p->prop_id;
		drmModeFreeProperty(p);
	}
	drmModeFreeObjectProperties(ps);
	return id;
}

static uint64_t
propval(uint32_t obj, uint32_t type, const char *name)
{
	drmModeObjectProperties *ps;
	drmModePropertyRes *p;
	uint32_t i;
	uint64_t v;

	v = ~0ULL;
	ps = drmModeObjectGetProperties(k.drmfd, obj, type);
	if(ps == NULL)
		return v;
	for(i = 0; i < ps->count_props; i++){
		p = drmModeGetProperty(k.drmfd, ps->props[i]);
		if(p && strcmp(p->name, name) == 0)
			v = ps->prop_values[i];
		drmModeFreeProperty(p);
	}
	drmModeFreeObjectProperties(ps);
	return v;
}

static int
mkdumb(Dumb *d, int w, int h, int fb)
{
	struct drm_mode_create_dumb cd;
	struct drm_mode_map_dumb md;
	uint32_t handles[4] = {0}, pitches[4] = {0}, offsets[4] = {0};

	memset(&cd, 0, sizeof cd);
	cd.width = w;
	cd.height = h;
	cd.bpp = 32;
	if(drmIoctl(k.drmfd, DRM_IOCTL_MODE_CREATE_DUMB, &cd) < 0)
		return -1;
	d->handle = cd.handle;
	d->pitch = cd.pitch;
	d->size = cd.size;
	d->w = w;
	d->h = h;
	if(fb){
		handles[0] = d->handle;
		pitches[0] = d->pitch;
		if(drmModeAddFB2(k.drmfd, w, h, DRM_FORMAT_XRGB8888, handles, pitches, offsets, &d->fb, 0) < 0)
			return -1;
	}
	memset(&md, 0, sizeof md);
	md.handle = d->handle;
	if(drmIoctl(k.drmfd, DRM_IOCTL_MODE_MAP_DUMB, &md) < 0)
		return -1;
	d->pix = mmap(NULL, d->size, PROT_READ|PROT_WRITE, MAP_SHARED, k.drmfd, md.offset);
	if(d->pix == MAP_FAILED){
		d->pix = NULL;
		return -1;
	}
	memset(d->pix, 0, d->size);
	d->d = (Damage){ 1, {{ 0, 0, w, h }} };
	return 0;
}

static void
freedumb(Dumb *d)
{
	struct drm_mode_destroy_dumb dd;

	if(d->pix)
		munmap(d->pix, d->size);
	if(d->fb)
		drmModeRmFB(k.drmfd, d->fb);
	target_free(d->t);
	if(d->handle){
		memset(&dd, 0, sizeof dd);
		dd.handle = d->handle;
		drmIoctl(k.drmfd, DRM_IOCTL_MODE_DESTROY_DUMB, &dd);
	}
	memset(d, 0, sizeof *d);
}

/* The modifiers plane takes format with. */
static int
planemods(uint32_t plane, uint32_t format, uint64_t *mods, int max)
{
	drmModePropertyBlobRes *b;
	struct drm_format_modifier_blob *h;
	struct drm_format_modifier *m;
	uint32_t *f, i, j;
	uint64_t id;
	int n;

	id = propval(plane, DRM_MODE_OBJECT_PLANE, "IN_FORMATS");
	if(id == 0 || id == ~0ULL || (b = drmModeGetPropertyBlob(k.drmfd, id)) == NULL)
		return 0;
	h = b->data;
	f = (uint32_t*)((char*)h + h->formats_offset);
	m = (struct drm_format_modifier*)((char*)h + h->modifiers_offset);
	n = 0;
	for(i = 0; i < h->count_formats; i++)
		if(f[i] == format)
			break;
	if(i < h->count_formats)
		for(j = 0; j < h->count_modifiers && n < max; j++)
			if(i >= m[j].offset && i < m[j].offset + 64 && (m[j].formats >> (i - m[j].offset) & 1))
				mods[n++] = m[j].modifier;
	drmModeFreePropertyBlob(b);
	return n;
}

/* A buffer of the GPU's that o's plane can show. */
static int
mkgpubuf(Dumb *d, Out *o, int w, int h)
{
	Dmabuf b;
	uint64_t mods[128], m[4] = {0};
	uint32_t handles[4] = {0}, pitches[4] = {0}, offsets[4] = {0};
	int i, n, r;

	n = 0;
	if(k.gpu == Gpumod && (n = planemods(o->plane, DRM_FORMAT_XRGB8888, mods, 128)) == 0)
		return -1;
	d->t = target_scanout(w, h, mods, n, &b);
	if(d->t == NULL)
		return -1;
	d->w = w;
	d->h = h;
	for(i = 0; i < b.n; i++){
		handles[i] = b.fd[i];
		pitches[i] = b.stride[i];
		offsets[i] = b.off[i];
		m[i] = b.mod;
	}
	if(n > 0)
		r = drmModeAddFB2WithModifiers(k.drmfd, w, h, DRM_FORMAT_XRGB8888, handles, pitches, offsets,
			m, &d->fb, DRM_MODE_FB_MODIFIERS);
	else
		r = drmModeAddFB2(k.drmfd, w, h, DRM_FORMAT_XRGB8888, handles, pitches, offsets, &d->fb, 0);
	if(r != 0){
		d->fb = 0;
		target_free(d->t);
		d->t = NULL;
		return -1;
	}
	d->d = (Damage){ 1, {{ 0, 0, w, h }} };
	return 0;
}

/* o's two buffers, of the kind k.gpu says. */
static int
mkbufs(Out *o)
{
	int i, r;

	for(i = 0; i < 2; i++){
		if(k.gpu != Gpunone)
			r = mkgpubuf(&o->buf[i], o, o->mode.hdisplay, o->mode.vdisplay);
		else
			r = mkdumb(&o->buf[i], o->mode.hdisplay, o->mode.vdisplay, 1);
		if(r < 0){
			while(i >= 0)
				freedumb(&o->buf[i--]);
			return -1;
		}
	}
	o->back = 0;
	return 0;
}

static int
getprops(Out *o)
{
	o->prop.conn_crtc = propid(o->conn, DRM_MODE_OBJECT_CONNECTOR, "CRTC_ID");
	o->prop.crtc_mode = propid(o->crtc, DRM_MODE_OBJECT_CRTC, "MODE_ID");
	o->prop.crtc_active = propid(o->crtc, DRM_MODE_OBJECT_CRTC, "ACTIVE");
	o->prop.fb = propid(o->plane, DRM_MODE_OBJECT_PLANE, "FB_ID");
	o->prop.plane_crtc = propid(o->plane, DRM_MODE_OBJECT_PLANE, "CRTC_ID");
	o->prop.srcx = propid(o->plane, DRM_MODE_OBJECT_PLANE, "SRC_X");
	o->prop.srcy = propid(o->plane, DRM_MODE_OBJECT_PLANE, "SRC_Y");
	o->prop.srcw = propid(o->plane, DRM_MODE_OBJECT_PLANE, "SRC_W");
	o->prop.srch = propid(o->plane, DRM_MODE_OBJECT_PLANE, "SRC_H");
	o->prop.crtcx = propid(o->plane, DRM_MODE_OBJECT_PLANE, "CRTC_X");
	o->prop.crtcy = propid(o->plane, DRM_MODE_OBJECT_PLANE, "CRTC_Y");
	o->prop.crtcw = propid(o->plane, DRM_MODE_OBJECT_PLANE, "CRTC_W");
	o->prop.crtch = propid(o->plane, DRM_MODE_OBJECT_PLANE, "CRTC_H");
	o->prop.infence = propid(o->plane, DRM_MODE_OBJECT_PLANE, "IN_FENCE_FD");
	if(!o->prop.conn_crtc || !o->prop.crtc_mode || !o->prop.crtc_active || !o->prop.fb ||
	   !o->prop.plane_crtc || !o->prop.srcw || !o->prop.crtcw){
		fprintf(stderr, "p9wm: %s: driver lacks atomic properties\n", o->name);
		return -1;
	}
	return 0;
}

/* ---- outputs ---- */

static int
crtcused(uint32_t crtc)
{
	int i;

	for(i = 0; i < k.nout; i++)
		if(k.out[i].crtc == crtc)
			return 1;
	return 0;
}

static int
planeused(uint32_t plane)
{
	int i;

	for(i = 0; i < k.nout; i++)
		if(k.out[i].plane == plane)
			return 1;
	return 0;
}

/* The connector's preferred mode, else its first. */
static drmModeModeInfo*
bestmode(drmModeConnector *c)
{
	int i;

	for(i = 0; i < c->count_modes; i++)
		if(c->modes[i].type & DRM_MODE_TYPE_PREFERRED)
			return &c->modes[i];
	return &c->modes[0];
}

/* Find a free CRTC (the one already driving the connector, if any) with a
 * free primary plane for it. */
static int
pickcrtc(Out *o, drmModeRes *res, drmModeConnector *c)
{
	drmModeEncoder *e;
	drmModePlaneRes *pr;
	drmModePlane *pl;
	uint32_t crtcs, now;
	int i, j, pass;

	crtcs = now = 0;
	for(i = 0; i < c->count_encoders; i++){
		e = drmModeGetEncoder(k.drmfd, c->encoders[i]);
		if(e){
			crtcs |= e->possible_crtcs;
			if(e->encoder_id == c->encoder_id)
				now = e->crtc_id;
			drmModeFreeEncoder(e);
		}
	}
	pr = drmModeGetPlaneResources(k.drmfd);
	if(pr == NULL)
		return -1;
	o->crtc = o->plane = 0;
	for(pass = 0; pass < 2 && o->plane == 0; pass++)
		for(i = 0; i < res->count_crtcs && o->plane == 0; i++){
			if(!(crtcs & (1u<<i)) || crtcused(res->crtcs[i]))
				continue;
			if(pass == 0 && res->crtcs[i] != now)
				continue;
			for(j = 0; j < (int)pr->count_planes && o->plane == 0; j++){
				pl = drmModeGetPlane(k.drmfd, pr->planes[j]);
				if(pl && (pl->possible_crtcs & (1u<<i)) && !planeused(pl->plane_id) &&
				   propval(pl->plane_id, DRM_MODE_OBJECT_PLANE, "type") == DRM_PLANE_TYPE_PRIMARY){
					o->crtc = res->crtcs[i];
					o->plane = pl->plane_id;
				}
				drmModeFreePlane(pl);
			}
		}
	drmModeFreePlaneResources(pr);
	return o->plane ? 0 : -1;
}

/* format, as the display is to take it: a window's alpha means nothing. */
static uint32_t
opaque(uint32_t format)
{
	switch(format){
	case DRM_FORMAT_ARGB8888: return DRM_FORMAT_XRGB8888;
	case DRM_FORMAT_ABGR8888: return DRM_FORMAT_XBGR8888;
	case DRM_FORMAT_ARGB2101010: return DRM_FORMAT_XRGB2101010;
	case DRM_FORMAT_ABGR2101010: return DRM_FORMAT_XBGR2101010;
	}
	return format;
}

/* The first monitor's; another's may differ, then we compose there. */
static int
k_scanmods(uint32_t format, uint64_t *mods, int max)
{
	if(k.gpu == Gpunone || k.nout == 0)
		return 0;
	return planemods(k.out[0].plane, opaque(format), mods, max);
}

/* No client's buffer is on o now, nor will be. */
static void
noscan(Out *o)
{
	if(o->scan)
		core_drop(o->scan);
	if(o->nextscan)
		core_drop(o->nextscan);
	o->scan = o->nextscan = NULL;
}

static void
freeout(Out *o)
{
	noscan(o);
	freedumb(&o->buf[0]);
	freedumb(&o->buf[1]);
	if(o->fence >= 0)
		close(o->fence);
	if(o->modeblob)
		drmModeDestroyPropertyBlob(k.drmfd, o->modeblob);
	memset(o, 0, sizeof *o);
}

static void
delout(int i)
{
	freeout(&k.out[i]);
	memmove(k.out+i, k.out+i+1, (k.nout-i-1)*sizeof k.out[0]);
	k.nout--;
}

/* Everything has to be drawn and shown again. */
static void
redrawall(void)
{
	Dumb *b;
	int i, j;

	for(i = 0; i < k.nout; i++){
		for(j = 0; j < 2; j++){
			b = &k.out[i].buf[j];
			b->d = (Damage){ 1, {{ 0, 0, b->w, b->h }} };
		}
		k.out[i].dirty = 1;
	}
}

static void layout(void);

/* The display refuses the buffers, or the GPU is lost (to Gpunone at once):
 * use the next simpler kind, for all outputs. */
static void
downgrade(int to)
{
	int i;

	while(k.gpu > to){
		k.gpu--;
		fprintf(stderr, "p9wm: showing %s buffers instead\n",
			k.gpu == Gpuplain ? "the GPU driver's default" : "dumb");
		for(i = 0; i < k.nout; i++){
			noscan(&k.out[i]);
			freedumb(&k.out[i].buf[0]);
			freedumb(&k.out[i].buf[1]);
			if(k.out[i].fence >= 0)
				close(k.out[i].fence);
			k.out[i].fence = -1;
			k.out[i].flipping = 0;
		}
		if(k.gpu == Gpunone)
			core_nogpu();
		for(i = 0; i < k.nout; i++)
			if(mkbufs(&k.out[i]) < 0)
				break;
		if(i < k.nout && k.gpu == Gpunone){
			fprintf(stderr, "p9wm: output %s: dumb buffer: %s\n", k.out[i].name, strerror(errno));
			core_quit();
			k.nout = i;
			return;
		}
		if(i < k.nout && to == k.gpu)
			to--;		/* that kind neither */
	}
	k.needmodeset = 1;
	k.pix = NULL;		/* wait for the core to draw again */
	core_damageall();
	redrawall();
}

static void
k_nogpu(void)
{
	downgrade(Gpunone);
}

/* Look at the connectors again: drop monitors that are gone (or are
 * another monitor now), add new ones. 1 if anything changed.
 * probe: only print, and make no buffers. */
static int
scanoutputs(int probe)
{
	drmModeRes *res;
	drmModeConnector *c;
	drmModeModeInfo *m;
	const char *type;
	Out o, *p;
	int i, j, changed, up;

	res = drmModeGetResources(k.drmfd);
	if(res == NULL){
		fprintf(stderr, "p9wm: %s: not a KMS device\n", k.path);
		return 0;
	}
	changed = 0;
	/* first the ones to drop, so that their CRTCs are free again */
	for(i = 0; i < k.nout; ){
		p = &k.out[i];
		c = drmModeGetConnector(k.drmfd, p->conn);
		up = c && c->connection == DRM_MODE_CONNECTED && c->count_modes > 0 &&
			memcmp(bestmode(c), &p->mode, sizeof p->mode) == 0;
		if(c)
			drmModeFreeConnector(c);
		if(up){
			i++;
			continue;
		}
		fprintf(stderr, "p9wm: output %s gone\n", p->name);
		delout(i);
		changed = 1;
	}
	for(i = 0; i < res->count_connectors; i++){
		for(j = 0; j < k.nout; j++)
			if(k.out[j].conn == res->connectors[i])
				break;
		if(j < k.nout || (c = drmModeGetConnector(k.drmfd, res->connectors[i])) == NULL)
			continue;
		memset(&o, 0, sizeof o);
		o.fence = -1;
		type = drmModeGetConnectorTypeName(c->connector_type);
		snprintf(o.name, sizeof o.name, "%s-%u", type ? type : "Unknown", c->connector_type_id);
		if(probe)
			printf("%s: %s (connector %u) %s, %d modes\n", k.path, o.name, c->connector_id,
				c->connection == DRM_MODE_CONNECTED ? "connected" : "disconnected", c->count_modes);
		if(c->connection != DRM_MODE_CONNECTED || c->count_modes == 0 || k.nout == Maxout){
			drmModeFreeConnector(c);
			continue;
		}
		o.conn = c->connector_id;
		o.internal = c->connector_type == DRM_MODE_CONNECTOR_eDP ||
			c->connector_type == DRM_MODE_CONNECTOR_LVDS || c->connector_type == DRM_MODE_CONNECTOR_DSI;
		m = bestmode(c);
		o.mode = *m;
		j = pickcrtc(&o, res, c);
		drmModeFreeConnector(c);
		if(j < 0){
			fprintf(stderr, "p9wm: output %s: no free CRTC and primary plane\n", o.name);
			continue;
		}
		if(getprops(&o) < 0)
			continue;
		if(probe)
			printf("  use mode %s %dx%d@%d, crtc %u, primary plane %u, atomic properties: ok\n",
				o.mode.name, o.mode.hdisplay, o.mode.vdisplay, o.mode.vrefresh, o.crtc, o.plane);
		else{
			while((j = mkbufs(&o)) < 0 && k.gpu > Gpunone)
				downgrade(k.gpu-1);	/* the others' buffers too */
			if(j < 0){
				fprintf(stderr, "p9wm: output %s: dumb buffer: %s\n", o.name, strerror(errno));
				freeout(&o);
				continue;
			}
		}
		if(!probe)
			fprintf(stderr, "p9wm: output %s %s %dx%d@%d\n", o.name, k.path,
				o.mode.hdisplay, o.mode.vdisplay, o.mode.vrefresh);
		/* the laptop's panel goes first, others in the order they came */
		j = o.internal ? 0 : k.nout;
		memmove(k.out+j+1, k.out+j, (k.nout-j)*sizeof k.out[0]);
		k.out[j] = o;
		k.nout++;
		changed = 1;
	}
	drmModeFreeResources(res);
	return changed;
}

/* Place the outputs (core_place) and tell the core. With none left the
 * core keeps the old screen until a monitor comes back. */
static void
layout(void)
{
	Output o[Maxout];
	int i;

	k.needmodeset = 1;
	if(k.nout == 0)
		return;
	memset(o, 0, sizeof o);
	for(i = 0; i < k.nout; i++){
		memcpy(o[i].name, k.out[i].name, sizeof o[i].name);
		o[i].w = k.out[i].mode.hdisplay;
		o[i].h = k.out[i].mode.vdisplay;
	}
	core_place(o, k.nout);
	k.w = k.h = 0;
	for(i = 0; i < k.nout; i++){
		k.out[i].x = o[i].x;
		k.out[i].y = o[i].y;
		if(o[i].x + o[i].w > k.w)
			k.w = o[i].x + o[i].w;
		if(o[i].y + o[i].h > k.h)
			k.h = o[i].y + o[i].h;
	}
	k.pix = NULL;		/* the core may replace its image */
	core_outputs(o, k.nout);
	core_damageall();
	redrawall();
	core_nearest(&k.x, &k.y);
}

/* Bring the buffer to show next up to date: draw, or copy, the damage. */
static Dumb*
fillbuf(Out *o)
{
	Dumb *b;
	Damage d;
	Box *r;
	int i, y;

	b = &o->buf[o->back];
	if(b->t){
		if(o->fence >= 0)
			close(o->fence);
		o->fence = -1;
		if(b->d.n > 0){
			d = b->d;
			for(r = d.b; r < d.b + d.n; r++){
				r->x0 += o->x; r->y0 += o->y;
				r->x1 += o->x; r->y1 += o->y;
			}
			o->fence = core_paint(b->t, o->x, o->y, &d, 1);
		}
		if(o->fence >= 0 && o->prop.infence == 0){	/* wait here, then */
			struct pollfd p = { o->fence, POLLIN, 0 };
			poll(&p, 1, 1000);
			close(o->fence);
			o->fence = -1;
		}
		return b;
	}
	for(i = 0; i < b->d.n; i++){
		r = &b->d.b[i];
		for(y = r->y0; y < r->y1; y++)
			memcpy((char*)b->pix + y*b->pitch + 4*r->x0,
				(const char*)k.pix + (o->y+y)*k.stride + 4*(o->x+r->x0), 4*(r->x1 - r->x0));
	}
	return b;
}

static void
shown(Out *o)
{
	Dumb *b;

	b = &o->buf[o->back];
	b->d.n = 0;
	if(o->fence >= 0)
		close(o->fence);
	o->fence = -1;
	o->back ^= 1;
	o->dirty = 0;
}

static void movecursor(void);

/* Turn off what others left on (the console may drive a monitor with the
 * CRTC we want for another). */
static void
addoff(drmModeAtomicReq *r)
{
	drmModeRes *res;
	uint32_t p;
	int i, j;

	res = drmModeGetResources(k.drmfd);
	if(res == NULL)
		return;
	for(i = 0; i < res->count_connectors; i++){
		for(j = 0; j < k.nout; j++)
			if(k.out[j].conn == res->connectors[i])
				break;
		if(j == k.nout && (p = propid(res->connectors[i], DRM_MODE_OBJECT_CONNECTOR, "CRTC_ID")))
			drmModeAtomicAddProperty(r, res->connectors[i], p, 0);
	}
	for(i = 0; i < res->count_crtcs; i++){
		if(crtcused(res->crtcs[i]))
			continue;
		if((p = propid(res->crtcs[i], DRM_MODE_OBJECT_CRTC, "ACTIVE")))
			drmModeAtomicAddProperty(r, res->crtcs[i], p, 0);
		if((p = propid(res->crtcs[i], DRM_MODE_OBJECT_CRTC, "MODE_ID")))
			drmModeAtomicAddProperty(r, res->crtcs[i], p, 0);
	}
	drmModeFreeResources(res);
}

static int
trymodeset(int off)
{
	drmModeAtomicReq *r;
	Out *o;
	int i, w, h, ret;

	r = drmModeAtomicAlloc();
	if(off)
		addoff(r);
	for(i = 0; i < k.nout; i++){
		o = &k.out[i];
		w = o->mode.hdisplay;
		h = o->mode.vdisplay;
		if(o->modeblob == 0 &&
		   drmModeCreatePropertyBlob(k.drmfd, &o->mode, sizeof o->mode, &o->modeblob) < 0){
			drmModeAtomicFree(r);
			return -1;
		}
		drmModeAtomicAddProperty(r, o->conn, o->prop.conn_crtc, o->crtc);
		drmModeAtomicAddProperty(r, o->crtc, o->prop.crtc_mode, o->modeblob);
		drmModeAtomicAddProperty(r, o->crtc, o->prop.crtc_active, 1);
		drmModeAtomicAddProperty(r, o->plane, o->prop.plane_crtc, o->crtc);
		drmModeAtomicAddProperty(r, o->plane, o->prop.srcx, 0);
		drmModeAtomicAddProperty(r, o->plane, o->prop.srcy, 0);
		drmModeAtomicAddProperty(r, o->plane, o->prop.srcw, (uint64_t)w<<16);
		drmModeAtomicAddProperty(r, o->plane, o->prop.srch, (uint64_t)h<<16);
		drmModeAtomicAddProperty(r, o->plane, o->prop.crtcx, 0);
		drmModeAtomicAddProperty(r, o->plane, o->prop.crtcy, 0);
		drmModeAtomicAddProperty(r, o->plane, o->prop.crtcw, w);
		drmModeAtomicAddProperty(r, o->plane, o->prop.crtch, h);
		drmModeAtomicAddProperty(r, o->plane, o->prop.fb, o->buf[o->back].fb);
		if(o->fence >= 0)
			drmModeAtomicAddProperty(r, o->plane, o->prop.infence, o->fence);
	}
	ret = drmModeAtomicCommit(k.drmfd, r, DRM_MODE_ATOMIC_ALLOW_MODESET, NULL);
	if(ret < 0)
		ret = -errno;
	drmModeAtomicFree(r);
	return ret;
}

/* Set every output's mode and show its buffer (blocking): at the start,
 * after a VT switch, and when monitors change. */
static void
modeset(void)
{
	int i, r;

	for(i = 0; i < k.nout; i++)
		fillbuf(&k.out[i]);
	r = trymodeset(1);
	if(r < 0 && r != -EACCES)
		r = trymodeset(0);
	if(r == -EACCES)	/* the VT is being taken away: seat_enable redoes it */
		return;
	if(r < 0){
		fprintf(stderr, "p9wm: modeset of %d outputs: %s\n", k.nout, strerror(-r));
		if(k.gpu > Gpunone){
			downgrade(k.gpu-1);
			return;
		}
		if(k.nout <= 1){
			core_quit();
			return;
		}
		/* more than the hardware can drive at once: do without the last */
		fprintf(stderr, "p9wm: output %s not used\n", k.out[k.nout-1].name);
		delout(k.nout-1);
		layout();
		return;
	}
	k.needmodeset = 0;
	for(i = 0; i < k.nout; i++){
		noscan(&k.out[i]);
		shown(&k.out[i]);
		k.out[i].curon = -1;
	}
	movecursor();
}

/* Make a framebuffer of a client's buffer for o, and ask the display
 * whether it would show it. */
static int
scanfb(Out *o, Scanbuf *s)
{
	Dmabuf h;
	drmModeAtomicReq *r;
	uint64_t mods[128], m[4] = {0};
	uint32_t handles[4] = {0}, pitches[4] = {0}, offsets[4] = {0}, format;
	int i, n, ret;

	if(s->bad)
		return -1;
	if(s->fb)
		return 0;
	s->bad = 1;
	format = opaque(s->d.format);
	n = planemods(o->plane, format, mods, 128);
	for(i = 0; i < n && mods[i] != s->d.mod; i++)
		;
	if(i == n)	/* and an unknown layout is not worth a guess */
		return -1;
	s->bo = scan_import(&s->d, &h);
	if(s->bo == NULL)
		return -1;
	for(i = 0; i < h.n; i++){
		handles[i] = h.fd[i];
		pitches[i] = h.stride[i];
		offsets[i] = h.off[i];
		m[i] = h.mod;
	}
	if(drmModeAddFB2WithModifiers(k.drmfd, h.w, h.h, format, handles, pitches, offsets, m,
	   &s->fb, DRM_MODE_FB_MODIFIERS) != 0){
		s->fb = 0;
		return -1;
	}
	r = drmModeAtomicAlloc();
	drmModeAtomicAddProperty(r, o->plane, o->prop.fb, s->fb);
	ret = drmModeAtomicCommit(k.drmfd, r, DRM_MODE_ATOMIC_TEST_ONLY, NULL);
	drmModeAtomicFree(r);
	if(ret < 0)
		return -1;
	s->bad = 0;
	return 0;
}

static void
k_scanfree(Scanbuf *s)
{
	if(s->fb)
		drmModeRmFB(k.drmfd, s->fb);
	scan_free(s->bo);
	s->fb = 0;
	s->bo = NULL;
}

/* Show the client's buffer that covers o, if one does: 0 if it will be. */
static int
flipscan(Out *o)
{
	Scanbuf *s;
	drmModeAtomicReq *r;
	int ret;

	if(k.gpu == Gpunone || (s = core_scanout(o->x, o->y, o->mode.hdisplay, o->mode.vdisplay)) == NULL
	|| scanfb(o, s) < 0)
		return -1;
	r = drmModeAtomicAlloc();
	drmModeAtomicAddProperty(r, o->plane, o->prop.fb, s->fb);
	ret = drmModeAtomicCommit(k.drmfd, r, DRM_MODE_ATOMIC_NONBLOCK | DRM_MODE_PAGE_FLIP_EVENT, NULL);
	if(ret < 0)
		ret = -errno;
	drmModeAtomicFree(r);
	if(ret < 0){
		if(ret == -EINVAL)
			s->bad = 1;
		return -1;	/* flip draws, or finds the same trouble */
	}
	core_hold(s);
	o->nextscan = s;
	o->flipping = 1;
	o->dirty = 0;		/* our buffers keep their damage, for later */
	return 0;
}

/* Flip o to its next buffer; flipdone follows. */
static void
flip(Out *o)
{
	drmModeAtomicReq *r;
	Dumb *b;
	int ret;

	if(flipscan(o) == 0)
		return;

	b = fillbuf(o);
	r = drmModeAtomicAlloc();
	drmModeAtomicAddProperty(r, o->plane, o->prop.fb, b->fb);
	if(o->fence >= 0)
		drmModeAtomicAddProperty(r, o->plane, o->prop.infence, o->fence);
	ret = drmModeAtomicCommit(k.drmfd, r, DRM_MODE_ATOMIC_NONBLOCK | DRM_MODE_PAGE_FLIP_EVENT, NULL);
	if(ret < 0)
		ret = -errno;
	drmModeAtomicFree(r);
	if(ret == 0){
		o->flipping = 1;
		shown(o);
	}else if(ret == -EBUSY){
		k.retry = wm_msec() + 10;
		if(k.retry == 0)
			k.retry = 1;
	}else if(ret == -EACCES){
		k.needmodeset = 1;	/* losing the VT */
	}else{
		/* unplugged, perhaps, with the udev event still to come */
		fprintf(stderr, "p9wm: output %s: flip: %s\n", o->name, strerror(-ret));
		o->dirty = 0;
		if(!scanoutputs(0)){
			if(ret == -EINVAL && k.gpu > Gpunone){	/* it's the buffer */
				downgrade(k.gpu-1);
				return;
			}
			if(k.nout == 1)
				core_quit();
			else if(k.nout > 1)
				delout(o - k.out);
		}
		layout();
	}
}

static void
flipdone(int fd, unsigned seq, unsigned sec, unsigned usec, unsigned crtc, void *data)
{
	int i;

	(void)fd; (void)seq; (void)sec; (void)usec; (void)data;
	for(i = 0; i < k.nout; i++)
		if(k.out[i].crtc == crtc && k.out[i].flipping){
			k.out[i].flipping = 0;
			if(k.out[i].scan)
				core_drop(k.out[i].scan);
			k.out[i].scan = k.out[i].nextscan;
			k.out[i].nextscan = NULL;
		}
}

/* $P9WM_GPU is p9wm's -gpu. */
static void
startgpu(void)
{
	const char *s;

	s = getenv("P9WM_GPU");
	if(s && strcmp(s, "off") == 0)
		return;
	if(gpu_init(k.drmfd, s && strcmp(s, "on") == 0) == 0)
		k.gpu = Gpumod;
}

/* Open the DRM device: the first card with a connected output. */
static int
opendrm(int probe)
{
	DIR *d;
	struct dirent *e;
	struct stat st;
	int fd, dev;

	d = opendir("/dev/dri");
	if(d == NULL)
		return -1;
	while((e = readdir(d)) != NULL){
		if(strncmp(e->d_name, "card", 4) != 0)
			continue;
		snprintf(k.path, sizeof k.path, "/dev/dri/%s", e->d_name);
		dev = -1;
		if(probe)
			fd = open(k.path, O_RDWR|O_CLOEXEC);
		else if((dev = libseat_open_device(k.seat, k.path, &fd)) < 0)
			fd = -1;
		if(fd < 0){
			fprintf(stderr, "p9wm: %s: %s\n", k.path, strerror(errno));
			continue;
		}
		k.drmfd = fd;
		k.drmdev = dev;
		if(drmSetClientCap(fd, DRM_CLIENT_CAP_UNIVERSAL_PLANES, 1) == 0 &&
		   drmSetClientCap(fd, DRM_CLIENT_CAP_ATOMIC, 1) == 0 &&
		   (startgpu(), scanoutputs(probe), k.nout > 0)){
			if(fstat(fd, &st) == 0)
				k.devnum = st.st_rdev;
			closedir(d);
			return 0;
		}
		k.gpu = Gpunone;
		core_nogpu();
		if(!probe)
			libseat_close_device(k.seat, dev);
		close(fd);
		k.drmfd = -1;
	}
	closedir(d);
	fprintf(stderr, "p9wm: no KMS device with a connected output and atomic modesetting\n");
	return -1;
}

/* Make o's buffers as they would be, and draw in one. */
static void
probebufs(Out *o)
{
	Target *t;
	uint32_t v[2] = {0};
	int f;

	for(k.gpu = Gpumod; k.gpu > Gpunone; k.gpu--){
		if(mkbufs(o) < 0){
			printf("  %s: GPU buffers with %s: refused\n", o->name,
				k.gpu == Gpumod ? "modifiers" : "the driver's default layout");
			continue;
		}
		t = o->buf[1].t;
		gpu_begin(t, o->x, o->y);
		gpu_fill(o->x, o->y, o->x+64, o->y+64, 0x123456);
		f = gpu_end(1);
		gpu_read(t, v, 8, 0, 0, 1, 1);
		printf("  %s: GPU buffers with %s: ok, drawing %s, %s\n", o->name,
			k.gpu == Gpumod ? "modifiers" : "the driver's default layout",
			(v[0] & 0xFFFFFF) == 0x563412 ? "ok" : "WRONG",
			f >= 0 && o->prop.infence ? "fences" : "no fences");
		if(f >= 0)
			close(f);
		freedumb(&o->buf[0]);
		freedumb(&o->buf[1]);
	}
}

/* For -probe: list the outputs, show nothing. */
int
kms_probe(void)
{
	int i;

	memset(&k, 0, sizeof k);
	k.drmfd = -1;
	if(opendrm(1) < 0){
		fflush(stdout);
		return -1;
	}
	if(gpu_up()){
		for(i = 0; i < k.nout; i++)
			probebufs(&k.out[i]);
		gpu_off();
	}else
		printf("no GPU: dumb buffers\n");
	fflush(stdout);
	close(k.drmfd);
	return 0;
}

/* ---- input ---- */

/* libinput opens input devices through the seat; libseat closes by id. */
static struct { int fd, id; } seatdev[128];

static int
li_open(const char *path, int flags, void *data)
{
	int fd, dev, i;

	(void)flags; (void)data;
	dev = libseat_open_device(k.seat, path, &fd);
	if(dev < 0)
		return -errno;
	for(i = 0; i < (int)(sizeof seatdev/sizeof seatdev[0]); i++)
		if(seatdev[i].fd == 0){
			seatdev[i].fd = fd + 1;
			seatdev[i].id = dev;
			break;
		}
	return fd;
}

static void
li_close(int fd, void *data)
{
	int i;

	(void)data;
	for(i = 0; i < (int)(sizeof seatdev/sizeof seatdev[0]); i++)
		if(seatdev[i].fd == fd + 1){
			libseat_close_device(k.seat, seatdev[i].id);
			seatdev[i].fd = 0;
			break;
		}
	close(fd);
}

static const struct libinput_interface li_iface = { li_open, li_close };

static int
torune(xkb_keysym_t s, uint32_t utf)
{
	switch(s){
	case XKB_KEY_BackSpace: return P9_Kbs;
	case XKB_KEY_Tab: case XKB_KEY_ISO_Left_Tab: return '\t';
	case XKB_KEY_Escape: return P9_Kesc;
	case XKB_KEY_Delete: case XKB_KEY_KP_Delete: return P9_Kdel;
	case XKB_KEY_Return: case XKB_KEY_KP_Enter: return '\n';
	case XKB_KEY_Home: case XKB_KEY_KP_Home: return P9_Khome;
	case XKB_KEY_End: case XKB_KEY_KP_End: return P9_Kend;
	case XKB_KEY_Left: case XKB_KEY_KP_Left: return P9_Kleft;
	case XKB_KEY_Right: case XKB_KEY_KP_Right: return P9_Kright;
	case XKB_KEY_Up: case XKB_KEY_KP_Up: return P9_Kup;
	case XKB_KEY_Down: case XKB_KEY_KP_Down: return P9_Kdown;
	case XKB_KEY_Page_Up: case XKB_KEY_KP_Page_Up: return P9_Kpgup;
	case XKB_KEY_Page_Down: case XKB_KEY_KP_Page_Down: return P9_Kpgdown;
	case XKB_KEY_Insert: case XKB_KEY_KP_Insert: return P9_Kins;
	case XKB_KEY_Print: return P9_Kprint;
	case XKB_KEY_XF86AudioPrev: return P9_Kprev;
	case XKB_KEY_XF86AudioNext: return P9_Knext;
	case XKB_KEY_XF86AudioPlay: case XKB_KEY_XF86AudioPause: return P9_Kplay;
	case XKB_KEY_XF86AudioLowerVolume: return P9_Kvoldn;
	case XKB_KEY_XF86AudioRaiseVolume: return P9_Kvolup;
	case XKB_KEY_XF86AudioMute: return P9_Kmute;
	case XKB_KEY_XF86AudioMicMute: return P9_Kmicmute;
	case XKB_KEY_XF86MonBrightnessDown: return P9_Kbrtdn;
	case XKB_KEY_XF86MonBrightnessUp: return P9_Kbrtup;
	}
	if(s >= XKB_KEY_F1 && s <= XKB_KEY_F12)
		return P9_KF | (s - XKB_KEY_F1 + 1);
	return utf ? (int)utf : -1;
}

/* The key's level-0 symbol as a rune (j for J, 1 for !): for bindings. */
static int
basekey(struct xkb_keymap *km, struct xkb_state *x, uint32_t code)
{
	const xkb_keysym_t *syms;
	xkb_layout_index_t l;

	l = xkb_state_key_get_layout(x, code);
	if(xkb_keymap_key_get_syms_by_level(km, code, l, 0, &syms) < 1)
		return -1;
	switch(syms[0]){	/* they type nothing, but /wm/kbd tells of them */
	case XKB_KEY_Shift_L: case XKB_KEY_Shift_R: return P9_Kshift;
	case XKB_KEY_Control_L: case XKB_KEY_Control_R: return P9_Kctl;
	case XKB_KEY_Alt_L: case XKB_KEY_Alt_R: case XKB_KEY_Meta_L: case XKB_KEY_Meta_R: return P9_Kalt;
	case XKB_KEY_ISO_Level3_Shift: return P9_Kaltgr;
	case XKB_KEY_Super_L: case XKB_KEY_Super_R: return P9_Kmod4;
	}
	return torune(syms[0], xkb_keysym_to_utf32(syms[0]));
}

static int
keymods(struct xkb_state *x)
{
	int m;

	m = 0;
	if(xkb_state_mod_name_is_active(x, XKB_MOD_NAME_SHIFT, XKB_STATE_MODS_EFFECTIVE) > 0) m |= Mshift;
	if(xkb_state_mod_name_is_active(x, XKB_MOD_NAME_CTRL, XKB_STATE_MODS_EFFECTIVE) > 0) m |= Mctl;
	if(xkb_state_mod_name_is_active(x, XKB_MOD_NAME_ALT, XKB_STATE_MODS_EFFECTIVE) > 0) m |= Malt;
	if(xkb_state_mod_name_is_active(x, XKB_MOD_NAME_LOGO, XKB_STATE_MODS_EFFECTIVE) > 0) m |= Msuper;
	return m;
}

static int
isalt(xkb_keysym_t s)
{
	return s == XKB_KEY_Alt_L || s == XKB_KEY_Alt_R || s == XKB_KEY_Meta_L ||
		s == XKB_KEY_Meta_R || s == XKB_KEY_Multi_key;
}

static void
key(uint32_t code, int down)
{
	xkb_keysym_t s;
	int r, ctlalt, base, mods, eaten;

	code += 8;
	s = xkb_state_key_get_one_sym(k.xstate, code);
	ctlalt = xkb_state_mod_name_is_active(k.xstate, XKB_MOD_NAME_CTRL, XKB_STATE_MODS_EFFECTIVE) > 0 &&
		xkb_state_mod_name_is_active(k.xstate, XKB_MOD_NAME_ALT, XKB_STATE_MODS_EFFECTIVE) > 0;
	xkb_state_update_key(k.xstate, code, down ? XKB_KEY_DOWN : XKB_KEY_UP);
	if(!down){
		eaten = core_keycode(code-8, 0, -1, -1, 0);
		if(k.repkey == code)
			k.repkey = 0;
		if(isalt(s) && k.altdown){
			k.altdown = 0;
			if(!eaten)
				core_key(P9_Kalt, P9_Kalt, 0);
		}
		return;
	}
	/* the escape hatches come first */
	if(ctlalt && s == XKB_KEY_BackSpace){
		if(!core_locked())	/* there may be a shell behind us */
			core_quit();
		return;
	}
	if(s >= XKB_KEY_XF86Switch_VT_1 && s <= XKB_KEY_XF86Switch_VT_12){
		libseat_switch_session(k.seat, s - XKB_KEY_XF86Switch_VT_1 + 1);
		return;
	}
	if(ctlalt && s >= XKB_KEY_F1 && s <= XKB_KEY_F12){
		libseat_switch_session(k.seat, s - XKB_KEY_F1 + 1);
		return;
	}
	base = basekey(k.keymap, k.xstate, code);
	if(isalt(s)){
		core_keycode(code-8, 1, -1, base, 0);
		k.altdown = 1;
		return;
	}
	k.altdown = 0;
	r = torune(s, xkb_state_key_get_utf32(k.xstate, code));
	if(r < 0){
		core_keycode(code-8, 1, -1, base, 0);
		return;
	}
	if(base < 0)
		base = r;
	mods = keymods(k.xstate);
	core_keycode(code-8, 1, r, base, mods);
	if(xkb_keymap_key_repeats(k.keymap, code)){
		k.repkey = code;
		k.reprune = r;
		k.repbase = base;
		k.repmods = mods;
		k.repnext = wm_msec() + Repdelay;
	}
}

/* Show the cursor on each output it touches. */
static void
movecursor(void)
{
	Out *o;
	int i, x, y;

	if(!k.active || k.needmodeset || !k.hascursor)
		return;
	for(i = 0; i < k.nout; i++){
		o = &k.out[i];
		x = (int)k.x - k.curhx - o->x;
		y = (int)k.y - k.curhy - o->y;
		if(x <= -Curw || y <= -Curh || x >= o->mode.hdisplay || y >= o->mode.vdisplay){
			if(o->curon)
				drmModeSetCursor(k.drmfd, o->crtc, 0, 0, 0);
			o->curon = 0;
			continue;
		}
		if(o->curon != 1)
			drmModeSetCursor2(k.drmfd, o->crtc, k.cursor.handle, Curw, Curh, k.curhx, k.curhy);
		o->curon = 1;
		drmModeMoveCursor(k.drmfd, o->crtc, x, y);
	}
}

static void
clampxy(void)
{
	core_nearest(&k.x, &k.y);
}

/* inputs[] for a device; what it can't do libinput refuses. */
static void
setdevice(struct libinput_device *d)
{
	Inputset *s;
	int touch;

	touch = libinput_device_config_tap_get_finger_count(d) > 0;
	s = &inputs[touch ? Itouchpad : Imouse];
	if(touch)
		libinput_device_config_tap_set_enabled(d, s->tap ? LIBINPUT_CONFIG_TAP_ENABLED : LIBINPUT_CONFIG_TAP_DISABLED);
	if(libinput_device_config_scroll_has_natural_scroll(d))
		libinput_device_config_scroll_set_natural_scroll_enabled(d, s->natural);
	if(libinput_device_config_accel_is_available(d))
		libinput_device_config_accel_set_speed(d, s->speed);
}

static void
k_inputset(void)
{
	int i;

	for(i = 0; i < k.ndev; i++)
		setdevice(k.dev[i]);
}

static void
device(struct libinput_device *d, int there)
{
	int i;

	if(there){
		setdevice(d);
		if(k.ndev < (int)(sizeof k.dev/sizeof k.dev[0]))
			k.dev[k.ndev++] = libinput_device_ref(d);
		return;
	}
	for(i = 0; i < k.ndev; i++)
		if(k.dev[i] == d){
			libinput_device_unref(d);
			k.dev[i] = k.dev[--k.ndev];
			return;
		}
}

static double
scrolled(struct libinput_event_pointer *p, int wheel, enum libinput_pointer_axis a)
{
	if(!libinput_event_pointer_has_axis(p, a))
		return 0;
	return wheel ? libinput_event_pointer_get_scroll_value_v120(p, a) / 8.0 :
		libinput_event_pointer_get_scroll_value(p, a);
}

static void
inputevents(void)
{
	struct libinput_event *e;
	struct libinput_event_pointer *p;
	struct libinput_event_keyboard *kb;
	struct libinput_event_switch *sw;
	struct libinput_event_gesture *g;
	int b, type;
	double dx, dy;

	libinput_dispatch(k.li);
	while((e = libinput_get_event(k.li)) != NULL){
		type = libinput_event_get_type(e);
		switch(type){
		case LIBINPUT_EVENT_DEVICE_ADDED:
		case LIBINPUT_EVENT_DEVICE_REMOVED:
			device(libinput_event_get_device(e), type == LIBINPUT_EVENT_DEVICE_ADDED);
			break;
		case LIBINPUT_EVENT_KEYBOARD_KEY:
			kb = libinput_event_get_keyboard_event(e);
			key(libinput_event_keyboard_get_key(kb),
				libinput_event_keyboard_get_key_state(kb) == LIBINPUT_KEY_STATE_PRESSED);
			break;
		case LIBINPUT_EVENT_POINTER_MOTION:
			p = libinput_event_get_pointer_event(e);
			dx = libinput_event_pointer_get_dx(p);
			dy = libinput_event_pointer_get_dy(p);
			if(core_moved(&k.x, &k.y, k.x + dx, k.y + dy, dx, dy, libinput_event_pointer_get_dx_unaccelerated(p),
			   libinput_event_pointer_get_dy_unaccelerated(p), libinput_event_pointer_get_time(p)))
				break;
			clampxy();
			movecursor();
			core_mouse(k.x, k.y, k.buttons, keymods(k.xstate), libinput_event_pointer_get_time(p));
			break;
		case LIBINPUT_EVENT_POINTER_MOTION_ABSOLUTE:
			p = libinput_event_get_pointer_event(e);
			dx = libinput_event_pointer_get_absolute_x_transformed(p, k.w);
			dy = libinput_event_pointer_get_absolute_y_transformed(p, k.h);
			if(!k.hasabs){
				k.absx = k.x;
				k.absy = k.y;
				k.hasabs = 1;
			}
			b = core_moved(&k.x, &k.y, dx, dy, dx - k.absx, dy - k.absy, dx - k.absx, dy - k.absy,
				libinput_event_pointer_get_time(p));
			k.absx = dx;
			k.absy = dy;
			if(b)
				break;
			clampxy();
			movecursor();
			core_mouse(k.x, k.y, k.buttons, keymods(k.xstate), libinput_event_pointer_get_time(p));
			break;
		case LIBINPUT_EVENT_POINTER_BUTTON:
			p = libinput_event_get_pointer_event(e);
			switch(libinput_event_pointer_get_button(p)){
			case BTN_LEFT: b = 1; break;
			case BTN_MIDDLE: b = 2; break;
			case BTN_RIGHT: b = 4; break;
			default: b = 0;
			}
			if(b == 0)
				break;
			k.altdown = 0;	/* alt-click is not Alt alone */
			if(libinput_event_pointer_get_button_state(p) == LIBINPUT_BUTTON_STATE_PRESSED)
				k.buttons |= b;
			else
				k.buttons &= ~b;
			core_mouse(k.x, k.y, k.buttons, keymods(k.xstate), libinput_event_pointer_get_time(p));
			break;
		case LIBINPUT_EVENT_POINTER_SCROLL_WHEEL:
		case LIBINPUT_EVENT_POINTER_SCROLL_FINGER:
		case LIBINPUT_EVENT_POINTER_SCROLL_CONTINUOUS:
			p = libinput_event_get_pointer_event(e);
			b = type == LIBINPUT_EVENT_POINTER_SCROLL_WHEEL;
			dx = scrolled(p, b, LIBINPUT_POINTER_AXIS_SCROLL_HORIZONTAL);
			dy = scrolled(p, b, LIBINPUT_POINTER_AXIS_SCROLL_VERTICAL);
			if(!b || dx != 0 || dy != 0)
				core_scroll(dx, dy, b ? Swheel : type == LIBINPUT_EVENT_POINTER_SCROLL_FINGER ?
					Sfinger : Scontinuous, keymods(k.xstate), libinput_event_pointer_get_time(p));
			break;
		case LIBINPUT_EVENT_GESTURE_SWIPE_BEGIN:
			core_swipebegin();
			break;
		case LIBINPUT_EVENT_GESTURE_SWIPE_UPDATE:
			g = libinput_event_get_gesture_event(e);
			core_swipe(libinput_event_gesture_get_finger_count(g), libinput_event_gesture_get_dx(g),
				libinput_event_gesture_get_dy(g), keymods(k.xstate));
			break;
		case LIBINPUT_EVENT_SWITCH_TOGGLE:	/* also at the start, if it is closed */
			sw = libinput_event_get_switch_event(e);
			if(libinput_event_switch_get_switch(sw) == LIBINPUT_SWITCH_LID)
				core_lid(libinput_event_switch_get_switch_state(sw) == LIBINPUT_SWITCH_STATE_ON);
			break;
		default:
			break;
		}
		libinput_event_destroy(e);
	}
}

/* The monitors' light: off is all CRTCs inactive, on is a modeset. */
static int
k_power(int on)
{
	drmModeAtomicReq *r;
	int i, ret;

	if(on){
		k.dark = 0;
		k.needmodeset = 1;
		return 0;
	}
	if(!k.active || k.nout == 0)
		return -1;
	r = drmModeAtomicAlloc();
	for(i = 0; i < k.nout; i++)
		drmModeAtomicAddProperty(r, k.out[i].crtc, k.out[i].prop.crtc_active, 0);
	ret = drmModeAtomicCommit(k.drmfd, r, DRM_MODE_ATOMIC_ALLOW_MODESET, NULL);
	if(ret < 0)
		fprintf(stderr, "p9wm: turning the monitors off: %s\n", strerror(errno));
	drmModeAtomicFree(r);
	if(ret < 0)
		return -1;
	k.dark = 1;
	return 0;
}

/* ---- seat ---- */

static void
seat_enable(struct libseat *s, void *data)
{
	int i;

	(void)s; (void)data;
	k.active = 1;
	k.needmodeset = 1;
	k.dark = 0;
	core_lit();
	for(i = 0; i < k.nout; i++)
		k.out[i].flipping = 0;
	if(k.li)
		libinput_resume(k.li);
	if(k.drmfd >= 0 && scanoutputs(0))	/* monitors changed meanwhile */
		layout();
	redrawall();
	core_damageall();
}

static void
seat_disable(struct libseat *s, void *data)
{
	(void)data;
	k.active = 0;
	k.repkey = 0;
	k.altdown = 0;
	k.retry = 0;
	k.buttons = 0;
	if(k.li)
		libinput_suspend(k.li);
	core_focusout();
	libseat_disable_seat(s);
}

static const struct libseat_seat_listener seat_listener = { seat_enable, seat_disable };

static void
logfn(enum libseat_log_level level, const char *fmt, va_list arg)
{
	(void)level;
	fprintf(stderr, "libseat: ");
	vfprintf(stderr, fmt, arg);
	fprintf(stderr, "\n");
}

/* ---- Backend ---- */

static void
eppoll(int fd)
{
	struct epoll_event ev;

	memset(&ev, 0, sizeof ev);
	ev.events = EPOLLIN;
	ev.data.fd = fd;
	epoll_ctl(k.epfd, EPOLL_CTL_ADD, fd, &ev);
}

static int
k_init(int w, int h, const char *arg)
{
	struct xkb_rule_names names;
	int i;

	(void)w; (void)h; (void)arg;
	memset(&k, 0, sizeof k);
	k.drmfd = -1;
	libseat_set_log_level(LIBSEAT_LOG_LEVEL_ERROR);
	libseat_set_log_handler(logfn);
	k.seat = libseat_open_seat(&seat_listener, NULL);
	if(k.seat == NULL){
		fprintf(stderr, "p9wm: no seat (run p9wm from a text VT login)\n");
		return -1;
	}
	/* wait for the seat to be enabled */
	for(i = 0; i < 50 && !k.active; i++)
		libseat_dispatch(k.seat, 100);
	if(!k.active){
		fprintf(stderr, "p9wm: seat not enabled (is this VT in the foreground?)\n");
		return -1;
	}
	if(opendrm(0) < 0)
		return -1;
	if(mkdumb(&k.cursor, Curw, Curh, 0) < 0)
		fprintf(stderr, "p9wm: no cursor buffer: %s\n", strerror(errno));

	k.xkb = xkb_context_new(XKB_CONTEXT_NO_FLAGS);
	memset(&names, 0, sizeof names);	/* XKB_DEFAULT_LAYOUT etc. apply */
	k.keymap = xkb_keymap_new_from_names(k.xkb, &names, 0);
	if(k.keymap == NULL){
		fprintf(stderr, "p9wm: no xkb keymap\n");
		return -1;
	}
	k.xstate = xkb_state_new(k.keymap);
	core_setkeymap(xkb_keymap_get_as_string(k.keymap, XKB_KEYMAP_FORMAT_TEXT_V1));
	k.udev = udev_new();
	k.li = libinput_udev_create_context(&li_iface, NULL, k.udev);
	if(k.li == NULL || libinput_udev_assign_seat(k.li, libseat_seat_name(k.seat)) < 0){
		fprintf(stderr, "p9wm: libinput failed\n");
		return -1;
	}
	k.epfd = epoll_create1(EPOLL_CLOEXEC);
	eppoll(libseat_get_fd(k.seat));
	eppoll(k.drmfd);
	eppoll(libinput_get_fd(k.li));
	k.mon = udev_monitor_new_from_netlink(k.udev, "udev");
	if(k.mon && udev_monitor_filter_add_match_subsystem_devtype(k.mon, "drm", NULL) >= 0 &&
	   udev_monitor_enable_receiving(k.mon) >= 0)
		eppoll(udev_monitor_get_fd(k.mon));
	else
		fprintf(stderr, "p9wm: no udev monitor: plugging in a display goes unnoticed\n");
	k.x = k.out[0].mode.hdisplay/2;
	k.y = k.out[0].mode.vdisplay/2;
	layout();
	fprintf(stderr, "p9wm: Ctrl-Alt-Backspace quits\n");
	return 0;
}

static int k_fd(void) { return k.epfd; }

static int
k_timeout(void)
{
	int32_t d, e;

	if(k.active && !k.dark && k.nout > 0 && k.pix == NULL)
		return 0;	/* new layout: the core has a frame to draw */
	d = -1;
	if(k.repkey){
		d = (int32_t)(k.repnext - wm_msec());
		if(d < 0)
			d = 0;
	}
	if(k.retry && k.active && !k.dark && k.nout > 0){	/* else k_flush never clears it: poll would spin */
		e = (int32_t)(k.retry - wm_msec());
		if(e < 0)
			e = 0;
		if(d < 0 || e < d)
			d = e;
	}
	return d;
}

/* Before each poll: show what changed on the outputs that can take it. */
static void
k_flush(void)
{
	int i, n;

	if(!k.active || k.dark || k.pix == NULL || k.nout == 0)
		return;
	if(k.needmodeset){
		k.retry = 0;	/* or k_timeout says 0 as long as modeset fails */
		modeset();
		if(k.needmodeset)
			return;
		/* a client's buffer can be back on the screen at once */
		for(i = 0; i < k.nout; i++)
			if(k.gpu != Gpunone && core_scanout(k.out[i].x, k.out[i].y, k.out[i].mode.hdisplay, k.out[i].mode.vdisplay))
				k.out[i].dirty = 1;
	}
	if(k.retry){
		if((int32_t)(k.retry - wm_msec()) > 0)
			return;
		k.retry = 0;
	}
	n = k.nout;
	for(i = 0; i < k.nout; i++)
		if(k.out[i].dirty && !k.out[i].flipping){
			flip(&k.out[i]);
			if(k.nout != n || k.pix == NULL || k.needmodeset)
				break;	/* the outputs changed under us */
		}
}

/* A DRM event from udev: a monitor may have come or gone. */
static void
hotplug(void)
{
	struct udev_device *d;
	int ours;

	ours = 0;
	while((d = udev_monitor_receive_device(k.mon)) != NULL){
		if(udev_device_get_devnum(d) == k.devnum)
			ours = 1;
		udev_device_unref(d);
	}
	/* on another VT the device isn't ours; seat_enable looks again */
	if(ours && k.active && scanoutputs(0))
		layout();
}

static int
k_dispatch(int revents)
{
	struct epoll_event ev[8];
	drmEventContext ec;
	int i, n;

	(void)revents;
	n = epoll_wait(k.epfd, ev, 8, 0);
	for(i = 0; i < n; i++){
		if(ev[i].data.fd == k.drmfd){
			memset(&ec, 0, sizeof ec);
			ec.version = 3;
			ec.page_flip_handler2 = flipdone;
			drmHandleEvent(k.drmfd, &ec);
		}else if(ev[i].data.fd == libinput_get_fd(k.li))
			inputevents();
		else if(k.mon && ev[i].data.fd == udev_monitor_get_fd(k.mon))
			hotplug();
		else if(libseat_dispatch(k.seat, 0) < 0){
			fprintf(stderr, "p9wm: lost the seat\n");
			return -1;
		}
	}
	if(k.repkey && k.active && (int32_t)(k.repnext - wm_msec()) <= 0){
		core_key(k.reprune, k.repbase, k.repmods);
		k.repnext = wm_msec() + 1000/Reprate;
	}
	return 0;
}

/* The core may draw a frame: some output could show it now. */
static int
k_ready(void)
{
	int i;

	if(!k.active || k.dark || k.nout == 0)
		return 0;
	if(k.needmodeset)
		return 1;
	for(i = 0; i < k.nout; i++)
		if(!k.out[i].flipping)
			return 1;
	return 0;
}

/* Note the damage per output; k_flush, which comes next, shows it. */
static void
k_present(const uint32_t *pix, int stride, int w, int h, const Damage *d)
{
	Out *o;
	Box b;
	int i, j;

	if(w != k.w || h != k.h)
		return;
	k.pix = pix;
	k.stride = stride;
	for(i = 0; i < k.nout; i++){
		o = &k.out[i];
		for(j = 0; j < d->n; j++){
			b = d->b[j];
			b.x0 -= o->x; if(b.x0 < 0) b.x0 = 0;
			b.y0 -= o->y; if(b.y0 < 0) b.y0 = 0;
			b.x1 -= o->x; if(b.x1 > o->mode.hdisplay) b.x1 = o->mode.hdisplay;
			b.y1 -= o->y; if(b.y1 > o->mode.vdisplay) b.y1 = o->mode.vdisplay;
			if(b.x0 >= b.x1 || b.y0 >= b.y1)
				continue;
			o->dirty = 1;
			damage_add(&o->buf[0].d, b);
			damage_add(&o->buf[1].d, b);
		}
	}
}

static void
k_setcursor(const uint32_t *argb, int w, int h, int hx, int hy)
{
	int y;

	if(k.cursor.pix == NULL || w > Curw || h > Curh)
		return;
	memset(k.cursor.pix, 0, k.cursor.size);
	for(y = 0; y < h; y++)
		memcpy((char*)k.cursor.pix + y*k.cursor.pitch, argb + y*w, 4*w);
	k.curhx = hx;
	k.curhy = hy;
	k.hascursor = 1;
	for(y = 0; y < k.nout; y++)
		k.out[y].curon = -1;	/* set it again, with this hotspot */
	movecursor();
}

static void
k_warp(int x, int y)
{
	k.x = x;
	k.y = y;
	clampxy();
	movecursor();
}

Backend kms_backend = {
	"kms",
	k_init,
	k_fd,
	k_timeout,
	k_flush,
	k_dispatch,
	k_ready,
	k_present,
	k_setcursor,
	NULL,
	NULL,
	k_warp,
	layout,
	k_nogpu,
	k_scanfree,
	k_scanmods,
	k_inputset,
	k_power,
};
