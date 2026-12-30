/*
 * What of the screen must be drawn again: a few boxes, so that a clock in one
 * corner and a terminal in the other don't cost all that is between them.
 * Plain C. Boxes may overlap: each is drawn whole, from the bottom up.
 */
#include <stddef.h>
#include <stdint.h>
#include "p9wm.h"

/* So many pixels drawn for nothing are cheaper than another box. */
enum { Slack = 128*128 };

static Box
hull(Box a, Box b)
{
	if(b.x0 < a.x0) a.x0 = b.x0;
	if(b.y0 < a.y0) a.y0 = b.y0;
	if(b.x1 > a.x1) a.x1 = b.x1;
	if(b.y1 > a.y1) a.y1 = b.y1;
	return a;
}

static int64_t
area(Box a)
{
	return (int64_t)(a.x1 - a.x0)*(a.y1 - a.y0);
}

/* The pixels that one box around both has too many. */
static int64_t
waste(Box a, Box b)
{
	return area(hull(a, b)) - area(a) - area(b);
}

void
damage_add(Damage *d, Box b)
{
	int i, best;

	if(b.x0 >= b.x1 || b.y0 >= b.y1)
		return;
	for(;;){
		best = -1;
		for(i = 0; i < d->n; i++)
			if(best < 0 || waste(d->b[i], b) < waste(d->b[best], b))
				best = i;
		if(best < 0 || d->n < Maxboxes && waste(d->b[best], b) > Slack)
			break;
		b = hull(d->b[best], b);
		d->b[best] = d->b[--d->n];
	}
	d->b[d->n++] = b;
}

/* If any of b is to be drawn, have all of it be, and at once: in one box.
 * Whether that changed anything. */
int
damage_whole(Damage *d, Box b)
{
	Box *p, m;
	int i, n, in;

	n = in = 0;
	m = b;
	for(i = 0; i < d->n; i++){
		p = &d->b[i];
		if(p->x0 < b.x1 && b.x0 < p->x1 && p->y0 < b.y1 && b.y0 < p->y1){
			n++;
			in = p->x0 <= b.x0 && p->y0 <= b.y0 && p->x1 >= b.x1 && p->y1 >= b.y1;
			m = hull(m, *p);
		}
	}
	if(n == 0 || n == 1 && in)
		return 0;
	for(i = 0; i < d->n; )
		if(d->b[i].x0 >= m.x0 && d->b[i].y0 >= m.y0 && d->b[i].x1 <= m.x1 && d->b[i].y1 <= m.y1)
			d->b[i] = d->b[--d->n];
		else
			i++;
	damage_add(d, m);
	return 1;
}
