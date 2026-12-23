package main

import (
	"context"
	"math"
	"math/rand"
	"strings"
	"testing"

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
		if keyName(r) != s {
			t.Error(r, keyName(r), s)
		}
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
