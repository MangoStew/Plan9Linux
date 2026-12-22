/*
 * p9wm core, CPU path: windows, compositing, damage, the rio user
 * interface (button-3 menu, sweep, move, pick) and the requests Go sends.
 *
 * A window is an outer rectangle with a Borderwidth border; its content is
 * the screen image of the devdraw client on top of the window's client
 * stack (a program run inside a window takes it over, as under rio, and
 * gives it back when it exits). Client images are XRGB32 with origin 0,0,
 * so moving a window needs no client redraw.
 *
 * Mechanism only: what a click or a key does, where a window goes and
 * what the menu holds is policy (lua.c: rio.lua, dwl.lua). The core
 * offers the gestures (menu, sweep, pick, move, edge drag), reports
 * events, and without a policy opens windows centred and focuses on click.
 */
#include <pixman.h>
#include <poll.h>
#include "p9wm.h"
#include "core.h"
#include "policy.h"

enum {
	Bw = Borderwidth,	/* 4, as rio */
	Selborder = 4,
	Minw = 100,
	Minh = 50,
	Maxconn = 16,
	Mmargin = 4,		/* menu, as rio's menuhit */
	Mborder = 2,
	Mvspace = 2,
};

/* A surface of p9wl's: a window's content, or an overlay. */
typedef struct Ext Ext;
struct Ext {
	int	s;		/* p9wl's number */
	Win	*w;		/* its window; nil: an overlay */
	u32int	*pix;		/* shared with p9wl; nil: none yet */
	ulong	len;
	int	pw, ph, stride;
	Point	sent;		/* the size last asked for (windows) */
	Rectangle	r;	/* overlay: on screen, or in its parent */
	int	parent, kbd;	/* overlay */
};

struct Win {
	int	id;
	Rectangle r;		/* outer, screen coordinates */
	char	*label;
	int	hidden;
	Conn	*conn[Maxconn];	/* client stack; the last one draws */
	int	nconn;
	int	hadconn;
	Ext	*ext;
};

/* rio's user-interface states */
enum {
	Idle,
	Overgrab,	/* buttons went down in an overlay: it gets all */
	Grab,		/* buttons went down in the current window: it gets all */
	Swallow,	/* ignore everything until the buttons are up */
	Menumode,	/* the button that opened it held, menu shown */
	Pick,		/* choose a window with a button press */
	Picked,		/* chosen, wait for the release */
	Sweepwait,	/* wait for a button to start a sweep */
	Sweeping,	/* that button held, rectangle follows */
	Moving,		/* the button held, window outline follows */
	Bordering,	/* the button held, edges follow */
};

static Win **wins;		/* stacking order, bottom to top */
static int nwin;
static int nextid = 1;
static Win *cur;		/* current (focused) window */

static Memimage *back;		/* what the output shows */
static Rectangle dirty;		/* damage since the last frame */
static int quitting;
static Memsubfont *menufont;

static Memimage *black, *white, *red, *bgcol, *titlecol, *lighttitlecol;
static Memimage *menuback, *menuhigh, *menubord;

static struct {
	int state;
	Point xy;		/* last mouse position */
	int b;			/* last buttons */
	Win *w;			/* subject of Picked/Moving/Bordering/Grab */
	Point p0;		/* sweep origin, move/border start */
	int held;		/* button(s) the gesture follows */
	Rectangle out;		/* outline being shown, if Dx>0 */
	int edge;		/* Bordering: which edges move (1 left 2 right 4 top 8 bottom) */
	int ref;		/* policy callback waiting for the gesture, 0 none */
	int box;		/* sweep: box cursor (resize) instead of the cross */
	int onpress;		/* pick: report at the press, not the release */
	/* menu */
	Rectangle mr;
	int mhit, lasthit, mn;
	char *mitem[64];
} ui;

static Ext **exts;		/* overlays: bottom to top */
static int next;
static int extkbd = -1, extout;	/* focus p9wl knows of */
static int extmouse;		/* surface the pointer is in, for p9wl */
static int outsdirty;

/*
 * Key states, for /wm/kbd. A client whose wsysid is "N keys" (only our own
 * Go side, files.go) finds them among the runes it reads, in order.
 */
enum {
	Keydown = 1<<24,	/* | the key's rune, unshifted */
	Keyup = 2<<24,
	Keynone = 3<<24,	/* all up, as far as this client is concerned */
};
static struct {
	int code, r;
} held[32];			/* keys down that no binding took */
static int nheld;
static Conn *keyconn;		/* the client that has the keyboard */
static char *keymaptext;
static u32int extcur[64*64];	/* p9wl's cursor */
static int extcw = -1, extch, extchx, extchy;	/* extcw -1: the arrow, 0: hidden */

static int defaultplace;	/* cascade counter for centred windows */

/* An event line: to Go (/wm/event) and to the policy. */
static void
event(char *fmt, ...)
{
	va_list arg;
	char *s;

	va_start(arg, fmt);
	s = vsmprint(fmt, arg);
	va_end(arg);
	wm_emit("%s", s);
	policy_event(s);
	free(s);
}

static void setout(Rectangle);
static void uicancel(void);
static Ext *overat(Point);
static Rectangle overrect(Ext*);
static Rectangle outrect(Output*);
static void reshape(Win*, Rectangle);

/* Finish the pending gesture: tell the policy (result nil = cancelled). */
static void
uidone(char *result)
{
	int ref;

	ref = ui.ref;
	ui.ref = 0;
	if(ref)
		policy_done(ref, result);
}

/* ---- cursors ---- */

/* plan9port's arrow (devdraw bigarrow.h, MIT) */
static Cursor arrow = {
	{ -1, -1 },
	{ 0xFF, 0xFF, 0x80, 0x01, 0x80, 0x02, 0x80, 0x0C,
	  0x80, 0x10, 0x80, 0x10, 0x80, 0x08, 0x80, 0x04,
	  0x80, 0x02, 0x80, 0x01, 0x80, 0x02, 0x8C, 0x04,
	  0x92, 0x08, 0x91, 0x10, 0xA0, 0xA0, 0xC0, 0x40, },
	{ 0x00, 0x00, 0x7F, 0xFE, 0x7F, 0xFC, 0x7F, 0xF0,
	  0x7F, 0xE0, 0x7F, 0xE0, 0x7F, 0xF0, 0x7F, 0xF8,
	  0x7F, 0xFC, 0x7F, 0xFE, 0x7F, 0xFC, 0x73, 0xF8,
	  0x61, 0xF0, 0x60, 0xE0, 0x40, 0x40, 0x00, 0x00, },
};

/* rio-style cursors, drawn here: black shape (set), white outline (clr). */
static ushort crossbits[16] = {
	0x0000, 0x0180, 0x0180, 0x0180, 0x0180, 0x0180, 0x0180, 0x7FFE,
	0x7FFE, 0x0180, 0x0180, 0x0180, 0x0180, 0x0180, 0x0180, 0x0000,
};
static ushort boxbits[16] = {
	0x0000, 0x7FFE, 0x7FFE, 0x6006, 0x6006, 0x6006, 0x6006, 0x6006,
	0x6006, 0x6006, 0x6006, 0x6006, 0x6006, 0x7FFE, 0x7FFE, 0x0000,
};
static ushort sightbits[16] = {
	0x0000, 0x07E0, 0x1998, 0x2184, 0x2184, 0x4182, 0x4182, 0x7FFE,
	0x7FFE, 0x4182, 0x4182, 0x2184, 0x2184, 0x1998, 0x07E0, 0x0000,
};
static Cursor crosscursor, boxcursor, sightcursor;

static void
mkcursor(Cursor *c, ushort *bits)
{
	int y, dy;
	ushort s, o;

	c->offset = Pt(-8, -8);
	for(y = 0; y < 16; y++){
		s = bits[y];
		o = 0;
		for(dy = -1; dy <= 1; dy++)
			if(y+dy >= 0 && y+dy < 16)
				o |= bits[y+dy] | bits[y+dy]<<1 | bits[y+dy]>>1;
		c->set[2*y] = s>>8;
		c->set[2*y+1] = s;
		c->clr[2*y] = o>>8;
		c->clr[2*y+1] = o;
	}
}

