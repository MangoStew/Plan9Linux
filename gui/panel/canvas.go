package panel

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"math"
	"strconv"
	"strings"

	"golang.org/x/image/draw"
	"golang.org/x/image/math/fixed"
)

// Canvas is a picture as p9wm has them: four bytes a pixel, blue, green, red
// and alpha, premultiplied. It is a draw.Image, for what isn't here.
type Canvas struct {
	Pix  []byte
	W, H int
	Clip image.Rectangle // nothing is drawn outside, unless it is empty
}

func NewCanvas(w, h int) *Canvas { return &Canvas{Pix: make([]byte, 4*w*h), W: w, H: h} }

func (c *Canvas) Bounds() image.Rectangle { return image.Rect(0, 0, c.W, c.H) }

// area is where it can be drawn on.
func (c *Canvas) area() image.Rectangle {
	if c.Clip.Empty() {
		return c.Bounds()
	}
	return c.Bounds().Intersect(c.Clip)
}
func (c *Canvas) ColorModel() color.Model { return color.RGBAModel }
func (c *Canvas) At(x, y int) color.Color {
	if !image.Pt(x, y).In(c.Bounds()) {
		return color.RGBA{}
	}
	p := c.Pix[4*(y*c.W+x):]
	return color.RGBA{p[2], p[1], p[0], p[3]}
}
func (c *Canvas) Set(x, y int, v color.Color) {
	if image.Pt(x, y).In(c.area()) {
		k := color.RGBAModel.Convert(v).(color.RGBA)
		p := c.Pix[4*(y*c.W+x):]
		p[0], p[1], p[2], p[3] = k.B, k.G, k.R, k.A
	}
}

// ParseColor reads RRGGBB or RRGGBBAA, with or without a #.
func ParseColor(s string) (color.NRGBA, error) {
	h := strings.TrimPrefix(s, "#")
	if len(h) == 6 {
		h += "ff"
	}
	v, err := strconv.ParseUint(h, 16, 32)
	if len(h) != 8 || err != nil {
		return color.NRGBA{}, fmt.Errorf("bad colour %q (want RRGGBB or RRGGBBAA)", s)
	}
	return color.NRGBA{uint8(v >> 24), uint8(v >> 16), uint8(v >> 8), uint8(v)}, nil
}

// Clear makes all of it k, transparent parts too.
func (c *Canvas) Clear(k color.Color) { c.ClearRect(c.Bounds(), k) }

func (c *Canvas) ClearRect(r image.Rectangle, k color.Color) {
	r = r.Intersect(c.area())
	if r.Empty() {
		return
	}
	v := color.RGBAModel.Convert(k).(color.RGBA)
	line := func(y int) []byte { return c.Pix[4*(y*c.W+r.Min.X) : 4*(y*c.W+r.Max.X)] }
	first := line(r.Min.Y)
	for i := 0; i < len(first); i += 4 {
		first[i], first[i+1], first[i+2], first[i+3] = v.B, v.G, v.R, v.A
	}
	for y := r.Min.Y + 1; y < r.Max.Y; y++ {
		copy(line(y), first)
	}
}

// FillRect is Fill of a rectangle of whole pixels, without the work of an
// outline: a row like the one above is copied.
func (c *Canvas) FillRect(r image.Rectangle, k color.Color) {
	r = r.Intersect(c.area())
	v := color.RGBAModel.Convert(k).(color.RGBA)
	if r.Empty() || v.A == 0 {
		return
	}
	if v.A == 255 {
		c.ClearRect(r, k)
		return
	}
	n := 4 * r.Dx()
	was, now := make([]byte, n), make([]byte, n)
	left := 255 - uint32(v.A)
	mix := func(old uint32, new uint8) uint32 { return uint32(new) + (old*left+127)/255 }
	var old, to uint32
	for y := r.Min.Y; y < r.Max.Y; y++ {
		row := c.Pix[4*(y*c.W+r.Min.X):][:n]
		if y == r.Min.Y || !bytes.Equal(row, was) {
			copy(was, row)
			for x := 0; x < n; x += 4 {
				if o := binary.LittleEndian.Uint32(row[x:]); o != old || x == 0 {
					old = o
					to = mix(o&255, v.B) | mix(o>>8&255, v.G)<<8 | mix(o>>16&255, v.R)<<16 | mix(o>>24, v.A)<<24
				}
				binary.LittleEndian.PutUint32(now[x:], to)
			}
		}
		copy(row, now)
	}
}

