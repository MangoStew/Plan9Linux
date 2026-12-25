package main

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"math"
	"math/rand"
	"strings"
	"testing"

	lua "github.com/yuin/gopher-lua"

	"plan9linux/gui/panel"
)

func draw(t *testing.T, w, h int, k float64, l ...string) *panel.Canvas {
	t.Helper()
	var ops []op
	for _, s := range l {
		o, err := parseOp(s)
		if err != nil {
			t.Fatal(err)
		}
		ops = append(ops, o)
	}
	c := panel.NewCanvas(w, h)
	if err := new(art).paint(c, ops, k); err != nil {
		t.Fatal(err)
	}
	return c
}

func alpha(c *panel.Canvas, x, y int) int { return int(c.Pix[4*(y*c.W+x)+3]) }

func TestParse(t *testing.T) {
	o, err := parseOp(`text 1 -2.5 "a \"b\" \\ c" size 20 align right font "Go Mono" color 11223344 width 9`)
	if err != nil || o.s != `a "b" \ c` || o.y != -2.5 || o.size != 20 || o.align != "right" || o.font != "Go Mono" || o.color.A != 0x44 || o.width != 9 {
		t.Error(o, err)
	}
	for _, s := range []string{"box 1 2", "rect 1 2 3", "rect 1 2 3 x", "rect 1 2 3 NaN", "rect 1 2 3 2e4", "rect 0 0 9 9 size 3",
		"rect 0 0 9 9 radius", "rect 0 0 9 9 radius -1", "rect 0 0 9 9 color red", `text 0 0 "a`, "text 0 0", "text 0 0 a size 0",
		"text 0 0 a align up", "text 0 0 a font -v", `click 0 0 1 1 "a b"`, "image 0 0 99999 9 f", `rect 0 0 9 9 "radius" 1`,
		`path "L 1 1"`, `path "M 1"`, `path "M 1 1 X"`, `path "M 1 1 A 1 1 0 2 0 3 3"`, `path "M 0 0 Z 1"`} {
		if _, err := parseOp(s); err == nil {
			t.Error("taken:", s)
		}
	}
}

func TestPath(t *testing.T) {
	// the same place by other ways, and numbers run together as SVG has them
	for _, s := range []string{"M1 2L5 2 5 9", "m1 2l4 0 0 7", "M1,2H5V9", "m1 2h4v7", "M1 2 5 2 5 9", "M1 2C2 2 3 2 5 2S5 9 5 9",
		"M1 2Q3 0 5 2T5 9", "M1 2a2 2 0 014 0V9", "M1-2.5.5L5 9", "M9 9L9 9ZM1 2L5 9"} {
		l, err := parsePath(strings.Replace(s, "-2.5.5", " -2.5 L.5.5", 1))
		if err != nil {
			t.Error(s, err)
			continue
		}
		if p := l[len(l)-1].p; math.Abs(p.x-5) > 1e-9 || math.Abs(p.y-9) > 1e-9 {
			t.Error(s, p)
		}
	}
	// half a circle, over the top
	l, _ := parsePath("M0 10A10 10 0 0 1 20 10")
	if len(l) != 3 || math.Hypot(l[1].p.x-10, l[1].p.y) > 1e-9 {
		t.Error(l)
	}
	// after Z it goes on from the start
	if _, err := parsePath("M3 4ZZ"); err != nil {
		t.Error(err)
	}
	l, _ = parsePath("M3 4L9 9ZL1 1")
	if l[3].kind != 'M' || l[3].p != (pt{3, 4}) {
		t.Error(l)
	}
}