static Cursor *shown;		/* nil: p9wl's */
static int shownext;

static void
showcursor(Cursor *c)
{
	u32int pix[16*16];
	int x, y, i;

	if(c == nil)
		c = &arrow;
	if(shown && memcmp(shown, c, sizeof *c) == 0)
		return;
	shown = c;
	shownext = 0;
	for(y = 0; y < 16; y++)
		for(x = 0; x < 16; x++){
			i = 2*y + x/8;
			if(c->set[i] & (0x80>>(x%8)))
				pix[16*y+x] = 0xFF000000;
			else if(c->clr[i] & (0x80>>(x%8)))
				pix[16*y+x] = 0xFFFFFFFF;
			else
				pix[16*y+x] = 0;
		}
	if(backend && backend->setcursor)
		backend->setcursor(pix, 16, 16, -c->offset.x, -c->offset.y);
}

/* p9wl's cursor, over one of its surfaces. */
static void
showextcursor(void)
{
	static u32int none[1];

	if(extcw < 0){
		showcursor(nil);
		return;
	}
	if(shownext)
		return;
	shownext = 1;
	shown = nil;
	if(backend && backend->setcursor){
		if(extcw == 0)
			backend->setcursor(none, 1, 1, 0, 0);
		else
			backend->setcursor(extcur, extcw, extch, extchx, extchy);
	}
}

/* ---- drawing ---- */

static Memimage*
col(u32int rgba)
{
	Memimage *i;

	i = allocmemimage(Rect(0,0,1,1), XRGB32);
	if(i == nil)
		sysfatal("allocmemimage: %r");
	i->flags |= Frepl;
	i->clipr = Rect(-0x3FFFFFF, -0x3FFFFFF, 0x3FFFFFF, 0x3FFFFFF);
	memfillcolor(i, rgba);
	return i;
}

static u32int
xrgb(Memimage *c)
{
	return *wordaddr(c, ZP);
}

static void
damage(Rectangle r)
{
	if(back == nil || !rectclip(&r, back->r))
		return;
	if(Dx(dirty) <= 0)
		dirty = r;
	else
		combinerect(&dirty, r);
}

static void
fill(Rectangle r, Rectangle clip, Memimage *c)
{
	/* rectclip passes rectangles with min > max; pixman would take a
	 * negative size as a huge one */
	if(Dx(r) <= 0 || Dy(r) <= 0 || !rectclip(&r, clip) || !rectclip(&r, back->r)
	|| Dx(r) <= 0 || Dy(r) <= 0)
		return;
	pixman_fill((uint32_t*)wordaddr(back, back->r.min), back->width, 32,
		r.min.x, r.min.y, Dx(r), Dy(r), xrgb(c));
}

/* Copy src's sp onwards into back's r (both XRGB32), clipped. */
static void
blit(Rectangle r, Rectangle clip, Memimage *src, Point sp)
{
	pixman_image_t *s, *d;
	Point delta;

	delta = subpt(r.min, sp);	/* screen = src + delta */
	if(Dx(r) <= 0 || Dy(r) <= 0 || !rectclip(&r, clip) || !rectclip(&r, back->r)
	|| !rectclip(&r, rectaddpt(src->r, delta)) || Dx(r) <= 0 || Dy(r) <= 0)
		return;
	sp = subpt(subpt(r.min, delta), src->r.min);	/* offset inside src's pixels */
	s =pixman_image_create_bits(PIXMAN_x8r8g8b8, Dx(src->r), Dy(src->r),
		(uint32_t*)wordaddr(src, src->r.min), src->width*4);
	d = pixman_image_create_bits(PIXMAN_x8r8g8b8, Dx(back->r), Dy(back->r),
		(uint32_t*)wordaddr(back, back->r.min), back->width*4);
	pixman_image_composite32(PIXMAN_OP_SRC, s, nil, d, sp.x, sp.y, 0, 0,
		r.min.x, r.min.y, Dx(r), Dy(r));
	pixman_image_unref(s);
	pixman_image_unref(d);
}

/* p9wl's pixels at r.min, clipped to r; op PIXMAN_OP_OVER or SRC. */
static void
blitext(Rectangle r, Rectangle clip, Ext *e, int op)
{
	pixman_image_t *s, *d;
	Point o;

	o = r.min;
	if(e->pix == nil || Dx(r) <= 0 || Dy(r) <= 0
	|| !rectclip(&r, Rect(o.x, o.y, o.x+e->pw, o.y+e->ph))
	|| !rectclip(&r, clip) || !rectclip(&r, back->r) || Dx(r) <= 0 || Dy(r) <= 0)
		return;
	s = pixman_image_create_bits(op == PIXMAN_OP_OVER ? PIXMAN_a8r8g8b8 : PIXMAN_x8r8g8b8,
		e->pw, e->ph, (uint32_t*)e->pix, e->stride);
	d = pixman_image_create_bits(PIXMAN_x8r8g8b8, Dx(back->r), Dy(back->r),
		(uint32_t*)wordaddr(back, back->r.min), back->width*4);
	pixman_image_composite32(op, s, nil, d, r.min.x-o.x, r.min.y-o.y, 0, 0,
		r.min.x, r.min.y, Dx(r), Dy(r));
	pixman_image_unref(s);
	pixman_image_unref(d);
}

static void
outline(Rectangle r, int w, Rectangle clip, Memimage *c)
{
	fill(Rect(r.min.x, r.min.y, r.max.x, r.min.y+w), clip, c);
	fill(Rect(r.min.x, r.max.y-w, r.max.x, r.max.y), clip, c);
	fill(Rect(r.min.x, r.min.y+w, r.min.x+w, r.max.y-w), clip, c);
	fill(Rect(r.max.x-w, r.min.y+w, r.max.x, r.max.y-w), clip, c);
}

static Rectangle
content(Win *w)
{
	return insetrect(w->r, Bw);
}

static Conn*
top(Win *w)
{
	return w->nconn ? w->conn[w->nconn-1] : nil;
}

/* ---- menu ---- */

static char*
menuitem(int i)
{
	return ui.mitem[i];
}

static int
itemh(void)
{
	return (menufont ? menufont->height : 13) + Mvspace;
}

static void
menuopen(Point xy)
{
	int i, wd, ww;
	Rectangle r;

	wd = 0;
	for(i = 0; i < ui.mn; i++){
		ww = menufont ? memsubfontwidth(menufont, menuitem(i)).x : 8*strlen(menuitem(i));
		if(ww > wd)
			wd = ww;
	}
	wd += 2*Mmargin;
	if(ui.lasthit >= ui.mn)
		ui.lasthit = 0;
	r.min = subpt(xy, Pt(wd/2+Mborder, ui.lasthit*itemh() + itemh()/2 + Mborder));
	r.max = addpt(r.min, Pt(wd + 2*Mborder, ui.mn*itemh() + 2*Mborder));
	if(r.max.x > back->r.max.x)
		r = rectsubpt(r, Pt(r.max.x - back->r.max.x, 0));
	if(r.max.y > back->r.max.y)
		r = rectsubpt(r, Pt(0, r.max.y - back->r.max.y));
	if(r.min.x < back->r.min.x)
		r = rectaddpt(r, Pt(back->r.min.x - r.min.x, 0));
	if(r.min.y < back->r.min.y)
		r = rectaddpt(r, Pt(0, back->r.min.y - r.min.y));
	ui.mr = r;
	ui.mhit = -1;
	ui.state = Menumode;
	damage(r);
}

static int
itemat(Point xy)
{
	Rectangle r;

	r = insetrect(ui.mr, Mborder);
	if(!ptinrect(xy, r))
		return -1;
	return (xy.y - r.min.y) / itemh();
}

static void
drawmenu(Rectangle clip)
{
	Rectangle r, ir;
	Point p;
	int i;
	char *s;

	fill(ui.mr, clip, menubord);
	r = insetrect(ui.mr, Mborder);
	for(i = 0; i < ui.mn; i++){
		ir = Rect(r.min.x, r.min.y + i*itemh(), r.max.x, r.min.y + (i+1)*itemh());
		fill(ir, clip, i == ui.mhit ? menuhigh : menuback);
		if(menufont == nil)
			continue;
		s = menuitem(i);
		p.x = (ir.min.x + ir.max.x - memsubfontwidth(menufont, s).x)/2;
		p.y = ir.min.y + Mvspace/2;
		back->clipr = clip;
		memimagestring(back, p, i == ui.mhit ? menuback : black, ZP, menufont, s);
		back->clipr = back->r;
	}
}

