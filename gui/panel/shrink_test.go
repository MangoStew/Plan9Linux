package panel

import (
	"image"
	"image/color"
	"math"
	"testing"

	"golang.org/x/image/draw"
)

// photo is smooth, with something in it to see where things are.
func photo(set func(x, y int, r, g, b uint8), w, h int) {
	for y := range h {
		for x := range w {
			f := func(k float64) uint8 {
				return uint8(128 + 100*math.Sin(float64(x)/k)*math.Cos(float64(y)/(k+7)))
			}
			set(x, y, f(40), f(55), f(70))
		}
	}
}

func TestShrink(t *testing.T) {
	const w, h = 801, 603
	rgb := image.NewRGBA(image.Rect(0, 0, w, h))
	photo(func(x, y int, r, g, b uint8) { rgb.SetRGBA(x, y, color.RGBA{r, g, b, 255}) }, w, h)
	pics := map[string]image.Image{"rgba": rgb}
	for _, s := range []image.YCbCrSubsampleRatio{image.YCbCrSubsampleRatio444, image.YCbCrSubsampleRatio422, image.YCbCrSubsampleRatio420, image.YCbCrSubsampleRatio440} {
		m := image.NewYCbCr(rgb.Rect, s)
		photo(func(x, y int, r, g, b uint8) {
			i, j := m.YOffset(x, y), m.COffset(x, y)
			m.Y[i], m.Cb[j], m.Cr[j] = color.RGBToYCbCr(r, g, b)
		}, w, h)
		pics[s.String()] = m
	}
	for name, m := range pics {
		for _, r := range []image.Rectangle{image.Rect(0, 0, 267, 201), image.Rect(10, 5, 110, 25), image.Rect(3, 3, 4, 200), image.Rect(0, 0, 500, 300)} {
			for _, b := range []image.Rectangle{m.Bounds(), image.Rect(31, 0, 801, 599)} {
				if 2*b.Dx() < 3*r.Dx() {
					continue
				}
				got, want := NewCanvas(500, 300), NewCanvas(500, 300)
				if !got.shrink(m, r, b) {
					t.Fatal(name, r, "not taken")
				}
				draw.CatmullRom.Scale(want, r, m, b, draw.Over, nil)
				worst := 0
				for i := range got.Pix {
					worst = max(worst, int(got.Pix[i])-int(want.Pix[i]), int(want.Pix[i])-int(got.Pix[i]))
				}
				if worst > 9 {
					t.Errorf("%s %v of %v: %d off", name, r, b, worst)
				}
			}
		}
	}
	// what it leaves to the other
	if c := NewCanvas(500, 300); c.shrink(rgb, image.Rect(0, 0, 500, 500), rgb.Rect) || c.shrink(rgb, image.Rect(0, 0, 600, 100), rgb.Rect) {
		t.Error("taken")
	}
	rgb.Pix[3] = 0
	if NewCanvas(500, 300).shrink(rgb, image.Rect(0, 0, 50, 50), rgb.Rect) {
		t.Error("taken, though it isn't opaque")
	}
}