func TestPaint(t *testing.T) {
	c := draw(t, 40, 40, 1, "rect 5 5 30 30 radius 10")
	if alpha(c, 20, 20) != 255 || alpha(c, 5, 5) != 0 || alpha(c, 4, 20) != 0 || alpha(c, 5, 20) != 255 {
		t.Error("rect")
	}
	c = draw(t, 40, 40, 1, "rect 5 5 30 30 radius 10 border 2")
	if alpha(c, 20, 20) != 0 || alpha(c, 20, 6) != 255 || alpha(c, 20, 7) != 0 || alpha(c, 34, 20) != 255 {
		t.Error("border")
	}
	c = draw(t, 80, 80, 2, "rect 5 5 30 30")
	if alpha(c, 10, 10) != 255 || alpha(c, 9, 10) != 0 || alpha(c, 69, 69) != 255 || alpha(c, 70, 69) != 0 {
		t.Error("scale 2")
	}
	c = draw(t, 100, 40, 1, `text 50 20 "HHHH" size 20 align center`)
	x0, x1, y0, y1 := 100, 0, 40, 0
	for y := range 40 {
		for x := range 100 {
			if alpha(c, x, y) > 128 {
				x0, x1, y0, y1 = min(x0, x), max(x1, x), min(y0, y), max(y1, y)
			}
		}
	}
	if d := x0 + x1 - 100; x1 < x0 || d < -3 || d > 3 {
		t.Error("text isn't in the middle:", x0, x1)
	}
	if d := y0 + y1 - 40; d < -6 || d > 6 {
		t.Error("text isn't at the middle:", y0, y1)
	}
}

// A stroke covers as much as it should: pieces neither cut nor thicken it.
func TestStroke(t *testing.T) {
	sum := func(c *panel.Canvas) (v float64) {
		for i := 3; i < len(c.Pix); i += 4 {
			v += float64(c.Pix[i]) / 255
		}
		return
	}
	for _, x := range []struct {
		s    string
		want float64
	}{
		{"line 10.3 10.7 80.1 60.9 width 3", 3*math.Hypot(69.8, 50.2) + math.Pi*1.5*1.5},
		{`path "M50 10A40 40 0 1 1 49.99 10Z" width 3`, 2 * math.Pi * 40 * 3},
		{`path "M20 20H80V80H20Z" width 4`, 4*240 - 4*4 + math.Pi*4},
		{`path "M50 50" width 10`, math.Pi * 25},
	} {
		if got := sum(draw(t, 100, 100, 1, x.s)); math.Abs(got-x.want) > x.want*0.02 {
			t.Errorf("%s: %.0f, not %.0f", x.s, got, x.want)
		}
	}
}

