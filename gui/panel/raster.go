package panel

import (
	"encoding/binary"
	"image"
	"image/color"
	"math"
	"math/bits"
	"sync"
)

// raster fills outlines, as golang.org/x/image/vector does (each edge adds to
// a cell how much it covers there, and the sum along a row is what is inside),
// but it knows which cells have an edge. What is between them is all the same,
// so a large thin ring costs its line and not the square around it.
type raster struct {
	w, h   int
	stride int       // cells to a row, whole blocks; more than w
	words  int       // of touched, to a row
	cells  []float32 // all 0 between uses, as is touched
	touch  []uint64  // a bit for each block
	pen    [2]float64
	first  [2]float64
}

const block = 8 // cells

var rasters = sync.Pool{New: func() any { return new(raster) }}

// newRaster gives one for w by h pixels; draw gives it back.
func newRaster(w, h int) *raster {
	z := rasters.Get().(*raster)
	z.w, z.h = w, h
	z.stride = (w + block) / block * block // an edge at w touches that cell
	z.words = (z.stride/block + 63) / 64
	if n := z.stride * h; n > len(z.cells) {
		z.cells = make([]float32, n)
	}
	if n := z.words * h; n > len(z.touch) {
		z.touch = make([]uint64, n)
	}
	z.pen, z.first = [2]float64{}, [2]float64{}
	return z
}

// near keeps a coordinate to what can be reckoned with; NaN too.
func near(v float32) float64 {
	const far = 1e7
	if !(v > -far) {
		return -far
	}
	return math.Min(float64(v), far)
}

func (z *raster) MoveTo(x, y float32) {
	z.first = [2]float64{near(x), near(y)}
	z.pen = z.first
}

func (z *raster) LineTo(x, y float32) { z.line(near(x), near(y)) }

func (z *raster) ClosePath() { z.line(z.first[0], z.first[1]) }

func (z *raster) CubeTo(bx, by, cx, cy, dx, dy float32) {
	a, b, c, d := z.pen, [2]float64{near(bx), near(by)}, [2]float64{near(cx), near(cy)}, [2]float64{near(dx), near(dy)}
	bend := func(b [2]float64) float64 {
		x, y := a[0]-2*b[0]+d[0], a[1]-2*b[1]+d[1]
		return x*x + y*y
	}
	if dev := max(bend(b), bend(c)); dev >= 0.333 {
		n := 1 + int(math.Sqrt(math.Sqrt(3*dev)))
		for i := 1; i < n; i++ {
			t := float64(i) / float64(n)
			s := 1 - t
			k0, k1, k2, k3 := s*s*s, 3*s*s*t, 3*s*t*t, t*t*t
			z.line(k0*a[0]+k1*b[0]+k2*c[0]+k3*d[0], k0*a[1]+k1*b[1]+k2*c[1]+k3*d[1])
		}
	}
	z.line(d[0], d[1])
}

func (z *raster) line(bx, by float64) {
	ax, ay := z.pen[0], z.pen[1]
	z.pen = [2]float64{bx, by}
	way := 1.0
	if ay > by {
		way = -1
		ax, ay, bx, by = bx, by, ax, ay
	}
	if ay == by || by <= 0 || ay >= float64(z.h) {
		return
	}
	slope := (bx - ax) / (by - ay)
	y0, y1 := max(ay, 0), min(by, float64(z.h))
	W := float64(z.w)
	x := ax + (y0-ay)*slope
	for y := int(y0); y < z.h && float64(y) < y1; y++ {
		dy := min(float64(y+1), y1) - max(float64(y), y0)
		x0, x1 := x, x+dy*slope
		x = x1
		if x0 > x1 {
			x0, x1 = x1, x0
		}
		d := dy * way
		if x0 >= W { // all that it covers is further right
			continue
		}
		row := z.cells[y*z.stride:][:z.stride]
		touch := z.touch[y*z.words:][:z.words]
		if x0 < 0 { // that part covers whole rows
			out := d
			if x1 > 0 {
				out = d * -x0 / (x1 - x0)
			}
			row[0] += float32(out)
			touch[0] |= 1
			if x1 <= 0 {
				continue
			}
			d -= out
			x0 = 0
		}
		if x1 > W {
			d *= (W - x0) / (x1 - x0)
			x1 = W
		}
		i := int(x0)
		n := int(math.Ceil(x1)) - i // cells
		f := x0 - float64(i)
		if n <= 1 {
			n = 1
			right := d * ((x0+x1)/2 - float64(i))
			row[i] += float32(d - right)
			row[i+1] += float32(right)
		} else {
			// in is what it covers of a cell; the next has the rest
			s := 1 / (x1 - x0)
			g := x1 - float64(i+n-1)
			in := s * (1 - f) * (1 - f) / 2
			row[i] += float32(d * in)
			sum := in
			for j := 1; j < n; j++ {
				all := s * (float64(j) + 0.5 - f) // of cell j, so far
				if j == n-1 {
					all = 1 - s*g*g/2
				}
				row[i+j] += float32(d * (all - sum))
				sum = all
			}
			row[i+n] += float32(d * (1 - sum))
		}
		for b := i / block; b <= (i+n)/block; b++ {
			touch[b/64] |= 1 << (b % 64)
		}
	}
}

