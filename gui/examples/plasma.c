/*
 * An animation in shared memory: how a program on this machine shows
 * frames through a window's files. It needs no library, only /wm:
 * shm to show pictures, window's label. Draws at the monitor's rate and
 * prints that rate at the end.
 *   cc -O2 -o plasma gui/examples/plasma.c
 *   in a terminal of p9wm -ns:  ./plasma
 *   plasma [frames]	stops after so many
 */
#define _GNU_SOURCE
#include <fcntl.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mman.h>
#include <time.h>
#include <unistd.h>

static const char *wm;

static int
file(const char *name, int mode)
{
	char path[4096];
	int fd;

	snprintf(path, sizeof path, "%s/%s", wm, name);
	if((fd = open(path, mode|O_CLOEXEC)) < 0){
		perror(path);
		exit(1);
	}
	return fd;
}

static void
put(int fd, const char *s)
{
	if(write(fd, s, strlen(s)) < 0){
		perror("write");
		exit(1);
	}
}

static double
now(void)
{
	struct timespec t;

	clock_gettime(CLOCK_MONOTONIC, &t);
	return t.tv_sec + t.tv_nsec/1e9;
}

static int
tri(int v)	/* 0..255..0, every 512 */
{
	v &= 511;
	return v < 256 ? v : 511 - v;
}

int
main(int argc, char **argv)
{
	int shm, fd, l, n, w, h, nw, nh, x, y, t, frames;
	uint32_t *pix;
	char buf[128];
	double t0;

	if((wm = getenv("WM")) == NULL)
		wm = "/wm";
	frames = argc > 1 ? atoi(argv[1]) : 0;
	l = file("label", O_WRONLY);
	put(l, "plasma");
	close(l);
	shm = file("shm", O_RDWR);
	fd = -1;
	pix = NULL;
	w = h = 0;
	t0 = now();
	for(t = 0; frames == 0 || t < frames; t++){
		/* the last frame is on the screen; the window may have a new size */
		n = read(shm, buf, 36);
		if(n <= 0)
			break;		/* the window is gone */
		buf[n] = 0;
		if(sscanf(buf, "%d %d", &nw, &nh) != 2)
			break;
		if(nw != w || nh != h){
			if(pix)
				munmap(pix, (size_t)4*w*h);
			if(fd >= 0)
				close(fd);
			w = nw;
			h = nh;
			fd = memfd_create("plasma", MFD_CLOEXEC|MFD_ALLOW_SEALING);
			if(fd < 0 || ftruncate(fd, (off_t)4*w*h) < 0
			|| fcntl(fd, F_ADD_SEALS, F_SEAL_SHRINK) < 0){
				perror("memfd");
				return 1;
			}
			pix = mmap(NULL, (size_t)4*w*h, PROT_READ|PROT_WRITE, MAP_SHARED, fd, 0);
			if(pix == MAP_FAILED){
				perror("mmap");
				return 1;
			}
			snprintf(buf, sizeof buf, "buf %d %d %d %d %d", getpid(), fd, w, h, 4*w);
			put(shm, buf);
		}
		for(y = 0; y < h; y++)
			for(x = 0; x < w; x++)
				pix[y*w+x] = tri(x+3*t)<<16 | tri(y+2*t)<<8 | tri(x+y-5*t);
		put(shm, "show");	/* when it returns, pix is ours again */
	}
	printf("%d frames, %dx%d, %.0f a second\n", t, w, h, t/(now()-t0));
	return 0;
}
