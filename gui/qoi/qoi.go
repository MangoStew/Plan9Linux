// Package qoi compresses pictures without loss, as qoiformat.org describes it.
// Text and windows become some 25 times smaller, photographs 3 times, in less
// time than any network takes for the rest. ports/p9win.c has the same encoder.
//
// Pixels are x8r8g8b8, in memory blue, green, red and a byte that is ignored.
package qoi

import (
	"encoding/binary"
	"errors"
)

const (
	opIndex = 0x00 // 2 bits, and 6 of where in the table
	opDiff  = 0x40 // and 2 bits each: red, green, blue differ by -2 to 1
	opLuma  = 0x80 // and 6: green by -32 to 31; a byte: red and blue against that
	opRun   = 0xC0 // and 6: 1 to 62 times the last
	opRGB   = 0xFE
	opRGBA  = 0xFF
	opaque  = 0xFF000000
)

func hash(p uint32) uint32 {
	return (p>>16&255*3 + p>>8&255*5 + p&255*7 + p>>24*11) % 64
}

// Encode appends w by h pixels to b, without a file's header and end.
func Encode(b, pix []byte, w, h int) []byte {
	var seen [64]uint32
	last, run := uint32(opaque), 0
	for i := 0; i < 4*w*h; i += 4 {
		p := binary.LittleEndian.Uint32(pix[i:]) | opaque
		if p == last {
			if run++; run == 62 {
				b = append(b, opRun|61)
				run = 0
			}
			continue
		}
		if run > 0 {
			b = append(b, opRun|byte(run-1))
			run = 0
		}
		k := hash(p)
		if seen[k] == p {
			b = append(b, opIndex|byte(k))
			last = p
			continue
		}
		seen[k] = p
		dr, dg, db := int8(p>>16-last>>16), int8(p>>8-last>>8), int8(p-last)
		rg, bg := dr-dg, db-dg
		switch {
		case dr >= -2 && dr < 2 && dg >= -2 && dg < 2 && db >= -2 && db < 2:
			b = append(b, opDiff|byte(dr+2)<<4|byte(dg+2)<<2|byte(db+2))
		case dg >= -32 && dg < 32 && rg >= -8 && rg < 8 && bg >= -8 && bg < 8:
			b = append(b, opLuma|byte(dg+32), byte(rg+8)<<4|byte(bg+8))
		default:
			b = append(b, opRGB, byte(p>>16), byte(p>>8), byte(p))
		}
		last = p
	}
	if run > 0 {
		b = append(b, opRun|byte(run-1))
	}
	return b
}

// File is a .qoi file of w by h pixels.
func File(pix []byte, w, h int) []byte {
	b := append(make([]byte, 0, w*h/2+64), "qoif"...)
	b = binary.BigEndian.AppendUint32(b, uint32(w))
	b = binary.BigEndian.AppendUint32(b, uint32(h))
	b = append(b, 3, 0) // red, green, blue; sRGB
	b = Encode(b, pix, w, h)
	return append(b, 0, 0, 0, 0, 0, 0, 0, 1)
}

// Decoder undoes Encode, a piece at a time.
type Decoder struct {
	seen [64]uint32
	last uint32
	run  int
}

func NewDecoder() *Decoder { return &Decoder{last: opaque} }

// Decode appends to pix what b says, until pix has size bytes or b has no
// whole operation left. It returns pix, and how much of b is done.
func (d *Decoder) Decode(pix, b []byte, size int) ([]byte, int) {
	n := 0
	for len(pix)+4 <= size {
		if d.run == 0 {
			if n == len(b) {
				break
			}
			c, p := b[n], d.last
			need := 1
			switch {
			case c == opRGB:
				need = 4
			case c == opRGBA:
				need = 5
			case c&0xC0 == opLuma:
				need = 2
			}
			if len(b)-n < need {
				break
			}
			d.run = 1
			switch {
			case c == opRGB:
				p = p&opaque | uint32(b[n+1])<<16 | uint32(b[n+2])<<8 | uint32(b[n+3])
			case c == opRGBA:
				p = uint32(b[n+4])<<24 | uint32(b[n+1])<<16 | uint32(b[n+2])<<8 | uint32(b[n+3])
			case c&0xC0 == opIndex:
				p = d.seen[c]
			case c&0xC0 == opDiff:
				p = add(p, c>>4&3-2, c>>2&3-2, c&3-2)
			case c&0xC0 == opLuma:
				g := c&63 - 32
				p = add(p, g+b[n+1]>>4-8, g, g+b[n+1]&15-8)
			default:
				d.run = int(c&63) + 1
			}
			n += need
			d.last = p
			d.seen[hash(p)] = p
		}
		pix = binary.LittleEndian.AppendUint32(pix, d.last)
		d.run--
	}
	return pix, n
}

func add(p uint32, r, g, b byte) uint32 {
	return p&opaque | uint32(byte(p>>16)+r)<<16 | uint32(byte(p>>8)+g)<<8 | uint32(byte(p)+b)
}

// End says whether the picture ended where the operations did.
func (d *Decoder) End() error {
	if d.run != 0 {
		return errors.New("qoi: more pixels than the picture has")
	}
	return nil
}