/* ---- frames ---- */

static Ext*
extof(int s)
{
	int i;

	for(i = 0; i < next; i++)
		if(exts[i]->s == s)
			return exts[i];
	return nil;
}

/* Where an overlay is on the screen; empty if its parent isn't shown. */
static Rectangle
overrect(Ext *e)
{
	Rectangle r;
	Ext *p;
	int n;

	r = e->r;
	for(n = 0; e->parent && n < 32; n++){
		p = extof(e->parent);
		if(p == nil || (p->w && p->w->hidden))
			return ZR;
		r = rectaddpt(r, p->w ? content(p->w).min : p->r.min);
		if(p->w)
			break;
		e = p;
	}
	return r;
}

static void
render(Rectangle r)
{
	int i;
	Win *w;
	Conn *c;
	Rectangle cr;

	fill(r, r, bgcol);
	for(i = 0; i < nwin; i++){
		w = wins[i];
		if(w->hidden || !rectXrect(w->r, r))
			continue;
		outline(w->r, Bw, r, w == cur ? titlecol : lighttitlecol);
		cr = content(w);
		c = top(w);
		if(w->ext){
			if(w->ext->pix == nil || w->ext->pw < Dx(cr) || w->ext->ph < Dy(cr))
				fill(cr, r, black);
			blitext(cr, r, w->ext, PIXMAN_OP_SRC);
		}else if(c && c->c.screenimage)
			blit(cr, r, c->c.screenimage, ZP);
		else
			fill(cr, r, white);
	}
	for(i = 0; i < next; i++)
		if(exts[i]->w == nil)
			blitext(overrect(exts[i]), r, exts[i], PIXMAN_OP_OVER);
	if(Dx(ui.out) > 0)
		outline(ui.out, Selborder, r, red);
	if(ui.state == Menumode)
		drawmenu(r);
}

void
core_frame(void)
{
	Rectangle r;

	if(back == nil || Dx(dirty) <= 0 || !backend->ready())
		return;
	r = dirty;
	dirty = Rect(0, 0, 0, 0);
	render(r);
	backend->present((uint32_t*)wordaddr(back, back->r.min), back->width*4,
		Dx(back->r), Dy(back->r), r.min.x, r.min.y, r.max.x, r.max.y);
}

void
core_damageall(void)
{
	if(back)
		dirty = back->r;
}

/* ---- outputs ---- */

static Output outs[Maxout];
static int nout;

static Rectangle
outrect(Output *o)
{
	return Rect(o->x, o->y, o->x + o->w, o->y + o->h);
}

static Output*
findout(Output *o, int n, char *name)
{
	int i;

	for(i = 0; i < n; i++)
		if(strcmp(o[i].name, name) == 0)
			return &o[i];
	return nil;
}

void
core_nearest(double *x, double *y)
{
	int i;
	double cx, cy, d, best, bx, by;

	best = -1;
	bx = *x;
	by = *y;
	for(i = 0; i < nout; i++){
		cx = *x;
		cy = *y;
		if(cx < outs[i].x) cx = outs[i].x;
		if(cy < outs[i].y) cy = outs[i].y;
		if(cx > outs[i].x + outs[i].w - 1) cx = outs[i].x + outs[i].w - 1;
		if(cy > outs[i].y + outs[i].h - 1) cy = outs[i].y + outs[i].h - 1;
		d = (cx - *x)*(cx - *x) + (cy - *y)*(cy - *y);
		if(best < 0 || d < best){
			best = d;
			bx = cx;
			by = cy;
		}
	}
	*x = bx;
	*y = by;
}

/* The output the pointer is on. */
static Output*
curout(void)
{
	int i;

	for(i = 0; i < nout; i++)
		if(ptinrect(ui.xy, outrect(&outs[i])))
			return &outs[i];
	return &outs[0];
}

/* Bring windows that no output shows any more to the first one. */
static void
rescuewins(void)
{
	int i, j;
	Win *w;
	Rectangle r, o;

	o = outrect(&outs[0]);
	for(i = 0; i < nwin; i++){
		w = wins[i];
		for(j = 0; j < nout; j++)
			if(rectXrect(w->r, outrect(&outs[j])))
				break;
		if(j < nout)
			continue;
		r = rectaddpt(rectsubpt(w->r, w->r.min), o.min);
		if(Dx(r) < Dx(o))
			r = rectaddpt(r, Pt((Dx(o) - Dx(r))/2, 0));
		if(Dy(r) < Dy(o))
			r = rectaddpt(r, Pt(0, (Dy(o) - Dy(r))/2));
		reshape(w, r);
	}
}

void
core_outputs(const Output *no, int n)
{
	Output old[Maxout], *p;
	Rectangle r;
	Memimage *b;
	int i, nold;

	if(n <= 0)
		return;
	if(n > Maxout)
		n = Maxout;
	if(n == nout){
		for(i = 0; i < n; i++)
			if(strcmp(no[i].name, outs[i].name) != 0 || no[i].x != outs[i].x ||
			   no[i].y != outs[i].y || no[i].w != outs[i].w || no[i].h != outs[i].h)
				break;
		if(i == n)
			return;
	}
	r = Rect(0, 0, 0, 0);
	for(i = 0; i < n; i++){
		if(no[i].x + no[i].w > r.max.x) r.max.x = no[i].x + no[i].w;
		if(no[i].y + no[i].h > r.max.y) r.max.y = no[i].y + no[i].h;
	}
	if(back == nil || !eqrect(r, back->r)){
		b = allocmemimage(r, XRGB32);
		if(b == nil){
			fprint(2, "p9wm: out of memory for a %dx%d screen\n", Dx(r), Dy(r));
			return;
		}
		if(back)
			freememimage(back);
		back = b;
	}
	/* a gesture in progress refers to the old screen */
	uicancel();
	memmove(old, outs, sizeof old);
	nold = nout;
	memmove(outs, no, n*sizeof outs[0]);
	nout = n;
	for(i = 0; i < nold; i++)
		if(findout(outs, nout, old[i].name) == nil)
			event("output del %s %dx%d %d %d", old[i].name, old[i].w, old[i].h, old[i].x, old[i].y);
	for(i = 0; i < nout; i++){
		p = findout(old, nold, outs[i].name);
		if(p && memcmp(&p->x, &outs[i].x, 4*sizeof(int)) == 0)
			continue;
		event("output %s %s %dx%d %d %d", p ? "change" : "add", outs[i].name,
			outs[i].w, outs[i].h, outs[i].x, outs[i].y);
	}
	rescuewins();
	outsdirty = 1;
	dirty = back->r;
}

void
core_resize(int w, int h)
{
	Output o;

	memset(&o, 0, sizeof o);
	strcpy(o.name, "screen");
	o.w = w;
	o.h = h;
	core_outputs(&o, 1);
}

/* ---- windows ---- */

static Win*
winid(int id)
{
	int i;

	for(i = 0; i < nwin; i++)
		if(wins[i]->id == id)
			return wins[i];
	return nil;
}

static Win*
winat(Point p)
{
	int i;

	for(i = nwin-1; i >= 0; i--)
		if(!wins[i]->hidden && ptinrect(p, wins[i]->r))
			return wins[i];
	return nil;
}

static void
updatecursor(void)
{
	Conn *c;

	switch(ui.state){
	case Pick:
		showcursor(&sightcursor);
		return;
	case Sweepwait:
	case Sweeping:
		showcursor(ui.box ? &boxcursor : &crosscursor);
		return;
	case Moving:
	case Bordering:
		showcursor(&boxcursor);
		return;
	}
	if(overat(ui.xy) || cur && cur->ext && !cur->hidden && ptinrect(ui.xy, content(cur))){
		showextcursor();
		return;
	}
	if(cur && !cur->hidden && ptinrect(ui.xy, content(cur)) && (c = top(cur)) && c->hascursor)
		showcursor(&c->cursor);
	else
		showcursor(nil);
}