// mask lays k over what is there, as much as m says.
func (c *Canvas) mask(m *image.Alpha, at image.Point, k color.Color) {
	l := newLay(k)
	d := at.Sub(m.Rect.Min)
	r := m.Rect.Add(d).Intersect(c.area())
	for y := r.Min.Y; y < r.Max.Y; y++ {
		l.row(c.Pix[4*(y*c.W+r.Min.X):], m.Pix[m.PixOffset(r.Min.X-d.X, y-d.Y):][:r.Dx()])
	}
}

// Path is an outline, in pixels: Move, Line, Cube.
type Path struct {
	z      *raster
	dx, dy float32
}

func (p Path) Move(x, y float32) { p.z.MoveTo(x-p.dx, y-p.dy) }
func (p Path) Line(x, y float32) { p.z.LineTo(x-p.dx, y-p.dy) }
func (p Path) Cube(bx, by, cx, cy, dx, dy float32) {
	p.z.CubeTo(bx-p.dx, by-p.dy, cx-p.dx, cy-p.dy, dx-p.dx, dy-p.dy)
}
func (p Path) Close() { p.z.ClosePath() }

// from is p for outlines whose 0 0 is at o.
func (p Path) from(o image.Point) Path {
	return Path{p.z, p.dx - float32(o.X), p.dy - float32(o.Y)}
}

// Fill lays k over the inside of the path that f makes, smoothly.
func (c *Canvas) Fill(k color.Color, f func(Path)) { c.FillIn(c.Bounds(), k, f) }

// FillIn is Fill of what is in r: faster, if that is small.
func (c *Canvas) FillIn(r image.Rectangle, k color.Color, f func(Path)) {
	r = r.Intersect(c.area())
	if r.Empty() {
		return
	}
	z := newRaster(r.Dx(), r.Dy())
	f(Path{z, float32(r.Min.X), float32(r.Min.Y)})
	z.ClosePath()
	z.draw(c, r.Min, k)
}

// Over lays another canvas over this one, its corner at p.
func (c *Canvas) Over(m *Canvas, p image.Point) {
	r := m.Bounds().Add(p).Intersect(c.area())
	for y := r.Min.Y; y < r.Max.Y; y++ {
		src := m.Pix[4*((y-p.Y)*m.W+r.Min.X-p.X):]
		dst := c.Pix[4*(y*c.W+r.Min.X) : 4*(y*c.W+r.Max.X)]
		for i := 0; i < len(dst); i += 4 {
			left := 255 - uint32(src[i+3])
			for j := i; j < i+4; j++ {
				dst[j] = uint8(min(255, uint32(src[j])+(uint32(dst[j])*left+127)/255))
			}
		}
	}
}

// Rect fills a rectangle, with round corners if rad > 0.
func (c *Canvas) Rect(r image.Rectangle, rad float32, k color.Color) {
	if rad <= 0 {
		c.FillRect(r, k)
		return
	}
	w, h := float32(r.Dx()), float32(r.Dy())
	rad = max(0, min(rad, w/2, h/2))
	const q = 0.5522847 // a quarter circle as a cubic
	b := rad * (1 - q)
	c.FillIn(r, k, func(z Path) {
		z = z.from(r.Min)
		z.Move(rad, 0)
		z.Line(w-rad, 0)
		z.Cube(w-b, 0, w, b, w, rad)
		z.Line(w, h-rad)
		z.Cube(w, h-b, w-b, h, w-rad, h)
		z.Line(rad, h)
		z.Cube(b, h, 0, h-b, 0, h-rad)
		z.Line(0, rad)
		z.Cube(0, b, b, 0, rad, 0)
		z.Close()
	})
}

