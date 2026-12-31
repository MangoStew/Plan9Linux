/*
 * p9wm core: windows, compositing (pixman, or the GPU: gpu.c), damage, the rio user
 * interface (button-3 menu, sweep, move, pick) and the requests Go sends.
 *
 * A window is an outer rectangle with a Borderwidth border; its content is
 * the screen image of the devdraw client on top of the window's client
 * stack (a program run inside a window takes it over, as under rio, and
 * gives it back when it exits). Client images are XRGB32 with origin 0,0,
 * so moving a window needs no client redraw.
 *
 * Mechanism only: what a click or a key does, where a window goes and
 * what the menu holds is policy (lua.c, gui/lua/warren.lua). The core
 * offers the gestures (menu, sweep, pick, move, edge drag), reports
 * events, and without a policy opens windows centred and focuses on click.
 */
#include <pixman.h>
#include <math.h>
#include <errno.h>
#include <linux/input-event-codes.h>
#include <poll.h>
#include <sys/socket.h>
#include "p9wm.h"
#include "core.h"
#include "policy.h"

#define Bw style.border		/* a new window's; else borderof */
#define min(a, b) ((a) < (b) ? (a) : (b))
#define max(a, b) ((a) > (b) ? (a) : (b))

enum {
	Selborder = 4,
	Minw = 100,
	Minh = 50,
	Maxconn = 16,
	Mmargin = 4,		/* menu, as rio's menuhit */
	Mborder = 2,
	Mvspace = 2,
};

/* Pixels of p9wl's: shared memory, or a dmabuf, which only the GPU reads. */
typedef struct Buf Buf;
struct Buf {
	Scanbuf	scan;		/* first: core_hold gets a Buf by it */
	int	id;		/* p9wl's number, for those in trees */
	u32int	*pix;		/* nil: a dmabuf, or none yet */
	ulong	len;
	int	w, h, stride;
	Tex	*tex;		/* the dmabuf, or pix's copy on the GPU, */
	Rectangle stale;	/* and what of that is out of date */
	int	uses;		/* parts it is in */
	int	holds;		/* times the backend shows it */
	int	owed;		/* rels to send p9wl once it isn't held */
	int	solid;		/* a dmabuf without alpha */
	int	gone;		/* its owner forgot it: free it with the last use */
	Buf	*next;
};

enum { Maxdim = 16384 };	/* memdraw counts an image's words in 32 bits */

typedef struct Part Part;
struct Part {
	Buf	*b;
	int	x, y, w, h;
	int	sx, sy, sw, sh;	/* what of b, in 1/256 */
};

/* A surface of p9wl's: a window's content, or an overlay. */
typedef struct Ext Ext;
struct Ext {
	int	s;		/* p9wl's number */
	Win	*w;		/* its window; nil: an overlay */
	Buf	own;		/* its picture, composed by p9wl, */
	Part	*part;		/* or, if npart > 0, for us to compose, bottom to top */
	int	npart;
	int	pw, ph;		/* the picture's size; 0: none yet */
	Point	sent;		/* the size last asked for (windows), */
	int	sentk, sento;	/* the scale, and the monitor */
	Rectangle	r;	/* overlay: on screen, or in its parent */
	int	parent, kbd;	/* overlay; kbd 1: takes the keyboard, 2: if clicked */
	int	under;		/* overlay: 1 below the windows; input if desktop. 2:
				 * it follows the pointer, on top; no input */
	Point	off;		/* 2: its corner, from there */
	int	awake;		/* it is watched: not idle while it shows */
	int	ntake;		/* overlay: it takes the mouse everywhere (-1), or in these */
	Blurred	blur;
	Rectangle *take;	/* from its corner */
};

/* A bar, a wallpaper, a menu: a window that isn't in wins, so the policy
 * never hears of it. Made with "panel new", set up with "panel N ...". */
enum { Lback, Lbottom, Ltop, Lover, Llock,	/* the first two are below the windows; the last is there only while the screen is locked */
	Ltitle };	/* a window's title bar: drawn, and pressed, as part of it */
enum { Atop = 1, Abottom = 2, Aleft = 4, Aright = 8 };
enum { Kbdnone, Kbdclick, Kbdall };
enum { Maxin = 32 };
typedef struct Panel Panel;
struct Panel {
	int	layer;
	int	anchor;
	int	w, h;		/* 0: as large as there is room */
	int	margin[4];	/* top right bottom left */
	int	reserve;	/* windows and other panels leave this; < 0: it minds no others */
	int	kbd;
	int	nin;		/* where it takes the mouse: -1 all of it, or these */
	Rectangle in[Maxin];
	char	out[32];	/* its monitor; */
	int	named;		/* nowhere without that one */
	int	away;		/* it isn't plugged in */
	int	fresh;		/* nothing drawn yet: not there */
	int	of;		/* the window it is the title bar of; 0: none */
};

struct Win {
	int	id;
	Panel	*p;		/* nil: an ordinary window */
	Rectangle r;		/* outer, screen coordinates */
	char	*label;
	int	hidden;
	Conn	*conn[Maxconn];	/* client stack; the last one draws */
	int	nconn;
	Ext	*ext;
	int	full;		/* fullscreen: content is a monitor's */
	int	head;		/* the policy leaves so much at the top, inside the border; */
	Win	*title;		/* the panel there, which can ask for it too */
	int	border;		/* its own, or -1: style's */
	u32int	color[2][2];	/* the border's as style.inactive and active; 0: those */
	int	allkeys;	/* its program wants our bindings' keys too; -1: not now, says the user */
	int	anim;		/* how it is moving on the screen (Aopen...), */
	uint	anim0;		/* since when, */
	Rectangle from;		/* from where, */
	double	fromalpha;
	Point	slide;		/* and by how much */
	Rectangle seen;		/* where the last frame had it */
	Rectangle before;	/* r, before that */
	Blurred	blur;		/* what is behind it */
	uint	sized;		/* when it changed size, if its program may still be drawing for that */
};

