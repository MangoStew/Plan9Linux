package panel

import (
	"image"
	"image/color"
	"math"
	"sync"
)

// plane is one colour of a picture: a byte each step, stride to a row.
type plane struct {
	pix          []byte
	step, stride int
}

// shrink puts the part of p in x0 to x1, y0 to y1 into w by h bytes: each is
// the mean of what it covers. A row at a time, so it needs no room.
func (p plane) shrink(w, h int, x0, y0, x1, y1 float64) []byte {
	const one = 256
	// span gives the i-th of n parts of a to b: samples from..to-1, the
	// first and the last of them only in part.
	type span struct {
		from, to    int
		first, last uint32
		all         uint64
	}
	spans := func(n int, a, b float64) []span {
		l := make([]span, n)
		at := func(i int) int { return int(math.Round((a + (b-a)*float64(i)/float64(n)) * one)) }
		for i := range l {
			s, e := at(i), at(i+1)
			e = max(e, s+1)
			v := span{from: s / one, to: (e + one - 1) / one, all: uint64(e - s)}
			v.first = uint32(min((v.from+1)*one, e) - s)
			v.last = uint32(e - (v.to-1)*one)
			l[i] = v
		}
		return l
	}
	cols, rows := spans(w, x0, x1), spans(h, y0, y1)
	out := make([]byte, w*h)
	line, sum := make([]uint32, w), make([]uint64, w)
	have := -1 // the row that line is of
	for y, r := range rows {
		clear(sum)
		for sy := r.from; sy < r.to; sy++ {
			if sy != have {
				have = sy
				row := p.pix[sy*p.stride:]
				for x := range cols {
					c := &cols[x]
					v := uint32(row[c.from*p.step]) * c.first
					if c.to-1 > c.from {
						mid := uint32(0)
						for i := c.from + 1; i < c.to-1; i++ {
							mid += uint32(row[i*p.step])
						}
						v += mid*one + uint32(row[(c.to-1)*p.step])*c.last
					}
					line[x] = v
				}
			}
			k := uint64(one)
			if sy == r.from {
				k = uint64(r.first)
			} else if sy == r.to-1 {
				k = uint64(r.last)
			}
			for x, v := range line {
				sum[x] += uint64(v) * k
			}
		}
		for x, v := range sum {
			n := cols[x].all * r.all
			out[y*w+x] = uint8((v + n/2) / n)
		}
	}
	return out
}

// shrink is Image for the part b of a photograph that is much larger than r:
// many times faster than the general way, which also takes a hundred
// megabytes for a large one. False: it isn't for this one.
func (c *Canvas) shrink(m image.Image, r, b image.Rectangle) bool {
	if r.Empty() || !r.In(c.Bounds()) || 2*b.Dx() < 3*r.Dx() || 2*b.Dy() < 3*r.Dy() || !b.In(m.Bounds()) || m.Bounds().Min != (image.Point{}) {
		return false
	}
	var planes [3]plane
	sx, sy := 1.0, 1.0 // of the last two
	ycc := false
	switch m := m.(type) {
	case *image.YCbCr:
		switch m.SubsampleRatio {
		case image.YCbCrSubsampleRatio444:
		case image.YCbCrSubsampleRatio422:
			sx = 2
		case image.YCbCrSubsampleRatio420:
			sx, sy = 2, 2
		case image.YCbCrSubsampleRatio440:
			sy = 2
		default:
			return false
		}
		ycc = true
		planes = [3]plane{{m.Y, 1, m.YStride}, {m.Cb, 1, m.CStride}, {m.Cr, 1, m.CStride}}
	case *image.RGBA:
		if !m.Opaque() {
			return false
		}
		for i := range planes {
			planes[i] = plane{m.Pix[i:], 4, m.Stride}
		}
	default:
		return false
	}
	var got [3][]byte
	var wg sync.WaitGroup
	for i, p := range planes {
		kx, ky := sx, sy
		if i == 0 {
			kx, ky = 1, 1
		}
		wg.Go(func() {
			got[i] = p.shrink(r.Dx(), r.Dy(), float64(b.Min.X)/kx, float64(b.Min.Y)/ky, float64(b.Max.X)/kx, float64(b.Max.Y)/ky)
		})
	}
	wg.Wait()
	for y := range r.Dy() {
		dst := c.Pix[4*((r.Min.Y+y)*c.W+r.Min.X):]
		for x := range r.Dx() {
			i := y*r.Dx() + x
			v0, v1, v2 := got[0][i], got[1][i], got[2][i]
			if ycc {
				v0, v1, v2 = color.YCbCrToRGB(v0, v1, v2)
			}
			d := dst[4*x : 4*x+4]
			d[0], d[1], d[2], d[3] = v2, v1, v0, 255
		}
	}
	return true
}
