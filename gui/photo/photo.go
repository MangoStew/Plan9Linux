// Package photo makes JPEGs of parts of a picture, for what moves and is no
// text, to send to a p9wm on another machine, and reads them there. Pixels are
// x8r8g8b8: in memory blue, green, red and a byte that is ignored.
package photo

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"sync"
)

// Header is an image(6)'s: what kind of pixels, and where.
const Header = "%11s %11d %11d %11d %11d "

// strip is so many rows, encoded by themselves: all processors have some.
const strip = 192

// Records are the part r of pix, rows stride bytes apart, as win/N/window takes
// pictures: each a header, how long the JPEG is, and that.
func Records(pix []byte, stride int, r image.Rectangle, quality int) ([]byte, error) {
	n := (r.Dy() + strip - 1) / strip
	out := make([][]byte, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			s := image.Rect(r.Min.X, r.Min.Y+i*strip, r.Max.X, min(r.Max.Y, r.Min.Y+(i+1)*strip))
			var b bytes.Buffer
			errs[i] = jpeg.Encode(&b, planes(pix, stride, s), &jpeg.Options{Quality: quality})
			h := fmt.Sprintf(Header+"%11d ", "jpeg", s.Min.X, s.Min.Y, s.Max.X, s.Max.Y, b.Len())
			out[i] = append([]byte(h), b.Bytes()...)
		})
	}
	wg.Wait()
	return bytes.Join(out, nil), errors.Join(errs...)
}

// planes is r of pix as JPEG has it: brightness, and colour for each 2 by 2.
func planes(pix []byte, stride int, r image.Rectangle) *image.YCbCr {
	w, h := r.Dx(), r.Dy()
	m := image.NewYCbCr(image.Rect(0, 0, w, h), image.YCbCrSubsampleRatio420)
	for y := range h {
		row := pix[(r.Min.Y+y)*stride+4*r.Min.X:][:4*w]
		to := m.Y[y*m.YStride:][:w]
		for x := range to {
			p := row[4*x : 4*x+4 : 4*x+4]
			to[x] = byte((19595*int32(p[2]) + 38470*int32(p[1]) + 7471*int32(p[0]) + 1<<15) >> 16)
		}
		if y&1 != 0 {
			continue
		}
		cb, cr := m.Cb[y/2*m.CStride:], m.Cr[y/2*m.CStride:]
		for x := 0; x < w; x += 2 {
			b, g, r := int32(row[4*x]), int32(row[4*x+1]), int32(row[4*x+2])
			cb[x/2] = byte((-11056*r - 21712*g + 32768*b + 257<<15 - 1) >> 16)
			cr[x/2] = byte((32768*r - 27440*g - 5328*b + 257<<15 - 1) >> 16)
		}
	}
	return m
}

// Decode is the pixels of a JPEG that has to be w by h.
func Decode(b []byte, w, h int) ([]byte, error) {
	c, err := jpeg.DecodeConfig(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	if c.Width != w || c.Height != h {
		return nil, fmt.Errorf("a jpeg of %dx%d for %dx%d", c.Width, c.Height, w, h)
	}
	m, err := jpeg.Decode(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	pix := make([]byte, 4*w*h)
	y, ok := m.(*image.YCbCr)
	if !ok || y.SubsampleRatio != image.YCbCrSubsampleRatio420 || y.Rect.Min != (image.Point{}) { // not one of ours
		for i := range w * h {
			r, g, b, _ := m.At(i%w, i/w).RGBA()
			pix[4*i], pix[4*i+1], pix[4*i+2], pix[4*i+3] = byte(b>>8), byte(g>>8), byte(r>>8), 0xFF
		}
		return pix, nil
	}
	for j := range h {
		row := pix[4*w*j:][:4*w]
		from := y.Y[j*y.YStride:][:w]
		cb, cr := y.Cb[j/2*y.CStride:], y.Cr[j/2*y.CStride:]
		for i := range from {
			l, u, v := int32(from[i])*0x10101, int32(cb[i/2])-128, int32(cr[i/2])-128
			p := row[4*i : 4*i+4 : 4*i+4]
			p[0] = clamp(l + 116130*u)
			p[1] = clamp(l - 22554*u - 46802*v)
			p[2] = clamp(l + 91881*v)
			p[3] = 0xFF
		}
	}
	return pix, nil
}

func clamp(v int32) byte { return byte(max(0, min(v, 0xFFFFFF)) >> 16) }
