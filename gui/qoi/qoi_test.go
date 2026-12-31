package qoi

import (
	"bytes"
	"math/rand"
	"testing"
)

// picture is like a screen: flat parts, few colours, a gradient, noise.
func picture(r *rand.Rand, w, h int) []byte {
	b := make([]byte, 0, 4*w*h)
	var c [4]byte
	for len(b) < 4*w*h {
		kind, n := r.Intn(5), 1+r.Intn(200)
		for ; n > 0 && len(b) < 4*w*h; n-- {
			switch kind {
			case 1:
				r.Read(c[:])
			case 2:
				c[r.Intn(3)] += byte(r.Intn(5) - 2)
			case 3:
				d := byte(r.Intn(60) - 30)
				c[0], c[1], c[2] = c[0]+d, c[1]+d, c[2]+d+byte(r.Intn(8))
			case 4:
				c = [][4]byte{{}, {255, 255, 255}, {1, 2, 3}, {200, 100, 0}}[r.Intn(4)]
			}
			b = append(b, c[:]...)
		}
	}
	return b
}

func plain(b []byte) []byte { // the fourth byte says nothing
	b = bytes.Clone(b)
	for i := 3; i < len(b); i += 4 {
		b[i] = 0xFF
	}
	return b
}

func TestBothWays(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	for range 300 {
		w, h := 1+r.Intn(90), 1+r.Intn(60)
		pix := picture(r, w, h)
		b := Encode(nil, pix, w, h)
		if len(b) > len(pix) {
			t.Fatalf("%d bytes became %d", len(pix), len(b))
		}
		// in pieces of any length, as writes come
		d := NewDecoder()
		var got, rest []byte
		for in := b; len(in) > 0 || len(got) < len(pix); {
			n := min(len(in), r.Intn(40))
			rest = append(rest, in[:n]...)
			in = in[n:]
			var used int
			got, used = d.Decode(got, rest, min(len(pix), len(got)+4*r.Intn(300)))
			rest = rest[used:]
		}
		if err := d.End(); err != nil || len(rest) > 0 {
			t.Fatal(err, len(rest))
		}
		if !bytes.Equal(got, plain(pix)) {
			t.Fatal("another picture")
		}
	}
}

// Whatever is written, no crash, and no more pixels than there are to be.
func FuzzDecode(f *testing.F) {
	f.Add([]byte{0xFD, 0xFE, 1, 2, 3, 0x80})
	f.Fuzz(func(t *testing.T, b []byte) {
		if pix, n := NewDecoder().Decode(nil, b, 400); len(pix) > 400 || n > len(b) {
			t.Error(len(pix), n)
		}
	})
}

func BenchmarkBoth(b *testing.B) {
	pix := picture(rand.New(rand.NewSource(1)), 1366, 768)
	b.SetBytes(int64(len(pix)))
	for b.Loop() {
		NewDecoder().Decode(make([]byte, 0, len(pix)), Encode(nil, pix, 1366, 768), len(pix))
	}
}