static void
focus(Win *w)
{
	Conn *c;

	if(w == cur)
		return;
	if(cur){
		damage(cur->r);
		if((c = top(cur)))
			gfx_abortcompose(&c->c);
	}
	cur = w;
	if(w)
		damage(w->r);
	event("focus %d", w ? w->id : 0);
	updatecursor();
}

static void
winraise(Win *w)
{
	int i;

	for(i = 0; i < nwin; i++)
		if(wins[i] == w){
			memmove(wins+i, wins+i+1, (nwin-i-1)*sizeof wins[0]);
			wins[nwin-1] = w;
			break;
		}
	damage(w->r);
}

static void
lower(Win *w)
{
	int i;

	for(i = 0; i < nwin; i++)
		if(wins[i] == w){
			memmove(wins+1, wins, i*sizeof wins[0]);
			wins[0] = w;
			break;
		}
	damage(w->r);
}

static Memimage*
clientimage(Win *w)
{
	Memimage *m;

	m = allocmemimage(Rect(0, 0, Dx(content(w)), Dy(content(w))), XRGB32);
	if(m)
		memfillcolor(m, DWhite);
	return m;
}

static Win*
newwin(Rectangle r)
{
	Win *w;

	w = mallocz(sizeof *w, 1);
	w->id = nextid++;
	w->r = r;
	w->label = strdup("");
	wins = realloc(wins, (nwin+1)*sizeof wins[0]);
	wins[nwin++] = w;
	damage(r);
	focus(w);
	event("new %d", w->id);
	return w;
}

static int
goodrect(Rectangle r)
{
	return Dx(r) >= Minw && Dy(r) >= Minh && rectXrect(r, back->r);
}

/* A new window's place (outer rectangle) for content dx by dy: the
 * policy's choice, else centred on the pointer's output, each a little below the last. */
static Rectangle
defaultrect(int dx, int dy)
{
	Point p;
	Rectangle r, o;
	int k;

	if(dx <= 0 || dy <= 0){
		dx = 640;
		dy = 480;
	}
	dx += 2*Bw;
	dy += 2*Bw;
	if(policy_place(dx, dy, &r.min.x, &r.min.y, &r.max.x, &r.max.y)){
		r = canonrect(r);
		if(goodrect(r))
			return r;
	}
	o = outrect(curout());
	if(dx > Dx(o))
		dx = Dx(o);
	if(dy > Dy(o))
		dy = Dy(o);
	k = 20*(defaultplace++ % 8);
	p = Pt(o.min.x + (Dx(o) - dx)/2 + k, o.min.y + (Dy(o) - dy)/2 + k);
	if(p.x + dx > o.max.x)
		p.x = o.max.x - dx;
	if(p.y + dy > o.max.y)
		p.y = o.max.y - dy;
	return Rect(p.x, p.y, p.x+dx, p.y+dy);
}

/* Give every client of w an image of the new content size. */
static void
reshape(Win *w, Rectangle r)
{
	int i, resized;
	Memimage *m;
	Conn *c;

	resized = Dx(r) != Dx(w->r) || Dy(r) != Dy(w->r);
	damage(w->r);
	w->r = r;
	damage(r);
	event("geom %d %d %d %d %d", w->id, r.min.x, r.min.y, r.max.x, r.max.y);
	if(!resized)
		return;
	for(i = 0; i < w->nconn; i++){
		c = w->conn[i];
		if(c->c.screenimage == nil || (m = clientimage(w)) == nil)
			continue;
		c->c.mouserect = m->r;
		gfx_replacescreenimage(&c->c, m);	/* queues a resize for the client */
	}
}

static void
extfree(Ext *e)
{
	int i;

	for(i = 0; i < next; i++)
		if(exts[i] == e){
			memmove(exts+i, exts+i+1, (next-i-1)*sizeof exts[0]);
			next--;
			break;
		}
	if(e->pix)
		ext_unmap((uint32_t*)e->pix, e->len);
	if(extmouse == e->s)
		extmouse = 0;
	free(e);
}

static void
delwin(Win *w)
{
	int i;

	for(i = 0; i < w->nconn; i++){
		w->conn[i]->win = nil;
		draw_hangup(w->conn[i]);
	}
	w->nconn = 0;
	for(i = 0; i < nwin; i++)
		if(wins[i] == w){
			memmove(wins+i, wins+i+1, (nwin-i-1)*sizeof wins[0]);
			nwin--;
			break;
		}
	damage(w->r);
	if(ui.w == w){
		ui.w = nil;
		if(ui.state != Idle && ui.state != Swallow){
			setout(ZR);
			ui.state = ui.b ? Swallow : Idle;
			uidone(nil);
		}
	}
	if(cur == w){
		cur = nil;
		for(i = nwin-1; i >= 0; i--)
			if(!wins[i]->hidden){
				focus(wins[i]);
				break;
			}
	}
	event("close %d", w->id);
	if(w->ext){
		w->ext->w = nil;
		extfree(w->ext);
	}
	free(w->label);
	free(w);
	updatecursor();
}

static void
hide(Win *w)
{
	int i;

	if(w->hidden)
		return;
	w->hidden = 1;
	damage(w->r);
	event("hide %d", w->id);
	if(cur == w){
		cur = nil;
		for(i = nwin-1; i >= 0; i--)
			if(!wins[i]->hidden){
				focus(wins[i]);
				break;
			}
	}
}

static void
unhide(Win *w)
{
	if(w->hidden)
		event("unhide %d", w->id);
	w->hidden = 0;
	winraise(w);
	focus(w);
}

/* ---- devdraw hooks (draw.c) ---- */

Memimage*
core_attach(Conn *c, char *label, char *winsize)
{
	Win *w;
	Memimage *m;
	Rectangle r;
	int havemin;

	w = nil;
	if(c->c.wsysid && c->c.wsysid[0] >= '0' && c->c.wsysid[0] <= '9')
		w = winid(atoi(c->c.wsysid));
	c->keys = c->c.wsysid && strstr(c->c.wsysid, " keys");
	if(w && (w->nconn >= Maxconn || w->ext))
		w = nil;
	if(w == nil){
		r = ZR;
		havemin = 0;
		if(winsize && winsize[0] && parsewinsize(winsize, &r, &havemin) < 0){
			r = ZR;
			havemin = 0;
		}
		if(havemin)	/* -W WxH@x,y */
			r = Rect(r.min.x, r.min.y, r.min.x + Dx(r) + 2*Bw, r.min.y + Dy(r) + 2*Bw);
		else
			r = defaultrect(Dx(r), Dy(r));
		w = newwin(r);
	}
	m = clientimage(w);
	if(m == nil){
		werrstr("out of memory");
		return nil;
	}
	c->c.mouserect = m->r;
	c->win = w;
	w->conn[w->nconn++] = c;
	w->hadconn = 1;
	if(label && label[0]){
		free(w->label);
		w->label = strdup(label);
		event("label %d %s", w->id, label);
	}
	damage(w->r);
	updatecursor();
	return m;
}

void
core_detach(Conn *c)
{
	Win *w;
	Conn *t;
	int i;

	if(keyconn == c)
		keyconn = nil;
	w = c->win;
	c->win = nil;
	if(w == nil)
		return;
	t = top(w);
	for(i = 0; i < w->nconn; i++)
		if(w->conn[i] == c){
			memmove(w->conn+i, w->conn+i+1, (w->nconn-i-1)*sizeof w->conn[0]);
			w->nconn--;
			break;
		}
	if(w->nconn == 0){
		delwin(w);
		return;
	}
	if(t == c){
		/* the window is the previous client's again: have it redraw */
		gfx_mouseresized(&top(w)->c);
		damage(w->r);
		updatecursor();
	}
}

void
core_flush(Conn *c, Rectangle r)
{
	Win *w;

	w = c->win;
	if(w == nil || c->hungup || w->hidden || top(w) != c)
		return;
	r = rectaddpt(r, content(w).min);
	if(rectclip(&r, content(w)))
		damage(r);
}

