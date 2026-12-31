/* For step12-kms.sh, preloaded into p9wm -b kms: a seat and a display that
 * aren't there. The DRM device, its buffers and the GPU are real, but no
 * commit reaches the kernel, we are never DRM master, and no input device
 * is opened, so the desktop running meanwhile notices nothing.
 *
 * KMSFAKE=dir	SIGUSR1: write what is on the "screen" to dir/shown.ppm
 *		SIGUSR2: another VT comes in front, for 0.2 s
 * KMSREFUSE=mod|gpu|client	refuse buffers with modifiers, or all but dumb
 *		ones (also once dir/nogpu exists), or clients' (those p9wm imported)
 */
#define _GNU_SOURCE
#include <dlfcn.h>
#include <errno.h>
#include <fcntl.h>
#include <gbm.h>
#include <libseat.h>
#include <poll.h>
#include <signal.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/epoll.h>
#include <sys/eventfd.h>
#include <sys/mman.h>
#include <sys/timerfd.h>
#include <unistd.h>
#include <xf86drm.h>
#include <xf86drmMode.h>
#include <drm_fourcc.h>

typedef struct Fb Fb;
struct Fb { uint32_t id, handle[4], pitch[4], off[4]; uint64_t mod; int w, h, n, gpu, client; uint32_t fmt; };
static Fb fbs[64];
static int nfb, drmfd = -1, timer = -1, seatev = -1, active, hidden;
static uint32_t crtc, shown;
static const struct libseat_seat_listener *lis;
static void *ldata;
static volatile sig_atomic_t wantshot, wantvt;
static int commits, fences, imported;

static void onsig(int s) { uint64_t one = 1; if(s == SIGUSR1) wantshot = 1; else wantvt = 1; write(seatev, &one, 8); }

struct libseat *
libseat_open_seat(const struct libseat_seat_listener *l, void *data)
{
	lis = l;
	ldata = data;
	seatev = eventfd(0, EFD_NONBLOCK|EFD_CLOEXEC);
	timer = timerfd_create(CLOCK_MONOTONIC, TFD_NONBLOCK|TFD_CLOEXEC);
	signal(SIGUSR1, onsig);
	signal(SIGUSR2, onsig);
	return (struct libseat*)&fbs;
}
int libseat_get_fd(struct libseat *s) { return seatev; }
const char *libseat_seat_name(struct libseat *s) { return "seat0"; }
int libseat_disable_seat(struct libseat *s) { return 0; }
int libseat_close_device(struct libseat *s, int id) { return 0; }
int libseat_switch_session(struct libseat *s, int n) { return 0; }

int
libseat_open_device(struct libseat *s, const char *path, int *fd)
{
	if(strncmp(path, "/dev/dri/", 9) != 0){
		errno = EACCES;
		return -1;
	}
	*fd = drmfd = open(path, O_RDWR|O_CLOEXEC);
	if(drmfd >= 0)
		drmDropMaster(drmfd);
	return drmfd < 0 ? -1 : 1;
}

