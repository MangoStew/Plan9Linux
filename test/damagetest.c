/* gui/p9wm/wm/damage.c: random boxes, against a map of the pixels. */
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include "../gui/p9wm/wm/p9wm.h"

enum { W = 640, H = 400 };
static char want[H][W];

static Box
some(void)
{
	Box b;

	b.x0 = rand()%W;
	b.y0 = rand()%H;
	b.x1 = b.x0 + rand()%(rand()%3 ? 40 : W);
	b.y1 = b.y0 + rand()%(rand()%3 ? 40 : H);
	if(b.x1 > W) b.x1 = W;
	if(b.y1 > H) b.y1 = H;
	return b;
}

static int
in(Box b, int x, int y)
{
	return x >= b.x0 && x < b.x1 && y >= b.y0 && y < b.y1;
}

static void
bad(const char *why, int round)
{
	printf("round %d: %s\n", round, why);
	exit(1);
}

int
main(void)
{
	Damage d;
	Box b;
	int i, j, x, y, n, round, whole, apart;

	apart = 0;
	for(round = 0; round < 3000; round++){
		memset(&d, 0, sizeof d);
		memset(want, 0, sizeof want);
		n = 1 + rand()%8;
		for(i = 0; i < n; i++){
			b = some();
			damage_add(&d, b);
			for(y = b.y0; y < b.y1; y++)
				if(b.x1 > b.x0)
					memset(&want[y][b.x0], 1, b.x1 - b.x0);
		}
		b = some();
		whole = 0;
		for(i = 0; i < 100 && damage_whole(&d, b); i++)
			whole = 1;
		if(i == 100)
			bad("damage_whole has no end", round);
		if(d.n < 0 || d.n > Maxboxes)
			bad("too many boxes", round);
		apart += d.n > 1;
		for(y = 0; y < H; y++)
			for(x = 0; x < W; x++)
				if(want[y][x] || whole && in(b, x, y)){
					for(j = 0; j < d.n && !in(d.b[j], x, y); j++)
						;
					if(j == d.n)
						bad("a pixel is missing", round);
				}
		/* what touches b has all of it, and is alone */
		for(i = j = 0; i < d.n; i++)
			if(b.x0 < b.x1 && b.y0 < b.y1 && d.b[i].x0 < b.x1 && b.x0 < d.b[i].x1
			&& d.b[i].y0 < b.y1 && b.y0 < d.b[i].y1){
				j++;
				if(d.b[i].x0 > b.x0 || d.b[i].y0 > b.y0 || d.b[i].x1 < b.x1 || d.b[i].y1 < b.y1)
					bad("a part of a whole", round);
			}
		if(j > 1)
			bad("a whole twice", round);
	}
	if(apart < 100)
		bad("never more than one box", apart);
	return 0;
}
