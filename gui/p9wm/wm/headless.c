/*
 * Headless backend: no display, for scripted tests. Input comes from
 * /wm/ctl (mouse, key); if an argument is given, each frame is written
 * there as a PPM (via a temporary file, renamed into place).
 * $P9WM_HZ: at most so many frames a second, as a monitor has it; without
 * it, as many as can be drawn, which leaves programs less of the machine.
 */
#define _GNU_SOURCE
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include "p9wm.h"

static char *path;
static int period;		/* ms */
static uint32_t last;

static int
hl_init(int w, int h, const char *arg)
{
	const char *hz;

	if(arg && arg[0])
		path = strdup(arg);
	if((hz = getenv("P9WM_HZ")) != NULL && atoi(hz) > 0)
		period = 1000/atoi(hz);
	core_resize(w > 0 ? w : 1024, h > 0 ? h : 768);
	return 0;
}

static int hl_fd(void) { return -1; }
static void hl_flush(void) { }
static int hl_dispatch(int revents) { (void)revents; return 0; }

/* ms until the next frame may be; 0: now */
static int
left(void)
{
	uint32_t d;

	d = wm_msec() - last;
	return d < (uint32_t)period ? period - (int)d : 0;
}

static int hl_ready(void) { return left() == 0; }

static int
hl_timeout(void)
{
	int t;

	t = left();
	return t > 0 ? t : -1;
}

static void
hl_present(const uint32_t *pix, int stride, int w, int h, int x0, int y0, int x1, int y1)
{
	char *tmp;
	FILE *f;
	int x, y;
	uint32_t v;
	unsigned char *row;

	(void)x0; (void)y0; (void)x1; (void)y1;
	last = wm_msec();
	if(path == NULL)
		return;
	if(asprintf(&tmp, "%s.tmp", path) < 0)
		return;
	f = fopen(tmp, "w");
	if(f == NULL){
		perror(tmp);
		free(tmp);
		return;
	}
	row = malloc(3*w);
	fprintf(f, "P6\n%d %d\n255\n", w, h);
	for(y = 0; y < h; y++){
		for(x = 0; x < w; x++){
			v = pix[y*(stride/4) + x];
			row[3*x] = v>>16;
			row[3*x+1] = v>>8;
			row[3*x+2] = v;
		}
		fwrite(row, 3, w, f);
	}
	free(row);
	if(fclose(f) == 0)
		rename(tmp, path);
	free(tmp);
}

static void
hl_setcursor(const uint32_t *argb, int w, int h, int hx, int hy)
{
	(void)argb; (void)w; (void)h; (void)hx; (void)hy;
}

static Output fake[Maxout];
static int nfake;

/* ctl outputs, for tests. */
void
hl_outputs(const Output *o, int n)
{
	memmove(fake, o, n*sizeof fake[0]);
	nfake = n;
	core_place(fake, nfake);
	core_outputs(fake, nfake);
}

static void
hl_relayout(void)
{
	if(nfake > 0)
		hl_outputs(fake, nfake);
}

static void hl_warp(int x, int y) { (void)x; (void)y; }

Backend headless_backend = {
	"headless",
	hl_init,
	hl_fd,
	hl_timeout,
	hl_flush,
	hl_dispatch,
	hl_ready,
	hl_present,
	hl_setcursor,
	NULL,
	NULL,
	hl_warp,
	hl_relayout,
};
