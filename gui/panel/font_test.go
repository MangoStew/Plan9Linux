package panel

import (
	"bytes"
	"encoding/binary"
	"image/color"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/image/font/gofont/goregular"
)

// fontconfig is asked once for a font, whatever its sizes.
func TestFontOnce(t *testing.T) {
	d := t.TempDir()
	sh, err := exec.LookPath("sh") // Guix builds have no /bin/sh
	if err != nil {
		t.Skip(err)
	}
	os.WriteFile(d+"/a.ttf", goregular.TTF, 0600)
	os.WriteFile(d+"/fc-match", []byte("#!"+sh+"\necho x >>"+d+"/asked\nprintf '0 %s' "+d+"/a.ttf\n"), 0700)
	t.Setenv("PATH", d+string(filepath.ListSeparator)+os.Getenv("PATH"))
	var w [2]float64
	for i, size := range []float64{10, 20} {
		f, err := OpenFont("only in TestFontOnce", size)
		if err != nil {
			t.Fatal(err)
		}
		w[i] = f.Width("wide")
	}
	if w[1] < 1.9*w[0] || w[1] > 2.1*w[0] {
		t.Errorf("widths %v", w)
	}
	if b, _ := os.ReadFile(d + "/asked"); string(b) != "x\n" {
		t.Errorf("asked %q", b)
	}
}

// small is goregular with twice the units to an em, so at half the size.
func small() []byte {
	b := bytes.Clone(goregular.TTF)
	for t := b[12:]; ; t = t[16:] {
		if string(t[:4]) == "head" {
			u := b[binary.BigEndian.Uint32(t[8:])+18:]
			binary.BigEndian.PutUint16(u, 2*binary.BigEndian.Uint16(u))
			return b
		}
	}
}

// collection has n fonts, all goregular but the last, which is small.
func collection(n int) []byte {
	be := binary.BigEndian
	b := be.AppendUint32([]byte("ttcf\x00\x01\x00\x00"), uint32(n))
	pad := func(l int) int { return (l + 3) &^ 3 }
	regular := pad(12 + 4*n)
	last := regular + pad(len(goregular.TTF))
	for i := range n {
		at := regular
		if i == n-1 {
			at = last
		}
		b = be.AppendUint32(b, uint32(at))
	}
	for _, f := range [][]byte{goregular.TTF, small()} {
		at := len(b)
		b = append(b, f...)
		b = append(b, make([]byte, pad(len(f))-len(f))...)
		for i := range int(be.Uint16(f[4:])) {
			o := b[at+12+16*i+8:]
			be.PutUint32(o, be.Uint32(o)+uint32(at)) // from the file's start
		}
	}
	return b
}

// A font of a large collection is that font.
func TestCollection(t *testing.T) {
	d := t.TempDir()
	const n = 324 // as Iosevka.ttc; sfnt takes 256
	os.WriteFile(d+"/a.ttc", collection(n), 0600)
	os.WriteFile(d+"/regular.ttf", goregular.TTF, 0600)
	os.WriteFile(d+"/small.ttf", small(), 0600)
	var widths []float64
	for i, alone := range map[int]string{0: "/regular.ttf", n - 1: "/small.ttf"} {
		var got [2][]byte
		var w [2]float64
		for j, s := range []source{{d + "/a.ttc", i}, {d + alone, 0}} {
			f := &Font{size: 20, runes: map[rune]glyph{}}
			if err := f.add(s.file, s.index); err != nil {
				t.Fatal(err)
			}
			c := NewCanvas(200, 30)
			c.Text(2, 22, "AVA wide, Too", f, color.White)
			got[j], w[j] = c.Pix, f.Width("AVA wide, Too")
		}
		if w[0] != w[1] || w[0] == 0 || !bytes.Equal(got[0], got[1]) || bytes.Count(got[0], []byte{0}) == len(got[0]) {
			t.Errorf("font %d isn't %s: widths %v", i, alone, w)
		}
		widths = append(widths, w[0])
	}
	if widths[0] == widths[1] {
		t.Error("both are the same font")
	}
	for _, i := range []int{-1, n} {
		if _, err := load(source{d + "/a.ttc", i}); err == nil {
			t.Errorf("there is a font %d", i)
		}
	}
}

// A font that can't be used is tried once, and told once.
func TestBadFont(t *testing.T) {
	var told bytes.Buffer
	log.SetOutput(&told)
	defer log.SetOutput(os.Stderr)
	name := t.TempDir() + "/bad.ttf"
	os.WriteFile(name, []byte("this is not a font at all"), 0600)
	for range 3 {
		if _, err := OpenFont(name, 10); err == nil {
			t.Fatal("no error")
		}
	}
	if n := strings.Count(told.String(), name); n != 1 {
		t.Errorf("told %d times: %s", n, told.String())
	}
}
