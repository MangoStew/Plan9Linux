package panel

import (
	"image"
	"image/color"
	"testing"
)

func (c *Canvas) px(x, y int) [4]byte { return [4]byte(c.Pix[4*(y*c.W+x):]) }

func TestBlend(t *testing.T) {
	c := NewCanvas(20, 20)
	c.Rect(c.Bounds(), 6, color.NRGBA{255, 0, 0, 128})
	if p := c.px(10, 10); p != [4]byte{0, 0, 128, 128} {
		t.Errorf("inside: %v", p) // premultiplied, blue first
	}
	if p := c.px(0, 0); p != [4]byte{} {
		t.Errorf("corner: %v", p)
	}
	c.Rect(image.Rect(5, 5, 15, 15), 0, color.White)
	if p := c.px(5, 5); p != [4]byte{255, 255, 255, 255} {
		t.Errorf("white: %v", p)
	}
	c.Rect(image.Rect(-5, -5, 40, 40), 0, color.Black) // beyond the edges
	if p := c.px(19, 19); p != [4]byte{0, 0, 0, 255} {
		t.Errorf("black: %v", p)
	}
}

func TestText(t *testing.T) {
	t.Setenv("PATH", "") // no fontconfig: Go's font
	f, err := OpenFont("sans", 16)
	if err != nil {
		t.Fatal(err)
	}
	if f.Ascent < 10 || f.Descent < 2 || f.Width("ii") >= f.Width("WW") {
		t.Errorf("%v %v %v %v", f.Ascent, f.Descent, f.Width("ii"), f.Width("WW"))
	}
	c := NewCanvas(60, 20)
	if x := c.Text(2, 15, "HI", f, color.White); x != 2+f.Width("HI") {
		t.Error("text and its width differ")
	}
	full := 0
	for i := 3; i < len(c.Pix); i += 4 {
		if c.Pix[i] == 255 {
			full++
		}
	}
	if full < 15 { // no hinting: most are partly covered
		t.Errorf("%d solid pixels", full)
	}
	if s := f.Fit("a long line of text", 60); f.Width(s) > 60 || len(s) < 5 {
		t.Errorf("fit: %q", s)
	}
	if s := f.Fit("W", 1); s != "" {
		t.Errorf("fit in nothing: %q", s)
	}
}

func TestRing(t *testing.T) {
	c := &Canvas{Pix: make([]byte, 20*20*4), W: 20, H: 20}
	c.Ring(c.Bounds(), 3, color.White)
	for _, p := range []struct{ x, y, a int }{{10, 1, 255}, {1, 10, 255}, {18, 10, 255}, {10, 10, 0}, {10, 5, 0}, {0, 0, 0}} {
		if a := int(c.Pix[4*(p.y*c.W+p.x)+3]); a != p.a {
			t.Errorf("%d,%d: alpha %d, want %d", p.x, p.y, a, p.a)
		}
	}
}

func TestBorder(t *testing.T) {
	c := NewCanvas(40, 20)
	c.Border(c.Bounds(), 6, 2, color.White)
	for _, p := range []struct{ x, y, a int }{{20, 0, 255}, {20, 1, 255}, {20, 2, 0}, {0, 10, 255}, {39, 10, 255}, {37, 10, 0}, {20, 19, 255}, {0, 0, 0}, {39, 19, 0}, {20, 10, 0}} {
		if a := int(c.px(p.x, p.y)[3]); a != p.a {
			t.Errorf("%d,%d: alpha %d, want %d", p.x, p.y, a, p.a)
		}
	}
}

func TestColor(t *testing.T) {
	if c, err := ParseColor("#11223344"); err != nil || c != (color.NRGBA{0x11, 0x22, 0x33, 0x44}) {
		t.Error(c, err)
	}
	for _, s := range []string{"", "123", "gggggg", "-12345"} {
		if _, err := ParseColor(s); err == nil {
			t.Errorf("%q", s)
		}
	}
}

func TestKern(t *testing.T) {
	f, err := OpenFont("sans", 16)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"Te", "AV", "To"} { // closer, but not over each other
		apart := f.Width(s[:1]) + f.Width(s[1:])
		if w := f.Width(s); w > apart || w < apart-4 {
			t.Errorf("%s: %.1f wide, %.1f apart", s, w, apart)
		}
	}
}
