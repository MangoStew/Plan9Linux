/*
 * p9gl: OpenGL in a p9win window. It draws off screen, on the GPU if EGL has
 * one, in a buffer that p9wm shows from there (with libgbm; without it, or
 * with $P9GL=blit, p9gl_show copies the frame to one, on the GPU). If p9wm
 * can't (it has no GPU, or is elsewhere) the frame is read back into the
 * window's shared memory. $P9GL=readback: always so.
 * Needs libEGL. MIT licence.
 */
#ifndef P9GL_H
#define P9GL_H
#include "p9win.h"

typedef struct P9gl P9gl;
typedef struct P9glconf P9glconf;
typedef void (*P9glproc)(void);	/* to cast to the function's type */
struct P9glconf {
	int es;			/* OpenGL ES, not OpenGL */
	int major, minor;
	int core, forward, debug;
	int srgb;	/* a wish: Mesa has no such surfaces off screen */
};

P9gl*	p9gl_open(const P9glconf*, P9gl *share, int w, int h);
void	p9gl_close(P9gl*);
int	p9gl_current(P9gl*);	/* use it in this thread; NULL: none */
int	p9gl_size(P9gl*, int w, int h);	/* what was drawn is lost */
/* The "swap buffers"; it must be current. Without vsync a frame may tear. */
int	p9gl_show(P9gl*, P9win*, int vsync);
void	p9gl_nogpu(P9gl*);	/* p9wm lost the buffers: read back from now on */
P9glproc p9gl_proc(const char *name);
int	p9gl_ext(const char *name);	/* is this EGL extension there? */
#endif