// Ring draws the outline of the largest circle in the middle of r, w thick.
func (c *Canvas) Ring(r image.Rectangle, w float32, k color.Color) {
	d := min(r.Dx(), r.Dy())
	at := r.Min.Add(image.Pt((r.Dx()-d)/2, (r.Dy()-d)/2))
	c.Border(image.Rectangle{Min: at, Max: at.Add(image.Pt(d, d))}, float32(d)/2, w, k)
}

// Border draws the outline of what Rect fills, w thick, inside r.
func (c *Canvas) Border(r image.Rectangle, rad, w float32, k color.Color) {
	if r.Empty() {
		return
	}
	W, H := float32(r.Dx()), float32(r.Dy())
	// one way round, or the other: a hole
	round := func(z Path, in float32, back bool) {
		const q = 0.5522847
		x0, y0, x1, y1 := in, in, W-in, H-in
		rd := max(0, min(rad-in, (x1-x0)/2, (y1-y0)/2))
		b := rd * (1 - q)
		if back { // mirrored
			x0, x1 = x1, x0
		}
		s := func(v float32) float32 { // toward the middle from x0
			if back {
				return -v
			}
			return v
		}
		z.Move(x0+s(rd), y0)
		z.Line(x1-s(rd), y0)
		z.Cube(x1-s(b), y0, x1, y0+b, x1, y0+rd)
		z.Line(x1, y1-rd)
		z.Cube(x1, y1-b, x1-s(b), y1, x1-s(rd), y1)
		z.Line(x0+s(rd), y1)
		z.Cube(x0+s(b), y1, x0, y1-b, x0, y1-rd)
		z.Line(x0, y0+rd)
		z.Cube(x0, y0+b, x0+s(b), y0, x0+s(rd), y0)
		z.Close()
	}
	c.FillIn(r, k, func(z Path) {
		z = z.from(r.Min)
		round(z, 0, false)
		if 2*w < W && 2*w < H {
			round(z, w, true)
		}
	})
}

// Image lays m over r, scaled.
func (c *Canvas) Image(m image.Image, r image.Rectangle) {
	if !c.shrink(m, r, m.Bounds()) {
		draw.CatmullRom.Scale(c, r, m, m.Bounds(), draw.Over, nil)
	}
}

// Cover is Image without changing the proportions: r is full, and what of m
// doesn't fit in is cut off on both sides.
func (c *Canvas) Cover(m image.Image, r image.Rectangle) {
	b := m.Bounds()
	if r.Empty() || b.Empty() {
		return
	}
	if w := b.Dy() * r.Dx() / r.Dy(); w < b.Dx() {
		b.Min.X += (b.Dx() - w) / 2
		b.Max.X = b.Min.X + max(w, 1)
	} else {
		h := b.Dx() * r.Dy() / r.Dx()
		b.Min.Y += (b.Dy() - h) / 2
		b.Max.Y = b.Min.Y + max(h, 1)
	}
	if !c.shrink(m, r, b) {
		draw.CatmullRom.Scale(c, r, m, b, draw.Over, nil)
	}
}

// Text writes s with its baseline at y, and gives the x after it.
func (c *Canvas) Text(x, y float64, s string, f *Font, k color.Color) float64 {
	return f.each(s, func(g glyph, at float64) {
		if p := g.pic; p != nil {
			at := image.Pt(int(math.Round(x+at))+p.x, int(math.Round(y))+p.y)
			draw.Draw(c, p.m.Rect.Add(at), p.m, image.Point{}, draw.Over)
			return
		}
		dot := fixed.Point26_6{X: fixed.Int26_6((x + at) * 64), Y: fixed.Int26_6(y * 64)}
		r, m, mp, _, ok := g.face.Glyph(dot, g.r)
		if a, is := m.(*image.Alpha); ok && is && !r.Empty() {
			sub := *a
			sub.Rect = image.Rectangle{mp, mp.Add(r.Size())}
			sub.Pix = a.Pix[a.PixOffset(mp.X, mp.Y):]
			c.mask(&sub, r.Min, k)
		}
	}) + x
}