/* The buffer on screen, whatever its layout, as the display would read it. */
static void
shot(void)
{
	char path[256], tmp[256];
	struct gbm_device *g;
	struct gbm_import_fd_modifier_data im;
	struct drm_mode_map_dumb md;
	struct gbm_bo *bo = NULL;
	Fb *f = NULL;
	uint32_t stride, v;
	void *map = NULL;
	char *p = NULL;
	FILE *o;
	int i, x, y, fd;

	for(i = 0; i < nfb; i++)
		if(fbs[i].id == shown)
			f = &fbs[i];
	if(f == NULL)
		return;
	fd = open("/dev/dri/renderD128", O_RDWR|O_CLOEXEC);
	g = gbm_create_device(fd);
	if(f->gpu){
		memset(&im, 0, sizeof im);
		im.width = f->w; im.height = f->h; im.format = f->fmt;
		im.num_fds = f->n; im.modifier = f->mod;
		for(i = 0; i < f->n; i++){
			drmPrimeHandleToFD(drmfd, f->handle[i], O_CLOEXEC, &im.fds[i]);
			im.strides[i] = f->pitch[i];
			im.offsets[i] = f->off[i];
		}
		bo = gbm_bo_import(g, GBM_BO_IMPORT_FD_MODIFIER, &im, GBM_BO_USE_RENDERING);
		if(bo)
			p = gbm_bo_map(bo, 0, 0, f->w, f->h, GBM_BO_TRANSFER_READ, &stride, &map);
	}else{
		memset(&md, 0, sizeof md);
		md.handle = f->handle[0];
		drmIoctl(drmfd, DRM_IOCTL_MODE_MAP_DUMB, &md);
		stride = f->pitch[0];
		p = mmap(NULL, (size_t)stride*f->h, PROT_READ, MAP_SHARED, drmfd, md.offset);
	}
	if(p == NULL || p == MAP_FAILED){
		fprintf(stderr, "kmsfake: can't read the buffer: %s\n", strerror(errno));
		return;
	}
	snprintf(path, sizeof path, "%s/shown.ppm", getenv("KMSFAKE"));
	snprintf(tmp, sizeof tmp, "%s.tmp", path);
	o = fopen(tmp, "w");
	fprintf(o, "P6\n%d %d\n255\n", f->w, f->h);
	for(y = 0; y < f->h; y++)
		for(x = 0; x < f->w; x++){
			v = ((uint32_t*)(p + (size_t)y*stride))[x];
			if(f->fmt == DRM_FORMAT_XBGR8888)
				v = v>>16 & 255 | v & 0xff00 | (v & 255)<<16;
			if(f->fmt == DRM_FORMAT_XRGB2101010)
				v = (v>>22 & 255)<<16 | (v>>12 & 255)<<8 | v>>2 & 255;
			if(f->fmt == DRM_FORMAT_XBGR2101010)
				v = (v>>2 & 255)<<16 | (v>>12 & 255)<<8 | v>>22 & 255;
			putc(v>>16 & 255, o); putc(v>>8 & 255, o); putc(v & 255, o);
		}
	fclose(o);
	rename(tmp, path);
	if(bo){
		gbm_bo_unmap(bo, map);
		gbm_bo_destroy(bo);
	}else
		munmap(p, (size_t)stride*f->h);
	gbm_device_destroy(g);
	close(fd);
	imported = 0;
	fprintf(stderr, "kmsfake: %s%s buffer, modifier %#llx, %d commits, %d with fences\n",
		f->client ? "client's " : "", f->gpu ? "GPU" : "dumb", (unsigned long long)f->mod, commits, fences);
}

int
libseat_dispatch(struct libseat *s, int timeout)
{
	uint64_t n;

	read(seatev, &n, 8);
	if(!active){
		active = 1;
		lis->enable_seat(s, ldata);
	}
	if(wantshot){
		wantshot = 0;
		shot();
	}
	if(wantvt){
		wantvt = 0;
		hidden = 1;
		lis->disable_seat(s, ldata);
		usleep(200000);
		hidden = 0;
		lis->enable_seat(s, ldata);
	}
	return 0;
}

int
epoll_ctl(int ep, int op, int fd, struct epoll_event *ev)
{
	static int (*real)(int, int, int, struct epoll_event*);

	if(real == NULL)
		real = dlsym(RTLD_NEXT, "epoll_ctl");
	if(fd == drmfd && drmfd >= 0)
		real(ep, op, timer, ev);	/* flips come from it, as if from drmfd */
	return real(ep, op, fd, ev);
}

int
drmHandleEvent(int fd, drmEventContextPtr ec)
{
	uint64_t n;

	if(read(timer, &n, 8) == 8)
		ec->page_flip_handler2(fd, 0, 0, 0, crtc, NULL);
	return 0;
}

struct gbm_bo*
gbm_bo_import(struct gbm_device *g, uint32_t type, void *b, uint32_t flags)
{
	static struct gbm_bo *(*real)(struct gbm_device*, uint32_t, void*, uint32_t);

	if(real == NULL)
		real = dlsym(RTLD_NEXT, "gbm_bo_import");
	imported = 1;
	return real(g, type, b, flags);
}

