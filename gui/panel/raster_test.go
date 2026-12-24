package panel

import (
	"image"
	"image/color"
	"image/draw"
	"math"
	"math/rand"
	"testing"

	"golang.org/x/image/vector"
)

// Outlines inside the canvas are as x/image/vector has them; and what is cut
// off at its edges changes nothing of the rest.
func TestRaster(t *testing.T) {
	const edge = 64
	rnd := rand.New(rand.NewSource(1))
	for n := range 3000 {
		w, h := 1+rnd.Intn(150), 1+rnd.Intn(60)
		cut := n%2 == 1
		at := func() (float32, float32) {
			p := func(n int) float32 {
				v := rnd.Float64() * float64(n)
				if cut {
					v = rnd.Float64()*float64(n+2*edge) - edge
				}
				if rnd.Intn(4) == 0 {
					v = math.Floor(v)
				}
				return float32(v)
			}
			return p(w), p(h)
		}
		var l [][6]float32
		var kinds []byte
		for range 1 + rnd.Intn(3) {
			for i := range 2 + rnd.Intn(6) {
				var s [6]float32
				for j := 0; j < 6; j += 2 {
					s[j], s[j+1] = at()
				}
				kind := byte('M')
				if i > 0 {
					kind = "LC"[rnd.Intn(2)]
				}
				l, kinds = append(l, s), append(kinds, kind)
			}
		}
		k := color.NRGBA{250, 100, 20, []uint8{255, 90}[rnd.Intn(2)]}
		draws := func(c *Canvas, o float32) {
			c.Clear(color.NRGBA{10, 60, 90, 200})
			c.Fill(k, func(p Path) {
				for i, s := range l {
					for j := range s {
						s[j] += o
					}
					switch kinds[i] {
					case 'M':
						p.Close()
						p.Move(s[0], s[1])
					case 'L':
						p.Line(s[0], s[1])
					case 'C':
						p.Cube(s[0], s[1], s[2], s[3], s[4], s[5])
					}
				}
			})
		}
		const most = 2
		got, want := NewCanvas(w, h), NewCanvas(w, h)
		draws(got, 0)
		if cut {
			all := NewCanvas(w+2*edge, h+2*edge)
			draws(all, edge)
			for y := range h {
				copy(want.Pix[4*y*w:][:4*w], all.Pix[4*((y+edge)*all.W+edge):])
			}
		} else {
			z := vector.NewRasterizer(w+512, h) // smaller ones reckon in 1/512 of a pixel
			z.DrawOp = draw.Src
			for i, s := range l {
				switch kinds[i] {
				case 'M':
					z.ClosePath()
					z.MoveTo(s[0], s[1])
				case 'L':
					z.LineTo(s[0], s[1])
				case 'C':
					z.CubeTo(s[0], s[1], s[2], s[3], s[4], s[5])
				}
			}
			z.ClosePath()
			m := image.NewAlpha(image.Rect(0, 0, w, h))
			z.Draw(m, m.Rect, image.Opaque, image.Point{})
			want.Clear(color.NRGBA{10, 60, 90, 200})
			want.mask(m, image.Point{}, k)
		}
		for i := range got.Pix {
			if d := int(got.Pix[i]) - int(want.Pix[i]); d < -most || d > most {
				t.Errorf("%d, cut %v: %dx%d: at %d %d: %d, want %d", n, cut, w, h, i/4%w, i/4/w, got.Pix[i], want.Pix[i])
				break
			}
		}
	}
	z := newRaster(200, 200)
	for i, v := range z.cells {
		if v != 0 {
			t.Fatalf("cell %d is %g after use", i, v)
		}
	}
	for i, v := range z.touch {
		if v != 0 {
			t.Fatalf("block %d is marked after use", i)
		}
	}
}

// Whatever the numbers, it ends, and stays in its memory.
func TestRasterFar(t *testing.T) {
	inf, nan := float32(math.Inf(1)), float32(math.NaN())
	l := []float32{0, 1, 16, 15.999999, 32, 33, -1, 1e9, -1e9, 1e38, inf, -inf, nan, 0.5, 31.99999}
	rnd := rand.New(rand.NewSource(2))
	v := func() float32 { return l[rnd.Intn(len(l))] }
	for range 20000 {
		c := NewCanvas(1+rnd.Intn(33), 1+rnd.Intn(33))
		c.Fill(color.White, func(p Path) {
			p.Move(v(), v())
			p.Line(v(), v())
			p.Cube(v(), v(), v(), v(), v(), v())
			p.Line(v(), v())
		})
	}
}

func BenchmarkRing(b *testing.B) {
	c := NewCanvas(1000, 700)
	for b.Loop() {
		c.Ring(c.Bounds(), 1.5, color.NRGBA{200, 160, 90, 190})
	}
}
