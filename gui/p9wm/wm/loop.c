/*
 * The core thread's poll loop, and the queues between it and Go:
 * requests in (wm_request, woken through an eventfd), events out (wm_event).
 */
#define _GNU_SOURCE
#include <errno.h>
#include <poll.h>
#include <pthread.h>
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/eventfd.h>
#include <time.h>
#include <unistd.h>
#include "p9wm.h"
#include "policy.h"
#include "wm.h"

Backend *backend;

typedef struct Req Req;
struct Req {
	char *cmd;
	char *reply;
	int done;
	Req *next;
};

typedef struct Ev Ev;
struct Ev {
	char *line;
	Ev *next;
};

static pthread_mutex_t mu = PTHREAD_MUTEX_INITIALIZER;
static pthread_cond_t reqdone = PTHREAD_COND_INITIALIZER;
static pthread_cond_t evready = PTHREAD_COND_INITIALIZER;
static Req *reqs, **reqtail = &reqs;
static Ev *evs, **evtail = &evs;
static int efd = -1;
static int running, stopped;

uint32_t
wm_msec(void)
{
	struct timespec ts;

	clock_gettime(CLOCK_MONOTONIC, &ts);
	return ts.tv_sec*1000 + ts.tv_nsec/1000000;
}

/* Out of fds, a listening socket stays ready and accept keeps failing: a
 * poll that has it returns at once, for ever. So leave it out for a while. */
static uint32_t acceptafter;
static int acceptoff;

void
wm_acceptfail(void)
{
	static uint32_t told;
	uint32_t now;

	now = wm_msec();
	if(told == 0 || now - told > 10000){
		fprintf(stderr, "p9wm: accept: %s\n", strerror(errno));
		told = now ? now : 1;
	}
	acceptoff = 1;
	acceptafter = now + 100;
}

int
wm_acceptwait(void)
{
	int32_t d;

	if(!acceptoff)
		return 0;
	d = acceptafter - wm_msec();
	if(d > 0)
		return d;
	acceptoff = 0;
	return 0;
}

char*
wm_request(const char *cmd)
{
	Req r;
	uint64_t one = 1;

	memset(&r, 0, sizeof r);
	r.cmd = (char*)cmd;
	pthread_mutex_lock(&mu);
	if(!running || stopped){
		pthread_mutex_unlock(&mu);
		return strdup("!window system not running");
	}
	*reqtail = &r;
	reqtail = &r.next;
	pthread_mutex_unlock(&mu);
	if(write(efd, &one, sizeof one) < 0)
		perror("p9wm: eventfd");
	pthread_mutex_lock(&mu);
	while(!r.done)
		pthread_cond_wait(&reqdone, &mu);
	pthread_mutex_unlock(&mu);
	return r.reply;
}

static void
runreqs(void)
{
	Req *r;

	for(;;){
		pthread_mutex_lock(&mu);
		r = reqs;
		if(r){
			reqs = r->next;
			if(reqs == NULL)
				reqtail = &reqs;
		}
		pthread_mutex_unlock(&mu);
		if(r == NULL)
			return;
		r->reply = core_request(r->cmd);
		pthread_mutex_lock(&mu);
		r->done = 1;
		pthread_cond_broadcast(&reqdone);
		pthread_mutex_unlock(&mu);
	}
}

/* Fail requests that arrive after the loop ends. */
static void
stop(void)
{
	Req *r;

	pthread_mutex_lock(&mu);
	stopped = 1;
	for(r = reqs; r; r = r->next){
		r->reply = strdup("!window system quit");
		r->done = 1;
	}
	reqs = NULL;
	reqtail = &reqs;
	pthread_cond_broadcast(&reqdone);
	pthread_cond_broadcast(&evready);
	pthread_mutex_unlock(&mu);
}

void
wm_emit(const char *fmt, ...)
{
	va_list arg;
	Ev *e;

	e = calloc(1, sizeof *e);
	va_start(arg, fmt);
	if(vasprintf(&e->line, fmt, arg) < 0){
		va_end(arg);
		free(e);
		return;
	}
	va_end(arg);
	pthread_mutex_lock(&mu);
	*evtail = e;
	evtail = &e->next;
	pthread_cond_signal(&evready);
	pthread_mutex_unlock(&mu);
}

void
wm_startlocked(void)
{
	core_startlocked();
}

int
wm_kmsprobe(void)
{
	return kms_probe();
}

char*
wm_event(void)
{
	Ev *e;
	char *s;

	pthread_mutex_lock(&mu);
	while(evs == NULL && !stopped)
		pthread_cond_wait(&evready, &mu);
	e = evs;
	if(e){
		evs = e->next;
		if(evs == NULL)
			evtail = &evs;
	}
	pthread_mutex_unlock(&mu);
	if(e == NULL)
		return NULL;
	s = e->line;
	free(e);
	return s;
}

enum { Maxfd = 768+64 };

int
wm_main(const char *bname, int w, int h, const char *drawname, const char *arg)
{
	struct pollfd p[Maxfd], *xp;
	int n, nd, bfd, t, wait;
	uint64_t v;
	const char *gpu;

	if(&nested_backend != NULL && strcmp(bname, "nested") == 0)
		backend = &nested_backend;
	else if(strcmp(bname, "kms") == 0)
		backend = &kms_backend;
	else if(strcmp(bname, "win") == 0)
		backend = &win_backend;
	else if(strcmp(bname, "headless") == 0)
		backend = &headless_backend;
	else{
		fprintf(stderr, "p9wm: no backend %s in this build\n", bname);
		return 1;
	}
	efd = eventfd(0, EFD_CLOEXEC|EFD_NONBLOCK);
	if(efd < 0 || core_init(drawname) < 0)
		return 1;
	if(backend != &kms_backend){	/* kms.c asks for its own device's */
		gpu = getenv("P9WM_GPU");
		if(gpu && strcmp(gpu, "on") == 0 && gpu_init(-1, 1) < 0)
			return 1;
	}
	if(backend->init(w, h, arg) < 0){
		fprintf(stderr, "p9wm: %s backend failed\n", backend->name);
		return 1;
	}
	policy_start();
	pthread_mutex_lock(&mu);
	running = 1;
	pthread_mutex_unlock(&mu);

	while(!core_quitting()){
		policy_pump();
		draw_tell();
		core_frame();
		core_extflush();
		backend->flush();
		n = 0;
		p[n].fd = efd;
		p[n++].events = POLLIN;
		bfd = backend->fd();
		if(bfd >= 0){
			p[n].fd = bfd;
			p[n++].events = POLLIN;
		}
		wait = wm_acceptwait();
		xp = p+n;
		n += ext_pollfds(xp);
		nd = draw_pollfds(p+n, Maxfd-n);
		t = backend->timeout();
		if(wait > 0 && (t < 0 || wait < t))
			t = wait;
		wait = core_animwait();
		if(wait >= 0 && (t < 0 || wait < t))
			t = wait;
		if(poll(p, n+nd, t) < 0){
			if(errno == EINTR)
				continue;
			perror("p9wm: poll");
			break;
		}
		if(p[0].revents & POLLIN){
			while(read(efd, &v, sizeof v) > 0)
				;
			runreqs();
		}
		if(bfd >= 0 || t >= 0)
			if(backend->dispatch(bfd >= 0 ? p[1].revents : 0) < 0)
				break;
		draw_dispatch(p+n, nd);
		ext_dispatch(xp);
	}
	stop();
	return 0;
}