void
core_setlabel(Conn *c, char *label)
{
	if(c->win == nil)
		return;
	free(c->win->label);
	c->win->label = strdup(label);
	event("label %d %s", c->win->id, label);
}

void
core_setcursor(Conn *c, Cursor *cur)
{
	if(cur){
		c->cursor = *cur;
		c->hascursor = 1;
	}else
		c->hascursor = 0;
	updatecursor();
}

void
core_topwin(Conn *c)
{
	if(c->win == nil)
		return;
	if(c->win->hidden)
		unhide(c->win);
	winraise(c->win);
	focus(c->win);
}

void
core_resizewin(Conn *c, Rectangle r)
{
	Win *w;

	w = c->win;
	if(w == nil)
		return;
	r = Rect(w->r.min.x, w->r.min.y, w->r.min.x + Dx(r) + 2*Bw, w->r.min.y + Dy(r) + 2*Bw);
	if(goodrect(r))
		reshape(w, r);
}

void
core_resizeimg(Conn *c)
{
	Memimage *m;

	if(c->win == nil || (m = clientimage(c->win)) == nil)
		return;
	c->c.mouserect = m->r;
	gfx_replacescreenimage(&c->c, m);
}

/* ---- p9wl's surfaces (ext.c) ---- */

/* The topmost overlay at p. */
static Ext*
overat(Point p)
{
	int i;

	for(i = next-1; i >= 0; i--)
		if(exts[i]->w == nil && exts[i]->pix && ptinrect(p, overrect(exts[i])))
			return exts[i];
	return nil;
}

/* The surface that has the keyboard: an overlay that wants it, else the
 * current window's; nil when a Plan 9 window (or nothing) has it. */
static Ext*
kbdext(void)
{
	int i;

	for(i = next-1; i >= 0; i--)
		if(exts[i]->w == nil && exts[i]->kbd && exts[i]->pix)
			return exts[i];
	return cur && !cur->hidden ? cur->ext : nil;
}

/* The Plan 9 client that has the keyboard, if one does. */
static Conn*
kbdconn(void)
{
	Conn *c;

	if(kbdext() || cur == nil || (c = top(cur)) == nil || c->c.screenimage == nil)
		return nil;
	return c;
}

static void
putkey(Conn *c, int r)
{
	if(c && c->keys && !c->hungup)
		gfx_putkey(&c->c, r);
}

/* The keyboard may have moved: the client that lost it sees no more keys
 * go up. */
static void
keyfocus(void)
{
	Conn *c;

	c = kbdconn();
	if(c == keyconn)
		return;
	putkey(keyconn, Keynone);
	keyconn = c;
}

/* A key went down (r: its rune, -1 none) or up (r is ignored). */
static void
keystate(int code, int down, int r)
{
	int i;

	keyfocus();
	for(i = 0; i < nheld; i++)
		if(held[i].code == code)
			break;
	if(down){
		if(i < nheld || r < 0 || nheld == nelem(held))
			return;
		held[nheld].code = code;
		held[nheld++].r = r;
		putkey(keyconn, Keydown|r);
	}else if(i < nheld){
		putkey(keyconn, Keyup|held[i].r);
		held[i] = held[--nheld];
	}
}

static void
extfocus(void)
{
	Ext *e;
	int i, o;
	Point p;

	e = kbdext();
	p = ui.xy;
	if(cur)
		p = divpt(addpt(cur->r.min, cur->r.max), 2);
	o = 0;
	for(i = 0; i < nout; i++)
		if(ptinrect(p, outrect(&outs[i])))
			o = i;
	i = e ? e->s : 0;
	if(i == extkbd && o == extout)
		return;
	extkbd = i;
	extout = o;
	ext_send("focus %d %d", i, o);
}

static void
extmouseto(Ext *e, Point p, int b, uint ms)
{
	Rectangle r;

	if(e == nil){
		if(extmouse)
			ext_send("mouse 0 0 0 0 %u", ms);
		extmouse = 0;
		return;
	}
	r = e->w ? content(e->w) : overrect(e);
	extmouse = e->s;
	ext_send("mouse %d %d %d %d %u", e->s, p.x - r.min.x, p.y - r.min.y, b, ms);
}

void
core_extflush(void)
{
	int i;
	Point d;
	Ext *e;

	keyfocus();
	if(!ext_up())
		return;
	if(outsdirty){
		outsdirty = 0;
		ext_send("outs %d", nout);
		for(i = 0; i < nout; i++)
			ext_send("out %s %d %d %d %d", outs[i].name, outs[i].x, outs[i].y, outs[i].w, outs[i].h);
	}
	for(i = 0; i < next; i++){
		e = exts[i];
		if(e->w == nil)
			continue;
		d = Pt(Dx(content(e->w)), Dy(content(e->w)));
		if(!eqpt(d, e->sent)){
			e->sent = d;
			ext_send("size %d %d %d", e->s, d.x, d.y);
		}
	}
	extfocus();
}

void
core_exthello(void)
{
	char *s;

	if(keymaptext)
		ext_sendtext("keymap", keymaptext);
	outsdirty = 1;
	extkbd = -1;
	extmouse = 0;
	extcw = -1;
	s = core_getsnarf();
	if(s && s[0] && strlen(s) < 65536)
		ext_send("snarf %s", s);
	free(s);
}

void
core_extgone(void)
{
	Ext *e;

	fprint(2, "p9wm: p9wl is gone\n");
	while(next > 0){
		e = exts[next-1];
		if(e->w)
			delwin(e->w);
		else{
			damage(overrect(e));
			extfree(e);
		}
	}
	if(ui.state == Overgrab)
		ui.state = Swallow;
}

static Ext*
addext(int s)
{
	Ext *e;

	e = mallocz(sizeof *e, 1);
	e->s = s;
	exts = realloc(exts, (next+1)*sizeof exts[0]);
	exts[next++] = e;
	return e;
}

void
core_extnew(int s)
{
	Ext *e;

	if(s <= 0 || extof(s) || back == nil)
		return;
	e = addext(s);
	e->w = newwin(defaultrect(0, 0));
	e->w->ext = e;
}

void
core_extover(int s, int x, int y, int w, int h, int kbd, int parent)
{
	Ext *e;

	e = extof(s);
	if(s <= 0 || e && e->w || w <= 0 || h <= 0 || parent == s)
		return;
	if(e == nil)
		e = addext(s);
	else
		damage(overrect(e));
	e->r = Rect(x, y, x+w, y+h);
	e->kbd = kbd;
	e->parent = parent;
	damage(overrect(e));
	updatecursor();
}

void
core_extbuf(int s, uint32_t *pix, size_t len, int w, int h, int stride)
{
	Ext *e;

	e = extof(s);
	if(e == nil){
		ext_unmap(pix, len);
		return;
	}
	if(e->pix)
		ext_unmap((uint32_t*)e->pix, e->len);
	e->pix = (u32int*)pix;
	e->len = len;
	e->pw = w;
	e->ph = h;
	e->stride = stride;
	damage(e->w ? content(e->w) : overrect(e));
}

void
core_extdamage(int s, int x0, int y0, int x1, int y1)
{
	Ext *e;
	Rectangle r, c;

	e = extof(s);
	if(e == nil || e->w && e->w->hidden)
		return;
	c = e->w ? content(e->w) : overrect(e);
	r = rectaddpt(Rect(x0, y0, x1, y1), c.min);
	if(rectclip(&r, c) && Dx(r) > 0 && Dy(r) > 0)
		damage(r);
}

void
core_exttitle(int s, const char *title)
{
	Ext *e;
	char *p;

	e = extof(s);
	if(e == nil || e->w == nil)
		return;
	free(e->w->label);
	e->w->label = strdup((char*)title);
	for(p = e->w->label; *p; p++)
		if(*p == '\n')
			*p = ' ';
	event("label %d %s", e->w->id, e->w->label);
}

void
core_extdel(int s)
{
	Ext *e;

	e = extof(s);
	if(e == nil)
		return;
	if(e->w)
		delwin(e->w);
	else{
		damage(overrect(e));
		if(ui.state == Overgrab && extmouse == s)
			ui.state = Swallow;
		extfree(e);
		updatecursor();
	}
}

