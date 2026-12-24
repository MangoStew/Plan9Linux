/* For step13-ports.sh: shows red, then gives p9wm new GPU buffers for all its
 * slots, as a program does at a new size, and draws nothing in them. */
#include "../gui/ports/p9gl.c"

typedef void Clearcol(float, float, float, float);
typedef void Clear(unsigned);

int
main(void)
{
	P9glconf c = { .major = 3, .minor = 3, .core = 1 };
	P9win *w;
	P9gl *g;
	int x, y, i;

	setenv("P9GL", "blit", 1);	/* these slots are that path's */
	if((w = p9win_open(0)) == NULL || p9win_size(w, &x, &y) < 0
	|| (g = p9gl_open(&c, NULL, x, y)) == NULL || p9gl_current(g) < 0)
		return 1;
	((Clearcol*)p9gl_proc("glClearColor"))(1, 0, 0, 1);
	for(i = 0; i < 4; i++){
		((Clear*)p9gl_proc("glClear"))(Colourbit);
		if(p9gl_show(g, w, 1) < 0 || g->nogpu)
			return 2;
	}
	if(mkslots(g, w) < 0)
		return 3;
	p9win_title(w, "swapped");
	sleep(60);
	return 0;
}