// Whatever is sent, it answers.
func TestRandom(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	num := func() string {
		return []string{"0", "-5", "1e4", "-1e4", "0.0001", "30", "17.5", "99", "0", "1"}[r.Intn(10)]
	}
	for range 300 {
		var b strings.Builder
		b.WriteString("M" + num() + " " + num())
		for range r.Intn(6) {
			c := "MLHVCSQTAZmlhvcsqtaz"[r.Intn(20)]
			b.WriteByte(c)
			for range map[byte]int{'M': 2, 'L': 2, 'H': 1, 'V': 1, 'C': 6, 'S': 4, 'Q': 4, 'T': 2, 'A': 3}[c&^32] {
				b.WriteString(num() + " ")
			}
			if c&^32 == 'A' {
				b.WriteString("1 0 " + num() + " " + num())
			}
		}
		for _, w := range []string{"", " width " + strings.TrimPrefix(num(), "-")} {
			if o, err := parseOp(`path "` + b.String() + `" scale 3` + w); err == nil {
				// too large is an answer too
				new(art).paint(panel.NewCanvas(60, 40), []op{o}, 1.5)
				if err := new(art).paint(panel.NewCanvas(60, 40), []op{{kind: "rect", x: -1e4, y: -1e4, w: 1e4 + 9, h: 2e4, radius: 1e4, scale: 1}}, 1.5); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
}

func TestEvents(t *testing.T) {
	e := events{wake: make(chan struct{})}
	for _, l := range []string{"size 1 1", "size 2 2", "key l", "key l", "drag a 1 1 1", "drag a 2 2 1"} {
		e.send(l)
	}
	e.end()
	got := ""
	b := make([]byte, 5) // smaller than a line
	for {
		n, _ := eventHandle{&e}.Read(context.Background(), b, 0)
		if n == 0 {
			break
		}
		got += string(b[:n])
	}
	if got != "size 2 2\nkey l\nkey l\ndrag a 2 2 1\n" {
		t.Errorf("%q", got)
	}
}

func TestKeyName(t *testing.T) {
	for r, s := range map[rune]string{'a': "a", 'é': "é", ' ': "space", 24: "ctrl-x", 0xF005: "f5", 0xF011: "left", 0xF100: "0xF100"} {
		if got := keyName(panel.Event{Rune: r}); got != s {
			t.Error(r, got, s)
		}
	}
	for _, x := range []struct {
		r, base rune
		mods    panel.Mods
		want    string
	}{
		{8, 'h', panel.Ctrl, "ctrl-h ctrl"}, {9, 'i', panel.Ctrl | panel.Shift, "ctrl-i shift ctrl"}, {9, 9, panel.Ctrl, "tab ctrl"},
		{8, 8, panel.Ctrl, "backspace ctrl"}, {27, 27, panel.Alt, "escape alt"}, {0xF011, 0xF011, panel.Shift, "left shift"}, {'A', 'a', panel.Shift, "A shift"},
	} {
		if got := keyName(panel.Event{Rune: x.r, Base: x.base, Mods: x.mods}) + held(x.mods); got != x.want {
			t.Error(got, x.want)
		}
	}
}

// clip is for what comes after it, and one in another is of both.
func TestClip(t *testing.T) {
	c := &canvas{}
	h := &drawHandle{c: c}
	for _, l := range []string{"clip 10 10 20 20", "rect 0 0 40 40", "click 0 0 40 40 a", "clip 0 0 15 40", "rect 0 0 40 40 color ff0000", "clip 30 0 9 9",
		"rect 0 0 40 40", "unclip", "unclip", "unclip", "click 0 0 5 5 b"} {
		if err := h.line(l); err != nil {
			t.Fatal(l, err)
		}
	}
	if h.line("unclip") == nil {
		t.Error("one unclip too many")
	}
	v := panel.NewCanvas(80, 80)
	if err := new(art).paint(v, h.ops, 2); err != nil {
		t.Fatal(err)
	}
	for _, x := range []struct{ x, y, r, a int }{{19, 30, 0, 0}, {20, 20, 255, 255}, {29, 59, 255, 255}, {31, 59, 0xe8, 255}, {59, 59, 0xe8, 255}, {60, 59, 0, 0}, {30, 60, 0, 0}} {
		if k := 4 * (x.y*80 + x.x); int(v.Pix[k+2]) != x.r || int(v.Pix[k+3]) != x.a {
			t.Error(x, v.Pix[k:k+4])
		}
	}
	for _, x := range []struct {
		x, y float64
		want string
	}{{4, 4, "b"}, {9, 12, ""}, {12, 12, "a"}, {31, 12, ""}} {
		if got := under(h.ops, x.x, x.y); got != x.want {
			t.Error(x, got)
		}
	}
}

// An image that is bad leaves the rest there, and its error gives way.
func TestBadImage(t *testing.T) {
	ops := []op{{kind: "image", w: 9, h: 9, s: `/no "such"`}, {kind: "rect", w: 9, h: 9, color: color.NRGBA{A: 255}, scale: 1}}
	c := panel.NewCanvas(9, 9)
	err := new(art).paint(c, ops, 1)
	if err == nil || !strings.HasPrefix(err.Error(), badImageIs+`"/no \"such\"" "`) || alpha(c, 4, 4) != 255 {
		t.Error(err)
	}
	ops = append(ops, op{kind: "text", s: "a", size: 9, font: "/none.ttf"})
	if err := new(art).paint(c, ops, 1); err == nil || strings.HasPrefix(err.Error(), badImageIs) {
		t.Error(err)
	}
}

func BenchmarkPaint(b *testing.B) {
	var ops []op
	for _, s := range []string{"rect 0 0 600 200 radius 20 color 1b1916d8",
		`path "M21 13 A9 9 0 1 1 11 3 A7 7 0 0 0 21 13 Z" at 20 40 scale 3 width 3`,
		`path "M21 13 A9 9 0 1 1 11 3 A7 7 0 0 0 21 13 Z" at 220 40 scale 3 width 3`,
		`path "M21 13 A9 9 0 1 1 11 3 A7 7 0 0 0 21 13 Z" at 420 40 scale 3 width 3`,
		`text 300 150 "frame 123" size 24 align center`} {
		o, err := parseOp(s)
		if err != nil {
			b.Fatal(err)
		}
		ops = append(ops, o)
	}
	a, c := new(art), panel.NewCanvas(600, 200)
	for b.Loop() {
		a.paint(c, ops, 1)
	}
}

// A rectangle is drawn in parts; it is to look as its outline does.
func TestRect(t *testing.T) {
	for _, o := range []op{
		{x: 3, y: 4, w: 60, h: 50}, {x: 3, y: 4, w: 60, h: 50, radius: 9}, {x: -5, y: -7, w: 200, h: 90, radius: 12.5},
		{x: 3, y: 4, w: 60, h: 50, border: 2}, {x: 3, y: 4, w: 60, h: 50, radius: 10, border: 3},
		{x: 3, y: 4, w: 60, h: 50, radius: 2, border: 8}, {x: 3, y: 4, w: 20, h: 50, radius: 40}, {x: 3, y: 4, w: 4, h: 50, border: 3},
		{x: 1e9, y: 0, w: 5, h: 5}, {x: -1e300, y: 0, w: 1e300, h: 5},
	} {
		for _, k := range []float64{1, 1.5, 2} {
			for _, a := range []uint8{255, 120} {
				o.kind, o.color = "rect", color.NRGBA{200, 100, 30, a}
				got, want := panel.NewCanvas(100, 80), panel.NewCanvas(100, 80)
				for _, c := range []*panel.Canvas{got, want} {
					c.Clear(color.NRGBA{10, 60, 90, 200})
					c.ClearRect(image.Rect(20, 20, 40, 40), color.White)
				}
				if err := new(art).draw(got, &o, k); err != nil {
					t.Fatal(err)
				}
				whole := func(v float64) float64 { return math.Floor(v + 0.5) }
				x0, y0, x1, y1 := whole(o.x*k), whole(o.y*k), whole((o.x+o.w)*k), whole((o.y+o.h)*k)
				l := box(x0, y0, x1-x0, y1-y0, o.radius*k, false)
				if b := max(1, whole(o.border*k)); o.border > 0 && 2*b < x1-x0 && 2*b < y1-y0 {
					l = append(l, box(x0+b, y0+b, x1-x0-2*b, y1-y0-2*b, o.radius*k-b, true)...)
				}
				want.FillIn(around(l, 0), o.color, func(z panel.Path) { fill(l, z) })
				for i := range got.Pix {
					if d := int(got.Pix[i]) - int(want.Pix[i]); d < -2 || d > 2 {
						t.Errorf("%+v, scale %g: at %d %d: %d, want %d", o, k, i/4%100, i/400, got.Pix[i], want.Pix[i])
						break
					}
				}
			}
		}
	}
}

// What line writes, parseOp reads.
func TestLine(t *testing.T) {
	L := lua.NewState()
	defer L.Close()
	h := new(host)
	L.SetGlobal("line", L.NewFunction(func(L *lua.LState) int { n, _ := h.line(L); return n }))
	for in, want := range map[string]string{
		`"rect", nil, {"radius"}, 0, 1, 2.5, -3, 1e6`:                                     `rect 1 2.5 -3 1e+06`,
		`"text", {size=11, font="a b", color=false}, {"color","size","font"}, 3, 1, 2, 7`: `text 1 2 "7" size 11 font "a b"`,
		`"path", {at={1,2.5}, width="3"}, {"at","width"}, 1, 'M "\\\n'`:                   `path "M \"\\ " at 1 2.5 width "3"`,
		`"image", {cover=true}, {"cover"}, 5, 1, 2, 3, 4, "é"`:                            `image 1 2 3 4 "é" cover`,
	} {
		if err := L.DoString("got = line(" + in + ")"); err != nil {
			t.Fatal(err)
		}
		if got := L.GetGlobal("got").String(); got != want {
			t.Errorf("%s: %s, want %s", in, got, want)
		}
	}
}

func BenchmarkBackground(b *testing.B) {
	c := panel.NewCanvas(1334, 736)
	o := op{kind: "rect", w: 1334, h: 736, color: color.NRGBA{27, 25, 22, 216}}
	for b.Loop() {
		new(art).paint(c, []op{o}, 1)
	}
}

// A large window of thin outlines, as in orrery.lua of p9wm-showcase.
func BenchmarkOutlines(b *testing.B) {
	var ops []op
	add := func(f string, a ...any) {
		o, err := parseOp(fmt.Sprintf(f, a...))
		if err != nil {
			b.Fatal(err)
		}
		ops = append(ops, o)
	}
	add("rect 0 0 1000 700 color 0b0f1af4")
	for r := 100; r < 340; r += 30 {
		add(`path "M%d 350 A%d %d 0 1 1 %d 350 A%d %d 0 1 1 %d 350 Z" width 1 color ffffff26`, 500+r, r, r, 500-r, r, r, 500+r)
	}
	for i := range 60 {
		add("line %d %d %d %d width 1.5 color c9a35bc0", 500, 350, 500+5*(i-30), 20+i)
	}
	a, c := new(art), panel.NewCanvas(1000, 700)
	for b.Loop() {
		a.paint(c, ops, 1)
	}
}

// Piece by piece, each a closed outline: what stroke has to look like.
func strokes(l []seg, w float64, z panel.Path) {
	w /= 2
	// pie is at p, from p+d on, clockwise by turn
	pie := func(p, d pt, turn float64) {
		n := max(1, int(math.Ceil(turn*(1+math.Sqrt(w)))))
		z.Move(float32(p.x), float32(p.y))
		for i := 0; i <= n; i++ {
			sin, cos := math.Sincos(turn * float64(i) / float64(n))
			z.Line(float32(p.x+d.x*cos-d.y*sin), float32(p.y+d.x*sin+d.y*cos))
		}
		z.Close()
	}
	side := func(a, b pt) pt { // to the left of the way
		d := b.sub(a)
		return pt{d.y, -d.x}.mul(w / math.Hypot(d.x, d.y))
	}
	all, closed := lines(l)
	for i, ps := range all {
		n := len(ps)
		if n == 1 {
			pie(ps[0], pt{w, 0}, 2*math.Pi)
			continue
		}
		join := func(p, d0, d1 pt) {
			turn := math.Atan2(d0.x*d1.y-d0.y*d1.x, d0.x*d1.x+d0.y*d1.y)
			if turn > 0 {
				pie(p, d0, turn)
			} else if turn < 0 {
				pie(p, d1.mul(-1), -turn)
			}
		}
		first := side(ps[0], ps[1])
		last := first
		for j := 1; j < n; j++ {
			a, b := ps[j-1], ps[j]
			d := side(a, b)
			if j > 1 {
				join(a, last, d)
			}
			for k, p := range []pt{a.add(d), b.add(d), b.sub(d), a.sub(d)} {
				if k == 0 {
					z.Move(float32(p.x), float32(p.y))
				} else {
					z.Line(float32(p.x), float32(p.y))
				}
			}
			z.Close()
			last = d
		}
		if closed[i] {
			join(ps[0], last, first)
		} else {
			pie(ps[n-1], last, math.Pi)
			pie(ps[0], first.mul(-1), math.Pi)
		}
	}
}

func TestStrokeSides(t *testing.T) {
	rnd := rand.New(rand.NewSource(3))
	for n := range 2000 {
		var l []seg
		at := func() pt {
			p := pt{rnd.Float64() * 120, rnd.Float64() * 90}
			if rnd.Intn(3) == 0 { // straight on, and straight back
				p = pt{math.Floor(p.x/40) * 40, 45}
			}
			return p
		}
		for range 1 + rnd.Intn(2) {
			l = append(l, seg{kind: 'M', p: at()})
			for range rnd.Intn(5) {
				if rnd.Intn(2) == 0 {
					l = append(l, seg{kind: 'L', p: at()})
				} else {
					l = append(l, seg{'C', at(), at(), at()})
				}
			}
			if rnd.Intn(2) == 0 {
				l = append(l, seg{kind: 'Z'})
			}
		}
		w := []float64{0.3, 1, 1.5, 4, 30}[rnd.Intn(5)]
		got, want := panel.NewCanvas(120, 90), panel.NewCanvas(120, 90)
		got.Fill(color.White, func(z panel.Path) { stroke(l, w, z) })
		want.Fill(color.White, func(z panel.Path) { strokes(l, w, z) })
		for i := range got.Pix {
			if d := int(got.Pix[i]) - int(want.Pix[i]); d < -4 || d > 4 {
				t.Errorf("%d: %g wide, %+v: at %d %d: %d, want %d", n, w, l, i/4%120, i/480, got.Pix[i], want.Pix[i])
				break
			}
		}
	}
}
