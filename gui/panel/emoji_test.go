package panel

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"testing"
)

// A font file of only CBLC and CBDT, with glyph 7 a red picture and 8 none.
func TestPictures(t *testing.T) {
	m := image.NewNRGBA(image.Rect(0, 0, 4, 2))
	for i := 0; i < len(m.Pix); i += 4 {
		m.Pix[i], m.Pix[i+3] = 255, 255
	}
	var pic bytes.Buffer
	png.Encode(&pic, m)
	be := binary.BigEndian
	glyph := append([]byte{2, 4, 1, 2, 5}, be.AppendUint32(nil, uint32(pic.Len()))...)
	glyph = append(glyph, pic.Bytes()...)
	data := append([]byte{0, 3, 0, 0}, glyph...)
	for _, format := range []uint16{1, 3} {
		index := be.AppendUint16(nil, 7)
		index = be.AppendUint16(index, 8)
		index = be.AppendUint32(index, 8)
		index = be.AppendUint16(index, format)
		index = be.AppendUint16(index, 17)
		index = be.AppendUint32(index, 4)
		for _, o := range []int{0, len(glyph), len(glyph)} {
			if format == 1 {
				index = be.AppendUint32(index, uint32(o))
			} else {
				index = be.AppendUint16(index, uint16(o))
			}
		}
		strike := make([]byte, 48)
		be.PutUint32(strike, 8+48)
		be.PutUint32(strike[8:], 1)
		strike[44], strike[45] = 4, 4
		loc := append(append([]byte{0, 3, 0, 0, 0, 0, 0, 1}, strike...), index...)
		file := []byte{0, 1, 0, 0, 0, 2, 0, 0, 0, 0, 0, 0}
		at := 12 + 32
		for _, tb := range []struct {
			name string
			b    []byte
		}{{"CBDT", data}, {"CBLC", loc}} {
			file = append(append(file, tb.name...), 0, 0, 0, 0)
			file = be.AppendUint32(be.AppendUint32(file, uint32(at)), uint32(len(tb.b)))
			at += len(tb.b)
		}
		file = append(append(file, data...), loc...)
		p := newPictures(bytes.NewReader(file))
		if p == nil {
			t.Fatal("no pictures")
		}
		s, err := p.sized(7, 8) // twice as large
		if err != nil {
			t.Fatal(format, err)
		}
		if s.m.Rect.Size() != image.Pt(8, 4) || s.x != 2 || s.y != -4 || s.m.RGBAAt(4, 2) != (color.RGBA{255, 0, 0, 255}) {
			t.Error(format, s.m.Rect, s.x, s.y, s.m.RGBAAt(4, 2))
		}
		for _, id := range []int{6, 8, 9} {
			if _, err := p.sized(id, 8); err == nil {
				t.Error("a picture of glyph", id)
			}
		}
		for n := range file { // cut short: no panic
			if p := newPictures(bytes.NewReader(file[:n])); p != nil {
				p.sized(7, 8)
			}
		}
	}
	if newPictures(bytes.NewReader(small())) != nil {
		t.Error("an ordinary font has them")
	}
}
