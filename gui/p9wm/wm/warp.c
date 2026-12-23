/*
 * draw(3)'s 'w', which 9front has and plan9port hasn't: draw src through an
 * affine map (scaled, rotated, sheared). It behaves as 9front's
 * memaffinewarp; page and other programs that zoom use it.
 */
#include <u.h>
#include <libc.h>
#include <draw.h>
#include <memdraw.h>
#include <memlayer.h>
#include <mouse.h>
#include <cursor.h>
#include <keyboard.h>
#include <drawfcall.h>
#include "p9p-devdraw.h"

enum { Fix = 13, One = 1<<Fix };	/* 19.13 fixed point */

typedef struct {
	Memimage *i;	/* what is needed of src, a8r8g8b8 */
	Rectangle r;	/* src's pixels */
	int repl;
} Samples;

static u32int
pixel(Samples *s, vlong x, vlong y)
{
	Point p;

	if(x < s->r.min.x || x >= s->r.max.x || y < s->r.min.y || y >= s->r.max.y){
		if(!s->repl || x != (int)x || y != (int)y)
			return 0;
		p = drawrepl(s->r, Pt(x, y));
		x = p.x;
		y = p.y;
	}
	if(!ptinrect(Pt(x, y), s->i->r))
		return 0;
	return *(u32int*)byteaddr(s->i, Pt(x, y));
}

static int
mix(int a, int b, int t)
{
	return a + ((b-a)*t >> Fix);
}

static u32int
smoothpixel(Samples *s, vlong x, vlong y, int fx, int fy)
{
	u32int c[4], v;
	int i;

	c[0] = pixel(s, x, y);
	c[1] = pixel(s, x+1, y);
	c[2] = pixel(s, x, y+1);
	c[3] = pixel(s, x+1, y+1);
	v = 0;
	for(i = 0; i < 32; i += 8)
		v |= (u32int)mix(mix(c[0]>>i & 0xFF, c[1]>>i & 0xFF, fx),
			mix(c[2]>>i & 0xFF, c[3]>>i & 0xFF, fx), fy) << i;
	return v;
}

/* The map from r's pixels, with dp the origin, to src's from sp, in Fix. */
static void
map(int m[6], Point dp, Point sp, int x, int y, vlong *sx, vlong *sy)
{
	vlong px, py;

	px = (((vlong)x - dp.x)<<Fix) + One/2;
	py = (((vlong)y - dp.y)<<Fix) + One/2;
	*sx = (px*m[0]>>Fix) + (py*m[1]>>Fix) + m[2] + ((vlong)sp.x<<Fix);
	*sy = (px*m[3]>>Fix) + (py*m[4]>>Fix) + m[5] + ((vlong)sp.y<<Fix);
}

int
drawwarp(Memimage *dst, Point dp, Rectangle r, Memimage *src, Point sp, int m[6], int smooth, int op)
{
	Samples s;
	Memimage *out;
	Rectangle need;
	vlong x, y, x0, y0, x1, y1;
	u32int *o, c, a, v;
	int i, blend;

	if(!rectclip(&r, dst->clipr) || !rectclip(&r, dst->r) || Dx(r) <= 0 || Dy(r) <= 0)
		return 0;
	s.r = src->clipr;
	if(!rectclip(&s.r, src->r) || Dx(s.r) <= 0 || Dy(s.r) <= 0)
		return 0;
	s.repl = (src->flags & Frepl) != 0;
	need = s.r;
	if(!s.repl){	/* r's corners bound it */
		x0 = y0 = 1LL<<62;
		x1 = y1 = -x0;
		for(i = 0; i < 4; i++){
			map(m, dp, sp, i&1 ? r.max.x : r.min.x, i&2 ? r.max.y : r.min.y, &x, &y);
			x0 = x < x0 ? x : x0;
			x1 = x > x1 ? x : x1;
			y0 = y < y0 ? y : y0;
			y1 = y > y1 ? y : y1;
		}
		x0 = (x0>>Fix) - 1;
		y0 = (y0>>Fix) - 1;
		x1 = (x1>>Fix) + 3;
		y1 = (y1>>Fix) + 3;
		if(x0 > need.min.x)
			need.min.x = x0 < need.max.x ? x0 : need.max.x;
		if(y0 > need.min.y)
			need.min.y = y0 < need.max.y ? y0 : need.max.y;
		if(x1 < need.max.x)
			need.max.x = x1 > need.min.x ? x1 : need.min.x;
		if(y1 < need.max.y)
			need.max.y = y1 > need.min.y ? y1 : need.min.y;
		if(Dx(need) <= 0 || Dy(need) <= 0)	/* all of it is off src */
			need = Rect(s.r.min.x, s.r.min.y, s.r.min.x+1, s.r.min.y+1);
	}
	if((s.i = allocmemimage(need, ARGB32)) == nil)
		return -1;
	if((out = allocmemimage(r, ARGB32)) == nil){
		freememimage(s.i);
		return -1;
	}
	memdraw(s.i, need, src, need.min, nil, ZP, S);

	/* as 9front: colours aren't premultiplied here, and any op but SoverD,
	 * or a source without alpha, replaces */
	blend = op == SoverD && (src->flags & Falpha);
	for(i = r.min.y; i < r.max.y; i++){
		o = (u32int*)byteaddr(out, Pt(r.min.x, i));
		map(m, dp, sp, r.min.x, i, &x, &y);
		for(v = 0; v < Dx(r); v++, x += m[0], y += m[3]){
			if(smooth)
				c = smoothpixel(&s, x>>Fix, y>>Fix, x&(One-1), y&(One-1));
			else
				c = pixel(&s, x>>Fix, y>>Fix);
			a = c>>24;
			if(blend && a != 0xFF)
				c = a<<24 | (c>>16&0xFF)*a/255<<16 | (c>>8&0xFF)*a/255<<8 | (c&0xFF)*a/255;
			o[v] = c;
		}
	}
	memdraw(dst, r, out, r.min, nil, ZP, blend ? SoverD : S);
	freememimage(out);
	freememimage(s.i);
	return 0;
}