// draw lays k over what is inside, on c from at on, which has to have room.
func (z *raster) draw(c *Canvas, at image.Point, k color.Color) {
	l := newLay(k)
	var some [block]uint8
	for y := range z.h {
		touch := z.touch[y*z.words:][:z.words]
		dst := c.Pix[4*((at.Y+y)*c.W+at.X):][:4*z.w]
		row := z.cells[y*z.stride:][:z.stride]
		var sum float32
		done := 0 // cells
		for i := range touch {
			for t := touch[i]; t != 0; t &= t - 1 {
				from := (i*64 + bits.TrailingZeros64(t)) * block
				if a := cover(sum); a != 0 && from > done {
					l.run(dst[4*done:4*from], a)
				}
				cells := row[from:][:block]
				a := cover(sum)
				for j, v := range cells {
					if v != 0 {
						sum += v
						a = cover(sum)
					}
					some[j] = a
				}
				clear(cells)
				if from < z.w {
					l.row(dst[4*from:], some[:min(block, z.w-from)])
				}
				done = from + block
			}
			touch[i] = 0
		}
		if a := cover(sum); a != 0 && done < z.w {
			l.run(dst[4*done:], a)
		}
	}
	rasters.Put(z)
}

func cover(v float32) uint8 {
	if v < 0 {
		v = -v
	}
	if v > 1 {
		v = 1
	}
	return uint8(uint32(v*0xFFFF) >> 8)
}

// lay puts a colour over pixels, as much as a (0 to 255) says. Most pixels
// are as the one before: the same a, over the same. That one's result does,
// and is what makes this fast enough.
type lay struct {
	v           color.RGBA
	a, old, now uint32
}

func newLay(k color.Color) lay { return lay{v: color.RGBAModel.Convert(k).(color.RGBA)} }

func (l *lay) mix(a, o uint32) {
	v := l.v
	l.a, l.old = a, o
	left := 255*255 - uint32(v.A)*a // what is there still counts for
	mix := func(old, new uint32) uint32 {
		return (new*a*255 + old*left + 255*255/2) / (255 * 255)
	}
	l.now = mix(o&255, uint32(v.B)) | mix(o>>8&255, uint32(v.G))<<8 | mix(o>>16&255, uint32(v.R))<<16 | mix(o>>24, uint32(v.A))<<24
}

func (l *lay) row(dst []byte, src []uint8) {
	for x, a := range src {
		if a == 0 {
			continue
		}
		p := dst[4*x : 4*x+4 : 4*x+4]
		if o := binary.LittleEndian.Uint32(p); uint32(a) != l.a || o != l.old {
			l.mix(uint32(a), o)
		}
		binary.LittleEndian.PutUint32(p, l.now)
	}
}

func (l *lay) run(dst []byte, a uint8) {
	if a == 255 && l.v.A == 255 { // nothing is left of what was there
		l.mix(255, 0)
		for ; len(dst) >= 4; dst = dst[4:] {
			binary.LittleEndian.PutUint32(dst, l.now)
		}
		return
	}
	for ; len(dst) >= 4; dst = dst[4:] {
		if o := binary.LittleEndian.Uint32(dst); uint32(a) != l.a || o != l.old {
			l.mix(uint32(a), o)
		}
		binary.LittleEndian.PutUint32(dst, l.now)
	}
}
