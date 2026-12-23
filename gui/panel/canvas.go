package panel

import (
	"fmt"
	"image"
	"image/color"
	"strconv"
	"strings"

	"golang.org/x/image/draw"
	"golang.org/x/image/math/fixed"
	"golang.org/x/image/vector"
)

// Canvas is a picture as p9wm has them: four bytes a pixel, blue, green, red
// and alpha, premultiplied. It is a draw.Image, for what isn't here.
type Canvas struct {
	Pix  []byte
	W, H int
}

func NewCanvas(w, h int) *Canvas { return &Canvas{make([]byte, 4*w*h), w, h} }

func (c *Canvas) Bounds() image.Rectangle { return image.Rect(0, 0, c.W, c.H) }
func (c *Canvas) ColorModel() color.Model { return color.RGBAModel }
func (c *Canvas) At(x, y int) color.Color {
	if !image.Pt(x, y).In(c.Bounds()) {
		return color.RGBA{}
	}
	p := c.Pix[4*(y*c.W+x):]
	return color.RGBA{p[2], p[1], p[0], p[3]}
}
func (c *Canvas) Set(x, y int, v color.Color) {
	if image.Pt(x, y).In(c.Bounds()) {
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
	r = r.Intersect(c.Bounds())
	v := color.RGBAModel.Convert(k).(color.RGBA)
	for y := r.Min.Y; y < r.Max.Y; y++ {
		row := c.Pix[4*(y*c.W+r.Min.X) : 4*(y*c.W+r.Max.X)]
		for i := 0; i < len(row); i += 4 {
			row[i], row[i+1], row[i+2], row[i+3] = v.B, v.G, v.R, v.A
		}
	}
}

// mask lays k over what is there, as much as a (0 to 255) says.
func (c *Canvas) mask(m *image.Alpha, at image.Point, k color.Color) {
	v := color.RGBAModel.Convert(k).(color.RGBA)
	d := at.Sub(m.Rect.Min)
	r := m.Rect.Add(d).Intersect(c.Bounds())
	for y := r.Min.Y; y < r.Max.Y; y++ {
		src := m.Pix[m.PixOffset(r.Min.X-d.X, y-d.Y):]
		dst := c.Pix[4*(y*c.W+r.Min.X):]
		for x := 0; x < r.Dx(); x++ {
			a := uint32(src[x])
			if a == 0 {
				continue
			}
			p := dst[4*x : 4*x+4]
			left := 255*255 - uint32(v.A)*a // what is there still counts for
			mix := func(old, new uint8) uint8 {
				return uint8((uint32(new)*a*255 + uint32(old)*left + 255*255/2) / (255 * 255))
			}
			p[0], p[1], p[2], p[3] = mix(p[0], v.B), mix(p[1], v.G), mix(p[2], v.R), mix(p[3], v.A)
		}
	}
}

// Path is an outline, in pixels: Move, Line, Cube.
type Path struct{ z *vector.Rasterizer }

func (p Path) Move(x, y float32)                   { p.z.MoveTo(x, y) }
func (p Path) Line(x, y float32)                   { p.z.LineTo(x, y) }
func (p Path) Cube(bx, by, cx, cy, dx, dy float32) { p.z.CubeTo(bx, by, cx, cy, dx, dy) }
func (p Path) Close()                              { p.z.ClosePath() }

// Fill lays k over the inside of the path that f makes, smoothly.
func (c *Canvas) Fill(k color.Color, f func(Path)) {
	z := vector.NewRasterizer(c.W, c.H)
	z.DrawOp = draw.Src
	f(Path{z})
	z.ClosePath()
	m := image.NewAlpha(c.Bounds())
	z.Draw(m, m.Rect, image.Opaque, image.Point{})
	c.mask(m, image.Point{}, k)
}

// Rect fills a rectangle, with round corners if rad > 0.
func (c *Canvas) Rect(r image.Rectangle, rad float32, k color.Color) {
	if r.Empty() {
		return
	}
	w, h := float32(r.Dx()), float32(r.Dy())
	rad = max(0, min(rad, w/2, h/2))
	const q = 0.5522847 // a quarter circle as a cubic
	z := vector.NewRasterizer(r.Dx(), r.Dy())
	z.DrawOp = draw.Src
	b := rad * (1 - q)
	z.MoveTo(rad, 0)
	z.LineTo(w-rad, 0)
	z.CubeTo(w-b, 0, w, b, w, rad)
	z.LineTo(w, h-rad)
	z.CubeTo(w, h-b, w-b, h, w-rad, h)
	z.LineTo(rad, h)
	z.CubeTo(b, h, 0, h-b, 0, h-rad)
	z.LineTo(0, rad)
	z.CubeTo(0, b, b, 0, rad, 0)
	z.ClosePath()
	m := image.NewAlpha(image.Rect(0, 0, r.Dx(), r.Dy()))
	z.Draw(m, m.Rect, image.Opaque, image.Point{})
	c.mask(m, r.Min, k)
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
	z := vector.NewRasterizer(r.Dx(), r.Dy())
	z.DrawOp = draw.Src
	// one way round, or the other: a hole
	round := func(in float32, back bool) {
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
		z.MoveTo(x0+s(rd), y0)
		z.LineTo(x1-s(rd), y0)
		z.CubeTo(x1-s(b), y0, x1, y0+b, x1, y0+rd)
		z.LineTo(x1, y1-rd)
		z.CubeTo(x1, y1-b, x1-s(b), y1, x1-s(rd), y1)
		z.LineTo(x0+s(rd), y1)
		z.CubeTo(x0+s(b), y1, x0, y1-b, x0, y1-rd)
		z.LineTo(x0, y0+rd)
		z.CubeTo(x0, y0+b, x0+s(b), y0, x0+s(rd), y0)
		z.ClosePath()
	}
	round(0, false)
	if 2*w < W && 2*w < H {
		round(w, true)
	}
	a := image.NewAlpha(image.Rect(0, 0, r.Dx(), r.Dy()))
	z.Draw(a, a.Rect, image.Opaque, image.Point{})
	c.mask(a, r.Min, k)
}

// Image lays m over r, scaled.
func (c *Canvas) Image(m image.Image, r image.Rectangle) {
	draw.CatmullRom.Scale(c, r, m, m.Bounds(), draw.Over, nil)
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
	draw.CatmullRom.Scale(c, r, m, b, draw.Over, nil)
}

// Text writes s with its baseline at y, and gives the x after it.
func (c *Canvas) Text(x, y float64, s string, f *Font, k color.Color) float64 {
	return f.each(s, func(g glyph, at float64) {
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