void
core_extcursor(const uint32_t *pix, int w, int h, int hx, int hy)
{
	extcw = w;
	extch = h;
	extchx = hx;
	extchy = hy;
	if(pix)
		memmove(extcur, pix, 4*w*h);
	shownext = 0;
	updatecursor();
}

void
core_extsnarf(const char *text)
{
	core_putsnarf((char*)text);
}

void
core_setkeymap(char *text)
{
	free(keymaptext);
	keymaptext = text;
	ext_sendtext("keymap", text);
}

/* ---- input ---- */

static void
tomouse(Win *w, Point p, int b, uint ms)
{
	Conn *c;
	Rectangle cr;

	if(w && w->ext){
		extmouseto(w->ext, p, b, ms);
		return;
	}
	if(w == nil || (c = top(w)) == nil || c->c.screenimage == nil)
		return;
	cr = content(w);
	gfx_mousetrack(&c->c, p.x - cr.min.x, p.y - cr.min.y, b, ms);
}

/* Which edges of w a border point grabs: 1 left, 2 right, 4 top, 8 bottom. */
static int
edges(Win *w, Point p)
{
	int e, k;

	k = 20;		/* corner size */
	e = 0;
	if(p.x < w->r.min.x + k)
		e |= 1;
	if(p.x >= w->r.max.x - k)
		e |= 2;
	if(p.y < w->r.min.y + k)
		e |= 4;
	if(p.y >= w->r.max.y - k)
		e |= 8;
	return e;
}

static Rectangle
edgerect(Rectangle r, int e, Point d)
{
	if(e & 1) r.min.x += d.x;
	if(e & 2) r.max.x += d.x;
	if(e & 4) r.min.y += d.y;
	if(e & 8) r.max.y += d.y;
	return canonrect(r);
}

static void
setout(Rectangle r)
{
	if(Dx(ui.out) > 0)
		damage(ui.out);
	ui.out = r;
	if(Dx(r) > 0)
		damage(r);
}

/* ---- gestures, started by the policy ---- */

/* Cancel a pending gesture before starting another. */
static void
uicancel(void)
{
	setout(ZR);
	if(ui.state == Menumode)
		damage(ui.mr);
	if(ui.state != Idle && ui.state != Grab)
		ui.state = (ui.b & 7) ? Swallow : Idle;
	uidone(nil);
}

/* The policy was replaced: drop the gesture without calling back. */
void
core_cancelgesture(void)
{
	ui.ref = 0;
	uicancel();
}

int
core_menu(char **items, int n, int ref)
{
	int i;

	if((ui.b & 7) == 0 || n <= 0 || back == nil)
		return 0;
	uicancel();
	for(i = 0; i < ui.mn; i++)
		free(ui.mitem[i]);
	if(n > nelem(ui.mitem))
		n = nelem(ui.mitem);
	for(i = 0; i < n; i++)
		ui.mitem[i] = strdup(items[i]);
	ui.mn = n;
	ui.held = ui.b & 7;
	menuopen(ui.xy);
	ui.ref = ref;
	return 1;
}

int
core_sweep(int ref, int box)
{
	if(back == nil)
		return 0;
	uicancel();
	ui.box = box;
	ui.state = Sweepwait;
	ui.ref = ref;
	updatecursor();
	return 1;
}

int
core_pick(int ref, int onpress)
{
	if(back == nil)
		return 0;
	uicancel();
	ui.onpress = onpress;
	ui.state = Pick;
	ui.ref = ref;
	updatecursor();
	return 1;
}

/* Move or resize window id while the buttons now down stay down. */
static int
drag(int id, int state)
{
	Win *w;
	Point c;

	w = winid(id);
	if(w == nil || w->hidden || (ui.b & 7) == 0)
		return 0;
	uicancel();
	ui.w = w;
	ui.p0 = ui.xy;
	ui.held = ui.b & 7;
	ui.state = state;
	if(state == Bordering){
		ui.edge = edges(w, ui.xy);
		if(ui.edge == 0){	/* inside: the nearest corner */
			c = divpt(addpt(w->r.min, w->r.max), 2);
			ui.edge = (ui.xy.x < c.x ? 1 : 2) | (ui.xy.y < c.y ? 4 : 8);
		}
	}
	setout(w->r);
	updatecursor();
	return 1;
}

int
core_move(int id)
{
	return drag(id, Moving);
}

int
core_edge(int id)
{
	return drag(id, Bordering);
}

void
core_mouse(int x, int y, int b, int mods, uint ms)
{
	Point p;
	int down, ob, id, hit;
	Win *w;
	Ext *over;
	Rectangle r;
	char *where, buf[64];

	if(back == nil)
		return;
	p = Pt(x, y);
	ob = ui.b;
	ui.xy = p;
	ui.b = b;
	down = b & ~ob & 7;	/* newly pressed real buttons */

	over = ui.state == Idle ? overat(p) : nil;
	if(over || ui.state == Overgrab){
		if(over == nil)
			over = extof(extmouse);
		if(down)
			ui.state = Overgrab;
		if((b & 7) == 0)
			ui.state = Idle;
		extmouseto(over, p, b, ms);
		updatecursor();
		return;
	}
	if(down && next > 0)
		ext_send("outside");
	if(extmouse && !(ui.state == Grab || ui.state == Idle && cur && cur->ext &&
	   cur->ext->s == extmouse && ptinrect(p, content(cur))))
		extmouseto(nil, p, b, ms);

	switch(ui.state){
	case Idle:
		if(!down){	/* motion, release, wheel: the current window */
			if(cur && ptinrect(p, content(cur)))
				tomouse(cur, p, b, ms);
			break;
		}
		w = winat(p);
		where = w == nil ? "background" : ptinrect(p, content(w)) ? "window" : "border";
		id = w ? w->id : 0;
		if(policy_button(id, where, down, mods, p.x, p.y)){
			if(ui.state == Idle)
				ui.state = Swallow;
			break;
		}
		/* no policy, or it passed: click to focus, clicks into the
		 * current window go to its program */
		w = id ? winid(id) : nil;
		if(w && w == cur && strcmp(where, "window") == 0){
			if(top(cur))
				gfx_abortcompose(&top(cur)->c);
			ui.state = Grab;
			ui.w = w;
			tomouse(w, p, b, ms);
			break;
		}
		if(w){
			winraise(w);
			focus(w);
		}
		ui.state = Swallow;
		break;

	case Grab:
		if(ui.w)
			tomouse(ui.w, p, b, ms);
		if((b & 7) == 0){
			ui.state = Idle;
			ui.w = nil;
		}
		break;

	case Swallow:
		if((b & 7) == 0)
			ui.state = Idle;
		break;

	case Menumode:
		if((b & ui.held) == 0){
			damage(ui.mr);
			hit = itemat(p);
			ui.state = (b & 7) ? Swallow : Idle;
			if(hit >= 0){
				ui.lasthit = hit;
				snprint(buf, sizeof buf, "%d", hit+1);
				uidone(buf);
			}else
				uidone(nil);
			break;
		}
		if(itemat(p) != ui.mhit){
			ui.mhit = itemat(p);
			damage(ui.mr);
		}
		break;

	case Pick:
		if(!down)
			break;
		w = winat(p);
		if(w == nil){
			ui.state = Swallow;
			uidone(nil);
			break;
		}
		if(ui.onpress){
			ui.state = Swallow;	/* the callback may start a drag */
			snprint(buf, sizeof buf, "%d", w->id);
			uidone(buf);
			break;
		}
		ui.w = w;
		ui.state = Picked;
		break;

	case Picked:
		if((b & 7) == 0){
			w = ui.w;
			ui.w = nil;
			ui.state = Idle;
			if(w){
				snprint(buf, sizeof buf, "%d", w->id);
				uidone(buf);
			}else
				uidone(nil);
		}
		break;

	case Sweepwait:
		if(down){
			ui.p0 = p;
			ui.held = down;
			ui.state = Sweeping;
			setout(Rect(p.x, p.y, p.x+1, p.y+1));
		}
		break;

	case Sweeping:
		r = canonrect(Rpt(ui.p0, p));
		if(b & ui.held){
			if(b & ~ui.held & 7){	/* another button: cancel, as rio */
				setout(ZR);
				ui.state = Swallow;
				uidone(nil);
				break;
			}
			setout(r);
			break;
		}
		setout(ZR);
		ui.state = (b & 7) ? Swallow : Idle;
		if(goodrect(r)){
			snprint(buf, sizeof buf, "%d %d %d %d", r.min.x, r.min.y, r.max.x, r.max.y);
			uidone(buf);
		}else
			uidone(nil);
		break;

	case Moving:
		r = rectaddpt(ui.w->r, subpt(p, ui.p0));
		if(b & ui.held){
			setout(r);
			break;
		}
		setout(ZR);
		ui.state = (b & 7) ? Swallow : Idle;
		if(rectXrect(r, back->r))
			reshape(ui.w, r);
		ui.w = nil;
		break;

	case Bordering:
		r = edgerect(ui.w->r, ui.edge, subpt(p, ui.p0));
		if(b & ui.held){
			setout(r);
			break;
		}
		setout(ZR);
		ui.state = (b & 7) ? Swallow : Idle;
		if(goodrect(r))
			reshape(ui.w, r);
		ui.w = nil;
		break;
	}
	updatecursor();
}

