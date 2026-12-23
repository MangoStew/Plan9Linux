package ccpoly

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"math/big"
	"math/rand"
	"testing"
)

func unhex(s string) []byte {
	b, err := hex.DecodeString(s)
	if err != nil {
		panic(err)
	}
	return b
}

// RFC 8439, 2.8.2.
func TestRFC(t *testing.T) {
	key := unhex("808182838485868788898a8b8c8d8e8f909192939495969798999a9b9c9d9e9f")
	nonce := unhex("070000004041424344454647")
	ad := unhex("50515253c0c1c2c3c4c5c6c7")
	pt := []byte("Ladies and Gentlemen of the class of '99: If I could offer you only one tip for the future, sunscreen would be it.")
	want := unhex("d31a8d34648e60db7b86afbc53ef7ec2a4aded51296e08fea9e2b5a736ee62d6" +
		"3dbea45e8ca9671282fafb69da92728b1a71de0a9e060b2905d6a5b67ecd3b36" +
		"92ddbd7f2d778b8c9803aee328091b58fab324e4fad675945585808b4831d7bc" +
		"3ff4def08e4b7a9de576d26586cec64b61161ae10b594f09e26a7e902ecbd0600691")
	a, _ := New(key)
	got := a.Seal(nil, nonce, pt, ad)
	if !bytes.Equal(got, want) {
		t.Fatalf("got %x", got)
	}
	back, err := a.Open(nil, nonce, got, ad)
	if err != nil || !bytes.Equal(back, pt) {
		t.Fatal(err)
	}
	for i := range got {
		got[i] ^= 1
		if _, err := a.Open(nil, nonce, got, ad); err == nil {
			t.Fatalf("byte %d changed: accepted", i)
		}
		got[i] ^= 1
	}
}

// The MAC against the definition, in big integers; many keys and blocks of
// ones, where the carries are.
func TestPoly(t *testing.T) {
	p := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 130), big.NewInt(5))
	le := func(b []byte) *big.Int {
		r := bytes.Clone(b)
		for i, j := 0, len(r)-1; i < j; i, j = i+1, j-1 {
			r[i], r[j] = r[j], r[i]
		}
		return new(big.Int).SetBytes(r)
	}
	rng := rand.New(rand.NewSource(1))
	for i := range 3000 {
		key := make([]byte, 32)
		rng.Read(key)
		ct := make([]byte, rng.Intn(200))
		ad := make([]byte, rng.Intn(40))
		if i%2 == 0 {
			rng.Read(ct)
		} else {
			for j := range ct {
				ct[j] = 0xff
			}
		}
		ai, _ := New(key)
		a := ai.(*aead)
		nonce := make([]byte, 12)
		var ks [64]byte
		a.block(&ks, nonce, 0)
		rb := bytes.Clone(ks[:16])
		for _, j := range []int{3, 7, 11, 15} {
			rb[j] &= 15
		}
		for _, j := range []int{4, 8, 12} {
			rb[j] &= 252
		}
		pad := func(b []byte) []byte { return append(bytes.Clone(b), make([]byte, (16-len(b)%16)%16)...) }
		msg := append(pad(ad), pad(ct)...)
		msg = binary.LittleEndian.AppendUint64(msg, uint64(len(ad)))
		msg = binary.LittleEndian.AppendUint64(msg, uint64(len(ct)))
		h, r := new(big.Int), le(rb)
		for ; len(msg) > 0; msg = msg[16:] {
			h.Add(h, le(append(bytes.Clone(msg[:16]), 1)))
			h.Mod(h.Mul(h, r), p)
		}
		h.Add(h, le(ks[16:32]))
		h.And(h, new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 128), big.NewInt(1)))
		got := a.tag(nonce, ct, ad)
		if le(got[:]).Cmp(h) != 0 {
			t.Fatalf("%d: got %x want %x", i, le(got[:]), h)
		}
	}
}

func BenchmarkSeal(b *testing.B) {
	a, _ := New(make([]byte, 32))
	buf := make([]byte, 16384, 16400)
	b.SetBytes(16384)
	for b.Loop() {
		a.Seal(buf[:0], make([]byte, 12), buf, nil)
	}
}
