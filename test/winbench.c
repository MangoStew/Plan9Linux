/* How long a program waits for p9wm, by gui/ports/p9win.c. Run it where
 * /wm/clone is: in a window of p9wm -ns, say. P9NOSOCK=1: by the files alone.
 * Prints medians in ms, and the processor time it took itself. */
#include <poll.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/resource.h>
#include <time.h>
#include "../gui/ports/p9win.h"

enum { Nopen = 15, Nshow = 200 };

static double
now(void)
{
	struct timespec t;

	clock_gettime(CLOCK_MONOTONIC, &t);
	return t.tv_sec*1e3 + t.tv_nsec/1e6;
}

static int
cmp(const void *a, const void *b)
{
	double d;

	d = *(double*)a - *(double*)b;
	return (d > 0) - (d < 0);
}

static void
say(const char *what, double *v, int n)
{
	qsort(v, n, sizeof *v, cmp);
	printf("%-34s %8.3f   90%%: %8.3f\n", what, v[n/2], v[n*9/10]);
	fflush(stdout);
}

/* events until one of type; 0: none came */
static int
until(P9win *w, int type)
{
	P9event e;
	struct pollfd p;

	for(;;){
		while(p9win_event(w, &e))
			if(e.type == type)
				return 1;
		p.fd = p9win_fd(w);
		p.events = POLLIN;
		if(poll(&p, 1, 2000) <= 0)
			return 0;
	}
}

int
main(void)
{
	static double v[Nshow], u[Nshow];
	P9win *w;
	struct rusage r;
	double t;
	int i, x, y, st, part;
	uint32_t *pix;

	for(i = 0; i < Nopen; i++){
		t = now();
		if((w = p9win_open(1)) == NULL || p9win_size(w, &x, &y) < 0){
			perror("p9win_open");
			return 1;
		}
		v[i] = now() - t;
		if(!until(w, P9scale))		/* the last thing a new window hears */
			puts("no P9scale");
		u[i] = now() - t;
		p9win_close(w);
	}
	say("a new window: open, and its size", v, Nopen);
	say("... and focus and scale", u, Nopen);
	if((w = p9win_open(1)) == NULL || p9win_size(w, &x, &y) < 0)
		return 1;
	for(part = 1; part >= 0; part--){
		for(i = 0; i < Nshow; i++){
			if((pix = p9win_pixels(w, x, y, &st)) == NULL)
				return 1;
			pix[0] = i*0x10101;
			t = now();
			if(p9win_show(w, 0, 0, part ? 8 : x, part ? 8 : y) < 0)
				return 1;
			v[i] = now() - t;
			p9win_vsync(w);
			u[i] = now() - t;
		}
		say(part ? "show 8 by 8 pixels" : "show all", v, Nshow);
		say("... until it is on the screen", u, Nshow);
	}
	getrusage(RUSAGE_SELF, &r);
	printf("%-34s %8.3f\n", "processor time, all of it",
		(r.ru_utime.tv_sec + r.ru_stime.tv_sec)*1e3 + (r.ru_utime.tv_usec + r.ru_stime.tv_usec)/1e3);
	p9win_close(w);
	return 0;
}