int
drmModeRmFB(int fd, uint32_t id)
{
	static int (*real)(int, uint32_t);
	char path[256];
	int i;

	if(real == NULL)
		real = dlsym(RTLD_NEXT, "drmModeRmFB");
	snprintf(path, sizeof path, "%s/nogpu", getenv("KMSFAKE"));
	for(i = 0; i < nfb; i++)
		if(fbs[i].id == id){
			/* when the GPU goes a modeset follows: a flicker, no more */
			if(fbs[i].client && id == shown && !hidden && access(path, F_OK) != 0)
				fprintf(stderr, "kmsfake: BAD: the buffer on screen is freed\n");
			fbs[i].id = 0;
		}
	return real(fd, id);
}

static int
add(int fd, uint32_t w, uint32_t h, const uint32_t *ha, const uint32_t *p, const uint32_t *o, uint64_t mod, uint32_t id, int gpu)
{
	Fb *f;
	int i;

	for(i = 0; i < nfb && fbs[i].id; i++)
		;
	if(i == 64){
		fprintf(stderr, "kmsfake: BAD: too many framebuffers\n");
		return 0;
	}
	if(i == nfb)
		nfb++;
	f = &fbs[i];
	memset(f, 0, sizeof *f);
	f->id = id; f->w = w; f->h = h; f->mod = mod; f->gpu = gpu; f->fmt = DRM_FORMAT_XRGB8888;
	for(f->n = 0; f->n < 4 && ha[f->n]; f->n++){
		f->handle[f->n] = ha[f->n]; f->pitch[f->n] = p[f->n]; f->off[f->n] = o[f->n];
	}
	return 0;
}

int
drmModeAddFB2WithModifiers(int fd, uint32_t w, uint32_t h, uint32_t fmt, const uint32_t ha[4], const uint32_t p[4],
	const uint32_t o[4], const uint64_t m[4], uint32_t *id, uint32_t flags)
{
	static int (*real)(int, uint32_t, uint32_t, uint32_t, const uint32_t*, const uint32_t*, const uint32_t*, const uint64_t*, uint32_t*, uint32_t);
	int r;

	if(real == NULL)
		real = dlsym(RTLD_NEXT, "drmModeAddFB2WithModifiers");
	r = real(fd, w, h, fmt, ha, p, o, m, id, flags);
	if(r == 0)
		if(m)	/* NULL: libdrm does drmModeAddFB2 with this */
			add(fd, w, h, ha, p, o, m[0], *id, 1);
	if(r == 0 && m)
		for(int i = 0; i < nfb; i++)
			if(fbs[i].id == *id){
				fbs[i].client = imported;
				fbs[i].fmt = fmt;
			}
	imported = 0;
	return r;
}

int
drmModeAddFB2(int fd, uint32_t w, uint32_t h, uint32_t fmt, const uint32_t ha[4], const uint32_t p[4],
	const uint32_t o[4], uint32_t *id, uint32_t flags)
{
	static int (*real)(int, uint32_t, uint32_t, uint32_t, const uint32_t*, const uint32_t*, const uint32_t*, uint32_t*, uint32_t);
	struct drm_mode_map_dumb md;
	int r;

	if(real == NULL)
		real = dlsym(RTLD_NEXT, "drmModeAddFB2");
	r = real(fd, w, h, fmt, ha, p, o, id, flags);
	memset(&md, 0, sizeof md);
	md.handle = ha[0];
	if(r == 0)	/* only dumb buffers can be mapped so */
		add(fd, w, h, ha, p, o, DRM_FORMAT_MOD_INVALID, *id, drmIoctl(fd, DRM_IOCTL_MODE_MAP_DUMB, &md) != 0);
	return r;
}

/* The commit being put together: its buffer, CRTC and fence. */
static uint32_t cfb, ccrtc;
static int cfence, coff;	/* coff: CRTCs that it turns off */
static int lights = 1;