void
core_key(int r, int base, int mods)
{
	Conn *c;

	if(policy_key(r, base, mods))
		return;
	if((c = kbdconn()) != nil)	/* Wayland clients repeat keys themselves */
		gfx_keystroke(&c->c, r);
}

void
core_keycode(int code, int down, int r, int base, int mods)
{
	Conn *c;
	int bound;

	bound = down && r >= 0 && policy_key(r, base, mods);
	extfocus();
	/* p9wl follows the modifiers, so it gets the others' keys as well */
	ext_send("key %d %d %d", code, down, bound || kbdext() == nil);
	if(!bound)
		keystate(code, down, base);
	if(down && r >= 0 && !bound && (c = kbdconn()) != nil)
		gfx_keystroke(&c->c, r);
}

/* A key that no keyboard sent (/wm/ctl): down, up or both. p9wl gets
 * whole keys only, at the press. */
enum { Kdn = 1, Kupw = 2 };
static void
injectkey(int r, int mods, int how)
{
	Conn *c;
	int code;

	code = -1 - r;		/* no evdev code is negative */
	if((how & Kdn) && !policy_key(r, r, mods)){
		if(kbdext()){
			extfocus();
			ext_send("rune %d %d", r, mods);
		}else{
			keystate(code, 1, r);
			if(how == Kdn && (r == Kshift || r == Kctl || r == Kalt || r == P9_Kaltgr || r == P9_Kmod4))
				return;		/* held, not typed */
			if((c = kbdconn()) != nil)
				gfx_keystroke(&c->c, r);
		}
	}
	if(how & Kupw)
		keystate(code, 0, -1);
}

void
core_focusout(void)
{
	Conn *c;

	ext_send("release");	/* we won't see the keys go up */
	nheld = 0;
	putkey(keyconn, Keynone);
	if(cur && (c = top(cur)))
		gfx_abortcompose(&c->c);
}

void
core_quit(void)
{
	quitting = 1;
}

int
core_quitting(void)
{
	return quitting;
}

/* ---- requests from Go ---- */

static char*
reply(char *fmt, ...)
{
	va_list arg;
	char *s;

	va_start(arg, fmt);
	s = vsmprint(fmt, arg);
	va_end(arg);
	/* Go frees with C.free: hand back a malloc'd copy (smprint uses lib9 malloc = libc malloc) */
	return s;
}

static int
dump(char *path)
{
	int fd, y, x, w, h;
	uchar *row;
	u32int *p;

	if(back == nil)
		return -1;
	fd = create(path, OWRITE, 0644);
	if(fd < 0)
		return -1;
	w = Dx(back->r);
	h = Dy(back->r);
	fprint(fd, "P6\n%d %d\n255\n", w, h);
	row = malloc(3*w);
	for(y = 0; y < h; y++){
		p = wordaddr(back, Pt(0, y));
		for(x = 0; x < w; x++){
			row[3*x] = p[x]>>16;
			row[3*x+1] = p[x]>>8;
			row[3*x+2] = p[x];
		}
		if(write(fd, row, 3*w) != 3*w){
			free(row);
			close(fd);
			return -1;
		}
	}
	free(row);
	close(fd);
	return 0;
}

static char*
wctl(Win *w, int nf, char **f)
{
	Rectangle r;

	if(nf == 0)
		return reply("!empty wctl message");
	if(strcmp(f[0], "move") == 0 && nf == 3){
		r = rectaddpt(rectsubpt(w->r, w->r.min), Pt(atoi(f[1]), atoi(f[2])));
		if(!rectXrect(r, back->r))
			return reply("!window off screen");
		reshape(w, r);
	}else if(strcmp(f[0], "resize") == 0 && nf == 5){
		r = Rect(atoi(f[1]), atoi(f[2]), atoi(f[3]), atoi(f[4]));
		if(!goodrect(r))
			return reply("!bad rectangle");
		reshape(w, canonrect(r));
	}else if(strcmp(f[0], "top") == 0 && nf == 1)
		winraise(w);
	else if(strcmp(f[0], "bottom") == 0 && nf == 1)
		lower(w);
	else if(strcmp(f[0], "current") == 0 && nf == 1){
		if(w->hidden)
			unhide(w);
		winraise(w);
		focus(w);
	}else if(strcmp(f[0], "hide") == 0 && nf == 1)
		hide(w);
	else if(strcmp(f[0], "unhide") == 0 && nf == 1)
		unhide(w);
	else if(strcmp(f[0], "delete") == 0 && nf == 1){
		if(w->ext)
			ext_send("close %d", w->ext->s);	/* it may ask to save, say */
		else
			delwin(w);
	}else
		return reply("!bad wctl message");
	return reply("");
}

/* Write an image(6), uncompressed, of w or (nil) the screen, to path. */
static int
imageto(char *path, Win *w)
{
	int fd, y, n, ok;
	char hdr[5*12+1];
	Rectangle r;
	uchar *p;
	ulong stride;
	Memimage *m;

	if(w && w->ext){
		if(w->ext->pix == nil){
			werrstr("window has no picture yet");
			return -1;
		}
		p = (uchar*)w->ext->pix;
		stride = w->ext->stride;
		r = Rect(0, 0, w->ext->pw, w->ext->ph);
	}else{
		m = back;
		if(w)
			m = top(w) ? top(w)->c.screenimage : nil;
		if(m == nil){
			werrstr("window has no picture yet");
			return -1;
		}
		r = m->r;
		p = (uchar*)wordaddr(m, r.min);
		stride = m->width*4;
	}
	fd = open(path, OWRITE|OTRUNC);
	if(fd < 0)
		return -1;
	sprint(hdr, "%11s %11d %11d %11d %11d ", "x8r8g8b8", r.min.x, r.min.y, r.max.x, r.max.y);
	n = 4*Dx(r);
	ok = write(fd, hdr, 5*12) == 5*12;
	for(y = 0; ok && y < Dy(r); y++)
		ok = write(fd, p + y*stride, n) == n;
	close(fd);
	return ok ? 0 : -1;
}