/* rio's user-interface states */
enum {
	Idle,
	Overgrab,	/* buttons went down in an overlay: it gets all */
	Panelgrab,	/* the same, a panel */
	Extdrag,	/* a Wayland program drags something, the buttons held */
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

/* The look: requests "style NAME VALUE...". As it is here it is rio's, but for live; the
 * rest needs the GPU, and without one only border and the colours count. */
static struct {
	int border;
	u32int active[2], inactive[2];	/* ARGB, from one corner to the other */
	int radius;
	int shadow, shadowx, shadowy;
	u32int shadowcolor;
	double opacity[2];	/* of the current window, and of the others */
	int alpha;		/* programs' own transparency counts */
	int blur;		/* behind what shows through: 0 to Maxblur */
	int anim;		/* ms that moves take; 0: none */
	int live;		/* drags move the window, not an outline */
} style = { .border = Borderwidth, .opacity = {1, 1}, .live = 1 };

enum { Aopen = 1, Amove, Ashow, Ahide };
static uint fxnow;		/* the time this frame shows */
static Point slide;		/* the way windows come and go */

/* A closed window's last picture, on its way out. */
typedef struct Ghost Ghost;
struct Ghost {
	Tex	*tex;
	Rectangle r;
	int	border;
	u32int	color[2];
	uint	t0;
	int	opaque;
	int	panel;		/* no border; it slides */
	Point	slide;
	Ghost	*next;
};
static Ghost *ghosts;

Inputset inputs[Ninput] = {
	[Imouse] = { .scroll = 1, .swipe = 120 },
	[Itouchpad] = { .tap = 1, .scroll = 1, .swipe = 120 },
};
static double notches;		/* scrolled, not yet a whole notch */
static struct {
	double x, y;
	int done;		/* it did what it does */
} swipe;

static Win **wins;		/* stacking order, bottom to top */
static int nwin;
static int nextid = 1;
static Win *cur;		/* current (focused) window */
static Win **panels;		/* oldest first */
static int npanel;
static Win *hover;		/* the panel the pointer is in */
static int pointed;		/* the window it is in, as the policy was told */
static int keymods;		/* the modifiers held, when last we heard */
static Win *inwin;		/* the window with pictures (shm) it was in */
static Win *clickedpan;		/* the panel with Kbdclick that has the keyboard */

static Memimage *back;		/* what the output shows */
static Damage dirty;		/* since the last frame */
static int quitting;
static Memsubfont *menufont, *lockfont;

static Memimage *black, *white, *red, *bgcol, *titlecol, *lighttitlecol;
static Memimage *menuback, *menuhigh, *menubord, *menuink;
static int menuclose;	/* the chosen item's colour is dark if the others' is */

static struct {
	int state;
	Point xy;		/* last mouse position */
	int b;			/* last buttons */
	Win *w;			/* subject of Picked/Moving/Bordering/Grab */
	Point p0;		/* sweep origin, move/border start */
	int held;		/* button(s) the gesture follows */
	Rectangle out;		/* outline being shown, if Dx>0 */
	Rectangle r0;		/* Moving, Bordering: the window's, at the start */
	uint moved;		/* live: when it last changed */
	int dragged;		/* the window whose geom /wm/event has still to hear, */
	uint told;		/* and when it last did */
	int edge;		/* Bordering: which edges move (1 left 2 right 4 top 8 bottom) */
	int ref;		/* policy callback waiting for the gesture, 0 none */
	int box;		/* sweep: box cursor (resize) instead of the cross */
	int onpress;		/* pick: report at the press, not the release */
	/* menu */
	Rectangle mr;
	int mhit, lasthit, mn, mk;
	char *mitem[64];
} ui;

static Target *shot;		/* with the GPU: the screen, to read back into back */
static int ongpu;		/* fill, blit, blitbuf draw there, not in back */
static Tex *menutex;
static Buf *bufs;		/* p9wl's buffers in trees */

static Ext **exts;		/* overlays: bottom to top */
static int next;
static int extkbd = -1, extout;	/* focus p9wl knows of */
static int extmouse;		/* surface the pointer is in, for p9wl */
static struct {			/* a program of p9wl's holds the pointer: ext.c's "lock" */
	int s, mode;
	Rectangle r;
} hold;
static int wantmoved;		/* p9wl's "relative" */
static Point absxy = { -1, -1 };	/* core_mouseabs's last */
static int outsdirty;
static int desktop;		/* the policy is one's: it asked for "desk" */
static int clicked;		/* overlay with kbd 2 that has the keyboard */

/*
 * Key states, for /wm/kbd. A client whose wsysid is "N keys SESSION" (only
 * our own Go side, files.go) finds them among the runes it reads, in order.
 */
enum {
	Keydown = 1<<24,	/* | the key's rune, unshifted */
	Keyup = 2<<24,
	Keynone = 3<<24,	/* all up, as far as this client is concerned */
	Keymods = 4<<24,	/* for those with mods: | the key unshifted, + (modifiers)<<24. The rune it types is next */
};
static struct {
	int code, r;
} held[32];			/* keys down that no binding took */
static int nheld;
static Conn *keyconn;		/* the client that has the keyboard */
static int tapped;		/* /wm/kbdtap is read: Plan 9 windows' keys go there */
static int tapwin = -1;		/* the window its reader was last told of */
static int tapkeys[nelem(held)], ntapkeys;	/* keys down, as keyconn has it from the tap */
static char *keymaptext;
static u32int extcur[64*64];	/* p9wl's cursor */
static int extcw = -1, extch, extchx, extchy;	/* extcw -1: the arrow, 0: hidden */

static void shmdrop(Conn*);
static char *setdmabuf(Conn*, int, Dmabuf*);
static void sockclose(Conn*);
static void unwatch(Win*);
static Win *kbdpanel(void);
static void damagewin(Rectangle);
static void animate(void);
static void blurgrow(Damage*, int);
static void changed(void*, Rectangle);
static void moved(Win*, int);
static void ghost(Win*);
static void bufunuse(Buf*);
static void dmadrop(Conn*);
static void dmaold(Conn*, Buf*);
static int barhidden(Ext*);
static int panelthere(Win*);
static Win *panelat(Point);
static Win *winat(Point);
static void updatecursor(void);
static void tomouse(Win*, Point, int, uint);
static Win *kbdpanel(void);
static void placepanels(int);
static void paneldrew(Win*);
static Output *outat(Rectangle);
static Output *outof(Win*);
static void paintconn(Target*, Conn*);
static char *reply(char*, ...);

/* The screen is locked: it shows none of the windows, and what is typed is a
 * password, for Go to check. */
static struct {
	int on;
	char pw[512];
	int n;			/* bytes of it */
	int checking;
	char *msg;		/* why the last didn't do */
	int broken;		/* that is because it couldn't be checked */
	int mods[16], nmods;	/* keys p9wl had, so it has their releases */
} lk;
static void lockdraw(Rectangle, int);
static void lockchanged(Win*);
static void lockkey(int, int);
static void lockcode(int, int, int);
static void hidecursor(void);

static char *status;		/* the policy's (setstatus) */
static int defaultplace;	/* cascade counter for centred windows */

/* Windows and then panels, by number: nil after the last. */
static Win*
anywin(int i)
{
	return i < nwin ? wins[i] : i - nwin < npanel ? panels[i-nwin] : nil;
}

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

enum { Maxtitle = 200 };
static int titlethere(Win*);
static void headchanged(Win*, int);
static Memimage *col(u32int);
static u32int xrgb(Memimage*);
static void putkey(Conn*, int);
static int drag(int, int);
static void setout(Rectangle);
static void uicancel(void);
static Ext *overat(Point);
static Rectangle overrect(Ext*);
static Rectangle outrect(Output*);
static Output *curout(void);
static int timesof(Output*);
static void newcontent(Win*);
static void reshape(Win*, Rectangle);
enum { Late = 1500 };	/* ms: a program that hasn't drawn at a new size by then won't */
static Win *winid(int);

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

static Cursor *shown;		/* a copy: clients change theirs in place. nil: p9wl's */
static int shownext;
static int shownk;		/* and how many times its size */

enum { Maxcurk = 4 };

static void
showcursor(Cursor *c)
{
	static u32int pix[Maxcurk*16*Maxcurk*16];
	static Cursor copy;
	const uint32_t *t;
	u32int v;
	int x, y, i, k, w, h, hx, hy;

	if(c == nil)
		c = &arrow;
	k = timesof(curout());
	if(k > Maxcurk)
		k = Maxcurk;
	if(shown && k == shownk && memcmp(shown, c, sizeof *c) == 0)
		return;
	copy = *c;
	shown = &copy;
	shownk = k;
	shownext = 0;
	if(c == &arrow && backend && backend->setcursor && (t = xcursor_arrow(k, &w, &h, &hx, &hy)) != nil){
		backend->setcursor(t, w, h, hx, hy);
		return;
	}
	for(y = 0; y < 16*k; y++)
		for(x = 0; x < 16*k; x++){
			i = 2*(y/k) + x/k/8;
			v = 0;
			if(c->set[i] & (0x80>>(x/k%8)))
				v = 0xFF000000;
			else if(c->clr[i] & (0x80>>(x/k%8)))
				v = 0xFFFFFFFF;
			pix[16*k*y+x] = v;
		}
	if(backend && backend->setcursor)
		backend->setcursor(pix, 16*k, 16*k, -c->offset.x*k, -c->offset.y*k);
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

static Box
box(Rectangle r)
{
	return (Box){ r.min.x, r.min.y, r.max.x, r.max.y };
}

/* All of the screen. */
static Damage
everything(void)
{
	return (Damage){ 1, { box(back->r) } };
}

/* r changed, but nothing under who (a Win or an Ext; nil: perhaps there too). */
static void
damageover(void *who, Rectangle r)
{
	if(back == nil || !rectclip(&r, back->r))
		return;
	changed(who, r);
	damage_add(&dirty, box(r));
}

static void
damage(Rectangle r)
{
	damageover(nil, r);
}

static void
fill(Rectangle r, Rectangle clip, Memimage *c)
{
	/* rectclip passes rectangles with min > max; pixman would take a
	 * negative size as a huge one */
	if(Dx(r) <= 0 || Dy(r) <= 0 || !rectclip(&r, clip) || !rectclip(&r, back->r)
	|| Dx(r) <= 0 || Dy(r) <= 0)
		return;
	if(ongpu){
		gpu_fill(r.min.x, r.min.y, r.max.x, r.max.y, xrgb(c));
		return;
	}
	pixman_fill((uint32_t*)wordaddr(back, back->r.min), back->width, 32,
		r.min.x, r.min.y, Dx(r), Dy(r), xrgb(c));
}

/* Pixels at o, clipped; op PIXMAN_OP_OVER or SRC. */
static void
blitpix(Point o, Rectangle clip, u32int *pix, int w, int h, int stride, int op)
{
	pixman_image_t *s, *d;
	Rectangle r;

	r = Rect(o.x, o.y, o.x+w, o.y+h);
	if(!rectclip(&r, clip) || !rectclip(&r, back->r) || Dx(r) <= 0 || Dy(r) <= 0)
		return;
	s = pixman_image_create_bits(op == PIXMAN_OP_OVER ? PIXMAN_a8r8g8b8 : PIXMAN_x8r8g8b8,
		w, h, (uint32_t*)pix, stride);
	d = pixman_image_create_bits(PIXMAN_x8r8g8b8, Dx(back->r), Dy(back->r),
		(uint32_t*)wordaddr(back, back->r.min), back->width*4);
	pixman_image_composite32(op, s, nil, d, r.min.x-o.x, r.min.y-o.y, 0, 0,
		r.min.x, r.min.y, Dx(r), Dy(r));
	pixman_image_unref(s);
	pixman_image_unref(d);
}

/* Add r to the rectangle *d. */
static void
addrect(Rectangle *d, Rectangle r)
{
	if(Dx(r) <= 0 || Dy(r) <= 0)
		return;
	if(Dx(*d) <= 0)
		*d = r;
	else
		combinerect(d, r);
}

/* Bring *t up to date with its pixels, if it has any in memory. */
static Tex*
fresh(Tex **t, Rectangle *stale, u32int *pix, int w, int h, int stride)
{
	if(pix && (*t == nil || Dx(*stale) > 0)){
		tex_upload(t, (uint32_t*)pix, stride, w, h,
			stale->min.x, stale->min.y, stale->max.x, stale->max.y);
		*stale = ZR;
	}
	return *t;
}

static Tex*
buftex(Buf *b)
{
	return fresh(&b->tex, &b->stale, b->pix, b->w, b->h, b->stride);
}

/* Of c's image in memory. */
static Tex*
memtex(Conn *c)
{
	Memimage *m;

	m = c->c.screenimage;
	return fresh(&c->tex, &c->stale, wordaddr(m, m->r.min), Dx(m->r), Dy(m->r), m->width*4);
}

/* Draw t, if it is there, at o. */
static void
drawtex(Tex *t, Point o, Rectangle clip, int op)
{
	if(t)
		gpu_draw(t, o.x, o.y, clip.min.x, clip.min.y, clip.max.x, clip.max.y, op == PIXMAN_OP_OVER);
}

/* c's screen image, its corner at o. */
static void
blitconn(Point o, Rectangle clip, Conn *c, int op)
{
	Memimage *m;

	m = c->c.screenimage;
	if(ongpu && c->dcur && c->dcur->tex){
		if(op == PIXMAN_OP_SRC && (c->dcur->w < Dx(m->r) || c->dcur->h < Dy(m->r)))
			fill(rectaddpt(m->r, o), clip, black);
		drawtex(c->dcur->tex, o, clip, op);
	}else if(ongpu)
		drawtex(memtex(c), o, clip, op);
	else
		blitpix(o, clip, wordaddr(m, m->r.min), Dx(m->r), Dy(m->r), m->width*4, op);
}

static void
blitbuf(Point o, Rectangle clip, Buf *b, int op)
{
	if(ongpu)
		drawtex(buftex(b), o, clip, op);
	else if(b->pix)
		blitpix(o, clip, b->pix, b->w, b->h, b->stride, op);
}

/* A part of a tree, whose corner is at o. */
static void
blitpart(Point o, Rectangle clip, Part *p, int op)
{
	Buf *b;
	pixman_image_t *s, *d;
	pixman_transform_t t;
	pixman_region32_t reg;
	int x, y;

	b = p->b;
	o = addpt(o, Pt(p->x, p->y));
	if(p->sx == 0 && p->sy == 0 && p->w == b->w && p->h == b->h
	&& p->sw == 256*b->w && p->sh == 256*b->h){
		blitbuf(o, clip, b, op);
		return;
	}
	if(!rectclip(&clip, Rect(o.x, o.y, o.x+p->w, o.y+p->h)) || Dx(clip) <= 0 || Dy(clip) <= 0)
		return;
	if(ongpu){
		if(buftex(b))
			gpu_drawscaled(b->tex, o.x, o.y, p->w, p->h, p->sx/256., p->sy/256., p->sw/256., p->sh/256.,
				clip.min.x, clip.min.y, clip.max.x, clip.max.y, op == PIXMAN_OP_OVER);
		return;
	}
	if(b->pix == nil)
		return;
	/* only the pixels of the part: its edges don't mix with others */
	x = p->sx/256;
	y = p->sy/256;
	s = pixman_image_create_bits(op == PIXMAN_OP_OVER ? PIXMAN_a8r8g8b8 : PIXMAN_x8r8g8b8,
		(p->sx+p->sw+255)/256 - x, (p->sy+p->sh+255)/256 - y,
		(uint32_t*)((uchar*)b->pix + (size_t)y*b->stride) + x, b->stride);
	d = pixman_image_create_bits(PIXMAN_x8r8g8b8, Dx(back->r), Dy(back->r),
		(uint32_t*)wordaddr(back, back->r.min), back->width*4);
	pixman_transform_init_scale(&t, pixman_double_to_fixed(p->sw/256./p->w), pixman_double_to_fixed(p->sh/256./p->h));
	t.matrix[0][2] = p->sx%256*256;
	t.matrix[1][2] = p->sy%256*256;
	pixman_image_set_transform(s, &t);
	pixman_image_set_filter(s, PIXMAN_FILTER_BILINEAR, nil, 0);
	pixman_image_set_repeat(s, PIXMAN_REPEAT_PAD);
	pixman_region32_init_rect(&reg, clip.min.x, clip.min.y, Dx(clip), Dy(clip));
	pixman_image_set_clip_region32(d, &reg);
	pixman_image_composite32(op, s, nil, d, 0, 0, 0, 0, o.x, o.y, p->w, p->h);
	pixman_region32_fini(&reg);
	pixman_image_unref(s);
	pixman_image_unref(d);
}

/* p9wl's picture at r.min, clipped to r; op is for its lowest part. */
static void
blitext(Rectangle r, Rectangle clip, Ext *e, int op)
{
	int i;
	Point o;

	o = r.min;
	if(e->pw == 0 || Dx(r) <= 0 || Dy(r) <= 0
	|| !rectclip(&r, Rect(o.x, o.y, o.x+e->pw, o.y+e->ph))
	|| !rectclip(&r, clip) || !rectclip(&r, back->r) || Dx(r) <= 0 || Dy(r) <= 0)
		return;
	if(e->npart == 0)
		blitbuf(o, r, &e->own, op);
	for(i = 0; i < e->npart; i++)
		blitpart(o, r, &e->part[i], i == 0 ? op : PIXMAN_OP_OVER);
}

static void
outline(Rectangle r, int w, Rectangle clip, Memimage *c)
{
	fill(Rect(r.min.x, r.min.y, r.max.x, r.min.y+w), clip, c);
	fill(Rect(r.min.x, r.max.y-w, r.max.x, r.max.y), clip, c);
	fill(Rect(r.min.x, r.min.y+w, r.min.x+w, r.max.y-w), clip, c);
	fill(Rect(r.max.x-w, r.min.y+w, r.max.x, r.max.y-w), clip, c);
}

static int
borderof(Win *w)
{
	return w->border >= 0 ? w->border : Bw;
}

/* What is inside the border: the title bar, if there is one, and the content. */
static Rectangle
inside(Win *w)
{
	return w->p ? w->r : insetrect(w->r, borderof(w));
}

/* How high the title bar is. */
static int
titleh(Win *w)
{
	int h;

	if(w->p || w->full)
		return 0;
	h = max(w->head, w->title ? w->title->p->h : 0);
	return h <= 0 ? 0 : max(0, min(h, Dy(inside(w)) - 1));
}

static Rectangle
titlerect(Win *w)
{
	Rectangle r;

	r = inside(w);
	r.max.y = r.min.y + titleh(w);
	return r;
}

static Rectangle
content(Win *w)
{
	Rectangle r;

	r = inside(w);
	r.min.y += titleh(w);
	return r;
}

/* The two colours of w's border, as ARGB. */
static void
bordercolors(Win *w, u32int *c)
{
	int act;
	u32int *l;

	act = w == cur;
	l = w->color[act];
	if(l[0] == 0)
		l = act ? style.active : style.inactive;
	c[0] = l[0] ? l[0] : xrgb(act ? titlecol : lighttitlecol) | 0xFF000000;	/* rio's */
	c[1] = l[1] ? l[1] : c[0];
}

/* The first, for fill. */
static Memimage*
bordercolor(Win *w)
{
	static Memimage *m;
	u32int c[2];

	if(m == nil)
		m = col(DBlack);
	bordercolors(w, c);
	*wordaddr(m, ZP) = c[0] | 0xFF000000;
	return m;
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

/* s in back at p, k times as large as f is. */
static void
bigstring(Point p, Memimage *ink, Memsubfont *f, char *s, int k)
{
	Memimage *m;
	Point d;
	int x, y;

	if(k <= 1){
		memimagestring(back, p, ink, ZP, f, s);
		return;
	}
	d = Pt(memsubfontwidth(f, s).x, f->height);
	if(d.x <= 0 || (m = allocmemimage(Rpt(ZP, d), XRGB32)) == nil)
		return;
	memfillcolor(m, DBlack);
	memimagestring(m, ZP, white, ZP, f, s);
	for(y = 0; y < d.y; y++)
		for(x = 0; x < d.x; x++)
			if(*wordaddr(m, Pt(x, y)) & 0x808080)
				fill(rectaddpt(Rect(k*x, k*y, k*x+k, k*y+k), p), back->clipr, ink);
	freememimage(m);
}

static int
itemh(void)
{
	return ((menufont ? menufont->height : 13) + Mvspace)*ui.mk;
}

static void
menuopen(Point xy)
{
	int i, wd, ww;
	Rectangle r;

	ui.mk = timesof(curout());
	wd = 0;
	for(i = 0; i < ui.mn; i++){
		ww = menufont ? memsubfontwidth(menufont, menuitem(i)).x : 8*strlen(menuitem(i));
		if(ww > wd)
			wd = ww;
	}
	wd = (wd + 2*Mmargin)*ui.mk;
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
		p.x = (ir.min.x + ir.max.x - ui.mk*memsubfontwidth(menufont, s).x)/2;
		p.y = ir.min.y + ui.mk*Mvspace/2;
		back->clipr = clip;
		bigstring(p, i == ui.mhit && !menuclose ? menuback : menuink, menufont, s, ui.mk);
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

/* Where an overlay is on the screen; empty if its parent isn't shown. One
 * with a parent, a menu, is kept on the parent's monitor. */
static Rectangle
overrect1(Ext *e, int depth)
{
	Rectangle r, pr, o;
	Ext *p;

	if(e->parent == 0)
		return e->r;
	p = extof(e->parent);
	if(p == nil || (p->w && p->w->hidden) || depth > 32)
		return ZR;
	pr = p->w ? content(p->w) : overrect1(p, depth+1);
	r = rectaddpt(e->r, pr.min);
	o = outrect(outat(pr));
	return rectaddpt(r, Pt(max(min(o.max.x - r.max.x, 0), o.min.x - r.min.x),
		max(min(o.max.y - r.max.y, 0), o.min.y - r.min.y)));
}

static Rectangle
overrect(Ext *e)
{
	return overrect1(e, 0);
}

/* Text is the CPU's: draw the menu in back, and copy it from there. */
static void
gpumenu(Rectangle r)
{
	Rectangle m;

	m = ui.mr;
	if(!rectXrect(m, r) || !rectclip(&m, back->r))
		return;
	ongpu = 0;
	drawmenu(m);
	ongpu = 1;
	tex_upload(&menutex, (uint32_t*)wordaddr(back, m.min), back->width*4, Dx(m), Dy(m), 0, 0, Dx(m), Dy(m));
	if(menutex)
		gpu_draw(menutex, m.min.x, m.min.y, r.min.x, r.min.y, r.max.x, r.max.y, 0);
}

/* ---- effects (with the GPU) ---- */

static int
fxon(void)
{
	return ongpu && gpu_effects();
}

/* r and the shadow round it. */
static Rectangle
withshadow(Rectangle r)
{
	int n;

	if(style.shadow == 0)
		return r;
	n = style.shadow;
	return Rect(r.min.x - n + min(style.shadowx, 0), r.min.y - n + min(style.shadowy, 0),
		r.max.x + n + max(style.shadowx, 0), r.max.y + n + max(style.shadowy, 0));
}

static void
damagewin(Rectangle r)
{
	if(Dx(r) > 0 && Dy(r) > 0)
		damage(withshadow(r));
}

static int
animated(void)
{
	return style.anim > 0 && back != nil && gpu_up() && gpu_effects();
}

static int
haspicture(Win *w)
{
	return w->ext ? w->ext->pw > 0 : w->nconn > 0;
}

/* How far a move that began at t0 is: 0 to 1, slowing down. */
static double
ease(uint t0)
{
	double t;

	if(style.anim <= 0)
		return 1;
	t = (double)(int)(fxnow - t0)/style.anim;
	if(t >= 1)
		return 1;
	if(t <= 0)
		return 0;
	t = 1 - t;
	return 1 - t*t*t*t;
}

static Rectangle
between(Rectangle a, Rectangle b, double t)
{
#define M(x) (a.x + (int)floor((b.x - a.x)*t + 0.5))
	return Rect(M(min.x), M(min.y), M(max.x), M(max.y));
#undef M
}

/* Where w is to be seen in this frame, and how solid. */
static Rectangle
view(Win *w, double *alpha)
{
	double t;
	Rectangle r;
	Win *o;

	*alpha = 1;
	if(w->p && w->p->of && (o = winid(w->p->of)) != nil && o->anim){
		/* it is stretched as its window is */
		r = insetrect(view(o, alpha), borderof(o));
		r.max.y = r.min.y + (int)((double)titleh(o)*Dy(r)/max(1, Dy(inside(o))) + 0.5);
		return r;
	}
	if(w->anim == 0)
		return w->r;
	t = ease(w->anim0);
	r = w->r;
	switch(w->anim){
	case Aopen:
		*alpha = t;
		return between(insetrect(r, min(Dx(r), Dy(r))/12), r, t);
	case Ashow:
		*alpha = t;
		return between(rectaddpt(r, w->slide), r, t);
	case Ahide:
		*alpha = 1-t;
		return between(r, rectsubpt(r, w->slide), t);
	}
	*alpha = w->fromalpha + (1 - w->fromalpha)*t;
	return between(w->from, r, t);
}

/* Which edge a panel belongs to: anchored there and not at the opposite one,
 * and to both of the others or neither; 0: none. */
static int
paneledge(Panel *p)
{
	int v, h;

	v = p->anchor & (Atop|Abottom);
	h = p->anchor & (Aleft|Aright);
	if((v == Atop || v == Abottom) && (h == 0 || h == (Aleft|Aright)))
		return v;
	if((h == Aleft || h == Aright) && (v == 0 || v == (Atop|Abottom)))
		return h;
	return 0;
}

/* Panels come from a little beyond their edge. */
static Point
panelslide(Win *w)
{
	enum { Far = 24 };

	if(w->p->layer != Lback)
		switch(paneledge(w->p)){
		case Atop:	return Pt(0, -min(Dy(w->r), Far));
		case Abottom:	return Pt(0, min(Dy(w->r), Far));
		case Aleft:	return Pt(-min(Dx(w->r), Far), 0);
		case Aright:	return Pt(min(Dx(w->r), Far), 0);
		}
	return ZP;
}

/* w goes somewhere, in the way how says. Call it before w->r changes. */
static void
moved(Win *w, int how)
{
	double a;

	if(w->p && w->p->of)	/* with its window */
		return;
	if(!animated() || w->full && how == Amove){
		w->anim = 0;
		return;
	}
	if(how == Amove){
		if(w->hidden || w->anim == Aopen || w->anim == Ashow)
			return;		/* it goes to its new place */
		w->from = view(w, &a);
		w->fromalpha = a;
	}else if(w->p)
		w->slide = how == Ahide ? mulpt(panelslide(w), -1) : panelslide(w);
	else
		w->slide = slide;
	w->anim = how;
	w->anim0 = fxnow = wm_msec();
	w->seen = view(w, &a);
}

/* w is about to go: keep its picture for a moment. */
static void
ghost(Win *w)
{
	Target *t;
	Ghost *g;
	Conn *c;
	Ext *e;
	int i, th;
	Rectangle r;
	Point o;

	if(!animated() || w->hidden || w->full || !haspicture(w) || quitting || w->p && (w->p->of || !panelthere(w)))
		return;
	e = w->ext;
	c = top(w);
	if(e == nil && c->c.screenimage == nil)
		return;
	t = target_new(Dx(inside(w)), Dy(inside(w)));
	if(t == nil || (g = mallocz(sizeof *g, 1)) == nil){
		target_free(t);
		return;
	}
	gpu_begin(t, 0, 0);
	gpu_clear();
	ongpu = 1;
	th = titleh(w);
	o = Pt(0, th);
	r = Rect(0, th, Dx(content(w)), th + Dy(content(w)));
	if(th > 0){
		fill(Rect(0, 0, r.max.x, th), Rect(0, 0, r.max.x, th), bordercolor(w));
		if(titlethere(w->title))
			blitconn(ZP, Rect(0, 0, r.max.x, th), top(w->title), PIXMAN_OP_OVER);
	}
	if(e == nil)
		blitconn(o, r, c, PIXMAN_OP_SRC);
	else if(e->npart == 0)
		blitbuf(o, r, &e->own, PIXMAN_OP_SRC);
	else for(i = 0; i < e->npart; i++)
		blitpart(o, r, &e->part[i], i == 0 ? PIXMAN_OP_SRC : PIXMAN_OP_OVER);
	ongpu = 0;
	gpu_end(0);
	g->tex = target_tex(t);
	g->r = w->r;
	g->border = borderof(w);
	bordercolors(w, g->color);
	g->t0 = wm_msec();
	g->opaque = !w->p && !(style.alpha && (e || c->alpha));
	if(w->p){
		g->panel = 1;
		g->slide = panelslide(w);
	}
	g->next = ghosts;
	ghosts = g;
}

static void
noghosts(void)
{
	Ghost *g;

	while((g = ghosts) != nil){
		ghosts = g->next;
		damagewin(g->r);
		tex_free(g->tex);
		free(g);
	}
}

/* Whether w's picture doesn't fill it. */
static int
smaller(Win *w)
{
	Conn *c;
	Rectangle r;

	r = content(w);
	if(w->ext)
		return w->ext->pw < Dx(r) || w->ext->ph < Dy(r);
	c = top(w);
	return c && c->dcur && (c->dcur->w < Dx(r) || c->dcur->h < Dy(r));
}

/* A new frame: have it draw what moves. */
static void
animate(void)
{
	int i;
	double a;
	Win *w;
	Ghost *g, **l;

	fxnow = wm_msec();
	for(i = 0; i < nwin; i++)
		if(wins[i]->sized && (int)(fxnow - wins[i]->sized) >= Late){
			wins[i]->sized = 0;
			if(smaller(wins[i]) && !wins[i]->hidden)
				damageover(wins[i], content(wins[i]));
		}
	if(!animated()){
		for(i = 0; (w = anywin(i)) != nil; i++)
			if(w->anim){
				damagewin(w->seen);
				damagewin(w->r);
				w->anim = 0;
			}
		noghosts();
		return;
	}
	for(i = 0; (w = anywin(i)) != nil; i++){
		if(w->anim == 0)
			continue;
		if(w->anim == Aopen && !haspicture(w) && (int)(fxnow - w->anim0) < 700 && ease(w->anim0) == 0)
			continue;
		damagewin(w->seen);
		w->seen = view(w, &a);
		damagewin(w->seen);
		if(ease(w->anim0) >= 1){
			w->anim = 0;
			damagewin(w->r);
			if(w->hidden)
				gpu_blurfree(&w->blur);
		}
	}
	for(l = &ghosts; (g = *l) != nil; ){
		damagewin(g->r);
		if(ease(g->t0) >= 1){
			*l = g->next;
			tex_free(g->tex);
			free(g);
		}else
			l = &g->next;
	}
}

int
core_animwait(void)
{
	int i, t, wait;
	Win *w;

	if(ghosts)
		return 8;
	wait = -1;
	for(i = 0; (w = anywin(i)) != nil; i++){
		if(w->anim)
			return 8;
		if(w->sized){
			t = Late - (int)(wm_msec() - w->sized);
			t = max(t, 1);
			if(wait < 0 || t < wait)
				wait = t;
		}
	}
	return wait;
}

/* Bring p9wl's picture up to date on the GPU, if it is one; else nil. */
static Tex*
exttex(Ext *e)
{
	Buf *b;
	Part *p;

	b = &e->own;
	if(e->npart > 0){
		p = &e->part[0];
		b = p->b;
		if(e->npart > 1 || p->x || p->y || p->w != b->w || p->h != b->h
		|| p->sx || p->sy || p->sw != 256*b->w || p->sh != 256*b->h)
			return nil;
	}
	return buftex(b);
}

/* Whether something may show through e: a guess, from some of its pixels. */
static int
seethrough(Ext *e)
{
	Buf *b;
	int x, y;

	b = e->npart > 0 ? e->part[0].b : &e->own;
	if(b->pix == nil)
		return b->tex && !b->solid;
	for(y = 0; y < 8; y++)
		for(x = 0; x < 8; x++)
			if(b->pix[(size_t)((2*y+1)*b->h/16)*(b->stride/4) + (2*x+1)*b->w/16]>>24 < 0xFF)
				return 1;
	return 0;
}

/* The same of a Plan 9 window's picture; what means its alpha. */
static int
connthrough(Conn *c)
{
	Memimage *m;
	int x, y;

	if(c == nil || (m = c->c.screenimage) == nil)
		return 0;
	if(c->dcur)
		return c->dcur->tex && !c->dcur->solid;
	for(y = 0; y < 8; y++)
		for(x = 0; x < 32; x++)
			if(*wordaddr(m, Pt((2*x+1)*Dx(m->r)/64, (2*y+1)*Dy(m->r)/16))>>24 < 0xFF)
				return 1;
	return 0;
}

static int
winthrough(Win *w)
{
	Conn *c;

	if(!style.alpha || w->full)
		return 0;
	if(w->ext)
		return w->ext->pw && seethrough(w->ext);
	return (c = top(w)) != nil && c->alpha && connthrough(c);
}

/* A Plan 9 window's picture on the GPU, up to date, w by h; or nil. */
static Tex*
conntex(Conn *c, int *w, int *h)
{
	Memimage *m;

	if(c->dcur && c->dcur->tex){
		*w = c->dcur->w;
		*h = c->dcur->h;
		return c->dcur->tex;
	}
	m = c->c.screenimage;
	*w = Dx(m->r);
	*h = Dy(m->r);
	return memtex(c);
}

static double
opacity(Win *w)
{
	return w->full ? 1 : style.opacity[w != cur];
}

/* Whether what is behind w shows, blurred. */
static int
winblurs(Win *w)
{
	return style.blur && !w->full && (!w->hidden || w->anim)
		&& (opacity(w) < 1 || winthrough(w) || titleh(w) > 0 && titlethere(w->title) && connthrough(top(w->title)));
}

static int
panelblurs(Win *w)
{
	return style.blur && w->p->layer != Lback && panelthere(w) && connthrough(top(w));
}

static int
overblurs(Ext *e)
{
	return style.blur && e->w == nil && !e->under && e->pw && e->npart <= 1
		&& !barhidden(e) && seethrough(e);
}

static Shape
shape(Rectangle r, double rad, double alpha)
{
	Shape s;

	s.x0 = r.min.x; s.y0 = r.min.y;
	s.x1 = r.max.x; s.y1 = r.max.y;
	s.rad = rad;
	s.alpha = alpha;
	return s;
}

/* All that can have a blur, as render draws them, bottom to top. */
typedef struct Layer Layer;
struct Layer {
	void	*who;
	Blurred	*k;
	Rectangle r, box;	/* where it is; where its blur is */
	int	blurs;
};

static int
layers(Layer **lp)
{
	static Layer *l;
	static int max;
	int i, n, pass;
	double a;
	Win *w;
	Ext *e;

	if(max < npanel + nwin + next){
		max = npanel + nwin + next + 16;
		l = realloc(l, max*sizeof l[0]);
	}
	n = 0;
	for(pass = Lback; pass <= Llock; pass++){
		for(i = 0; i < npanel; i++)
			if((w = panels[i])->p->layer == pass){
				l[n] = (Layer){ w, &w->blur, view(w, &a), ZR, panelblurs(w) };
				l[n].box = l[n].r;
				n++;
			}
		if(pass == Lbottom)
			for(i = 0; i < nwin; i++){
				w = wins[i];
				l[n] = (Layer){ w, &w->blur, view(w, &a), ZR, winblurs(w) };
				l[n].box = insetrect(l[n].r, borderof(w));
				n++;
				if(w->title){	/* the blur behind it is the window's */
					l[n] = (Layer){ w->title, &w->title->blur, view(w->title, &a), ZR, 0 };
					l[n].box = l[n].r;
					n++;
				}
			}
		if(pass == Ltop)
			for(i = 0; i < next; i++)
				if((e = exts[i])->w == nil && !e->under){
					l[n] = (Layer){ e, &e->blur, overrect(e), ZR, overblurs(e) };
					l[n].box = l[n].r;
					n++;
				}
	}
	*lp = l;
	return n;
}

/* r changed, in who or under it (nil: anywhere): the blurs over it aren't
 * right now, nor those over these. */
static void
changed(void *who, Rectangle r)
{
	Layer *l;
	int i, n;

	if(style.blur == 0 || !gpu_up())
		return;
	n = layers(&l);
	i = 0;
	if(who){
		for(; i < n && l[i].who != who; i++)
			;
		i = i < n ? i+1 : 0;	/* not there: below all, or unknown */
	}
	for(; i < n; i++)
		if(rectXrect(insetrect(l[i].r, -gpu_blurreach(style.blur)), r)){
			l[i].k->ok = l[i].k->seen = 0;
			l[i].k->again = 1;
			if(l[i].blurs)
				combinerect(&r, l[i].r);
		}
}

static void
changedall(void)
{
	int i;
	Win *w;

	for(i = 0; (w = anywin(i)) != nil; i++){
		w->blur.ok = w->blur.seen = 0;
		w->blur.again = 1;
	}
	for(i = 0; i < next; i++){
		exts[i]->blur.ok = exts[i]->blur.seen = 0;
		exts[i]->blur.again = 1;
	}
}

/* Add to d what must be drawn again if that is. For a frame: a blur that changed did so
 * everywhere, in each of the backend's buffers. To paint one: a blur that
 * isn't kept needs all that is under it. */
static void
blurgrow(Damage *d, int painting)
{
	Rectangle b;
	Layer *l;
	Shape s;
	int i, n, more;

	if(style.blur == 0 || d->n == 0 || !gpu_up() || !gpu_effects())
		return;
	n = layers(&l);
	do{
		more = 0;
		for(i = 0; i < n; i++){
			if(painting){
				s = shape(l[i].box, 0, 1);
				if(!l[i].blurs || gpu_blurkept(l[i].k, &s, style.blur))
					continue;
			}else if((!l[i].blurs || !l[i].k->again) && l[i].blurs == l[i].k->was)
				continue;
			b = insetrect(l[i].r, -gpu_blurreach(style.blur));
			if(rectclip(&b, back->r) && Dx(b) > 0 && Dy(b) > 0)
				more |= damage_whole(d, box(b));
		}
	}while(more);
	if(!painting)
		for(i = 0; i < n; i++){
			l[i].k->again = 0;
			l[i].k->was = l[i].blurs;
		}
}

/* p9wl's picture at x y, scaled by kx ky, in the shape s; all: of which it
 * leaves nothing out. */
static void
fxext(double x, double y, double kx, double ky, Ext *e, const Shape *s, int opaque, const int *clip, int all)
{
	void (*shaped)(Tex*, const double*, const double*, const Shape*, int, const int*);
	double dst[4], src[4];
	int i;
	Part *p;
	Buf *b;

	exttex(e);
	if(e->npart == 0 && e->own.tex){
		dst[0] = x; dst[1] = y;
		dst[2] = e->pw*kx; dst[3] = e->ph*ky;
		src[0] = src[1] = 0;
		src[2] = e->pw; src[3] = e->ph;
		shaped = all ? gpu_shapedall : gpu_shaped;
		shaped(e->own.tex, dst, src, s, opaque, clip);
	}
	for(i = 0; i < e->npart; i++){
		p = &e->part[i];
		b = p->b;
		if(buftex(b) == nil)
			continue;
		dst[0] = x + p->x*kx; dst[1] = y + p->y*ky;
		dst[2] = p->w*kx; dst[3] = p->h*ky;
		src[0] = p->sx/256.; src[1] = p->sy/256.;
		src[2] = p->sw/256.; src[3] = p->sh/256.;
		shaped = all && i == 0 ? gpu_shapedall : gpu_shaped;
		shaped(b->tex, dst, src, s, opaque && i == 0, clip);
	}
}

static u32int
argb(Memimage *c)
{
	return xrgb(c) | 0xFF000000;
}

static void
fxwin(Win *w, Rectangle clip)
{
	Rectangle r, cr, ir, tr;
	Shape out, in;
	double a, kx, ky, rad, dst[4], src[4];
	int c[4], ct[4], through, opaque, tw, th, bw;
	int lags;	/* its program hasn't drawn at this size yet: for a while its edges go on */
	u32int col[2];
	Conn *cn;
	Tex *t;
	Memimage *m;

	if(w->anim == Aopen && !haspicture(w) && ease(w->anim0) == 0)
		return;
	r = view(w, &a);
	if(!rectclip(&clip, withshadow(r)) || !rectclip(&clip, back->r) || Dx(clip) <= 0 || Dy(clip) <= 0 || a <= 0)
		return;
	c[0] = clip.min.x; c[1] = clip.min.y; c[2] = clip.max.x; c[3] = clip.max.y;
	bw = borderof(w);
	bordercolors(w, col);
	rad = w->full ? 0 : style.radius;
	out = shape(r, rad, a);
	ir = insetrect(r, bw);
	a *= opacity(w);
	in = shape(ir, max(rad - bw, 0), a);
	if(Dx(ir) <= 0 || Dy(ir) <= 0)
		return;
	if(style.shadow > 0 && !w->full)
		gpu_shadow(&out, style.shadow, style.shadowx, style.shadowy, style.shadowcolor, c);
	through = winthrough(w);
	opaque = !through;
	if(winblurs(w)){
		in.alpha = out.alpha;
		gpu_blur(&in, style.blur, nil, 0, 0, c, &w->blur);
		in.alpha = a;
	}
	if(bw > 0)
		gpu_ring(&out, bw + 0.5, col[0], col[1], 0.6, 0.8, c);
	/* while it changes size, its picture is stretched */
	cr = tr = ir;
	if(titleh(w) > 0){
		cr.min.y += (int)((double)titleh(w)*Dy(ir)/Dy(inside(w)) + 0.5);
		tr.max.y = cr.min.y;
		if(rectclip(&tr, clip) && Dx(tr) > 0 && Dy(tr) > 0){
			ct[0] = tr.min.x; ct[1] = tr.min.y; ct[2] = tr.max.x; ct[3] = tr.max.y;
			if(titlethere(w->title) && (t = conntex(top(w->title), &tw, &th)) != nil){
				src[0] = src[1] = 0;
				src[2] = tw; src[3] = th;
				dst[0] = ir.min.x; dst[1] = ir.min.y;
				dst[2] = (double)tw*Dx(ir)/Dx(inside(w));
				dst[3] = (double)th*Dy(ir)/Dy(inside(w));
				gpu_shaped(t, dst, src, &in, 0, ct);
			}else
				gpu_ring(&in, 1e6, col[0], col[0], 0, 0, ct);
		}
		if(!rectclip(&clip, cr) || Dx(clip) <= 0 || Dy(clip) <= 0)
			return;
		c[0] = clip.min.x; c[1] = clip.min.y; c[2] = clip.max.x; c[3] = clip.max.y;
	}
	lags = 0;
	kx = (double)Dx(cr)/Dx(content(w));
	ky = (double)Dy(cr)/Dy(content(w));
	if(w->ext){
		if(w->anim == Amove && w->ext->pw && !eqpt(subpt(cr.max, cr.min), Pt(w->ext->pw, w->ext->ph))){
			kx = (double)Dx(cr)/w->ext->pw;
			ky = (double)Dy(cr)/w->ext->ph;
		}else if(w->ext->pw && (w->ext->pw < Dx(content(w)) || w->ext->ph < Dy(content(w))))
			lags = 1;
		if((lags || w->ext->pw == 0) && !through)	/* if it isn't to go on, or has parts elsewhere */
			gpu_ring(&in, 1e6, argb(black), argb(black), 0, 0, c);
		fxext(cr.min.x, cr.min.y, kx, ky, w->ext, &in, opaque, c, lags && w->sized);
		return;
	}
	cn = top(w);
	if(cn == nil || (m = cn->c.screenimage) == nil){
		gpu_ring(&in, 1e6, argb(white), argb(white), 0, 0, c);
		return;
	}
	t = conntex(cn, &tw, &th);
	src[2] = tw;
	src[3] = th;
	lags = tw < Dx(m->r) || th < Dy(m->r);
	if(lags && !w->sized && !through)
		gpu_ring(&in, 1e6, argb(black), argb(black), 0, 0, c);
	lags = lags && w->sized;
	src[0] = src[1] = 0;
	dst[0] = cr.min.x; dst[1] = cr.min.y;
	dst[2] = src[2]*kx; dst[3] = src[3]*ky;
	if(t && lags)
		gpu_shapedall(t, dst, src, &in, opaque, c);
	else if(t)
		gpu_shaped(t, dst, src, &in, opaque, c);
}

static void
fxghosts(Rectangle clip)
{
	Ghost *g;
	Rectangle r, cr;
	double t, dst[4], src[4];
	int c[4];
	Shape s;

	c[0] = clip.min.x; c[1] = clip.min.y; c[2] = clip.max.x; c[3] = clip.max.y;
	for(g = ghosts; g; g = g->next){
		t = ease(g->t0);
		r = g->panel ? rectaddpt(g->r, Pt(g->slide.x*t, g->slide.y*t))
			: between(g->r, insetrect(g->r, min(Dx(g->r), Dy(g->r))/12), t);
		if(g->tex == nil || t >= 1 || !rectXrect(r, clip))
			continue;
		if(g->panel){
			s = shape(r, 0, 1-t);
			dst[0] = r.min.x; dst[1] = r.min.y; dst[2] = Dx(r); dst[3] = Dy(r);
			src[0] = src[1] = 0;
			src[2] = Dx(r); src[3] = Dy(r);
			gpu_shaped(g->tex, dst, src, &s, 0, c);
			continue;
		}
		s = shape(r, style.radius, 1-t);
		if(g->border > 0)
			gpu_ring(&s, g->border + 0.5, g->color[0], g->color[1], 0.6, 0.8, c);
		cr = insetrect(r, g->border);
		if(Dx(cr) <= 0 || Dy(cr) <= 0)
			continue;
		s = shape(cr, max(style.radius - g->border, 0), 1-t);
		dst[0] = cr.min.x; dst[1] = cr.min.y; dst[2] = Dx(cr); dst[3] = Dy(cr);
		src[0] = src[1] = 0;
		src[2] = Dx(g->r) - 2*g->border; src[3] = Dy(g->r) - 2*g->border;
		gpu_shaped(g->tex, dst, src, &s, g->opaque, c);
	}
}

/* The blur behind an overlay, where it isn't clear. */
static void
fxover(Ext *e, Rectangle clip)
{
	Rectangle r;
	Shape s;
	Tex *t;
	int c[4];

	r = overrect(e);
	if(!overblurs(e) || (t = exttex(e)) == nil || !rectclip(&clip, r) || !rectclip(&clip, back->r)
	|| Dx(clip) <= 0 || Dy(clip) <= 0)
		return;
	c[0] = clip.min.x; c[1] = clip.min.y; c[2] = clip.max.x; c[3] = clip.max.y;
	s = shape(r, 0, 1);
	gpu_blur(&s, style.blur, t, r.min.x, r.min.y, c, &e->blur);
}

static void
drawpanels(int layer, Rectangle clip, int fx)
{
	int i, tw, th, c[4];
	Win *w;
	Conn *cn;
	Tex *t;
	Rectangle r, v;
	Shape s;
	double a, dst[4], src[4];

	for(i = 0; i < npanel; i++){
		w = panels[i];
		if(w->p->layer != layer || w->hidden && !w->anim || !panelthere(w)
		|| (cn = top(w)) == nil || cn->c.screenimage == nil)
			continue;
		r = view(w, &a);
		v = r;
		if(!rectclip(&v, clip) || !rectclip(&v, back->r) || Dx(v) <= 0 || Dy(v) <= 0)
			continue;
		if(fx && (a < 1 || panelblurs(w)) && (t = conntex(cn, &tw, &th)) != nil){
			c[0] = v.min.x; c[1] = v.min.y; c[2] = v.max.x; c[3] = v.max.y;
			s = shape(r, 0, a);
			if(panelblurs(w))
				gpu_blur(&s, style.blur, t, r.min.x, r.min.y, c, &w->blur);
			if(a < 1){
				dst[0] = r.min.x; dst[1] = r.min.y;
				src[0] = src[1] = 0;
				dst[2] = src[2] = tw;
				dst[3] = src[3] = th;
				gpu_shaped(t, dst, src, &s, 0, c);
				continue;
			}
		}
		blitconn(r.min, v, cn, PIXMAN_OP_OVER);
	}
}

/* Nothing about the look needs more than render does by itself. */
static int
plain(void)
{
	return style.radius == 0 && style.shadow == 0 && style.blur == 0 && style.alpha == 0
		&& style.opacity[0] >= 1 && style.opacity[1] >= 1 && style.anim == 0
		&& style.active[0] == style.active[1] && style.inactive[0] == style.inactive[1];
}

/* e's picture's last corner, as an image of that colour: without effects it
 * goes on with that where it is too small. */
static Memimage*
lastcolor(Ext *e)
{
	static Memimage *m;
	Buf *b;

	b = e->npart > 0 ? e->part[0].b : &e->own;
	if(b->pix == nil || b->w <= 0 || b->h <= 0)
		return black;
	if(m == nil)
		m = col(DBlack);
	*wordaddr(m, ZP) = b->pix[(size_t)(b->h-1)*(b->stride/4) + b->w-1];
	return m;
}

static void
render(Rectangle r)
{
	int fx;
	int i;
	Win *w;
	Conn *c;
	Rectangle cr, tr;

	fx = !plain() && fxon();
	if(lk.on){
		lockdraw(r, fx);
		return;
	}
	fill(r, r, bgcol);
	for(i = 0; i < next; i++)
		if(exts[i]->w == nil && exts[i]->under == 1)
			blitext(overrect(exts[i]), r, exts[i], PIXMAN_OP_OVER);
	drawpanels(Lback, r, fx);
	drawpanels(Lbottom, r, fx);
	for(i = 0; i < nwin; i++){
		w = wins[i];
		if(fx){
			if(!w->hidden || w->anim)
				fxwin(w, r);
			continue;
		}
		if(w->hidden || !rectXrect(w->r, r))
			continue;
		outline(w->r, borderof(w), r, bordercolor(w));
		cr = content(w);
		if(titleh(w) > 0){
			tr = titlerect(w);
			fill(tr, r, bordercolor(w));
			if(titlethere(w->title) && rectclip(&tr, r) && rectclip(&tr, back->r))
				blitconn(titlerect(w).min, tr, top(w->title), PIXMAN_OP_OVER);
		}
		c = top(w);
		if(w->ext){
			if(w->ext->pw < Dx(cr) || w->ext->ph < Dy(cr)
			|| w->ext->npart > 0 && w->ext->part[0].b->tex == nil)
				fill(cr, r, w->sized ? lastcolor(w->ext) : black);
			blitext(cr, r, w->ext, PIXMAN_OP_SRC);
		}else if(c && c->c.screenimage){
			tr = cr;
			if(rectclip(&tr, r) && rectclip(&tr, back->r))
				blitconn(cr.min, tr, c, PIXMAN_OP_SRC);
		}else
			fill(cr, r, white);
	}
	if(fx)
		fxghosts(r);
	drawpanels(Ltop, r, fx);
	for(i = 0; i < next; i++)
		if(exts[i]->w == nil && !exts[i]->under && !barhidden(exts[i])){
			if(fx)
				fxover(exts[i], r);
			blitext(overrect(exts[i]), r, exts[i], PIXMAN_OP_OVER);
		}
	drawpanels(Lover, r, fx);
	for(i = 0; i < next; i++)
		if(exts[i]->w == nil && exts[i]->under == 2)
			blitext(exts[i]->r, r, exts[i], PIXMAN_OP_OVER);
	if(Dx(ui.out) > 0)
		outline(ui.out, Selborder, r, red);
	if(ui.state == Menumode){
		if(ongpu)
			gpumenu(r);
		else
			drawmenu(r);
	}
}

int
core_paint(Target *t, int ox, int oy, const Damage *dp, int fence)
{
	Damage d;
	Box *b;

	d = *dp;
	gpu_begin(t, ox, oy);
	ongpu = 1;
	if(!plain() && fxon())
		blurgrow(&d, 1);
	for(b = d.b; b < d.b + d.n; b++)
		render(Rect(b->x0, b->y0, b->x1, b->y1));
	ongpu = 0;
	return gpu_end(fence);
}

/* The topmost window that shows on o. */
static Win*
topon(Rectangle o)
{
	int i;

	for(i = nwin-1; i >= 0; i--)
		if(!wins[i]->hidden && rectXrect(wins[i]->r, o))
			return wins[i];
	return nil;
}

/* A bar gives way to a fullscreen window; menus and lock screens don't. */
static int
barhidden(Ext *e)
{
	Win *w;

	if(e->parent || e->kbd == 1)
		return 0;
	w = topon(e->r);
	return w && w->full && rectinrect(e->r, content(w));
}

/* t, a window's title bar or nil, is to be drawn when that window is. */
static int
titlethere(Win *t)
{
	return t && !t->hidden && !t->p->away && !t->p->fresh && t->nconn > 0 && top(t)->c.screenimage != nil;
}

/* It has something to show and a monitor to show it on; whether it is hidden
 * is another matter. As bars do, one of the top layer gives way to a
 * fullscreen window. */
static int
panelthere(Win *w)
{
	Win *t;

	if(w->p->away || w->p->fresh || w->nconn == 0 || w->p->layer == Llock && !lk.on)
		return 0;
	if(w->p->of)
		return (t = winid(w->p->of)) != nil && !t->hidden && !lk.on;
	if(w->p->layer != Ltop || w->p->kbd == Kbdall)
		return 1;
	t = topon(w->r);
	return !(t && t->full && rectinrect(w->r, content(t)));
}

Scanbuf*
core_scanout(int x, int y, int wd, int ht)
{
	Rectangle o, c;
	Win *w;
	Conn *cn;
	Part *p;
	Buf *b;
	int i;

	if(lk.on)
		return nil;
	o = Rect(x, y, x+wd, y+ht);
	w = topon(o);
	if(w == nil || w->anim || ghosts || ui.state == Menumode && rectXrect(ui.mr, o) || Dx(ui.out) > 0)
		return nil;
	c = content(w);
	if(!eqrect(c, o))
		return nil;
	for(i = 0; i < next; i++)
		if(exts[i]->w == nil && exts[i]->under != 1 && exts[i]->pw && (exts[i]->under || !barhidden(exts[i]))
		&& rectXrect(overrect(exts[i]), o))
			return nil;
	for(i = 0; i < npanel; i++)
		if(panels[i]->p->layer >= Ltop && (!panels[i]->hidden || panels[i]->anim)
		&& panelthere(panels[i]) && rectXrect(panels[i]->r, o))
			return nil;
	b = nil;
	if(w->ext){
		if(w->ext->npart != 1 || w->ext->pw != wd || w->ext->ph != ht)
			return nil;
		p = &w->ext->part[0];
		if(p->x == 0 && p->y == 0 && p->w == wd && p->h == ht
		&& p->sx == 0 && p->sy == 0 && p->sw == 256*wd && p->sh == 256*ht)
			b = p->b;
	}else if((cn = top(w)) != nil)
		b = cn->dcur;
	if(b == nil || b->scan.d.n == 0 || b->w != wd || b->h != ht)
		return nil;
	return &b->scan;
}

/* Draw d on the GPU and read it back into back. */
static void
paintback(Damage d)
{
	static int w, h;
	Box *b;

	if(shot && (w != Dx(back->r) || h != Dy(back->r))){
		target_free(shot);
		shot = nil;
	}
	if(shot == nil){
		w = Dx(back->r);
		h = Dy(back->r);
		shot = target_new(w, h);
		if(shot == nil){
			fprint(2, "p9wm: gpu: no %dx%d picture\n", w, h);
			if(backend->nogpu)
				backend->nogpu();
			core_nogpu();
			render(back->r);
			return;
		}
		d = everything();
	}
	core_paint(shot, 0, 0, &d, 0);
	for(b = d.b; b < d.b + d.n; b++)
		gpu_read(shot, (uint32_t*)wordaddr(back, back->r.min), back->width*4,
			b->x0, b->y0, b->x1, b->y1);
}

/* back is to hold the whole screen as it is now. */
static void
snap(void)
{
	if(gpu_up() && backend->nogpu)
		paintback(everything());
}

void
core_nogpu(void)
{
	int i, j;
	Buf *b;
	Win *w;

	if(!gpu_up())
		return;
	for(i = 0; (w = anywin(i)) != nil; i++)
		for(j = 0; j < w->nconn; j++){
			dmadrop(w->conn[j]);
			tex_free(w->conn[j]->tex);
			w->conn[j]->tex = nil;
		}
	for(i = 0; i < next; i++){
		tex_free(exts[i]->own.tex);
		exts[i]->own.tex = nil;
		gpu_blurfree(&exts[i]->blur);
	}
	for(i = 0; (w = anywin(i)) != nil; i++)
		gpu_blurfree(&w->blur);
	for(b = bufs; b; b = b->next){
		tex_free(b->tex);
		b->tex = nil;
		if(b->scan.bo && backend->scanfree)	/* while there is a device */
			backend->scanfree(&b->scan);
		b->scan.bad = 1;
	}
	tex_free(menutex);
	menutex = nil;
	target_free(shot);
	shot = nil;
	noghosts();
	for(i = 0; (w = anywin(i)) != nil; i++)
		w->anim = 0;
	gpu_off();
	ext_send("nodmabuf");
	fprint(2, "p9wm: drawing on the CPU\n");
	core_damageall();
}

/* c's picture alone, at t's corner. */
static void
paintconn(Target *t, Conn *c)
{
	Memimage *m;

	m = c->c.screenimage;
	gpu_begin(t, 0, 0);
	ongpu = 1;
	blitconn(ZP, Rect(0, 0, Dx(m->r), Dy(m->r)), c, PIXMAN_OP_SRC);
	ongpu = 0;
	gpu_end(0);
}

/* Tell the programs whose shared pixels this frame showed. */
static void
shmshown(void)
{
	int i;
	Conn *c;
	Win *w;

	for(i = 0; (w = anywin(i)) != nil; i++){
		c = top(w);
		if(c && c->shmwait && !w->hidden){
			c->shmwait = 0;
			c->pic.shown = c->pic.seq;	/* core_tell says it */
			wm_emit("shown %d %d %u", w->id, c->keys, c->shmseq);
		}
	}
}

void
core_frame(void)
{
	Damage d;
	Box *b;

	if(gpu_lost()){
		if(backend->nogpu)
			backend->nogpu();
		core_nogpu();
	}
	if(back == nil)
		return;
	animate();		/* even if it can't be shown: core_animwait waits for its end */
	if(!backend->ready())
		return;
	if(dirty.n == 0)
		return;
	d = dirty;
	dirty.n = 0;
	blurgrow(&d, 0);
	if(!gpu_up())
		for(b = d.b; b < d.b + d.n; b++)
			render(Rect(b->x0, b->y0, b->x1, b->y1));
	else if(!backend->nogpu)	/* else it calls core_paint */
		paintback(d);
	backend->present((uint32_t*)wordaddr(back, back->r.min), back->width*4,
		Dx(back->r), Dy(back->r), &d);
	shmshown();
}

void
core_damageall(void)
{
	if(back == nil)
		return;
	dirty = everything();
	changedall();
}

/* ---- outputs ---- */

static Output outs[Maxout];
static int nout;
static Rectangle outuse[Maxout];	/* what bars leave of each, */
static Rectangle extuse[Maxout];	/* and p9wl's bars alone */

/* Where the policy wants monitors, plugged in or not (wm.arrange). */
static struct {
	char name[32];
	int x, y;
} places[4*Maxout];
static int nplace;

/* How large things are to be on a monitor, plugged in or not: 120 is 1. All
 * numbers here and in /wm stay pixels. Programs are told, and draw larger:
 * p9wl's by its messages, Plan 9's by their display's dpi. */
enum { One = 120 };
static struct {
	char name[32];
	int k;
} scales[4*Maxout];
static int nscale;

static int
scaleof(Output *o)
{
	int i;

	for(i = 0; i < nscale; i++)
		if(strcmp(scales[i].name, o->name) == 0)
			return scales[i].k;
	return One;
}

/* The same, whole, for what can only be drawn so. */
static int
timesof(Output *o)
{
	return (scaleof(o) + One/2)/One;
}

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

/* scale NAME S: a monitor's. */
static char*
setscale(char *name, char *s)
{
	double v;
	int i, k;
	char *e;

	v = strtod(s, &e);
	if(e == s || *e != 0 || !(v >= 0.5 && v <= 4))
		return reply("!bad scale (want 0.5 to 4)");
	k = v*One + 0.5;
	for(i = 0; i < nscale; i++)
		if(strcmp(scales[i].name, name) == 0)
			break;
	if(i == nelem(scales))
		return reply("!too many monitors");
	if(i == nscale){
		strecpy(scales[i].name, scales[i].name + sizeof scales[i].name, name);
		scales[nscale++].k = One;
	}
	if(scales[i].k == k)
		return reply("");
	scales[i].k = k;
	for(i = 0; i < nout; i++)
		if(strcmp(outs[i].name, name) == 0){
			if(ui.state == Menumode)
				uicancel();
			outsdirty = 1;
			event("output change %s %dx%d %d %d", name, outs[i].w, outs[i].h, outs[i].x, outs[i].y);
			core_damageall();
		}
	return reply("");
}

static int
dpiof(Win *w)
{
	return 100*scaleof(outof(w))/One;
}

/* Tell a Plan 9 program how large to draw; if that is news, with a resize. */
static void
setdpi(Win *w)
{
	int i, dpi, new;

	dpi = dpiof(w);
	new = 0;
	for(i = 0; i < w->nconn; i++)
		if(w->conn[i]->c.displaydpi != dpi){
			w->conn[i]->c.displaydpi = dpi;
			new |= w->conn[i]->c.screenimage != nil;
		}
	if(new)
		newcontent(w);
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
core_place(Output *o, int n)
{
	int i, j, x, minx, miny;

	x = 0;
	for(i = 0; i < n; i++){	/* those without a place go right of the rest */
		for(j = 0; j < nplace; j++)
			if(strcmp(places[j].name, o[i].name) == 0)
				break;
		if(j < nplace){
			o[i].x = places[j].x;
			o[i].y = places[j].y;
			if(o[i].x + o[i].w > x)
				x = o[i].x + o[i].w;
		}else
			o[i].x = -1000000;
	}
	for(i = 0; i < n; i++)
		if(o[i].x == -1000000){
			o[i].x = x;
			o[i].y = 0;
			x += o[i].w;
		}
	minx = miny = 1<<30;
	for(i = 0; i < n; i++){
		if(o[i].x < minx) minx = o[i].x;
		if(o[i].y < miny) miny = o[i].y;
	}
	for(i = 0; i < n; i++){	/* the screen starts at 0,0 */
		o[i].x -= minx;
		o[i].y -= miny;
	}
}

/* p9wl: bars leave this of monitor n. */
void
core_extuse(int n, int x0, int y0, int x1, int y1)
{
	Rectangle r;

	r = Rect(x0, y0, x1, y1);
	if(n < 0 || n >= nout || Dx(r) < Minw || Dy(r) < Minh || !rectinrect(r, outrect(&outs[n]))
	|| eqrect(r, extuse[n]))
		return;
	extuse[n] = r;
	placepanels(1);
}

/* ---- panels ---- */

static Output*
panelout(Panel *p)
{
	Output *o;

	o = findout(outs, nout, p->out);
	return o || p->named || nout == 0 ? o : &outs[0];
}

static int
panelsize(int want, int room)
{
	return max(1, min(want > 0 ? want : room, Maxdim));
}

/* Where on a, between margins m0 and m1, n long: at the low end, at the high
 * end, or in the middle. */
static int
panelpos(int a0, int a1, int m0, int m1, int n, int lo, int hi)
{
	if(lo && !hi)
		return a0 + m0;
	if(hi && !lo)
		return a1 - m1 - n;
	return (a0 + m0 + a1 - m1 - n)/2;
}

static void
panelmove(Win *w, Rectangle r)
{
	int resized;

	if(eqrect(r, w->r))
		return;
	resized = Dx(r) != Dx(w->r) || Dy(r) != Dy(w->r);
	damagewin(w->r);
	w->r = r;
	damagewin(r);
	if(resized)
		newcontent(w);
}

/* w's title bar goes where w is. */
static void
placetitle(Win *w)
{
	int away;

	if(w->title == nil)
		return;
	away = titleh(w) == 0;
	if(!away)
		panelmove(w->title, titlerect(w));
	if(away != w->title->p->away){
		w->title->p->away = away;
		damagewin(w->r);
	}
}

/* Put the panels where they belong: each edge's, oldest first, inwards from
 * p9wl's bars; then those that reserve nothing, in what is left. If tell,
 * the policy hears which monitors have another room for windows now. */
static void
placepanels(int tell)
{
	Rectangle use[Maxout], a, r;
	Win *w;
	Panel *p;
	Output *o;
	int i, n, pass, k, wd, ht, res;

	for(n = 0; n < nout; n++)
		use[n] = extuse[n];
	for(pass = 0; pass < 2; pass++)
		for(i = 0; i < npanel; i++){
			w = panels[i];
			p = w->p;
			if(p->of)
				continue;
			res = p->reserve > 0 && p->layer != Llock && paneledge(p);
			if(res != (pass == 0))
				continue;
			o = panelout(p);
			if(p->away != (o == nil)){
				p->away = o == nil;
				damagewin(w->r);
			}
			if(o == nil)
				continue;
			n = o - outs;
			a = p->reserve < 0 ? outrect(o) : use[n];
			wd = panelsize(p->w, Dx(a) - p->margin[1] - p->margin[3]);
			ht = panelsize(p->h, Dy(a) - p->margin[0] - p->margin[2]);
			r.min.x = panelpos(a.min.x, a.max.x, p->margin[3], p->margin[1], wd, p->anchor&Aleft, p->anchor&Aright);
			r.min.y = panelpos(a.min.y, a.max.y, p->margin[0], p->margin[2], ht, p->anchor&Atop, p->anchor&Abottom);
			r.max = addpt(r.min, Pt(wd, ht));
			panelmove(w, r);
			if(!res || w->hidden || p->fresh || w->nconn == 0)
				continue;
			a = use[n];
			k = p->reserve;
			switch(paneledge(p)){
			case Atop:	a.min.y += k + p->margin[0]; break;
			case Abottom:	a.max.y -= k + p->margin[2]; break;
			case Aleft:	a.min.x += k + p->margin[3]; break;
			case Aright:	a.max.x -= k + p->margin[1]; break;
			}
			if(Dx(a) >= Minw && Dy(a) >= Minh)
				use[n] = a;
		}
	for(n = 0; n < nout; n++){
		if(eqrect(use[n], outuse[n]))
			continue;
		outuse[n] = use[n];
		if(tell)
			event("output change %s %dx%d %d %d", outs[n].name, outs[n].w, outs[n].h, outs[n].x, outs[n].y);
	}
	updatecursor();
}

static Win*
newpanel(void)
{
	Win *w;

	w = mallocz(sizeof *w, 1);
	w->p = mallocz(sizeof *w->p, 1);
	w->id = nextid++;
	w->label = strdup("");
	w->r = Rect(0, 0, 1, 1);
	w->p->layer = Ltop;
	w->p->w = w->p->h = 1;
	w->p->nin = -1;
	w->p->fresh = 1;
	strcpy(w->p->out, curout()->name);
	panels = realloc(panels, (npanel+1)*sizeof panels[0]);
	panels[npanel++] = w;
	wm_emit("panel new %d", w->id);
	return w;
}

/* One of the lock layer comes or goes: with the first or last of them all
 * the locked screen is another. */
static void
lockchanged(Win *w)
{
	if(lk.on && w->p && w->p->layer == Llock)
		core_damageall();
}

/* The first picture, or the first since it was made: now it is there. */
static void
paneldrew(Win *w)
{
	if(!w->p->fresh)
		return;
	w->p->fresh = 0;
	placepanels(1);
	if(!w->hidden)
		moved(w, Ashow);
	lockchanged(w);
	damagewin(w->r);
}

static char *layernames[] = { "background", "bottom", "top", "overlay", "lock", "title" };
static char *kbdnames[] = { "none", "click", "exclusive" };
static char *anchornames[] = { "top", "bottom", "left", "right" };

static int
lookname(char *s, char **l, int n)
{
	while(--n >= 0)
		if(strcmp(s, l[n]) == 0)
			break;
	return n;
}

/* One setting: 0, or -1 if it makes no sense. */
static int
panelset(Panel *p, int nf, char **f)
{
	int i, k, v[4*Maxin];
	char *e;

	if(strcmp(f[0], "layer") == 0 && nf == 2){
		if((k = lookname(f[1], layernames, Ltitle)) < 0)
			return -1;
		if(!p->of)
			p->layer = k;
		return 0;
	}
	if(strcmp(f[0], "keyboard") == 0 && nf == 2)
		return (p->kbd = lookname(f[1], kbdnames, nelem(kbdnames)));
	if(strcmp(f[0], "anchor") == 0){
		p->anchor = 0;
		for(i = 1; i < nf; i++){
			if((k = lookname(f[i], anchornames, nelem(anchornames))) < 0)
				return -1;
			p->anchor |= 1<<k;
		}
		return 0;
	}
	if(strcmp(f[0], "output") == 0 && nf == 2){
		if(strlen(f[1]) >= sizeof p->out)
			return -1;
		p->named = strcmp(f[1], "*") != 0;
		if(p->named)
			strcpy(p->out, f[1]);
		return 0;
	}
	if(strcmp(f[0], "input") == 0 && nf == 2 && (strcmp(f[1], "all") == 0 || strcmp(f[1], "none") == 0)){
		p->nin = f[1][0] == 'a' ? -1 : 0;
		return 0;
	}
	if(nf-1 > nelem(v))
		return -1;
	for(i = 1; i < nf; i++){
		v[i-1] = strtol(f[i], &e, 10);
		if(e == f[i] || *e || v[i-1] < -Maxdim || v[i-1] > Maxdim)
			return -1;
	}
	if(strcmp(f[0], "size") == 0 && nf == 3 && v[0] >= 0 && v[1] >= 0){
		p->w = v[0];
		p->h = v[1];
		return 0;
	}
	if(strcmp(f[0], "margin") == 0 && nf == 5){
		memmove(p->margin, v, sizeof p->margin);
		return 0;
	}
	if(strcmp(f[0], "window") == 0 && nf == 2){
		p->of = v[0];
		return p->of > 0 ? 0 : -1;
	}
	if(strcmp(f[0], "reserve") == 0 && nf == 2){
		p->reserve = v[0];
		return 0;
	}
	if(strcmp(f[0], "input") == 0 && nf > 1 && nf%4 == 1){
		p->nin = (nf-1)/4;
		for(i = 0; i < p->nin; i++)
			p->in[i] = Rect(v[4*i], v[4*i+1], v[4*i+2], v[4*i+3]);
		return 0;
	}
	return -1;
}

/* panel N SETTING ; SETTING ...: all or none of it. Without: what they are. */
static char*
panelreq(Win *w, int nf, char **f)
{
	Panel p;
	Fmt fmt;
	int i, n, th;
	Win *o;

	p = *w->p;
	if(nf == 0){
		fmtstrinit(&fmt);
		fmtprint(&fmt, "layer %s\nanchor", layernames[p.layer]);
		for(i = 0; i < nelem(anchornames); i++)
			if(p.anchor & 1<<i)
				fmtprint(&fmt, " %s", anchornames[i]);
		fmtprint(&fmt, "\nsize %d %d\nmargin %d %d %d %d\nreserve %d\nkeyboard %s\ninput",
			p.w, p.h, p.margin[0], p.margin[1], p.margin[2], p.margin[3], p.reserve, kbdnames[p.kbd]);
		if(p.nin <= 0)
			fmtprint(&fmt, p.nin < 0 ? " all" : " none");
		for(i = 0; i < p.nin; i++)
			fmtprint(&fmt, " %d %d %d %d", p.in[i].min.x, p.in[i].min.y, p.in[i].max.x, p.in[i].max.y);
		fmtprint(&fmt, "\noutput %s\n", p.out);
		if(p.of)
			fmtprint(&fmt, "window %d\n", p.of);
		return fmtstrflush(&fmt);
	}
	for(; nf > 0; nf -= n+1, f += n+1){
		for(n = 0; n < nf && strcmp(f[n], ";") != 0; n++)
			;
		if(n > 0 && panelset(&p, n, f) < 0)
			return reply("!bad panel setting: %s", f[0]);
	}
	o = nil;
	if(p.of){
		o = winid(p.of);
		if(o == nil || o->p)
			return reply("!no window %d", p.of);
		if(o->title && o->title != w)
			return reply("!window %d has a title bar", p.of);
		if(w->p->of && w->p->of != p.of)
			return reply("!it is another window's title bar");
		if(p.h <= 0 || p.h > Maxtitle)
			return reply("!a title bar is 1 to %d pixels high", Maxtitle);
		p.layer = Ltitle;
		p.kbd = Kbdnone;
	}
	if(clickedpan == w && p.kbd != Kbdclick)
		clickedpan = nil;
	lockchanged(w);
	th = o ? titleh(o) : 0;
	damagewin(w->r);
	*w->p = p;
	lockchanged(w);
	if(o){
		o->title = w;
		headchanged(o, th);
	}
	placepanels(1);
	damagewin(w->r);
	return reply("");
}

static Win*
panelin(int layer, Point p)
{
	int i, j;
	Win *w;

	for(i = npanel-1; i >= 0; i--){
		w = panels[i];
		if(w->p->layer != layer || w->hidden || !ptinrect(p, w->r) || !panelthere(w))
			continue;
		if(w->p->nin < 0)
			return w;
		for(j = 0; j < w->p->nin; j++)
			if(ptinrect(subpt(p, w->r.min), w->p->in[j]))
				return w;
	}
	return nil;
}

/* The panel that has the mouse at p, if nothing over it does. */
static Win*
panelat(Point p)
{
	Win *w;
	Ext *e;

	if(npanel == 0)
		return nil;
	if((w = panelin(Lover, p)) != nil)
		return w;
	e = overat(p);
	if(e && !e->under)
		return nil;
	if((w = panelin(Ltop, p)) != nil)
		return w;
	if((w = winat(p)) != nil)
		return w->title && panelin(Ltitle, p) == w->title ? w->title : nil;
	if((w = panelin(Lbottom, p)) != nil)
		return w;
	return e ? nil : panelin(Lback, p);
}

/* The panel that has the keyboard. */
static Win*
kbdpanel(void)
{
	int i;
	Win *w;

	for(i = npanel-1; i >= 0; i--){
		w = panels[i];
		if(!w->hidden && w->p->layer != Llock && panelthere(w) && (w->p->kbd == Kbdall || w == clickedpan))
			return w;
	}
	return nil;
}

/* The pointer is in w (nil: in none). The one it left hears where it went. */
static void
panelmouse(Win *w, Point p, int b, uint ms)
{
	if(hover && hover != w)
		tomouse(hover, p, 0, ms);
	hover = w;
	tomouse(w, p, b, ms);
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
	for(i = 0; i < nout; i++)
		extuse[i] = outrect(&outs[i]);	/* p9wl will tell again */
	placepanels(0);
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
	for(i = 0; i < nwin; i++)
		if(wins[i]->full)
			reshape(wins[i], insetrect(outrect(outof(wins[i])), -borderof(wins[i])));
	outsdirty = 1;
	core_damageall();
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

	Win *w;

	for(i = 0; (w = anywin(i)) != nil; i++)
		if(w->id == id)
			return w;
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
	Win *w;

	if(lk.on){
		hidecursor();
		return;
	}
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
	case Extdrag:
		showcursor(nil);
		return;
	}
	if((w = panelat(ui.xy)) != nil){
		showcursor((c = top(w)) != nil && c->hascursor ? &c->cursor : nil);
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

	clicked = 0;
	clickedpan = nil;
	if(w == cur)
		return;
	if(cur){
		damagewin(cur->r);
		if((c = top(cur)))
			gfx_abortcompose(&c->c);
	}
	cur = w;
	if(w)
		damagewin(w->r);
	event("focus %d", w ? w->id : 0);
	updatecursor();
}

/* The one with the focus goes: the next on top gets it. */
static void
focusnext(void)
{
	int i;

	cur = nil;
	for(i = nwin-1; i >= 0; i--)
		if(!wins[i]->hidden){
			focus(wins[i]);
			break;
		}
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
	damagewin(w->r);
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
	damagewin(w->r);
}

static Memimage*
clientimage(Win *w)
{
	Memimage *m;

	m = allocmemimage(Rect(0, 0, Dx(content(w)), Dy(content(w))), w->p ? ARGB32 : XRGB32);
	if(m)
		memfillcolor(m, w->p ? DTransparent : DWhite);
	return m;
}

/* devdraw keeps the pointer in here; a panel is to know that it went. */
static Rectangle
mouserect(Memimage *m, Win *w, Conn *c)
{
	return w->p || c->mods ? Rect(-2*Maxdim, -2*Maxdim, 2*Maxdim, 2*Maxdim) : m->r;
}

static Win*
newwin(Rectangle r)
{
	Win *w;

	w = mallocz(sizeof *w, 1);
	w->id = nextid++;
	w->r = r;
	w->label = strdup("");
	w->border = -1;
	wins = realloc(wins, (nwin+1)*sizeof wins[0]);
	wins[nwin++] = w;
	moved(w, Aopen);
	damagewin(r);
	focus(w);
	event("new %d", w->id);
	return w;
}

static int
goodrect(Rectangle r)
{
	return Dx(r) >= Minw && Dy(r) >= Minh && Dx(r) <= Maxdim && Dy(r) <= Maxdim && rectXrect(r, back->r);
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


enum { Dragtell = 100 };	/* ms: each step of a drag would wake all who read /wm/event */

/* The drag is over: say where the window is, if that wasn't said. */
static void
dragtold(void)
{
	Win *w;

	w = ui.dragged ? winid(ui.dragged) : nil;
	ui.dragged = 0;
	if(w)
		wm_emit("geom %d %d %d %d %d", w->id, w->r.min.x, w->r.min.y, w->r.max.x, w->r.max.y);
}

/* Move w to r, and give every client an image of the new content size. */
static void
reshape(Win *w, Rectangle r)
{
	int resized;
	char s[100];

	resized = Dx(r) != Dx(w->r) || Dy(r) != Dy(w->r);
	damagewin(w->r);
	moved(w, Amove);
	w->r = r;
	damagewin(r);
	snprint(s, sizeof s, "geom %d %d %d %d %d", w->id, r.min.x, r.min.y, r.max.x, r.max.y);
	if((ui.state == Moving || ui.state == Bordering) && ui.w == w && wm_msec() - ui.told < Dragtell)
		ui.dragged = w->id;
	else{
		wm_emit("%s", s);
		ui.told = wm_msec();
		if(ui.dragged == w->id)
			ui.dragged = 0;
	}
	policy_event(s);
	if(resized){
		w->sized = wm_msec() | 1;
		newcontent(w);
	}
	placetitle(w);
}

/* The title bar's height changed from th, or the border's width: the content
 * has what they leave. */
static void
headchanged(Win *w, int th)
{
	if(titleh(w) != th){
		w->sized = wm_msec() | 1;
		newcontent(w);
	}
	placetitle(w);
	damagewin(w->r);
}

static void
newcontent(Win *w)
{
	int i, x, y;
	Memimage *m, *old;
	Rectangle r;
	Conn *c;
	u32int *p, bg;

	for(i = 0; i < w->nconn; i++){
		c = w->conn[i];
		if((old = c->c.screenimage) == nil || (m = clientimage(w)) == nil)
			continue;
		r = m->r;
		if(c->shm && (!w->p || w->p->of)){	/* nor a white flash: what is new is as its last corner */
			bg = *wordaddr(old, subpt(old->r.max, Pt(1, 1)));
			for(y = 0; y < Dy(m->r); y++)
				for(p = wordaddr(m, Pt(0, y)), x = 0; x < Dx(m->r); x++)
					p[x] = bg;
		}
		if((w->p || c->shm) && rectclip(&r, old->r))	/* no gap until it draws */
			for(y = r.min.y; y < r.max.y; y++)
				memmove(byteaddr(m, Pt(r.min.x, y)), byteaddr(old, Pt(r.min.x, y)), 4*Dx(r));
		c->c.mouserect = mouserect(m, w, c);
		c->stale = m->r;
		gfx_replacescreenimage(&c->c, m);	/* queues a resize for the client */
	}
}

/* The monitor with the middle of r, else the pointer's. */
static Output*
outat(Rectangle r)
{
	int i;
	Point p;

	p = divpt(addpt(r.min, r.max), 2);
	for(i = 0; i < nout; i++)
		if(ptinrect(p, outrect(&outs[i])))
			return &outs[i];
	return curout();
}

static Output*
outof(Win *w)
{
	return outat(w->r);
}

/* Fullscreen: the borders are outside the monitor. The policy hears first. */
static void
setfull(Win *w, int on)
{
	int th;

	on = on != 0;
	if(on != w->full){
		th = titleh(w);
		event("full %d %d", w->id, on);
		w->full = on;
		if(on){
			w->before = w->r;
			reshape(w, insetrect(outrect(outof(w)), -borderof(w)));
			winraise(w);
		}else
			reshape(w, w->before);
		headchanged(w, th);
		damage(outrect(outof(w)));	/* bars, too */
	}
	if(w->ext)
		ext_send("full %d %d", w->ext->s, w->full);
}

static void
buffree(Buf *b)
{
	Buf **l;
	int i;

	for(l = &bufs; *l; l = &(*l)->next)
		if(*l == b){
			*l = b->next;
			break;
		}
	if(b->scan.bo && backend->scanfree)
		backend->scanfree(&b->scan);
	for(i = 0; i < b->scan.d.n; i++)
		close(b->scan.d.fd[i]);
	tex_free(b->tex);
	if(b->pix)
		ext_unmap((uint32_t*)b->pix, b->len);
	free(b);
}

/* b isn't used, or not held, any more: what follows from that. */
static void
bufcheck(Buf *b)
{
	int fd;

	if(b->holds > 0)
		return;
	for(; b->owed > 0; b->owed--){
		fd = gpu_fence();
		ext_sendfd(fd, "rel %d", b->id);
		if(fd >= 0)
			close(fd);
	}
	if(b->uses == 0 && b->gone)
		buffree(b);
}

static void
bufunuse(Buf *b)
{
	if(--b->uses == 0 && b->id)
		b->owed++;
	bufcheck(b);
}

void
core_hold(Scanbuf *s)
{
	((Buf*)s)->holds++;
}

void
core_drop(Scanbuf *s)
{
	((Buf*)s)->holds--;
	bufcheck((Buf*)s);
}

/* Have b be the dmabuf d; whether the GPU takes it. */
static int
bufimport(Buf *b, const Dmabuf *d)
{
	int i;

	if(!gpu_up() || (b->tex = tex_import(d)) == nil)
		return 0;
	b->solid = (d->format & 0xFF) == 'X' || (d->format & 0xFF) == 'R';	/* XR24, RG16 */
	if(backend->scanfree){
		b->scan.d = *d;
		for(i = 0; i < d->n; i++)
			if((b->scan.d.fd[i] = fcntl(d->fd[i], F_DUPFD_CLOEXEC, 0)) < 0){
				while(--i >= 0)
					close(b->scan.d.fd[i]);
				b->scan.d.n = 0;
				break;
			}
	}
	return 1;
}

/* Drop a tree's parts; p9wl hears of the buffers that no tree has now. */
static void
partsfree(Part *p, int n)
{
	int i;

	for(i = 0; i < n; i++)
		bufunuse(p[i].b);
	free(p);
}

/* e's own picture. */
static void
ownfree(Ext *e)
{
	if(e->own.pix)
		ext_unmap((uint32_t*)e->own.pix, e->own.len);
	tex_free(e->own.tex);
	memset(&e->own, 0, sizeof e->own);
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
	partsfree(e->part, e->npart);
	ownfree(e);
	free(e->take);
	gpu_blurfree(&e->blur);
	if(extmouse == e->s)
		extmouse = 0;
	if(hold.s == e->s)
		hold.s = 0;
	free(e);
}

/* ---- idle: how long nobody has touched anything (/wm/idle) ---- */

static uint lastinput;
static int unlit;		/* the monitors are off ("screen off") */
static int telltouch;		/* somebody waits for the next input ("touch") */
static int eatcode, eatbutton;	/* what turned them on is for no program: until it is up */
static int wheeling;		/* core_mouse is called for a wheel: the buttons are as they were */
static int withmod;		/* a binding with a modifier ran, and that is still down */

void
core_lit(void)
{
	lastinput = wm_msec();	/* else they go off again at once */
	if(!unlit)
		return;
	unlit = 0;
	event("screen on");
}

static char*
setdark(int on)
{
	if(on == unlit)
		return reply("");
	if(on){
		if(backend->power && backend->power(0) < 0)
			return reply("!the monitors can't be turned off");
		unlit = 1;
		event("screen off");
		return reply("");
	}
	if(backend->power)
		backend->power(1);
	core_lit();
	core_damageall();
	return reply("");
}

static void
active(void)
{
	lastinput = wm_msec();
	if(telltouch){
		telltouch = 0;
		event("touched");
	}
	if(unlit)
		setdark(0);
}

/* w is watched, a film say: nobody has to touch anything. */
static int
watched(Win *w)
{
	if(w->hidden)
		return 0;
	return w->ext ? w->ext->awake : top(w) && top(w)->awake;
}

/* Before w goes, is hidden, or stops being watched: the time starts there. */
static void
unwatch(Win *w)
{
	if(watched(w))
		lastinput = wm_msec();	/* not active(): nobody touched anything */
}

/* Milliseconds; if a window is watched, 0 and its number. */
static char*
idle(void)
{
	int i;
	Win *w;

	if(!lk.on)	/* nobody sees it then */
		for(i = 0; (w = anywin(i)) != nil; i++)
			if(watched(w)){
				lastinput = wm_msec();
				return reply("0 %d", w->id);
			}
	return reply("%ud 0", wm_msec() - lastinput);
}

void
core_extawake(int s, int on)
{
	Ext *e;

	if((e = extof(s)) == nil)
		return;
	if(e->w)
		unwatch(e->w);
	e->awake = on;
}

static void
delwin(Win *w)
{
	int i, th;
	Win *t;

	unwatch(w);
	ghost(w);
	damagewin(w->seen);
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
	for(i = 0; i < npanel; i++)
		if(panels[i] == w){
			memmove(panels+i, panels+i+1, (npanel-i-1)*sizeof panels[0]);
			npanel--;
			break;
		}
	if(hover == w)
		hover = nil;
	if(inwin == w)
		inwin = nil;
	if(clickedpan == w)
		clickedpan = nil;
	lockchanged(w);
	damagewin(w->r);
	if((t = w->title) != nil){	/* it goes with it */
		w->title = nil;
		delwin(t);
	}
	if(w->p && w->p->of && (t = winid(w->p->of)) != nil && t->title == w){
		th = titleh(t);
		t->title = nil;
		headchanged(t, th);
	}
	if(ui.w == w){
		ui.w = nil;
		if(ui.state != Idle && ui.state != Swallow){
			setout(ZR);
			ui.state = ui.b ? Swallow : Idle;
			uidone(nil);
		}
	}
	if(cur == w)
		focusnext();
	if(w->p){
		wm_emit("panel close %d", w->id);
		placepanels(1);
	}else
		event("close %d", w->id);
	if(desktop && !w->p)
		ext_send("untask %d", w->id);
	if(w->ext){
		w->ext->w = nil;
		extfree(w->ext);
	}
	gpu_blurfree(&w->blur);
	free(w->label);
	free(w->p);
	free(w);
	updatecursor();
}

static void
hide(Win *w)
{
	if(w->hidden)
		return;
	unwatch(w);
	moved(w, Ahide);
	w->hidden = 1;
	if(!w->anim)
		gpu_blurfree(&w->blur);
	damagewin(w->r);
	if(w->p){
		lockchanged(w);
		placepanels(1);
		return;
	}
	event("hide %d", w->id);
	if(cur == w)
		focusnext();
}

static void
show(Win *w)
{
	if(w->p){
		if(!w->hidden)
			return;
		w->hidden = 0;
		placepanels(1);
		moved(w, Ashow);
		lockchanged(w);
		damagewin(w->r);
		return;
	}
	if(w->hidden){
		event("unhide %d", w->id);
		moved(w, Ashow);
	}
	w->hidden = 0;
	winraise(w);
}

static void
unhide(Win *w)
{
	show(w);
	if(!w->p)
		focus(w);
}

static void
labelled(Win *w)
{
	if(!w->p)
		event("label %d %s", w->id, w->label);
}

/* A copy of a label: /wm lists windows by lines. */
static char*
oneline(const char *s)
{
	char *t, *p;

	t = strdup((char*)s);
	for(p = t; *p; p++)
		if(*p == '\n')
			*p = ' ';
	return t;
}

/* ---- devdraw hooks (draw.c) ---- */

Memimage*
core_attach(Conn *c, char *label, char *winsize)
{
	Win *w;
	Memimage *m;
	Rectangle r;
	int havemin, new;
	char *p;

	if(c->win || c->c.screenimage){
		werrstr("already attached");
		return nil;
	}
	w = nil;
	if(c->c.wsysid && c->c.wsysid[0] >= '0' && c->c.wsysid[0] <= '9')
		w = winid(atoi(c->c.wsysid));
	p = c->c.wsysid ? strstr(c->c.wsysid, " keys ") : nil;
	c->keys = p ? atoi(p+6) : 0;
	if(w && (w->nconn >= Maxconn || w->ext))
		w = nil;
	new = w == nil;
	if(new){
		r = ZR;
		havemin = 0;
		if(winsize && winsize[0] && parsewinsize(winsize, &r, &havemin) < 0
		|| Dx(r) < 0 || Dy(r) < 0 || Dx(r) > Maxdim-2*Bw || Dy(r) > Maxdim-2*Bw
		|| havemin && (Dx(r) == 0 || Dy(r) == 0)){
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
		if(new)
			delwin(w);
		werrstr("out of memory");
		return nil;
	}
	c->c.mouserect = mouserect(m, w, c);
	c->stale = m->r;
	c->win = w;
	if(nout > 0)
		c->c.displaydpi = dpiof(w);
	w->conn[w->nconn++] = c;
	if(label && label[0]){
		free(w->label);
		w->label = oneline(label);
		labelled(w);
	}
	damagewin(w->r);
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
	if(c->win && c->win->nconn == 1)
		ghost(c->win);
	sockclose(c);
	shmdrop(c);
	tex_free(c->tex);
	c->tex = nil;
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
		damagewin(w->r);
		updatecursor();
	}
}

void
core_flush(Conn *c, Rectangle r)
{
	Win *w;

	w = c->win;
	addrect(&c->stale, r);
	if(w && w->p && top(w) == c)
		paneldrew(w);
	if(c->dcur){		/* it draws in memory again */
		c->dcur = nil;
		dmaold(c, nil);
		if(w)
			damageover(w, content(w));
	}
	if(w == nil || c->hungup || w->hidden || top(w) != c)
		return;
	r = rectaddpt(r, content(w).min);
	if(rectclip(&r, content(w)))
		damageover(w, r);
}

void
core_setlabel(Conn *c, char *label)
{
	if(c->win == nil)
		return;
	free(c->win->label);
	c->win->label = oneline(label);
	labelled(c->win);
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
	if(c->win == nil || c->win->p)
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
	if(w == nil || w->p)
		return;
	r = Rect(w->r.min.x, w->r.min.y, w->r.min.x + Dx(r) + 2*borderof(w), w->r.min.y + Dy(r) + 2*borderof(w) + titleh(w));
	if(goodrect(r))
		reshape(w, r);
}

void
core_resizeimg(Conn *c)
{
	Memimage *m;

	if(c->win == nil || (m = clientimage(c->win)) == nil)
		return;
	c->c.mouserect = mouserect(m, c->win, c);
	c->stale = m->r;
	gfx_replacescreenimage(&c->c, m);
}

/* ---- pixels shared by a program (/wm/shm, files.go) ---- */

static void
dmafree(Conn *c, int i)
{
	Buf *b;

	b = c->dma[i];
	if(b == nil)
		return;
	if(c->dcur == b)
		c->dcur = nil;
	c->dma[i] = nil;
	b->gone = 1;
	bufcheck(b);
}

/* b, still shown, has no slot any more; nil: nor is it shown. */
static void
dmaold(Conn *c, Buf *b)
{
	Buf *o;

	o = c->dold;
	c->dold = b;
	if(o){
		o->gone = 1;
		bufcheck(o);
	}
}

/* Its GPU buffers go; the picture stays, in memory. */
static void
dmadrop(Conn *c)
{
	Memimage *m;
	Target *t;
	int i;

	m = c->c.screenimage;
	if(c->dcur && m && c->win && !gpu_lost() && (t = target_new(Dx(m->r), Dy(m->r))) != nil){
		paintconn(t, c);
		gpu_read(t, (uint32_t*)wordaddr(m, m->r.min), m->width*4, 0, 0, Dx(m->r), Dy(m->r));
		target_free(t);
		c->stale = m->r;
	}
	for(i = 0; i < nelem(c->dma); i++)
		dmafree(c, i);
	c->dcur = nil;
	dmaold(c, nil);
}

/* dmabuf SLOT w h format modifier n fd off stride ...: a buffer to show. */
static char*
dmabuf(Conn *c, int nf, char **f)
{
	Dmabuf d;
	int i;

	memset(&d, 0, sizeof d);
	d.w = atoi(f[2]);
	d.h = atoi(f[3]);
	d.format = strtoul(f[4], nil, 0);
	d.mod = strtoull(f[5], nil, 0);
	d.n = atoi(f[6]);
	if(d.n < 1 || d.n > 4 || nf != 7 + 3*d.n)
		return reply("!bad dmabuf message");
	for(i = 0; i < d.n; i++){
		d.fd[i] = atoi(f[7+3*i]);
		d.off[i] = strtoul(f[8+3*i], nil, 0);
		d.stride[i] = strtoul(f[9+3*i], nil, 0);
	}
	return setdmabuf(c, atoi(f[1]), &d);
}

static char*
setdmabuf(Conn *c, int slot, Dmabuf *d)
{
	Buf *b;

	if(slot < 0 || slot >= nelem(c->dma) || d->w <= 0 || d->h <= 0 || d->w > 16384 || d->h > 16384)
		return reply("!bad dmabuf message");
	b = mallocz(sizeof *b, 1);
	b->w = d->w;
	b->h = d->h;
	if(!bufimport(b, d)){
		buffree(b);
		return reply(gpu_up() ? "!the GPU can't read that buffer" : "!p9wm has no GPU");
	}
	if(c->dcur && c->dcur == c->dma[slot])	/* no gap until it shows a new one */
		dmaold(c, c->dcur);
	else
		dmafree(c, slot);
	c->dma[slot] = b;
	return reply("");
}

static void
shmdrop(Conn *c)
{
	dmadrop(c);
	if(c->shm)
		ext_unmap(c->shm, c->shmlen);
	c->shm = nil;
}

/*
 * A program's two sockets, SOCK_SEQPACKET ones: the short way, without Go, 9P and
 * the kernel's mount in between. files.go, at shm, has the messages.
 *
 * What we send is mostly state: the size, whose the keyboard is, the scale, where
 * the pointer is, which picture is on the screen. told is what the program knows of
 * it, and core_tell sends what differs. So a program that doesn't read for a while
 * costs nothing, and then hears how things are, not how they were. Only characters
 * can be lost, if very many wait, as from kbd. Nothing blocks.
 */
static int
tosock(Conn *c, int i, char *s, int n)
{
	if(!c->hassock || c->sockfull & 1<<i)
		return 0;
	while(send(c->sock[i], s, n, MSG_DONTWAIT|MSG_NOSIGNAL) < 0){
		if(errno == EINTR)
			continue;
		if(errno == EAGAIN || errno == ENOBUFS || errno == ENOMEM)
			c->sockfull |= 1<<i;	/* until it can be written */
		else
			sockclose(c);
		return 0;
	}
	return 1;
}

static int
tellf(Conn *c, int i, char *fmt, ...)
{
	char s[64];
	va_list a;
	int n;

	va_start(a, fmt);
	n = vsnprint(s, sizeof s, fmt, a);
	va_end(a);
	return tosock(c, i, s, n+1);
}

static int
tellkeys(Conn *c, int t)
{
	char s[nelem(c->pkeys)*UTFmax + 2];
	int i, j, n;
	Rune u;

	s[0] = t;
	n = 1;
	for(i = 0; i < c->npkeys; i++){
		for(j = 0; j < i && c->pkeys[j] != c->pkeys[i]; j++)
			;
		if(j < i)	/* both shifts, say */
			continue;
		u = c->pkeys[i];
		n += runetochar(s+n, &u);
	}
	s[n++] = 0;
	return tosock(c, Sevent, s, n);
}

/* Send what the program doesn't know yet. */
void
core_tell(Conn *c)
{
	Memimage *m;
	Win *w;
	int k, foc;
	uint n;

	w = c->win;
	if(!c->hassock || w == nil || (m = c->c.screenimage) == nil)
		return;
	/* the size first: a new program waits for it */
	if((c->told.w != Dx(m->r) || c->told.h != Dy(m->r))
	&& tellf(c, Sevent, "z%d %d", Dx(m->r), Dy(m->r))){
		c->told.w = Dx(m->r);
		c->told.h = Dy(m->r);
	}
	foc = 1 + (w == (w->p ? kbdpanel() : cur));
	if(c->told.focus != foc && tellf(c, Sevent, "f%d", foc-1))
		c->told.focus = foc;
	k = scaleof(outof(w));
	if(c->told.scale != k && tellf(c, Sevent, "d%.6g", (double)k/One))
		c->told.scale = k;
	if(c->keysold && tellkeys(c, 'K'))
		c->keysold = 0;
	if(c->moved && tellf(c, Sevent, "m%d %d %d %ud", c->at.x, c->at.y, c->atb, c->atms)){
		c->moved = 0;
		c->toldb = c->atb;
	}
	/* a failure before what came after it */
	if((n = c->pic.bad) != c->told.bad && tellf(c, Spicture, "e%ud", n))
		c->told.bad = n;
	if((n = c->pic.done) != c->told.done && tellf(c, Spicture, "r%ud", n))
		c->told.done = n;
	if((n = c->pic.shown) != c->told.shown && tellf(c, Spicture, "s%ud", n))
		c->told.shown = n;
}

/* The pointer: a move waits for core_tell, and only the last counts; a button doesn't. */
static void
sockmouse(Conn *c, int x, int y, int b, uint ms)
{
	Rectangle r;

	r = c->c.mouserect;
	if(x < r.min.x) x = r.min.x;
	if(x > r.max.x) x = r.max.x;
	if(y < r.min.y) y = r.min.y;
	if(y > r.max.y) y = r.max.y;
	if(b != c->toldb || c->moved && b != c->atb)
		core_tell(c);	/* where it was before */
	c->at = Pt(x, y);
	c->atb = b;
	c->atms = ms;
	c->moved = 1;
	if(b != c->toldb)
		core_tell(c);
}

/* kbd's message for r, which is what kputc has: a rune, or a key's state. */
static int
sockkey(Client *cl, int r)
{
	Conn *c;
	char s[UTFmax + 2];
	int i, n, t;
	Rune u;

	c = (Conn*)cl;
	core_tell(c);
	u = r & 0xFFFFFF;
	switch(t = r & ~0xFFFFFF){
	case 0:
		s[0] = 'c';
		n = 1 + runetochar(s+1, &u);
		s[n++] = 0;
		tosock(c, Sevent, s, n);
		return 1;
	case Keydown:
		if(c->npkeys < nelem(c->pkeys))
			c->pkeys[c->npkeys++] = u;
		break;
	case Keyup:
		for(i = 0; i < c->npkeys && c->pkeys[i] != u; i++)
			;
		if(i == c->npkeys)	/* it went down in another window */
			return 1;
		memmove(c->pkeys+i, c->pkeys+i+1, (--c->npkeys-i)*sizeof c->pkeys[0]);
		break;
	default:
		if(c->npkeys == 0)
			return 1;
		c->npkeys = 0;
	}
	if(!tellkeys(c, t == Keydown ? 'k' : 'K'))
		c->keysold = 1;
	return 1;
}

static void
sockclose(Conn *c)
{
	if(!c->hassock)
		return;
	c->hassock = 0;
	c->c.kbdto = nil;
	close(c->sock[Sevent]);
	close(c->sock[Spicture]);
	c->npkeys = 0;
	if(c->sockawake){
		if(c->win)
			unwatch(c->win);
		c->awake = c->sockawake = 0;
	}
	if(c->hascursor)
		core_setcursor(c, nil);
}

/* The descriptors are Go's: we take copies. */
static char*
sockopen(Conn *c, int ev, int pic)
{
	sockclose(c);
	gfx_putkey(&c->c, Keynone);	/* kbd says no more of those that are down */
	if((c->sock[Sevent] = fcntl(ev, F_DUPFD_CLOEXEC, 0)) < 0)
		return reply("!no socket");
	if((c->sock[Spicture] = fcntl(pic, F_DUPFD_CLOEXEC, 0)) < 0){
		close(c->sock[Sevent]);
		return reply("!no socket");
	}
	c->hassock = 1;
	c->sockfull = 0;
	c->npkeys = c->keysold = c->moved = c->toldb = c->atb = 0;
	memset(&c->pic, 0, sizeof c->pic);
	memset(&c->told, 0, sizeof c->told);
	c->c.kbdto = sockkey;
	core_tell(c);
	return reply("");
}

static char *shm(Win*, int, int, char**);
static char *setpixels(Conn*, int, int, int, int);

static int
hexcursor(Conn *c, char *s)
{
	uchar b[72];
	Cursor cur;

	if(strlen(s) != 2*sizeof b || dec16(b, sizeof b, s, 2*sizeof b) != sizeof b)
		return -1;
	cur.offset.x = (int)(b[0] | b[1]<<8 | b[2]<<16 | (uint)b[3]<<24);
	cur.offset.y = (int)(b[4] | b[5]<<8 | b[6]<<16 | (uint)b[7]<<24);
	memmove(cur.clr, b+8, 32);
	memmove(cur.set, b+40, 32);
	core_setcursor(c, &cur);
	return 0;
}

/* What it says beside its pictures. Nothing answers these. */
static void
eventcmd(Conn *c, char *s)
{
	char *f[4];
	int nf;

	if(strncmp(s, "label ", 6) == 0){
		core_setlabel(c, s+6);
		return;
	}
	nf = tokenize(s, f, nelem(f));
	if(nf == 1 && strcmp(f[0], "cursor") == 0)
		core_setcursor(c, nil);
	else if(nf == 2 && strcmp(f[0], "cursor") == 0)
		hexcursor(c, f[1]);
	else if(nf == 3 && strcmp(f[0], "warp") == 0){
		core_tell(c);
		if(top(c->win) == c)
			core_warp(c->win, Pt(atoi(f[1]), atoi(f[2])));
		core_tell(c);	/* a record of its own */
	}else if(nf == 2 && (strcmp(f[0], "alpha") == 0 || strcmp(f[0], "awake") == 0)){
		if(f[0][1] == 'w')
			c->sockawake = atoi(f[1]) != 0;
		free(shm(c->win, c->keys, nf, f));
	}
}

/* Pictures. Each message has a number, from 1 on: the answers name it. */
static void
picturecmd(Conn *c, char *s, int *fd, int nfd)
{
	Dmabuf d;
	char *r, *f[16];
	int i, nf, show;

	c->pic.n++;
	nf = tokenize(s, f, nelem(f));
	r = nil;
	show = nf > 1 && strcmp(f[0], "show") == 0;
	if(show && (nf == 2 || nf == 5) && nfd == 0)
		r = shm(c->win, c->keys, nf, f);
	else if(nf == 4 && nfd == 1 && strcmp(f[0], "buf") == 0)
		r = setpixels(c, fd[0], atoi(f[1]), atoi(f[2]), atoi(f[3]));
	else if(nf == 1 && strcmp(f[0], "drop") == 0){
		shmdrop(c);
		r = reply("");
	}else if(nf == 1 && strcmp(f[0], "sync") == 0){
		c->pic.shown = c->pic.n;	/* it wrote window, say: nothing to wait for */
		r = reply("");
	}else if(nf == 7+2*nfd && nfd > 0 && strcmp(f[0], "dmabuf") == 0 && atoi(f[6]) == nfd){
		memset(&d, 0, sizeof d);
		d.w = atoi(f[2]);
		d.h = atoi(f[3]);
		d.format = strtoul(f[4], nil, 0);
		d.mod = strtoull(f[5], nil, 0);
		d.n = nfd;
		for(i = 0; i < nfd; i++){
			d.fd[i] = fd[i];
			d.off[i] = strtoul(f[7+2*i], nil, 0);
			d.stride[i] = strtoul(f[8+2*i], nil, 0);
		}
		r = setdmabuf(c, atoi(f[1]), &d);
	}
	if(r == nil || r[0] == '!')
		c->pic.bad = c->pic.n;
	else{
		if(show)
			c->pic.seq = c->pic.n;
		if(!show || nf == 5)	/* it waits for these */
			c->pic.done = c->pic.n;
	}
	free(r);
}

/* The next message on socket i. 0: none, -1: it is closed. */
static int
sockread(Conn *c, int i)
{
	union { struct cmsghdr h; char b[CMSG_SPACE(4*sizeof(int))]; } ctl;
	struct cmsghdr *h;
	struct msghdr m;
	struct iovec v;
	char s[1024];
	int n, j, nfd, fd[4];

	v.iov_base = s;
	v.iov_len = sizeof s - 1;
	memset(&m, 0, sizeof m);
	m.msg_iov = &v;
	m.msg_iovlen = 1;
	m.msg_control = &ctl;
	m.msg_controllen = sizeof ctl;
	n = recvmsg(c->sock[i], &m, MSG_DONTWAIT|MSG_CMSG_CLOEXEC);
	if(n < 0 && (errno == EAGAIN || errno == EINTR))
		return 0;
	if(n <= 0)
		return -1;
	nfd = 0;
	for(h = CMSG_FIRSTHDR(&m); h != nil; h = CMSG_NXTHDR(&m, h))
		if(h->cmsg_level == SOL_SOCKET && h->cmsg_type == SCM_RIGHTS && nfd == 0){
			nfd = (h->cmsg_len - CMSG_LEN(0))/sizeof(int);
			memmove(fd, CMSG_DATA(h), nfd*sizeof(int));
		}
	s[n] = 0;
	if(i == Sevent)
		eventcmd(c, s);
	else
		picturecmd(c, s, fd, nfd);
	for(j = 0; j < nfd; j++)
		close(fd[j]);
	return 1;
}

void
core_sock(Conn *c)
{
	int i, n, r;

	c->sockfull = 0;	/* if it still is, we'll hear */
	for(i = 0; i < 2; i++){		/* events' first: alpha, before the picture it is for */
		r = 0;
		for(n = 0; n < 64 && c->hassock && c->win && (r = sockread(c, i)) > 0; n++)
			;
		if(r < 0)
			sockclose(c);
	}
	core_tell(c);
}

/* fd, a memfd of w by h pixels, is what show shows. */
static char*
setpixels(Conn *c, int fd, int w, int h, int stride)
{
	uint32_t *p;
	size_t len;

	p = ext_map(fd, w, h, stride, &len);
	if(p == nil)
		return reply("!bad buffer (want: a memfd sealed against shrinking, big enough)");
	shmdrop(c);
	c->shm = p;
	c->shmlen = len;
	c->shmw = w;
	c->shmh = h;
	c->shmstride = stride;
	return reply("");
}

/*
 * shm N SESSION ...: size | buf FD w h stride | show [x0 y0 x1 y1] | drop
 *	| dmabuf (above) | show SLOT | awake 0|1 | alpha 0|1 | mods 0|1 | sock FD FD
 * The pixels are copied during show, so the program may draw again as soon
 * as it is answered, and the window keeps its picture without it.
 */
static char*
shm(Win *w, int session, int nf, char **f)
{
	Conn *c;
	Memimage *m;
	Rectangle r;
	int i, y;

	c = nil;
	for(i = 0; i < w->nconn; i++)
		if(session != 0 && w->conn[i]->keys == session)
			c = w->conn[i];
	if(c == nil || (m = c->c.screenimage) == nil)
		return reply("!window deleted");
	if(nf == 1 && strcmp(f[0], "size") == 0)
		return reply("%d %d", Dx(m->r), Dy(m->r));
	if(nf == 1 && strcmp(f[0], "drop") == 0){
		core_sock(c);	/* its last words */
		sockclose(c);
		shmdrop(c);
		return reply("");
	}
	if(nf == 2 && strcmp(f[0], "awake") == 0){
		unwatch(w);
		c->awake = atoi(f[1]) != 0;
		return reply("");
	}
	if(nf == 2 && strcmp(f[0], "alpha") == 0){
		c->alpha = atoi(f[1]) != 0;
		if(c->alpha && c->shmseq == 0 && !w->p){	/* nothing shown yet: not white either */
			memfillcolor(m, DTransparent);
			c->stale = m->r;
		}
		damagewin(w->r);
		return reply("");
	}
	if(nf == 2 && strcmp(f[0], "mods") == 0){
		c->mods = atoi(f[1]) != 0;
		c->c.mouserect = mouserect(m, w, c);
		return reply("");
	}
	if(nf == 3 && strcmp(f[0], "sock") == 0)
		return sockopen(c, atoi(f[1]), atoi(f[2]));
	if(nf >= 7 && strcmp(f[0], "dmabuf") == 0)
		return dmabuf(c, nf, f);
	if(nf == 2 && strcmp(f[0], "show") == 0){
		i = atoi(f[1]);
		if(i < 0 || i >= nelem(c->dma) || c->dma[i] == nil)
			return reply("!no such buffer");
		c->dcur = c->dma[i];
		dmaold(c, nil);
		if(w->p && top(w) == c)
			paneldrew(w);
		if(!w->hidden && top(w) == c)
			damageover(w, content(w));
		c->shmwait = 1;
		return reply("%ud", ++c->shmseq);
	}
	if(nf == 5 && strcmp(f[0], "buf") == 0)
		return setpixels(c, atoi(f[1]), atoi(f[2]), atoi(f[3]), atoi(f[4]));
	if((nf == 1 || nf == 5) && strcmp(f[0], "show") == 0){
		if(c->shm == nil)
			return reply("!no buffer");
		r = Rect(0, 0, c->shmw, c->shmh);
		if(nf == 5 && !rectclip(&r, Rect(atoi(f[1]), atoi(f[2]), atoi(f[3]), atoi(f[4]))))
			r = ZR;
		if(rectclip(&r, m->r) && Dx(r) > 0 && Dy(r) > 0){
			for(y = r.min.y; y < r.max.y; y++)
				memmove(byteaddr(m, Pt(r.min.x, y)),
					(uchar*)c->shm + (ulong)y*c->shmstride + 4*r.min.x, 4*Dx(r));
			core_flush(c, r);
		}
		c->shmwait = 1;
		return reply("%ud", ++c->shmseq);
	}
	return reply("!bad shm message");
}

/* ---- p9wl's surfaces (ext.c) ---- */

static int
takesat(Ext *e, Point p)
{
	int i;

	if(e->ntake < 0)
		return 1;
	p = subpt(p, overrect(e).min);
	for(i = 0; i < e->ntake; i++)
		if(ptinrect(p, e->take[i]))
			return 1;
	return 0;
}

/* The topmost overlay at p that takes the mouse there; on a desktop also those below the windows, where
 * there is none. */
static Ext*
overat(Point p)
{
	int i, under, n;

	n = desktop && winat(p) == nil;
	for(under = 0; under <= n; under++)
		for(i = next-1; i >= 0; i--)
			if(exts[i]->w == nil && exts[i]->under == under && exts[i]->pw && !barhidden(exts[i])
			&& ptinrect(p, overrect(exts[i])) && takesat(exts[i], p))
				return exts[i];
	return nil;
}

/* The surface that has the keyboard: an overlay that wants it, else the
 * current window's; nil when a Plan 9 window (or nothing) has it. */
static Ext*
kbdext(void)
{
	int i;

	if(lk.on || kbdpanel())
		return nil;
	for(i = next-1; i >= 0; i--)
		if(exts[i]->w == nil && exts[i]->pw && (exts[i]->kbd == 1 || exts[i]->kbd && exts[i]->s == clicked))
			return exts[i];
	return cur && !cur->hidden ? cur->ext : nil;
}

/* The Plan 9 window that has it, if one does: a panel before the current. */
static Win*
kbdwin(void)
{
	Win *w;

	w = kbdpanel();
	return w ? w : cur;
}

static Conn*
kbdconn(void)
{
	Conn *c;
	Win *w;

	if(lk.on || kbdext() || (w = kbdwin()) == nil || (c = top(w)) == nil || c->c.screenimage == nil)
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
	ntapkeys = 0;
	keyconn = c;
}

/*
 * The keyboard tap, as 9front's rio has it: messages are kbd's, "c" and a
 * rune or "k"/"K" and the keys now down, and "z" and a window's id when
 * another has the keyboard. Go gets them as "tap" events with the runes as
 * numbers, and "tapkey" requests are the way back. Bindings come before it,
 * and Wayland windows' keys (which aren't runes) pass it by.
 */
static void
tapwindow(void)
{
	Win *w;

	w = kbdwin();
	if(w && w->id != tapwin){
		tapwin = w->id;
		wm_emit("tap z %d", tapwin);
	}
}

static void
tapstate(int t)
{
	Fmt fmt;
	char *s;
	int i;

	tapwindow();
	fmtstrinit(&fmt);
	for(i = 0; i < nheld; i++)
		fmtprint(&fmt, " %d", held[i].r);
	s = fmtstrflush(&fmt);
	wm_emit("tap %c%s", t, s);
	free(s);
}

/* A rune for the Plan 9 window that has the keyboard, if one does. */
static void
typerune(int r, int base, int mods)
{
	Conn *c;

	if(r >= P9_Kprev && r <= P9_Kmicmute || (c = kbdconn()) == nil)
		return;
	if(tapped){
		tapwindow();
		wm_emit("tap c %d", r);
	}else{
		if(c->mods && base >= 0)
			putkey(c, Keymods + ((mods&15)<<24) + (base & 0xFFFFFF));
		gfx_keystroke(&c->c, r);
	}
}

static void
settap(int on)
{
	keyfocus();
	tapped = on;
	tapwin = -1;
	ntapkeys = 0;
	putkey(keyconn, Keynone);
}

static int
hasint(int *l, int n, int v)
{
	while(n > 0)
		if(l[--n] == v)
			return 1;
	return 0;
}

/* "tapkey c|k|K RUNE...": what the tap's writer types. */
static char*
tapkey(int nf, char **f)
{
	Conn *c;
	int l[nelem(held)], n, i;

	keyfocus();
	if((c = kbdconn()) == nil || tapped && kbdwin()->id != tapwin)
		return reply("");	/* meant for the window before */
	n = 0;
	for(i = 1; i < nf && n < nelem(l); i++)
		l[n++] = atoi(f[i]);
	if(f[0][0] == 'c'){
		for(i = 0; i < n; i++)
			gfx_keystroke(&c->c, l[i]);
		return reply("");
	}
	for(i = 0; i < ntapkeys; i++)
		if(!hasint(l, n, tapkeys[i]))
			putkey(c, Keyup|tapkeys[i]);
	for(i = 0; i < n; i++)
		if(!hasint(tapkeys, ntapkeys, l[i]))
			putkey(c, Keydown|l[i]);
	memmove(tapkeys, l, n*sizeof l[0]);
	ntapkeys = n;
	return reply("");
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
		if(tapped && keyconn)
			tapstate('k');
		else
			putkey(keyconn, Keydown|r);
	}else if(i < nheld){
		r = held[i].r;
		held[i] = held[--nheld];
		if(tapped && keyconn)
			tapstate('K');
		else
			putkey(keyconn, Keyup|r);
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
	if(b & 7)	/* pasting needs the keyboard, and what is offered with it */
		extfocus();
	ext_send("mouse %d %d %d %d %u", e->s, p.x - r.min.x, p.y - r.min.y, b, ms);
}

void
core_extflush(void)
{
	int i, k;
	Point d;
	Ext *e;
	Output *o;
	Win *w;

	keyfocus();
	if(nout > 0 && ui.state != Moving)	/* not halfway */
		for(i = 0; (w = anywin(i)) != nil; i++)
			setdpi(w);
	if(!ext_up())
		return;
	if(outsdirty){
		outsdirty = 0;
		ext_send("outs %d", nout);
		for(i = 0; i < nout; i++)
			ext_send("out %s %d %d %d %d %d", outs[i].name, outs[i].x, outs[i].y, outs[i].w, outs[i].h, scaleof(&outs[i]));
	}
	for(i = 0; i < next; i++){
		e = exts[i];
		if(e->w == nil)
			continue;
		d = Pt(Dx(content(e->w)), Dy(content(e->w)));
		if(nout == 0 || e->sentk && ui.state == Moving && eqpt(d, e->sent))
			continue;	/* not halfway */
		o = outof(e->w);
		k = scaleof(o);
		if(!eqpt(d, e->sent) || k != e->sentk || o - outs != e->sento){
			e->sent = d;
			e->sentk = k;
			e->sento = o - outs;
			ext_send("size %d %d %d %d %d", e->s, d.x, d.y, k, e->sento);
		}
	}
	extfocus();
}

/* Which of the table's n entries the display takes: a memfd, or -1. */
static int
scanentries(int tab, int n, int *count)
{
	struct { uint32_t format, pad; uint64_t mod; } e;
	uint64_t mods[128];
	uint32_t format;
	uint16_t v[1024];
	int i, j, nm, nv;

	if(backend->scanmods == nil)
		return -1;
	format = 0;
	nm = nv = 0;
	for(i = 0; i < n && i < nelem(v); i++){
		if(pread(tab, &e, sizeof e, (vlong)i*sizeof e) != sizeof e)
			return -1;
		if(e.format != format){
			format = e.format;
			nm = backend->scanmods(format, mods, nelem(mods));
		}
		for(j = 0; j < nm; j++)
			if(mods[j] == e.mod){
				v[nv++] = i;
				break;
			}
	}
	*count = nv;
	return nv ? ext_memfd(v, nv*sizeof v[0]) : -1;
}

void
core_exthello(void)
{
	char *s;
	int fd, n, sfd, ns;
	unsigned maj, min;

	if(keymaptext)
		ext_sendtext("keymap", keymaptext);
	if((fd = gpu_formats(&n, &maj, &min)) >= 0){
		ext_sendfd(fd, "dmabuf %d %u %u", n, maj, min);
		if((sfd = scanentries(fd, n, &ns)) >= 0){
			ext_sendfd(sfd, "scan %d", ns);
			close(sfd);
		}
		close(fd);
	}
	outsdirty = 1;
	extkbd = -1;
	extmouse = 0;
	hold.s = wantmoved = 0;
	extcw = -1;
	event("bridge");	/* a policy that is a desktop's says so again */
	s = core_getsnarf();
	if(s && s[0] && strlen(s) < 65536)
		ext_send("snarf %s", s);
	free(s);
}

void
core_extgone(void)
{
	Ext *e;
	Buf *b, *nb;
	int i;

	fprint(2, "p9wm: p9wl is gone\n");
	for(i = 0; i < nout; i++)
		if(!eqrect(outuse[i], outrect(&outs[i])))
			core_extuse(i, outs[i].x, outs[i].y, outs[i].x+outs[i].w, outs[i].y+outs[i].h);
	while(next > 0){	/* and with them their parts */
		e = exts[next-1];
		if(e->w)
			delwin(e->w);
		else{
			damage(overrect(e));
			extfree(e);
		}
	}
	for(b = bufs; b; b = nb){	/* the backend may show some still */
		nb = b->next;
		b->gone = 1;
		b->owed = 0;
		bufcheck(b);
	}
	if(ui.state == Overgrab || ui.state == Extdrag)
		ui.state = Swallow;
}

static Ext*
addext(int s)
{
	Ext *e;

	e = mallocz(sizeof *e, 1);
	e->s = s;
	e->ntake = -1;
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
core_extover(int s, int x, int y, int w, int h, int kbd, int parent, int under)
{
	Ext *e;

	e = extof(s);
	if(s <= 0 || e && e->w || w <= 0 || h <= 0 || parent == s)
		return;
	if(e == nil)
		e = addext(s);
	else
		damage(overrect(e));
	e->off = Pt(x, y);
	e->r = Rect(x, y, x+w, y+h);
	if(under == 2)
		e->r = rectaddpt(e->r, ui.xy);
	e->kbd = kbd;
	e->parent = parent;
	e->under = under;
	damage(overrect(e));
	updatecursor();
}

void
core_exttakes(int s, int n, const int *r)
{
	Ext *e;
	Rectangle *t;
	int i;

	e = extof(s);
	if(e == nil || e->w)
		return;
	t = nil;
	if(n > 0 && (t = malloc(n*sizeof t[0])) == nil)
		return;
	for(i = 0; i < n; i++)
		t[i] = Rect(r[4*i], r[4*i+1], r[4*i+2], r[4*i+3]);
	free(e->take);
	e->take = t;
	e->ntake = n < 0 ? -1 : n;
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
	partsfree(e->part, e->npart);
	e->part = nil;
	e->npart = 0;
	ownfree(e);
	e->own.pix = (u32int*)pix;
	e->own.len = len;
	e->own.w = e->pw = w;
	e->own.h = e->ph = h;
	e->own.stride = stride;
	e->own.stale = Rect(0, 0, w, h);
	damageover(e->w ? (void*)e->w : e, e->w ? content(e->w) : overrect(e));
}

static Buf*
bufof(int id)
{
	Buf *b;

	for(b = bufs; b; b = b->next)
		if(b->id == id && !b->gone)
			return b;
	return nil;
}

static Buf*
addbuf(int id, int w, int h)
{
	Buf *b;

	core_extfree(id);
	b = mallocz(sizeof *b, 1);
	b->id = id;
	b->w = w;
	b->h = h;
	b->next = bufs;
	bufs = b;
	return b;
}

void
core_extshm(int id, uint32_t *pix, size_t len, int w, int h, int stride)
{
	Buf *b;

	b = addbuf(id, w, h);
	b->pix = (u32int*)pix;
	b->len = len;
	b->stride = stride;
	b->stale = Rect(0, 0, w, h);
}

void
core_extshmdamage(int id, int x0, int y0, int x1, int y1)
{
	Buf *b;

	b = bufof(id);
	if(b && b->pix)
		addrect(&b->stale, Rect(x0, y0, x1, y1));
}

void
core_extdmabuf(int id, const Dmabuf *d)
{
	Buf *b;

	b = addbuf(id, d->w, d->h);
	bufimport(b, d);
}

void
core_extfree(int id)
{
	Buf *b;

	b = bufof(id);
	if(b == nil)
		return;
	b->gone = 1;
	bufcheck(b);
}

void
core_extfull(int s, int on)
{
	Ext *e;

	e = extof(s);
	if(e && e->w)
		setfull(e->w, on);
}

/* s shows these buffers. p9wl says itself what changed on the screen. */
void
core_exttree(int s, int w, int h, int n, const int *v)
{
	Ext *e;
	Part *p, *op;
	Buf *b;
	int i, np, on;

	p = mallocz((n+1)*sizeof *p, 1);
	np = 0;
	for(i = 0; i < n; i++, v += Partn){
		b = bufof(v[0]);
		if(b == nil)
			continue;
		b->uses++;
		if(v[3] <= 0 || v[4] <= 0 || v[5] < 0 || v[6] < 0 || v[7] <= 0 || v[8] <= 0){
			bufunuse(b);
			continue;
		}
		p[np++] = (Part){ b, v[1], v[2], v[3], v[4], v[5], v[6], v[7], v[8] };
	}
	e = extof(s);
	if(e == nil || np == 0){
		partsfree(p, np);	/* p9wl hears that they are free */
		return;
	}
	op = e->part;
	on = e->npart;
	e->part = p;
	e->npart = np;
	partsfree(op, on);
	ownfree(e);
	if(w != e->pw || h != e->ph)
		damage(e->w ? content(e->w) : overrect(e));
	e->pw = w;
	e->ph = h;
}

void
core_extdamage(int s, int x0, int y0, int x1, int y1)
{
	Ext *e;
	Rectangle r, c;

	e = extof(s);
	if(e == nil)
		return;
	addrect(&e->own.stale, Rect(x0, y0, x1, y1));
	if(e->w && e->w->hidden)
		return;
	c = e->w ? content(e->w) : overrect(e);
	r = rectaddpt(Rect(x0, y0, x1, y1), c.min);
	if(e->w && e->w->sized && smaller(e->w))
		r = c;		/* an edge may go on */
	if(rectclip(&r, c) && Dx(r) > 0 && Dy(r) > 0)
		damageover(e->w ? (void*)e->w : e, r);
}

void
core_exttitle(int s, const char *title)
{
	Ext *e;

	e = extof(s);
	if(e == nil || e->w == nil)
		return;
	free(e->w->label);
	e->w->label = oneline(title);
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

static int secret;		/* what comes next is a password, say */

void
core_extsecret(void)
{
	secret = 1;
}

void
core_snarfed(void)
{
	event(secret ? "snarf secret" : "snarf");
	secret = 0;
}

void
core_extsnarf(const char *text)
{
	core_putsnarf((char*)text);
}

/* A program or a taskbar wants something of a window: the policy decides. */
void
core_extask(int s, int id, const char *what)
{
	Ext *e;

	e = s ? extof(s) : nil;
	event("ask %d %s", e && e->w ? e->w->id : id, what);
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
	if(c->mods)
		b |= (keymods&15)<<8;
	cr = content(w);
	if(c->hassock)
		sockmouse(c, p.x - cr.min.x, p.y - cr.min.y, b, ms);
	else
		gfx_mousetrack(&c->c, p.x - cr.min.x, p.y - cr.min.y, b, ms);
}

/*
 * A program moves the pointer to p in its window, as acme does and games
 * that turn with the mouse. Only in the current window, and not while the
 * pointer does something else.
 */
char*
core_warp(Win *w, Point p)
{
	if(lk.on)
		return "the screen is locked";
	if(backend->warp == NULL)
		return "can't move the pointer here";
	if(w == nil)
		return "no window";
	p = addpt(p, content(w).min);
	if(w != cur || w->hidden || !ptinrect(p, content(w)) || !ptinrect(p, back->r)
	|| ui.state != Idle && ui.state != Grab)
		return "not the current window, or outside it";
	backend->warp(p.x, p.y);
	core_mouse(p.x, p.y, ui.b, keymods, wm_msec());
	return nil;
}

/* What holds the pointer now: 1 locked, 2 kept in *r. Only the current
 * window may, while the pointer is in it: another one current frees it. */
static int
holds(Rectangle *r)
{
	if(hold.s == 0 || lk.on || cur == nil || cur->hidden || cur->ext == nil || cur->ext->s != hold.s
	|| ui.state != Idle && ui.state != Grab || !ptinrect(ui.xy, content(cur)))
		return 0;
	*r = rectaddpt(hold.r, content(cur).min);
	if(!rectclip(r, content(cur)))
		return 0;
	return hold.mode;
}

int
core_moved(double *x, double *y, double nx, double ny, double dx, double dy, double ux, double uy, uint ms)
{
	Rectangle r;
	int h;

	h = back ? holds(&r) : 0;
	if((h == 1 || wantmoved && extmouse && !lk.on) && (dx != 0 || dy != 0 || ux != 0 || uy != 0))
		ext_send("moved %d %d %d %d %u", (int)rint(256*dx), (int)rint(256*dy), (int)rint(256*ux), (int)rint(256*uy), ms);
	if(h == 1){
		active();
		return 1;
	}
	if(h == 2){
		nx = nx < r.min.x ? r.min.x : nx > r.max.x-1 ? r.max.x-1 : nx;
		ny = ny < r.min.y ? r.min.y : ny > r.max.y-1 ? r.max.y-1 : ny;
	}
	*x = nx;
	*y = ny;
	return 0;
}

void
core_mouseabs(int x, int y, int b, int mods, uint ms)
{
	double px, py, dx, dy;
	int locked;

	if(absxy.x < 0)
		absxy = ui.xy;
	dx = x - absxy.x;
	dy = y - absxy.y;
	absxy = Pt(x, y);
	px = ui.xy.x;
	py = ui.xy.y;
	locked = core_moved(&px, &py, x, y, dx, dy, dx, dy, ms);
	if(!locked || b != ui.b)
		core_mouse(px, py, b, mods, ms);
}

void
core_extlock(int s, int mode, int x0, int y0, int x1, int y1)
{
	hold.s = s;
	hold.mode = mode;
	hold.r = Rect(x0, y0, x1, y1);
}

void
core_extwarp(int s, int x, int y)
{
	Ext *e;

	e = extof(s);
	if(e && e->w)
		core_warp(e->w, Pt(x, y));
}

void
core_extrelative(int on)
{
	wantmoved = on;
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

/* A live drag: the window follows at once. */
static void
dragto(Rectangle r)
{
	int t;

	t = style.anim;
	style.anim = 0;
	reshape(ui.w, r);
	style.anim = t;
}

/* w, which was dragged, is where it stays: the last geom is out. */
static void
dragend(Win *w, int state)
{
	if(w)
		event("dragend %d %s %d %d", w->id, state == Moving ? "move" : "size", ui.xy.x, ui.xy.y);
}

/* The press that w had is for something else now: it hears that the button
 * went up, but not in it, so that it isn't a click. */
static void
letgo(Win *w)
{
	Conn *c;

	if(w && w->ext == nil && (c = top(w)) != nil && (w->p || c->mods))
		tomouse(w, subpt(content(w).min, Pt(Maxdim, Maxdim)), 0, wm_msec());
}

/* ---- gestures, started by the policy ---- */

/* Cancel a pending gesture before starting another. */
static void
uicancel(void)
{
	Win *w;
	int state;

	state = ui.state;
	w = state == Moving || state == Bordering ? ui.w : nil;
	setout(ZR);
	if(ui.state == Menumode)
		damage(ui.mr);
	if(ui.state == Extdrag)
		ext_send("drop 0");
	if(ui.state != Idle && ui.state != Grab && ui.state != Panelgrab)
		ui.state = (ui.b & 7) ? Swallow : Idle;
	dragtold();
	dragend(w, state);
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

	if(lk.on || (ui.b & 7) == 0 || n <= 0 || back == nil)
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
	if(back == nil || lk.on)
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
	if(back == nil || lk.on)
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
	if(lk.on || w == nil || w->p || w->hidden || (ui.b & 7) == 0)
		return 0;
	uicancel();
	if(ui.state == Grab || ui.state == Panelgrab)
		letgo(ui.w);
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
	ui.r0 = w->r;
	if(!style.live)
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

/* Something is dragged, and the pointer moved, or the buttons are up. */
static void
dragging(Point p, int b, uint ms)
{
	Ext *e;
	Win *w;
	int i;

	for(i = 0; i < next; i++){
		e = exts[i];
		if(e->w == nil && e->under == 2){
			damage(e->r);
			e->r = rectaddpt(Rect(0, 0, Dx(e->r), Dy(e->r)), addpt(p, e->off));
			damage(e->r);
		}
	}
	e = nil;
	if(panelat(p) == nil && (e = overat(p)) == nil && (w = winat(p)) != nil && ptinrect(p, content(w)))
		e = w->ext;
	extmouseto(e, p, b, ms);
	if((b & 7) == 0){
		ui.state = Idle;
		ext_send("drop 1");
	}
	updatecursor();
}

void
core_extdrag(void)
{
	if((ui.b & 7) == 0 || !(ui.state == Overgrab || ui.state == Grab && ui.w && ui.w->ext)){
		ext_send("drop 0");	/* too late */
		return;
	}
	ui.state = Extdrag;
	ui.w = nil;
	dragging(ui.xy, ui.b, wm_msec());
}

/* The window that moves of the pointer at p, and the wheel, are for: one that asked for
 * them, wherever the focus is, or the current one. */
static Win*
motionwin(Point p)
{
	Win *w;
	Conn *c;

	w = winat(p);
	if(w && w != cur && w->ext == nil && (c = top(w)) != nil && c->mods && ptinrect(p, content(w)))
		return w;
	return cur && ptinrect(p, content(cur)) ? cur : nil;
}

/* The policy hears that the pointer went into another window, if it moved. */
static void
entered(Point p)
{
	Win *w;
	int id;

	w = panelat(p);
	if(w && w->p->of)
		w = winid(w->p->of);
	else if(w || overat(p))
		return;		/* a bar, a menu */
	else
		w = winat(p);
	id = w ? w->id : 0;
	if(id == pointed)
		return;
	pointed = id;
	event("enter %d", id);
}

void
core_mouse(int x, int y, int b, int mods, uint ms)
{
	Point p;
	int down, ob, id, hit, went;
	Win *w, *m;
	Ext *over;
	Conn *c;
	Rectangle r;
	char *where, buf[64];

	if(back == nil)
		return;
	if(unlit && (b & 7))
		eatbutton = 1;
	active();
	if(eatbutton){
		if((b & 7) == 0 && !wheeling)
			eatbutton = 0;
		b &= ~7;
	}
	p = Pt(x, y);
	ob = ui.b;
	went = !eqpt(p, ui.xy);
	ui.xy = p;
	ui.b = b;
	keymods = mods;
	if(lk.on)
		return;
	if(ui.state == Extdrag){
		dragging(p, b, ms);
		return;
	}
	down = b & ~ob & 7;	/* newly pressed real buttons */

	if(went && ui.state == Idle && (b & 7) == 0)
		entered(p);
	w = ui.state == Idle ? panelat(p) : ui.state == Panelgrab ? ui.w : nil;
	m = ui.state == Idle && w == nil ? motionwin(p) : nil;
	if(inwin && ui.state == Idle && inwin != m){
		if((c = top(inwin)) != nil){	/* it left: say so with where it is, not the nearest edge */
			r = c->c.mouserect;
			c->c.mouserect = Rect(-2*Maxdim, -2*Maxdim, 2*Maxdim, 2*Maxdim);
			tomouse(inwin, p, 0, ms);
			c->c.mouserect = r;
		}
		inwin = nil;
	}
	if(w){
		if(extmouse)
			extmouseto(nil, p, b, ms);
		if(down && ui.state == Idle && (id = w->p->of) != 0){
			/* its window's: bindings and the focus as anywhere in that */
			if(policy_button(id, "title", down, mods, p.x, p.y)){
				if(ui.state == Idle)
					ui.state = Swallow;
				updatecursor();
				return;
			}
			if((m = winid(id)) == nil || (w = m->title) == nil || ui.state != Idle)
				return;
			if(m != cur){
				winraise(m);
				focus(m);
			}
		}
		if(down && ui.state == Idle){
			ui.state = Panelgrab;
			ui.w = w;
			clicked = 0;
			clickedpan = w->p->kbd == Kbdclick ? w : nil;
			if(next > 0)
				ext_send("outside");
		}
		panelmouse(w, p, b, ms);
		if((b & 7) == 0){
			ui.state = Idle;
			ui.w = nil;
		}
		updatecursor();
		return;
	}
	if(hover)
		panelmouse(nil, p, b, ms);
	if(down && ui.state == Idle && (w = kbdpanel()) != nil){	/* it may want to go now */
		tomouse(w, p, b, ms);
		tomouse(w, p, 0, ms);
		clickedpan = nil;
	}

	over = ui.state == Idle ? overat(p) : nil;
	if(over || ui.state == Overgrab){
		if(over == nil)
			over = extof(extmouse);
		if(down){
			ui.state = Overgrab;
			if(over->kbd > 1)
				clicked = over->s;
		}
		if((b & 7) == 0)
			ui.state = Idle;
		extmouseto(over, p, b, ms);
		updatecursor();
		return;
	}
	if(down)
		clicked = 0;
	if(down && next > 0)
		ext_send("outside");
	if(extmouse && !(ui.state == Grab || ui.state == Idle && cur && cur->ext &&
	   cur->ext->s == extmouse && ptinrect(p, content(cur))))
		extmouseto(nil, p, b, ms);

	switch(ui.state){
	case Idle:
		if(!down){	/* motion, release, wheel */
			if(m){
				tomouse(m, p, b, ms);
				if(top(m) && top(m)->shm)
					inwin = m;
			}
			break;
		}
		w = winat(p);
		where = w == nil ? "background" : ptinrect(p, content(w)) ? "window"
			: ptinrect(p, titlerect(w)) ? "title" : "border";
		id = w ? w->id : 0;
		if(!(mods && w && w == cur && w->allkeys > 0 && strcmp(where, "window") == 0)
		&& policy_button(id, where, down, mods, p.x, p.y)){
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
		r = rectaddpt(ui.r0, subpt(p, ui.p0));
		if(b & ui.held){
			if(style.live && rectXrect(r, back->r))
				dragto(r);
			else if(!style.live)
				setout(r);
			break;
		}
		setout(ZR);
		ui.state = (b & 7) ? Swallow : Idle;
		if(rectXrect(r, back->r))
			dragto(r);
		dragtold();
		dragend(ui.w, Moving);
		ui.w = nil;
		break;

	case Bordering:
		r = edgerect(ui.r0, ui.edge, subpt(p, ui.p0));
		if(b & ui.held){
			if(!style.live)
				setout(r);
			else if(goodrect(r) && ms - ui.moved >= 16){	/* its program draws anew */
				ui.moved = ms;
				dragto(r);
			}
			break;
		}
		setout(ZR);
		ui.state = (b & 7) ? Swallow : Idle;
		if(goodrect(r))
			dragto(r);
		dragtold();
		dragend(ui.w, Bordering);
		ui.w = nil;
		break;
	}
	updatecursor();
}

/* The surface of p9wl's that has the wheel, as core_mouse decides it. */
static Ext*
scrollext(void)
{
	Ext *e;

	switch(ui.state){
	case Overgrab:
		return extof(extmouse);
	case Grab:
		return ui.w ? ui.w->ext : nil;
	case Idle:
		if(panelat(ui.xy))
			return nil;
		if((e = overat(ui.xy)) != nil)
			return e;
		if(cur && cur->ext && ptinrect(ui.xy, content(cur)))
			return cur->ext;
	}
	return nil;
}

/* Wayland programs get it as fine as it comes, and sideways too; Plan 9 ones
 * have only a wheel up and down, buttons 4 and 5. */
void
core_scroll(double dx, double dy, int source, int mods, uint ms)
{
	Ext *e;
	double k;
	int b, was;

	was = unlit;
	active();
	keymods = mods;
	if(back == nil || lk.on || was)
		return;
	k = inputs[source == Swheel ? Imouse : Itouchpad].scroll;
	dx *= k;
	dy *= k;
	if((e = scrollext()) != nil){
		notches = 0;
		if(extmouse != e->s)
			extmouseto(e, ui.xy, ui.b, ms);
		ext_send("scroll %d %d %d %d %u", e->s, (int)rint(256*dx), (int)rint(256*dy), source, ms);
		return;
	}
	if(dx == 0 && dy == 0){
		notches = 0;
		return;
	}
	notches += dy/15;
	b = ui.b & 7;
	wheeling = 1;
	for(; notches <= -1 || notches >= 1; notches += notches < 0 ? 1 : -1){
		core_mouse(ui.xy.x, ui.xy.y, b | (notches < 0 ? 8 : 16), mods, ms);
		core_mouse(ui.xy.x, ui.xy.y, b, mods, ms);
	}
	wheeling = 0;
}

void
core_swipebegin(void)
{
	memset(&swipe, 0, sizeof swipe);
}

/* A swipe does its thing once, as soon as it is long enough. */
void
core_swipe(int fingers, double dx, double dy, int mods)
{
	char *way;

	if(unlit)
		swipe.done = 1;
	active();
	if(lk.on || swipe.done || ui.state != Idle)
		return;
	swipe.x += dx;
	swipe.y += dy;
	if(fabs(swipe.x) >= fabs(swipe.y)){
		if(fabs(swipe.x) < inputs[Itouchpad].swipe)
			return;
		way = swipe.x < 0 ? "left" : "right";
	}else{
		if(fabs(swipe.y) < inputs[Itouchpad].swipe)
			return;
		way = swipe.y < 0 ? "up" : "down";
	}
	swipe.done = 1;
	policy_swipe(fingers, way, mods);
}

/* A window with a whole desktop in it (p9desk) wants the keys that would be
 * bindings here. super-escape takes them back, and gives them again: no
 * program can keep it from the user. */
static int
escapekey(int base, int mods)
{
	Win *w;

	return base == Kesc && mods == Msuper && kbdconn() && (w = kbdwin())->allkeys;
}

/* 1: the key is ours, not the window's. */
static int
bindkey(int r, int base, int mods)
{
	Win *w;

	if(escapekey(base, mods)){
		w = kbdwin();
		w->allkeys = -w->allkeys;
		return 1;
	}
	if(kbdconn() && kbdwin()->allkeys > 0)
		return 0;
	return policy_key(r, base, mods);
}

void
core_key(int r, int base, int mods)
{
	int was;

	was = unlit;
	active();
	if(was || eatcode)	/* or its repeats */
		return;
	if(lk.on)
		lockkey(r, mods);
	else if(!escapekey(base, mods) && !bindkey(r, base, mods))
		typerune(r, base, mods);	/* Wayland clients repeat keys themselves */
}

/* alt-tab's end */
static void
modsup(void)
{
	if(withmod && !lk.on)
		event("released");
	withmod = 0;
}

static int
ismod(int code)
{
	return code == KEY_LEFTALT || code == KEY_RIGHTALT || code == KEY_LEFTMETA || code == KEY_RIGHTMETA
		|| code == KEY_LEFTCTRL || code == KEY_RIGHTCTRL;
}

/* 1: it turned the monitors on, and is nothing else. */
int
core_keycode(int code, int down, int r, int base, int mods)
{
	int bound;

	if(unlit && down)
		eatcode = code;
	if(down || !unlit)	/* one that goes up may have been down for long */
		active();
	if(eatcode && eatcode == code){
		if(!down){
			eatcode = 0;
			if(ismod(code))
				modsup();
		}
		return 1;
	}
	if(lk.on){
		withmod = 0;
		lockcode(code, down, r);
		if(down)
			lockkey(r, mods);
		return 0;
	}
	bound = down && r >= 0 && bindkey(r, base, mods);
	if(bound && mods)
		withmod = 1;
	if(!down && ismod(code))
		modsup();
	extfocus();
	/* p9wl follows the modifiers, so it gets the others' keys as well */
	ext_send("key %d %d %d", code, down, bound || kbdext() == nil);
	if(!bound)
		keystate(code, down, base);
	if(down && r >= 0 && !bound)
		typerune(r, base, mods);
	return 0;
}

/* A key that no keyboard sent (/wm/ctl): down, up or both. p9wl gets
 * whole keys only, at the press. */
enum { Kdn = 1, Kupw = 2 };
static void
injectkey(int r, int mods, int how)
{
	int code, was;

	was = unlit;
	if((how & Kdn) || !was)
		active();
	if(was)		/* it only turned them on; but what is down has to go up */
		how &= ~Kdn;
	code = -1 - r;		/* no evdev code is negative */
	if(lk.on){
		if(how & Kdn)
			lockkey(r, mods);
		return;
	}
	if((how & Kdn) && !bindkey(r, r, mods)){
		if(kbdext()){
			extfocus();
			ext_send("rune %d %d", r, mods);
		}else{
			keystate(code, 1, r);
			if(how == Kdn && (r == Kshift || r == Kctl || r == Kalt || r == P9_Kaltgr || r == P9_Kmod4))
				return;		/* held, not typed */
			typerune(r, r, mods);
		}
	}
	if(how & Kupw)
		keystate(code, 0, -1);
}

/* From a backend whose keyboard isn't laid out as ours: base went down and
 * typed r. p9wl gets the whole key; the modifiers it has already. */
void
core_rune(int r, int base, int mods)
{
	int was;

	was = unlit;
	active();
	if(was)
		return;
	if(lk.on)
		lockkey(r, mods);
	else if(!bindkey(r, base, mods)){
		if(kbdext()){
			extfocus();
			ext_send("rune %d 0", r);
		}else{
			keystate(-1 - base, 1, base);
			typerune(r, base, mods);
		}
	}
}

/* And up again. */
void
core_runeup(int base)
{
	keystate(-1 - base, 0, -1);
}

void
core_focusout(void)
{
	Conn *c;
	Win *w;

	ext_send("release");	/* we won't see the keys go up */
	eatcode = eatbutton = 0;
	modsup();
	lk.nmods = 0;
	nheld = 0;
	ntapkeys = 0;
	if(tapped && keyconn)
		tapstate('K');
	putkey(keyconn, Keynone);
	if((w = kbdwin()) != nil && (c = top(w)))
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

/* ---- the lock ---- */

int
core_locked(void)
{
	return lk.on;
}

/* For who draws the lock screen: /wm/lockstate (lock.go). */
static void
locktell(void)
{
	int i, n;

	n = 0;
	for(i = 0; i < lk.n; i++)
		n += (lk.pw[i] & 0xC0) != 0x80;
	if(!lk.on)
		wm_emit("lockstate open");
	else if(lk.checking)
		wm_emit("lockstate checking");
	else if(lk.msg)
		wm_emit("lockstate %s", lk.broken ? "broken" : "wrong");
	else
		wm_emit("lockstate typing %d", n);
}

static void
lockclear(void)
{
	explicit_bzero(lk.pw, sizeof lk.pw);
	lk.n = 0;
}

static void
lockon(void)
{
	if(lk.on)
		return;
	if(back){	/* not before the first frame: nothing is there yet */
		uicancel();
		if(ui.b & 7)	/* the program that has the buttons sees them go up */
			core_mouse(ui.xy.x, ui.xy.y, 0, 0, wm_msec());
		extmouseto(nil, ui.xy, 0, wm_msec());
		core_focusout();
	}
	lockclear();
	lk.checking = 0;
	lk.msg = nil;
	lk.on = 1;
	event("locked 1");
	locktell();
	updatecursor();
	core_damageall();
}

/* A laptop's lid: p9session locks. */
void
core_lid(int closed)
{
	event("lid %d", closed);
}

/* The password was right. */
static void
lockoff(void)
{
	if(!lk.on)
		return;
	lockclear();
	lk.on = 0;
	ui.state = (ui.b & 7) ? Swallow : Idle;
	event("locked 0");
	locktell();
	updatecursor();
	core_damageall();
}

/* For wm_main, before there is a screen. */
void
core_startlocked(void)
{
	lk.on = 1;
}

/* Keys that type nothing go on to p9wl, but not to its programs: it follows
 * Caps Lock and the like. */
static void
lockcode(int code, int down, int r)
{
	int i;

	for(i = 0; i < lk.nmods; i++)
		if(lk.mods[i] == code)
			break;
	if(down && r < 0 && i == lk.nmods && i < nelem(lk.mods))
		lk.mods[lk.nmods++] = code;
	else if(!down && i < lk.nmods)
		lk.mods[i] = lk.mods[--lk.nmods];
	else
		return;
	ext_send("key %d %d 1", code, down);
}

/* A key for the password. */
static void
lockkey(int r, int mods)
{
	Rune u;
	char hex[2*sizeof lk.pw + 1];
	int i;

	if(r < 0 || lk.checking)
		return;
	if(r == 0x15 || r == P9_Kesc)
		lockclear();
	else if(r == P9_Kbs){
		while(lk.n > 0 && (lk.pw[--lk.n] & 0xC0) == 0x80)
			;
	}else if(r == '\n' || r == '\r'){
		if(lk.n == 0)
			return;
		for(i = 0; i < lk.n; i++)
			sprint(hex+2*i, "%02x", (uchar)lk.pw[i]);
		wm_emit("auth %s", hex);
		explicit_bzero(hex, sizeof hex);
		lk.checking = 1;
	}else if(r < ' ' || r >= 0x7F && r < 0xA0 || r >= 0xF000 && r < 0xF900
	|| r > Runemax || mods & (Mctl|Malt|Msuper) || lk.n + UTFmax > sizeof lk.pw)
		return;
	else{
		u = r;
		lk.n += runetochar(lk.pw + lk.n, &u);
	}
	lk.msg = nil;
	locktell();
	core_damageall();
}

static void
hidecursor(void)
{
	static u32int none[1];

	if(shownext == 2)
		return;
	shownext = 2;
	shown = nil;
	if(backend && backend->setcursor)
		backend->setcursor(none, 1, 1, 0, 0);
}

/* A dot in back, with a smooth edge. */
static void
dot(Point c, double rad, u32int rgb, Rectangle clip)
{
	int x, y, i, v;
	double a;
	u32int *p, o;
	Rectangle r;

	r = insetrect(Rpt(c, c), -(int)rad - 2);
	if(!rectclip(&r, clip))
		return;
	for(y = r.min.y; y < r.max.y; y++)
		for(x = r.min.x; x < r.max.x; x++){
			a = rad + 0.5 - hypot(x - c.x, y - c.y);
			if(a <= 0)
				continue;
			if(a > 1)
				a = 1;
			p = wordaddr(back, Pt(x, y));
			o = 0;
			for(i = 0; i < 24; i += 8){
				v = (*p>>i & 0xFF)*(1-a) + (rgb>>i & 0xFF)*a + 0.5;
				o |= (u32int)v<<i;
			}
			*p = o;
		}
}

enum { Dotr = 7, Dotgap = 26, Maxdots = 24 };

/* The middle of a monitor, whose middle is c; in back. */
static void
lockbox(Point c, Rectangle clip, int k)
{
	u32int bg;
	int i, n;
	char *s;
	Memimage *ink;

	fill(clip, clip, bgcol);
	bg = xrgb(bgcol);
	n = 0;
	for(i = 0; i < lk.n; i++)
		n += (lk.pw[i] & 0xC0) != 0x80;
	if(n > Maxdots)
		n = Maxdots;
	for(i = 0; i < n; i++)
		dot(Pt(c.x + (i*Dotgap - (n-1)*Dotgap/2)*k, c.y), k*Dotr, xrgb(lk.msg ? red : titlecol), clip);
	s = lk.checking ? "Checking" : lk.msg ? lk.msg : n ? "" : "Locked. Type your password";
	if(lockfont == nil)
		return;
	ink = 2*(bg>>16 & 0xFF) + 5*(bg>>8 & 0xFF) + (bg & 0xFF) > 8*128 ? black : white;
	back->clipr = clip;
	bigstring(Pt(c.x - k*memsubfontwidth(lockfont, s).x/2, c.y + 2*Dotgap*k), ink, lockfont, s, k);
	back->clipr = back->r;
}

/* The locked screen, instead of all else: the lock layer's panels over the
 * wallpaper (p9ui :lock), or without any our own words. They only draw: the
 * keys and the password stay here. */
static void
lockdraw(Rectangle r, int fx)
{
	Win *w;
	int i, gpu;
	Rectangle m;
	Point c;

	fill(r, r, bgcol);
	for(i = 0; i < npanel; i++){
		w = panels[i];
		if(w->p->layer != Llock || w->hidden || !panelthere(w))
			continue;
		drawpanels(Lback, r, fx);
		drawpanels(Llock, r, fx);
		return;
	}
	for(i = 0; i < nout; i++){
		m = outrect(&outs[i]);
		c = divpt(addpt(m.min, m.max), 2);
		if(!rectclip(&m, insetrect(Rpt(c, c), -(Maxdots*Dotgap/2 + Dotgap)*timesof(&outs[i])))
		|| !rectclip(&m, r) || !rectclip(&m, back->r))
			continue;
		gpu = ongpu;	/* as in gpumenu */
		ongpu = 0;
		lockbox(c, m, timesof(&outs[i]));
		ongpu = gpu;
		if(!gpu)
			continue;
		tex_upload(&menutex, (uint32_t*)wordaddr(back, m.min), back->width*4, Dx(m), Dy(m), 0, 0, Dx(m), Dy(m));
		if(menutex)
			gpu_draw(menutex, m.min.x, m.min.y, r.min.x, r.min.y, r.max.x, r.max.y, 0);
	}
}

/* lock on | off | wrong | broken: from Go, which checks passwords */
static char*
lockreq(char *f)
{
	if(strcmp(f, "on") == 0)
		lockon();
	else if(strcmp(f, "off") == 0)
		lockoff();
	else if(strcmp(f, "wrong") == 0 || strcmp(f, "broken") == 0){
		lockclear();
		lk.checking = 0;
		lk.broken = f[0] == 'b';
		lk.msg = f[0] == 'w' ? "Wrong password" : "Can't check passwords: see p9wm's log";
		locktell();
		core_damageall();
	}else
		return reply("!bad lock request");
	return reply("");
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
	snap();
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
	if(strcmp(f[0], "drag") == 0 && nf <= 2){	/* its program had a press in it, and gives it away */
		if(nf == 2 && strcmp(f[1], "move") && strcmp(f[1], "size"))
			return reply("!drag move, or drag size");
		if(w->p && w->p->of == 0)
			return reply("!it isn't a window");
		if((ui.state == Grab || ui.state == Panelgrab) && ui.w == w)	/* else that is over */
			drag(w->p ? w->p->of : w->id, nf == 2 && f[1][0] == 's' ? Bordering : Moving);
		return reply("");
	}
	if(w->p && strcmp(f[0], "hide") && strcmp(f[0], "unhide") && strcmp(f[0], "show") && strcmp(f[0], "delete"))
		return reply("!it is a panel: see its ctl");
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
	}else if(strcmp(f[0], "focus") == 0 && nf == 1){	/* as current, but where it is */
		if(!w->hidden)
			focus(w);
	}else if(strcmp(f[0], "full") == 0 && nf <= 2)
		setfull(w, nf == 2 ? atoi(f[1]) : !w->full);
	else if(strcmp(f[0], "keys") == 0 && nf == 2)
		w->allkeys = atoi(f[1]) != 0;
	else if(strcmp(f[0], "hide") == 0 && nf == 1)
		hide(w);
	else if(strcmp(f[0], "unhide") == 0 && nf == 1)
		unhide(w);
	else if(strcmp(f[0], "show") == 0 && nf == 1)	/* without the focus */
		show(w);
	else if(strcmp(f[0], "delete") == 0 && nf == 1){
		if(w->ext)
			ext_send("close %d", w->ext->s);	/* it may ask to save, say */
		else
			delwin(w);
	}else
		return reply("!bad wctl message");
	return reply("");
}

/* Compare the screen as the GPU drew it, frame by frame, with the CPU's
 * drawing of it now: nil if they agree, but for the rounding of blends. */
static char*
gpucheck(void)
{
	Memimage *m;
	u32int *p, *q;
	int x, y, i, d, e, worst, n;
	Point at;

	if(!gpu_up())
		return reply("!not drawing on the GPU");
	core_frame();
	if(dirty.n > 0 && !backend->nogpu)
		return reply("!a frame is due: try again");
	snap();
	if(!gpu_up() || (m = allocmemimage(back->r, XRGB32)) == nil)
		return reply("!%r");
	memmove(wordaddr(m, m->r.min), wordaddr(back, back->r.min), (ulong)4*back->width*Dy(back->r));
	render(back->r);
	n = worst = 0;
	at = ZP;
	for(y = 0; y < Dy(m->r); y++){
		p = wordaddr(m, Pt(0, y));
		q = wordaddr(back, Pt(0, y));
		for(x = 0; x < Dx(m->r); x++){
			for(i = d = 0; i < 24; i += 8)
				if((e = abs((int)(p[x]>>i & 0xFF) - (int)(q[x]>>i & 0xFF))) > d)
					d = e;
			if(d > 2 && n++ == 0)
				at = Pt(x, y);
			if(d > worst)
				worst = d;
		}
	}
	memmove(wordaddr(back, back->r.min), wordaddr(m, m->r.min), (ulong)4*back->width*Dy(back->r));
	freememimage(m);
	if(n > 0)
		return reply("!%d pixels differ, by up to %d, the first at %d %d", n, worst, at.x, at.y);
	return reply("");
}

/* Compose a window's parts (or c's buffer) on the GPU, to malloc'd pixels. */
static u32int*
extshot(Ext *e, Conn *c, int pw, int ph)
{
	Target *t;
	u32int *p;
	int i;

	if(!gpu_up() || (t = target_new(pw, ph)) == nil)
		return nil;
	p = mallocz((ulong)4*pw*ph, 1);
	if(p && c){
		paintconn(t, c);
		gpu_read(t, (uint32_t*)p, 4*pw, 0, 0, pw, ph);
	}else if(p){
		gpu_begin(t, 0, 0);
		ongpu = 1;
		gpu_fill(0, 0, e->pw, e->ph, 0);
		for(i = 0; i < e->npart; i++)
			blitpart(ZP, Rect(0, 0, e->pw, e->ph), &e->part[i],
				i == 0 ? PIXMAN_OP_SRC : PIXMAN_OP_OVER);
		ongpu = 0;
		gpu_end(0);
		gpu_read(t, (uint32_t*)p, 4*e->pw, 0, 0, e->pw, e->ph);
	}
	target_free(t);
	return p;
}

/* Write an image(6), uncompressed, of w or (nil) the screen, to path. */
static int
imageto(char *path, Win *w)
{
	int fd, y, n, ok;
	char hdr[5*12+1];
	Rectangle r;
	uchar *p;
	u32int *tmp;
	ulong stride;
	Memimage *m;

	tmp = nil;
	if(w && w->ext){
		p = (uchar*)w->ext->own.pix;
		stride = w->ext->own.stride;
		if(w->ext->npart > 0){
			p = (uchar*)(tmp = extshot(w->ext, nil, w->ext->pw, w->ext->ph));
			stride = 4*w->ext->pw;
		}
		if(p == nil){
			werrstr("window has no picture yet");
			return -1;
		}
		r = Rect(0, 0, w->ext->pw, w->ext->ph);
	}else{
		m = back;
		if(w == nil && back)
			snap();
		if(w)
			m = top(w) ? top(w)->c.screenimage : nil;
		if(m == nil){
			werrstr("window has no picture yet");
			return -1;
		}
		r = m->r;
		p = (uchar*)wordaddr(m, r.min);
		stride = m->width*4;
		if(w && top(w)->dcur && (tmp = extshot(nil, top(w), Dx(r), Dy(r))) != nil){
			p = (uchar*)tmp;
			stride = 4*Dx(r);
		}
	}
	fd = open(path, OWRITE|OTRUNC);
	if(fd < 0){
		free(tmp);
		return -1;
	}
	sprint(hdr, "%11s %11d %11d %11d %11d ", w && w->p ? "a8r8g8b8" : "x8r8g8b8", r.min.x, r.min.y, r.max.x, r.max.y);
	n = 4*Dx(r);
	ok = write(fd, hdr, 5*12) == 5*12;
	for(y = 0; ok && y < Dy(r); y++)
		ok = write(fd, p + y*stride, n) == n;
	close(fd);
	free(tmp);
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
		core_mouseabs(atoi(f[1]), atoi(f[2]), atoi(f[3]), nf == 5 ? strtol(f[4], nil, 0) : 0, wm_msec());
		return reply("");
	}
	if(strcmp(f[0], "scroll") == 0 && nf >= 3 && nf <= 5){	/* DX DY [SOURCE [MODS]] */
		core_scroll(atof(f[1]), atof(f[2]), nf >= 4 ? atoi(f[3]) & 3 : Swheel, nf == 5 ? strtol(f[4], nil, 0) : 0, wm_msec());
		return reply("");
	}
	if(strcmp(f[0], "swipe") == 0 && (nf == 4 || nf == 5)){	/* FINGERS DX DY [MODS] */
		core_swipebegin();
		core_swipe(atoi(f[1]), atof(f[2]), atof(f[3]), nf == 5 ? strtol(f[4], nil, 0) : 0);
		return reply("");
	}
	if(strcmp(f[0], "key") == 0 && rest){	/* UTF-8 text, \n etc. literal */
		for(s = rest; *s; ){
			s += chartorune(&r, s);
			injectkey(r, 0, Kdn|Kupw);
		}
		return reply("");
	}
	if(strcmp(f[0], "do") == 0 && rest){	/* a command for the policy */
		s = smprint("do %s", rest);
		policy_event(s);
		free(s);
		return reply("");
	}
	if(strcmp(f[0], "lid") == 0 && nf == 2){	/* for tests */
		core_lid(atoi(f[1]) != 0);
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
	if(strcmp(f[0], "screen") == 0 && nf == 2 && (strcmp(f[1], "off") == 0 || strcmp(f[1], "on") == 0))
		return setdark(f[1][1] == 'f');
	if(strcmp(f[0], "touch") == 0 && nf == 1){	/* "touched" follows, once, at the next input */
		telltouch = 1;
		return reply("");
	}
	if(strcmp(f[0], "modup") == 0 && nf == 1){	/* for tests */
		event("released");
		return reply("");
	}
	if(strcmp(f[0], "image") == 0 && rest){	/* a png file, for Wayland programs to paste */
		if(!ext_up())
			return reply("!no Wayland programs here");
		ext_send("image %s", rest);
		return reply("");
	}
	if(strcmp(f[0], "token") == 0 && nf == 2 && strlen(f[1]) < 40){	/* who shows it may come to the front */
		ext_send("token %s", f[1]);
		return reply("");
	}
	if(strcmp(f[0], "unfocus") == 0 && nf == 1){
		focus(nil);
		return reply("");
	}
	if(strcmp(f[0], "outputs") == 0 && nf >= 3 && nf%2 == 1){
		/* headless only: outputs NAME WxH NAME WxH ..., left to right */
		Output o[Maxout];
		int i;

		if(strcmp(backend->name, "headless") != 0)
			return reply("!outputs: headless only");
		memset(o, 0, sizeof o);
		for(i = 0; i < nf/2 && i < Maxout; i++){
			strecpy(o[i].name, o[i].name + sizeof o[i].name, f[1+2*i]);
			o[i].w = strtol(f[2+2*i], &s, 10);
			o[i].h = *s == 'x' ? strtol(s+1, nil, 10) : 0;
			if(o[i].w < Minw || o[i].h < Minh ||
			   o[i].w > 16384 || o[i].h > 16384)
				return reply("!outputs: bad size");
		}
		hl_outputs(o, i);
		return reply("");
	}
	if(strcmp(f[0], "gpucheck") == 0 && nf == 1)
		return gpucheck();
	if(strcmp(f[0], "redraw") == 0 && nf == 1){
		core_damageall();
		return reply("");
	}
	if(strcmp(f[0], "lock") == 0 && nf == 1){	/* from the policy: Go does it */
		wm_emit("lock now");
		return reply("");
	}
	if(strcmp(f[0], "quit") == 0 && nf == 1){
		core_quit();
		return reply("");
	}
	return reply("!bad ctl message");
}

/* RRGGBB or RRGGBBAA to ARGB; 0 (nothing is that) if it isn't one. */
static u32int
color(char *s)
{
	char *e;
	uvlong v;
	int n;

	n = strlen(s);
	v = strtoull(s, &e, 16);
	if(*e != 0 || n != 6 && n != 8)
		return 0;
	if(n == 6)
		return 0xFF000000 | v;
	v = (v & 0xFF)<<24 | v>>8;
	return v ? v : 0x01000000;
}

static int
within(char *s, int lo, int hi)
{
	int v;

	v = atoi(s);
	return v < lo ? lo : v > hi ? hi : v;
}

static void
recolor(Memimage *m, u32int argb)
{
	memfillcolor(m, argb<<8 | 0xFF);
}

/* Whether white shows better on it than black. */
static int
dark(u32int c)
{
	return (c>>16 & 0xFF)*299 + (c>>8 & 0xFF)*587 + (c & 0xFF)*114 < 128*1000;
}

static void
borderchanged(Win *w)
{
	if(w->full)
		reshape(w, insetrect(outrect(outof(w)), -borderof(w)));
	else{
		newcontent(w);
		placetitle(w);
	}
}

/* style NAME VALUE...: see doc/POLICY.org */
static char*
setstyle(int nf, char **f)
{
	u32int c[4];
	int i, n;

	for(i = 0; i < 4; i++)
		c[i] = nf > i+1 ? color(f[i+1]) : 0;
	if(strcmp(f[0], "border") == 0 && nf == 2){
		n = within(f[1], 0, 32);
		if(n != Bw){
			Bw = n;
			for(i = 0; i < nwin; i++)
				if(wins[i]->border < 0)
					borderchanged(wins[i]);
		}
	}else if(strcmp(f[0], "active") == 0 && (nf == 2 || nf == 3) && c[0]){
		style.active[0] = c[0];
		style.active[1] = c[1] ? c[1] : c[0];
		recolor(titlecol, c[0]);
	}else if(strcmp(f[0], "inactive") == 0 && (nf == 2 || nf == 3) && c[0]){
		style.inactive[0] = c[0];
		style.inactive[1] = c[1] ? c[1] : c[0];
		recolor(lighttitlecol, c[0]);
	}else if(strcmp(f[0], "background") == 0 && nf == 2 && c[0])
		recolor(bgcol, c[0]);
	else if(strcmp(f[0], "menu") == 0 && (nf == 4 || nf == 5 && c[3]) && c[0] && c[1] && c[2]){
		recolor(menuback, c[0]);
		recolor(menuhigh, c[1]);
		recolor(menubord, c[2]);
		menuclose = dark(c[0]) == dark(c[1]);
		recolor(menuink, nf == 5 ? c[3] : dark(c[0]) ? 0xFFFFFFFF : 0xFF000000);
	}else if(strcmp(f[0], "radius") == 0 && nf == 2)
		style.radius = within(f[1], 0, 200);
	else if(strcmp(f[0], "shadow") == 0 && (nf == 2 || nf == 5 && c[1])){
		if(back)
			core_damageall();
		style.shadow = within(f[1], 0, 100);
		style.shadowcolor = nf == 5 ? c[1] : 0x80000000;
		style.shadowx = nf == 5 ? within(f[3], -100, 100) : 0;
		style.shadowy = nf == 5 ? within(f[4], -100, 100) : 0;
	}else if(strcmp(f[0], "opacity") == 0 && nf == 3){
		for(i = 0; i < 2; i++){
			style.opacity[i] = atof(f[i+1]);
			if(!(style.opacity[i] >= 0.1))
				style.opacity[i] = 0.1;
			if(style.opacity[i] > 1)
				style.opacity[i] = 1;
		}
	}else if(strcmp(f[0], "alpha") == 0 && nf == 2)
		style.alpha = within(f[1], 0, 1);
	else if(strcmp(f[0], "blur") == 0 && nf == 2)
		style.blur = within(f[1], 0, Maxblur);
	else if(strcmp(f[0], "anim") == 0 && nf == 2)
		style.anim = within(f[1], 0, 2000);
	else if(strcmp(f[0], "live") == 0 && nf == 2)
		style.live = within(f[1], 0, 1);
	else
		return reply("!bad style");
	core_damageall();
	return reply("");
}

/* border N, active C [C], inactive C [C]: this window's own; "-": style's again. */
static char*
setlook(Win *w, int nf, char **f)
{
	u32int c[2];
	int i, dash;

	dash = nf == 2 && strcmp(f[1], "-") == 0;
	if(strcmp(f[0], "border") == 0 && nf == 2){
		i = dash ? -1 : within(f[1], 0, 32);
		if(i != w->border){
			damagewin(w->r);
			w->border = i;
			borderchanged(w);
		}
	}else if((strcmp(f[0], "active") == 0 || strcmp(f[0], "inactive") == 0) && (nf == 2 || nf == 3)){
		c[0] = dash ? 0 : color(f[1]);
		c[1] = nf == 3 ? color(f[2]) : c[0];
		if(!dash && (c[0] == 0 || c[1] == 0))
			return reply("!bad colour");
		memmove(w->color[f[0][0] == 'a'], c, sizeof c);
	}else
		return reply("!bad look (want border, active or inactive)");
	damagewin(w->r);
	return reply("");
}

static char *inputname[] = { [Imouse] = "mouse", [Itouchpad] = "touchpad" };

/* All there is, as lines that setinput takes. */
static char*
getinput(void)
{
	Fmt fmt;
	Inputset *p;
	int i;

	fmtstrinit(&fmt);
	for(i = 0; i < Ninput; i++){
		p = &inputs[i];
		fmtprint(&fmt, "%s natural %d\n%s speed %.6g\n%s scroll %.6g\n", inputname[i], p->natural,
			inputname[i], p->speed, inputname[i], p->scroll);
		if(i == Itouchpad)
			fmtprint(&fmt, "%s tap %d\n%s swipe %.6g\n", inputname[i], p->tap, inputname[i], p->swipe);
	}
	return fmtstrflush(&fmt);
}

/* KIND NAME VALUE, and more of the same. All of it is right, or none is done. */
static char*
setinput(int nf, char **f)
{
	Inputset new[Ninput], *p;
	double v;
	char *e;
	int i, k;

	memmove(new, inputs, sizeof new);
	for(i = 0; i < nf; i += 3){
		for(k = 0; k < Ninput && strcmp(f[i], inputname[k]) != 0; k++)
			;
		v = strtod(f[i+2], &e);
		if(k == Ninput || e == f[i+2] || *e != 0 || v != v)
			return reply("!input: bad %s %s %s", f[i], f[i+1], f[i+2]);
		p = &new[k];
		if(strcmp(f[i+1], "natural") == 0 && (v == 0 || v == 1))
			p->natural = v;
		else if(strcmp(f[i+1], "speed") == 0 && v >= -1 && v <= 1)
			p->speed = v;
		else if(strcmp(f[i+1], "scroll") == 0 && v >= 0.1 && v <= 10)
			p->scroll = v;
		else if(k == Itouchpad && strcmp(f[i+1], "tap") == 0 && (v == 0 || v == 1))
			p->tap = v;
		else if(k == Itouchpad && strcmp(f[i+1], "swipe") == 0 && v >= 10 && v <= 2000)
			p->swipe = v;
		else
			return reply("!input: bad %s %s %s", f[i], f[i+1], f[i+2]);
	}
	memmove(inputs, new, sizeof new);
	if(backend->inputset)
		backend->inputset();
	return reply("");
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

static int
clampplace(int v)
{
	return v < -30000 ? -30000 : v > 30000 ? 30000 : v;
}

/* How often has session's program attached to its window's image, and is what
 * it has the present one? */
static char*
attached(int session)
{
	int i, j, n, now;
	Conn *c;
	Win *w;

	for(i = 0; (w = anywin(i)) != nil; i++)
		for(j = 0; j < w->nconn; j++){
			c = w->conn[j];
			if(c->keys != session)
				continue;
			qlock(&drawlk);
			n = c->c.nattach;
			now = c->c.attvers == c->c.imgvers;
			qunlock(&drawlk);
			return reply("%d %d", n, now);
		}
	return reply("!no such session");
}

/* What is under the pointer: a panel's or a window's id (0: neither), and
 * where in its picture that is; then where on the screen. */
static char*
pointer(void)
{
	Win *w;
	Point p;

	w = nil;
	if(!lk.on && (w = panelat(ui.xy)) == nil && overat(ui.xy) == nil
	&& (w = winat(ui.xy)) != nil && !ptinrect(ui.xy, content(w)))
		w = nil;
	p = w ? subpt(ui.xy, content(w).min) : ZP;
	return reply("%d %d %d %d %d", w ? w->id : 0, p.x, p.y, ui.xy.x, ui.xy.y);
}

char*
core_request(const char *req)
{
	char *s, *f[256], *rest, *out;
	int nf, i;
	Win *w;
	Fmt fmt;
	Rectangle r;

	s = strdup((char*)req);
	rest = nil;
	/* "ctl key TEXT": keep TEXT verbatim */
	if(strncmp(req, "ctl key ", 8) == 0)
		rest = (char*)req+8;
	if(strncmp(req, "ctl do ", 7) == 0)
		rest = (char*)req+7;
	if(strncmp(req, "ctl image ", 10) == 0)
		rest = (char*)req+10;
	nf = tokenize(s, f, nelem(f));
	out = nil;
	if(nf == 0)
		out = reply("!empty request");
	else if(strcmp(f[0], "lock") == 0)
		out = nf == 2 ? lockreq(f[1]) : reply("%d", lk.on);
	else if(strcmp(f[0], "idle") == 0 && nf == 1)
		out = idle();
	else if(strcmp(f[0], "pointer") == 0 && nf == 1)
		out = pointer();
	else if(strcmp(f[0], "list") == 0){
		fmtstrinit(&fmt);
		for(i = 0; i < nwin; i++)
			fmtprint(&fmt, "%s%d", i ? " " : "", wins[i]->id);
		out = fmtstrflush(&fmt);
	}else if(strcmp(f[0], "panels") == 0 && nf == 1){
		fmtstrinit(&fmt);
		for(i = 0; i < npanel; i++)
			fmtprint(&fmt, "%s%d", i ? " " : "", panels[i]->id);
		out = fmtstrflush(&fmt);
	}else if(strcmp(f[0], "panel") == 0 && nf >= 2){
		if(strcmp(f[1], "new") == 0)
			out = back ? reply("%d", newpanel()->id) : reply("!no screen");
		else if((w = winid(atoi(f[1]))) == nil || w->p == nil)
			out = reply("!no such panel");
		else
			out = panelreq(w, nf-2, f+2);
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
	}else if(strcmp(f[0], "tap") == 0 && nf == 2){
		settap(atoi(f[1]));
		out = reply("");
	}else if(strcmp(f[0], "tapkey") == 0 && nf >= 2)
		out = tapkey(nf-1, f+1);
	else if(strcmp(f[0], "attached") == 0 && nf == 2)
		out = attached(atoi(f[1]));
	else if(strcmp(f[0], "outputs") == 0 && nf == 1){
		/* one line each: name minx miny maxx maxy current (has the pointer) */
		fmtstrinit(&fmt);
		for(i = 0; i < nout; i++){
			r = outrect(&outs[i]);
			fmtprint(&fmt, "%s %d %d %d %d %d\n", outs[i].name, r.min.x, r.min.y,
				r.max.x, r.max.y, &outs[i] == curout());
		}
		out = fmtstrflush(&fmt);
	}else if(strcmp(f[0], "usable") == 0 && nf == 1){
		/* in the order of outputs: minx miny maxx maxy, without the bars */
		fmtstrinit(&fmt);
		for(i = 0; i < nout; i++)
			fmtprint(&fmt, "%d %d %d %d\n", outuse[i].min.x, outuse[i].min.y,
				outuse[i].max.x, outuse[i].max.y);
		out = fmtstrflush(&fmt);
	}else if(strcmp(f[0], "arrange") == 0 && nf%3 == 1 && nf/3 <= nelem(places)){
		/* arrange NAME x y ...: where monitors go, now and when plugged in */
		nplace = 0;
		for(i = 1; i < nf; i += 3){
			strecpy(places[nplace].name, places[nplace].name + sizeof places[0].name, f[i]);
			places[nplace].x = clampplace(atoi(f[i+1]));
			places[nplace++].y = clampplace(atoi(f[i+2]));
		}
		if(backend->relayout)
			backend->relayout();
		out = reply("");
	}else if(strcmp(f[0], "scale") == 0 && nf == 1){
		fmtstrinit(&fmt);
		for(i = 0; i < nout; i++)
			fmtprint(&fmt, "%s %.6g\n", outs[i].name, (double)scaleof(&outs[i])/One);
		out = fmtstrflush(&fmt);
	}else if(strcmp(f[0], "scale") == 0 && nf%2 == 1){
		for(i = 1; i < nf; i += 2){
			free(out);
			out = setscale(f[i], f[i+1]);
			if(out[0])
				break;
		}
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
	}else if(strcmp(f[0], "style") == 0 && nf >= 2)
		out = setstyle(nf-1, f+1);
	else if(strcmp(f[0], "input") == 0 && nf == 1)
		out = getinput();
	else if(strcmp(f[0], "input") == 0 && nf%3 == 1)
		out = setinput(nf-1, f+1);
	else if(strcmp(f[0], "slide") == 0 && nf == 3){
		/* windows hidden and shown from now on go and come this way; 0 0: they fade */
		slide = Pt(atoi(f[1]), atoi(f[2]));
		out = reply("");
	}else if(strcmp(f[0], "desk") == 0 && nf == 3){
		/* desk N I: the policy is a desktop's (ext.c) */
		desktop = 1;
		ext_send("desk %d %d", atoi(f[1]), atoi(f[2]));
		out = reply("");
	}else if(strcmp(f[0], "tell") == 0 && nf >= 2){
		/* the policy to programs that read /wm/event */
		wm_emit("tell %s", after(req, s, f[0]));
		out = reply("");
	}else if(strcmp(f[0], "status") == 0 && nf == 1)
		out = reply("%s", status ? status : "");
	else if(strcmp(f[0], "setstatus") == 0){
		/* what the policy has to say to bars: /wm/status, and an event */
		free(status);
		status = strdup(after(req, s, f[0]));
		wm_emit("status %s", status);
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
	else if(strcmp(f[0], "title") == 0 && nf == 3 && !w->p){
		/* title N PIXELS: leave that at the top for a title bar */
		i = titleh(w);
		w->head = within(f[2], 0, Maxtitle);
		headchanged(w, i);
		out = reply("");
	}else if(strcmp(f[0], "look") == 0 && nf >= 4 && !w->p)
		out = setlook(w, nf-2, f+2);
	else if(strcmp(f[0], "task") == 0 && nf == 4 && !w->p){
		/* task N MAX MIN: have taskbars show it so */
		ext_send("task %d %d %d %d %.1000s", w->id, w->ext ? w->ext->s : 0, atoi(f[2]) | atoi(f[3])<<1
			| (w == cur)<<2 | w->full<<3, (int)(outof(w) - outs), w->label[0] ? w->label : "window");
		out = reply("");
	}else if(strcmp(f[0], "shm") == 0 && nf >= 4)
		out = shm(w, atoi(f[2]), nf-3, f+3);
	else if(strcmp(f[0], "warp") == 0 && nf == 4){
		char *e = core_warp(w, Pt(atoi(f[2]), atoi(f[3])));
		out = e ? reply("!%s", e) : reply("");
	}else if(strcmp(f[0], "clients") == 0 && nf == 2){
		if(w->ext)
			out = reply("!not a Plan 9 window");
		else if(w->nconn >= Maxconn)
			out = reply("!too many programs in the window");
		else
			out = reply("%d", w->nconn);
	}else if(strcmp(f[0], "wread") == 0 && nf == 2)
		out = reply("%11d %11d %11d %11d %s %s ", w->r.min.x, w->r.min.y,
			w->r.max.x, w->r.max.y, w == (w->p ? kbdpanel() : cur) ? "current" : "notcurrent",
			w->hidden ? "hidden" : "visible");
	else if(strcmp(f[0], "size") == 0 && nf == 2)
		out = reply("%d %d", Dx(content(w)), Dy(content(w)));
	else if(strcmp(f[0], "label") == 0 && nf == 2)
		out = reply("%s", w->label);
	else if(strcmp(f[0], "setlabel") == 0 && nf >= 2){
		free(w->label);
		w->label = strdup(after(req, s, f[1]));
		labelled(w);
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
	active();
	black = col(DBlack);
	white = col(DWhite);
	red = col(DRed);
	bgcol = col(0x777777FF);
	titlecol = col(DGreygreen);
	lighttitlecol = col(DPalegreygreen);
	menuback = col(0xEAFFFFFF);
	menuhigh = col(DDarkgreen);
	menubord = col(DMedgreen);
	menuink = col(DBlack);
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
		p = smprint("%s/font/fixed/10x20.0000", getenv("PLAN9"));
		lockfont = openmemsubfont(p);
		if(lockfont == nil)
			lockfont = menufont;
		free(p);
	}
	return 0;
}