drmModeAtomicReqPtr
drmModeAtomicAlloc(void)
{
	static drmModeAtomicReqPtr (*real)(void);

	if(real == NULL)
		real = dlsym(RTLD_NEXT, "drmModeAtomicAlloc");
	cfb = ccrtc = 0;
	coff = 0;
	cfence = -1;
	return real();
}

int
drmModeAtomicAddProperty(drmModeAtomicReqPtr r, uint32_t obj, uint32_t prop, uint64_t v)
{
	drmModePropertyPtr p = drmModeGetProperty(drmfd, prop);

	if(p == NULL || prop == 0)
		fprintf(stderr, "kmsfake: BAD property %u\n", prop);
	else if(strcmp(p->name, "FB_ID") == 0)
		cfb = v;
	else if(strcmp(p->name, "CRTC_ID") == 0 && v)
		ccrtc = v;
	else if(strcmp(p->name, "IN_FENCE_FD") == 0)
		cfence = v;
	else if(strcmp(p->name, "ACTIVE") == 0 && v == 0)
		coff++;
	drmModeFreeProperty(p);
	return 0;
}

int
drmModeAtomicCommit(int fd, const drmModeAtomicReqPtr r, uint32_t flags, void *data)
{
	const char *no = getenv("KMSREFUSE");
	char path[256];
	struct itimerspec it = { .it_value.tv_nsec = 16000000 };
	Fb *f = NULL;
	int i;

	snprintf(path, sizeof path, "%s/nogpu", getenv("KMSFAKE"));
	if(access(path, F_OK) == 0)	/* it turns up later */
		no = "gpu";
	for(i = 0; i < nfb; i++)
		if(fbs[i].id == cfb)
			f = &fbs[i];
	if(hidden){
		errno = EACCES;
		return -1;
	}
	if(cfb == 0 && coff > 0){
		lights = 0;
		fprintf(stderr, "kmsfake: dark\n");
		return 0;
	}
	if(!lights){
		if(!(flags & (DRM_MODE_ATOMIC_ALLOW_MODESET|DRM_MODE_ATOMIC_TEST_ONLY)))
			fprintf(stderr, "kmsfake: BAD flip in the dark\n");
		else if(flags & DRM_MODE_ATOMIC_ALLOW_MODESET){
			lights = 1;
			fprintf(stderr, "kmsfake: light\n");
		}
	}
	if(f == NULL || no && f->gpu && (strcmp(no, "gpu") == 0 || strcmp(no, "client") == 0 && f->client
	|| strcmp(no, "mod") == 0 && f->mod != DRM_FORMAT_MOD_INVALID)){
		if(f == NULL)
			fprintf(stderr, "kmsfake: BAD framebuffer %u\n", cfb);
		errno = EINVAL;
		return -1;
	}
	if(flags & DRM_MODE_ATOMIC_TEST_ONLY)
		return 0;
	if(cfence >= 0){
		struct pollfd p = { cfence, POLLIN, 0 };
		do
			i = poll(&p, 1, 2000);
		while(i < 0 && errno == EINTR);
		if(i != 1 || !(p.revents & POLLIN))
			fprintf(stderr, "kmsfake: BAD fence: poll %d, events %#x\n", i, p.revents);
		fences++;
	}
	if(ccrtc)
		crtc = ccrtc;
	commits++;
	shown = cfb;
	if(flags & DRM_MODE_PAGE_FLIP_EVENT)
		timerfd_settime(timer, 0, &it, NULL);
	return 0;
}

int drmModeSetCursor(int fd, uint32_t c, uint32_t bo, uint32_t w, uint32_t h) { return 0; }
int drmModeSetCursor2(int fd, uint32_t c, uint32_t bo, uint32_t w, uint32_t h, int32_t x, int32_t y) {
	static int ox = -1, oy = -1;

	if(x != ox || y != oy)
		fprintf(stderr, "kmsfake: cursor %d %d\n", ox = x, oy = y);
	return 0;
}
int drmModeMoveCursor(int fd, uint32_t c, int x, int y) { return 0; }
