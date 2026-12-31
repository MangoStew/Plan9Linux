package main

import (
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"os"
	"strings"

	lua "github.com/yuin/gopher-lua"
	xdraw "golang.org/x/image/draw"
)

// fidReader reads a file of /wm's from its beginning.
type fidReader struct {
	at  func([]byte, int64) (int, error)
	off int64
}

func (r *fidReader) Read(p []byte) (int, error) {
	n, err := r.at(p, r.off)
	r.off += int64(n)
	if n == 0 && err == nil {
		err = io.EOF
	}
	return n, err
}

// plan9Image reads an image(6) that isn't compressed, as p9wm writes them: only
// part of it, if part isn't empty.
func plan9Image(r io.Reader, part image.Rectangle) (*image.RGBA, error) {
	var head [60]byte
	if _, err := io.ReadFull(r, head[:]); err != nil {
		return nil, errors.New("there is no picture")
	}
	var kind string
	var b image.Rectangle
	if _, err := fmt.Sscan(string(head[:]), &kind, &b.Min.X, &b.Min.Y, &b.Max.X, &b.Max.Y); err != nil {
		return nil, err
	}
	if (kind != "x8r8g8b8" && kind != "a8r8g8b8") || b.Empty() || b.Dx() > 1<<15 || b.Dy() > 1<<15 {
		return nil, fmt.Errorf("a picture of %s, %v", kind, b)
	}
	if !part.Empty() {
		part = part.Intersect(b)
	} else {
		part = b
	}
	if part.Empty() {
		return nil, errors.New("nothing is there")
	}
	m := image.NewRGBA(part.Sub(part.Min))
	line := make([]byte, 4*b.Dx())
	for y := b.Min.Y; y < part.Max.Y; y++ {
		if _, err := io.ReadFull(r, line); err != nil {
			return nil, err
		}
		if y < part.Min.Y {
			continue
		}
		from := line[4*(part.Min.X-b.Min.X):]
		to := m.Pix[(y-part.Min.Y)*m.Stride:]
		for i := 0; i < 4*part.Dx(); i += 4 {
			to[i], to[i+1], to[i+2], to[i+3] = from[i+2], from[i+1], from[i], 255
			if kind[0] == 'a' {
				to[i+3] = from[i+3]
			}
		}
	}
	return m, nil
}

// shot(file, what, x, y, w, h, most): a png of what is in a file such as
// "screen": all of it, or that part; no larger than most by most, if that isn't
// 0. Its width and height; or nil, and what is wrong.
func (h *host) shot(L *lua.LState) (int, error) {
	n := func(i int) int { return int(L.OptNumber(i, 0)) }
	m, err := h.takeShot(L.CheckString(1), L.CheckString(2), image.Rect(n(3), n(4), n(3)+n(5), n(4)+n(6)), n(7))
	if err != nil {
		L.Push(lua.LNil)
		L.Push(lua.LString(err.Error()))
		return 2, nil
	}
	L.Push(lua.LNumber(m.X))
	L.Push(lua.LNumber(m.Y))
	return 2, nil
}

func (h *host) takeShot(file, what string, part image.Rectangle, most int) (image.Point, error) {
	fid, err := h.desk.Open(strings.TrimPrefix(what, "/"), 0)
	if err != nil {
		return image.Point{}, err
	}
	defer fid.Clunk()
	m, err := plan9Image(&fidReader{at: func(p []byte, off int64) (int, error) { return fid.ReadAt(bg, p, off) }}, part)
	if err != nil {
		return image.Point{}, err
	}
	if s := m.Rect.Size(); most > 0 && max(s.X, s.Y) > most {
		k := float64(most) / float64(max(s.X, s.Y))
		small := image.NewRGBA(image.Rect(0, 0, max(1, int(float64(s.X)*k)), max(1, int(float64(s.Y)*k))))
		xdraw.ApproxBiLinear.Scale(small, small.Rect, m, m.Rect, xdraw.Src, nil)
		m = small
	}
	f, err := os.OpenFile(file, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return image.Point{}, err
	}
	e := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := e.Encode(f, m); err != nil {
		f.Close()
		return image.Point{}, err
	}
	return m.Rect.Size(), f.Close()
}
