package panel

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/png"
	"io"
	"math"

	"golang.org/x/image/draw"
)

// pictures are the glyphs of a font that has them as png pictures, as Noto
// Color Emoji: its tables CBLC, which says where, and CBDT. sfnt knows such a
// font's characters and widths, but not these. Glyphs made of several
// characters, as flags are, come apart.
type pictures struct {
	r    io.ReaderAt
	data int64 // CBDT
	ppem float64
	ids  []pictureRange
}

type pictureRange struct {
	first, last   int
	format, image uint16
	at            uint32 // in data
	table         int64  // of offsets, in the file
}

// newPictures is nil if the font has none, or not as this can read them.
func newPictures(r io.ReaderAt) *pictures {
	b := func(at int64, n int) []byte { // zeros, where there is nothing
		p := make([]byte, n)
		if _, err := r.ReadAt(p, at); err != nil {
			clear(p)
		}
		return p
	}
	be := binary.BigEndian
	n := int(be.Uint16(b(4, 2)))
	var loc, data int64
	for i := range min(n, 100) {
		t := b(12+16*int64(i), 16)
		switch string(t[:4]) {
		case "CBLC":
			loc = int64(be.Uint32(t[8:]))
		case "CBDT":
			data = int64(be.Uint32(t[8:]))
		}
	}
	if loc == 0 || data == 0 {
		return nil
	}
	var best []byte // the largest strike
	for i := range min(be.Uint32(b(loc+4, 4)), 50) {
		if s := b(loc+8+48*int64(i), 48); best == nil || s[45] > best[45] {
			best = s
		}
	}
	if best == nil || best[45] == 0 {
		return nil
	}
	p := &pictures{r: r, data: data, ppem: float64(best[45])}
	list := loc + int64(be.Uint32(best))
	for i := range min(be.Uint32(best[8:]), 1000) {
		e := b(list+8*int64(i), 8)
		at := list + int64(be.Uint32(e[4:]))
		h := b(at, 8)
		p.ids = append(p.ids, pictureRange{int(be.Uint16(e)), int(be.Uint16(e[2:])), be.Uint16(h), be.Uint16(h[2:]), be.Uint32(h[4:]), at + 8})
	}
	return p
}

var errNoPicture = errors.New("no picture")

// glyph is a character's picture, and its left and top edge from where it is
// written, the baseline.
func (p *pictures) glyph(id int) (image.Image, int, int, error) {
	for _, g := range p.ids {
		if id < g.first || id > g.last {
			continue
		}
		var o [8]byte
		var from, to uint32
		switch k := int64(id - g.first); g.format {
		case 1:
			if _, err := p.r.ReadAt(o[:8], g.table+4*k); err != nil {
				return nil, 0, 0, err
			}
			from, to = binary.BigEndian.Uint32(o[:]), binary.BigEndian.Uint32(o[4:])
		case 3:
			if _, err := p.r.ReadAt(o[:4], g.table+2*k); err != nil {
				return nil, 0, 0, err
			}
			from, to = uint32(binary.BigEndian.Uint16(o[:])), uint32(binary.BigEndian.Uint16(o[2:]))
		}
		head := map[uint16]int{17: 5, 18: 8}[g.image] // height, width, left, top, ...
		if head == 0 || to < from || int(to-from) < head+4 || to-from > 1<<20 {
			break
		}
		b := make([]byte, to-from)
		if _, err := p.r.ReadAt(b, p.data+int64(g.at)+int64(from)); err != nil {
			return nil, 0, 0, err
		}
		size := image.Pt(int(b[1]), int(b[0]))
		m, err := png.DecodeConfig(bytes.NewReader(b[head+4:]))
		if err != nil || m.Width != size.X || m.Height != size.Y {
			break
		}
		pic, err := png.Decode(bytes.NewReader(b[head+4:]))
		return pic, int(int8(b[2])), int(int8(b[3])), err
	}
	return nil, 0, 0, errNoPicture
}

// sized is a picture as large as text of that size has it, and its place.
type sized struct {
	m    *image.RGBA
	x, y int
}

func (p *pictures) sized(id int, size float64) (*sized, error) {
	m, x, y, err := p.glyph(id)
	if err != nil {
		return nil, err
	}
	k := size / p.ppem
	at := func(v int) int { return int(math.Round(float64(v) * k)) }
	s := &sized{image.NewRGBA(image.Rect(0, 0, max(1, at(m.Bounds().Dx())), max(1, at(m.Bounds().Dy())))), at(x), at(-y)}
	draw.CatmullRom.Scale(s.m, s.m.Rect, m, m.Bounds(), draw.Src, nil)
	return s, nil
}
