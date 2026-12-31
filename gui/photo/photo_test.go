package photo

import (
	"fmt"
	"image"
	"testing"
)

// What is sent of a gradient, in any place and size, looks as it did.
func TestBothWays(t *testing.T) {
	const W, H = 500, 450
	pix := make([]byte, 4*W*H)
	for y := range H {
		for x := range W {
			p := pix[4*(y*W+x):]
			p[0], p[1], p[2], p[3] = byte(x/2), byte(y/2), byte(255-(x+y)/4), 0x55
		}
	}
	for _, r := range []image.Rectangle{image.Rect(0, 0, W, H), image.Rect(3, 7, 4, 8), image.Rect(64, 128, 499, 321)} {
		b, err := Records(pix, 4*W, r, 90)
		if err != nil {
			t.Fatal(err)
		}
		if r.Dy() > 100 && len(b) > 4*r.Dx()*r.Dy()/20 {
			t.Errorf("%v: %d bytes", r, len(b))
		}
		at := r.Min.Y
		for len(b) > 0 {
			var kind string
			var q image.Rectangle
			var n int
			if _, err := fmt.Sscan(string(b[:72]), &kind, &q.Min.X, &q.Min.Y, &q.Max.X, &q.Max.Y, &n); err != nil || kind != "jpeg" {
				t.Fatal(kind, err)
			}
			if q.Min.Y != at || q.Min.X != r.Min.X || q.Max.X != r.Max.X {
				t.Fatal("where?", q)
			}
			at = q.Max.Y
			got, err := Decode(b[72:72+n], q.Dx(), q.Dy())
			if err != nil {
				t.Fatal(err)
			}
			b = b[72+n:]
			for i := range got {
				if i%4 == 3 {
					continue
				}
				was := pix[4*((q.Min.Y+i/4/q.Dx())*W+q.Min.X+i/4%q.Dx())+i%4]
				if d := int(got[i]) - int(was); d < -12 || d > 12 {
					t.Fatalf("%v: byte %d is %d, was %d", q, i, got[i], was)
				}
			}
		}
		if at != r.Max.Y {
			t.Error("not all of it", r, at)
		}
	}
	if _, err := Decode([]byte("no jpeg"), 1, 1); err == nil {
		t.Error("no error")
	}
}