static char*
ctl(int nf, char **f, char *rest)
{
	Rune r;
	char *s, *out;

	if(nf == 0)
		return reply("!empty ctl message");
	if(strcmp(f[0], "mouse") == 0 && (nf == 4 || nf == 5)){
		core_mouse(atoi(f[1]), atoi(f[2]), atoi(f[3]), nf == 5 ? strtol(f[4], nil, 0) : 0, wm_msec());
		return reply("");
	}
	if(strcmp(f[0], "key") == 0 && rest){	/* UTF-8 text, \n etc. literal */
		for(s = rest; *s; ){
			s += chartorune(&r, s);
			injectkey(r, 0, Kdn|Kupw);
		}
		return reply("");
	}
	if(strcmp(f[0], "rune") == 0 && (nf == 2 || nf == 3)){
		/* one key by number, with modifiers: rune 0x6A 8 = super-j */
		r = strtol(f[1], nil, 0);
		injectkey(r, nf == 3 ? strtol(f[2], nil, 0) : 0, Kdn|Kupw);
		return reply("");
	}
	if((strcmp(f[0], "press") == 0 || strcmp(f[0], "release") == 0) && (nf == 2 || nf == 3)){
		/* half of that */
		r = strtol(f[1], nil, 0);
		injectkey(r, nf == 3 ? strtol(f[2], nil, 0) : 0, f[0][0] == 'p' ? Kdn : Kupw);
		return reply("");
	}
	if(strcmp(f[0], "reload") == 0 && nf == 1){
		if(policy_load(&s) < 0){
			out = reply("!%s", s);
			free(s);
			return out;
		}
		return reply("");
	}
	if(strcmp(f[0], "dump") == 0 && nf == 2){
		if(dump(f[1]) < 0)
			return reply("!dump: %r");
		return reply("");
	}
	if(strcmp(f[0], "unfocus") == 0 && nf == 1){
		focus(nil);
		return reply("");
	}
	if(strcmp(f[0], "outputs") == 0 && nf >= 3 && nf%2 == 1){
		/* headless only: outputs NAME WxH NAME WxH ..., left to right */
		Output o[Maxout];
		int i, x;

		if(strcmp(backend->name, "headless") != 0)
			return reply("!outputs: headless only");
		memset(o, 0, sizeof o);
		x = 0;
		for(i = 0; i < nf/2 && i < Maxout; i++){
			strecpy(o[i].name, o[i].name + sizeof o[i].name, f[1+2*i]);
			o[i].w = strtol(f[2+2*i], &s, 10);
			o[i].h = *s == 'x' ? strtol(s+1, nil, 10) : 0;
			if(o[i].w < Minw || o[i].h < Minh ||
			   o[i].w > 16384 || o[i].h > 16384)
				return reply("!outputs: bad size");
			o[i].x = x;
			x += o[i].w;
		}
		core_outputs(o, i);
		return reply("");
	}
	if(strcmp(f[0], "redraw") == 0 && nf == 1){
		core_damageall();
		return reply("");
	}
	if(strcmp(f[0], "quit") == 0 && nf == 1){
		core_quit();
		return reply("");
	}
	return reply("!bad ctl message");
}

/* The text of req after word f (a word of its tokenized copy s). */
static char*
after(const char *req, char *s, char *f)
{
	const char *p;

	p = req + (f - s) + strlen(f);
	while(*p == ' ' || *p == '\t')
		p++;
	return (char*)p;
}

char*
core_request(const char *req)
{
	char *s, *f[16], *rest, *out;
	int nf, i;
	Win *w;
	Fmt fmt;
	Rectangle r;

	s = strdup((char*)req);
	rest = nil;
	/* "ctl key TEXT": keep TEXT verbatim */
	if(strncmp(req, "ctl key ", 8) == 0)
		rest = (char*)req+8;
	nf = tokenize(s, f, nelem(f));
	out = nil;
	if(nf == 0)
		out = reply("!empty request");
	else if(strcmp(f[0], "list") == 0){
		fmtstrinit(&fmt);
		for(i = 0; i < nwin; i++)
			fmtprint(&fmt, "%s%d", i ? " " : "", wins[i]->id);
		out = fmtstrflush(&fmt);
	}else if(strcmp(f[0], "wins") == 0){
		/* one line per window, bottom to top:
		 * id minx miny maxx maxy current hidden label */
		fmtstrinit(&fmt);
		for(i = 0; i < nwin; i++){
			w = wins[i];
			fmtprint(&fmt, "%d %d %d %d %d %d %d %s\n", w->id, w->r.min.x, w->r.min.y,
				w->r.max.x, w->r.max.y, w == cur, w->hidden, w->label);
		}
		out = fmtstrflush(&fmt);
	}else if(strcmp(f[0], "snarf") == 0 && nf == 1)
		out = core_getsnarf();
	else if(strncmp(req, "setsnarf", 8) == 0 && (req[8] == ' ' || req[8] == 0)){
		core_putsnarf((char*)req + (req[8] ? 9 : 8));
		out = reply("");
	}else if(strcmp(f[0], "outputs") == 0 && nf == 1){
		/* one line each: name minx miny maxx maxy current (has the pointer) */
		fmtstrinit(&fmt);
		for(i = 0; i < nout; i++){
			r = outrect(&outs[i]);
			fmtprint(&fmt, "%s %d %d %d %d %d\n", outs[i].name, r.min.x, r.min.y,
				r.max.x, r.max.y, &outs[i] == curout());
		}
		out = fmtstrflush(&fmt);
	}else if(strcmp(f[0], "info") == 0)
		out = reply("%11d %11d %11d %11d %11d ", back->r.min.x, back->r.min.y,
			back->r.max.x, back->r.max.y, cur ? cur->id : 0);
	else if(strcmp(f[0], "new") == 0 && (nf == 1 || nf == 5)){
		r = ZR;
		if(nf == 5)
			r = canonrect(Rect(atoi(f[1]), atoi(f[2]), atoi(f[3]), atoi(f[4])));
		if(nf == 1)
			r = defaultrect(0, 0);
		if(!goodrect(r))
			out = reply("!bad rectangle");
		else
			out = reply("%d", newwin(r)->id);
	}else if(strcmp(f[0], "spawn") == 0 && nf >= 2){
		/* run a command that makes its own window, if any */
		wm_emit("spawn %s", after(req, s, f[0]));
		out = reply("");
	}else if(strcmp(f[0], "ctl") == 0)
		out = ctl(nf-1, f+1, rest);
	else if(strcmp(f[0], "image") == 0 && nf == 3){
		/* image N FILE: window N's picture; 0: the screen's */
		w = winid(atoi(f[1]));
		if(w == nil && atoi(f[1]) != 0)
			out = reply("!no such window");
		else{
			if(w == nil)
				core_frame();
			out = imageto(f[2], w) < 0 ? reply("!%r") : reply("");
		}
	}else if(nf >= 2 && (w = winid(atoi(f[1]))) == nil)
		out = reply("!no such window");
	else if(strcmp(f[0], "wctl") == 0 && nf >= 2)
		out = wctl(w, nf-2, f+2);
	else if(strcmp(f[0], "clients") == 0 && nf == 2){
		if(w->ext)
			out = reply("!not a Plan 9 window");
		else if(w->nconn >= Maxconn)
			out = reply("!too many programs in the window");
		else
			out = reply("%d", w->nconn);
	}else if(strcmp(f[0], "wread") == 0 && nf == 2)
		out = reply("%11d %11d %11d %11d %s %s ", w->r.min.x, w->r.min.y,
			w->r.max.x, w->r.max.y, w == cur ? "current" : "notcurrent",
			w->hidden ? "hidden" : "visible");
	else if(strcmp(f[0], "label") == 0 && nf == 2)
		out = reply("%s", w->label);
	else if(strcmp(f[0], "setlabel") == 0 && nf >= 2){
		free(w->label);
		w->label = strdup(after(req, s, f[1]));
		event("label %d %s", w->id, w->label);
		out = reply("");
	}else if(strcmp(f[0], "exec") == 0 && nf >= 2){
		/* run a command (default: the terminal) in window N; Go does it */
		wm_emit("exec %d %s", w->id, after(req, s, f[1]));
		out = reply("");
	}else
		out = reply("!bad request");
	free(s);
	updatecursor();
	return out;
}

int
core_init(const char *drawname)
{
	char *p;

	if(draw_listen(drawname) < 0)
		return -1;
	black = col(DBlack);
	white = col(DWhite);
	red = col(DRed);
	bgcol = col(0x777777FF);
	titlecol = col(DGreygreen);
	lighttitlecol = col(DPalegreygreen);
	menuback = col(0xEAFFFFFF);
	menuhigh = col(DDarkgreen);
	menubord = col(DMedgreen);
	mkcursor(&crosscursor, crossbits);
	mkcursor(&boxcursor, boxbits);
	mkcursor(&sightcursor, sightbits);
	p = getenv("PLAN9");
	if(p){
		p = smprint("%s/font/fixed/7x13.0000", p);
		menufont = openmemsubfont(p);
		if(menufont == nil)
			fprint(2, "p9wm: menu font %s: %r\n", p);
		free(p);
	}
	return 0;
}
