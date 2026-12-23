package ed448pak

import (
	"bytes"
	"math/big"
	"math/rand"
	"testing"
)

// A second implementation, in big integers, written from the formulas in
// 9front's libauthsrv *.mpc line by line (Python-like, slow, not constant
// time), to compare the fast one with.
var (
	bp = func() *big.Int {
		p := new(big.Int).Lsh(big.NewInt(1), 448)
		p.Sub(p, new(big.Int).Lsh(big.NewInt(1), 224))
		return p.Sub(p, big.NewInt(1))
	}()
	bd = m(big.NewInt(-39081))
	b0 = big.NewInt(0)
	b1 = big.NewInt(1)
	b2 = big.NewInt(2)
)

func m(x *big.Int) *big.Int { return new(big.Int).Mod(x, bp) }
func bmul(a ...*big.Int) *big.Int {
	r := b1
	for _, x := range a {
		r = m(new(big.Int).Mul(r, x))
	}
	return r
}
func badd(a, b *big.Int) *big.Int { return m(new(big.Int).Add(a, b)) }
func bsub(a, b *big.Int) *big.Int { return m(new(big.Int).Sub(a, b)) }
func binv(a *big.Int) *big.Int {
	if a.Sign() == 0 {
		return b0
	}
	return new(big.Int).ModInverse(a, bp)
}

// msqrt: the root 9front gets, a^((p+1)/4); 0 if there is none.
func msqrt(a *big.Int) *big.Int {
	if big.Jacobi(a, bp) != 1 {
		return b0
	}
	e := new(big.Int).Add(bp, b1)
	return new(big.Int).Exp(a, e.Rsh(e, 2), bp)
}
func misqrt(a *big.Int) *big.Int {
	e := new(big.Int).Sub(bp, big.NewInt(3))
	return new(big.Int).Exp(a, e.Rsh(e, 2), bp)
}
func bneg(n, r *big.Int) *big.Int { // decaf_neg
	h := new(big.Int).Sub(bp, b1)
	if n.Cmp(h.Rsh(h, 1)) > 0 {
		return bsub(b0, r)
	}
	return r
}

type bpoint [4]*big.Int

func (p bpoint) encode() *big.Int {
	X, Y, Z, T := p[0], p[1], p[2], p[3]
	r := misqrt(bmul(bsub(b1, bd), badd(Z, Y), bsub(Z, Y)))
	u := bmul(bsub(b1, bd), r)
	r = bneg(bsub(b0, bmul(b2, u, Z)), r)
	s := bmul(u, badd(bmul(r, bsub(bmul(Z, X), bmul(bd, Y, T))), Y))
	return bneg(s, s)
}

func bdecode(s *big.Int) (bpoint, bool) {
	h := new(big.Int).Sub(bp, b1)
	if s.Cmp(h.Rsh(h, 1)) > 0 {
		return bpoint{}, false
	}
	ss := bmul(s, s)
	Z := badd(b1, ss)
	u := bsub(bmul(Z, Z), bmul(big.NewInt(4), bd, ss))
	v := bmul(u, ss)
	if v.Sign() != 0 {
		r := msqrt(v)
		if r.Sign() == 0 {
			return bpoint{}, false
		}
		v = binv(r)
	}
	v = bneg(bmul(u, v), v)
	w := bmul(v, s, bsub(b2, Z))
	if s.Sign() == 0 {
		w = badd(w, b1)
	}
	X := badd(s, s)
	return bpoint{X, bmul(w, Z), Z, bmul(w, X)}, true
}

func (p bpoint) add(q bpoint) bpoint {
	A, B := bmul(p[0], q[0]), bmul(p[1], q[1])
	C, D := bmul(bd, p[3], q[3]), bmul(p[2], q[2])
	E := bsub(bsub(bmul(badd(p[0], p[1]), badd(q[0], q[1])), A), B)
	F, G, H := bsub(D, C), badd(D, C), bsub(B, A)
	return bpoint{bmul(E, F), bmul(G, H), bmul(F, G), bmul(E, H)}
}

func (p bpoint) scale(s *big.Int) bpoint { // from the low bit, as 9front's
	r := bpoint{b0, b1, b1, b0}
	for i := range 448 {
		if s.Bit(i) == 1 {
			r = r.add(p)
		}
		p = p.add(p)
	}
	return r
}

func belligator(r0 *big.Int) bpoint {
	n := big.NewInt(2)
	for big.Jacobi(n, bp) != -1 {
		n = new(big.Int).Add(n, b1)
	}
	r0 = m(r0)
	r := bmul(n, r0, r0)
	D := bmul(bsub(badd(bmul(bd, r), b1), bd), bsub(bsub(bmul(bd, r), r), bd))
	a2d := bsub(b1, badd(bd, bd))
	N := bmul(badd(r, b1), a2d)
	ND := bmul(N, D)
	var c, e *big.Int
	if ND.Sign() == 0 {
		c, e = b1, b0
	} else if e = msqrt(ND); e.Sign() != 0 {
		c, e = b1, binv(e)
	} else {
		c = bsub(b0, b1)
		e = bmul(n, r0, misqrt(bmul(n, ND)))
	}
	s := bmul(c, N, e)
	k := bmul(a2d, e)
	t := bsub(bsub(b0, bmul(c, N, bsub(r, b1), k, k)), b1)
	ss := bmul(s, s)
	return bpoint{bmul(b2, s, t), bmul(bsub(b1, ss), badd(b1, ss)), bmul(badd(b1, ss), t), bmul(b2, s, bsub(b1, ss))}
}

func fb(b *big.Int) []byte { return b.FillBytes(make([]byte, 56)) }

func same(t *testing.T, what string, p point, q bpoint) {
	t.Helper()
	for i, f := range []fe{p.x, p.y, p.z, p.t} {
		if !bytes.Equal(f.bytes(), fb(q[i])) {
			t.Fatalf("%s: coordinate %d: %x want %x", what, i, f.bytes(), q[i])
		}
	}
	// on the curve: x^2 + y^2 = z^2 + d t^2, xy = zt
	if equal(add(mul(p.x, p.x), mul(p.y, p.y)), add(mul(p.z, p.z), mul(d, mul(p.t, p.t)))) == 0 ||
		equal(mul(p.x, p.y), mul(p.z, p.t)) == 0 {
		t.Fatalf("%s: not on the curve", what)
	}
}

// samples are edge cases, then random ones.
func samples(n int) [][]byte {
	rng := rand.New(rand.NewSource(7))
	var l [][]byte
	half := new(big.Int).Rsh(bp, 1)
	for _, x := range []*big.Int{b0, b1, b2, half, new(big.Int).Add(half, b1), new(big.Int).Sub(bp, b1), bp,
		new(big.Int).Add(bp, b1), new(big.Int).Lsh(b1, 224), new(big.Int).Sub(new(big.Int).Lsh(b1, 448), b1)} {
		l = append(l, fb(x))
	}
	for range n {
		b := make([]byte, 56)
		rng.Read(b)
		if rng.Intn(4) == 0 { // long runs of ones
			for i := range b {
				if i%8 < 7 {
					b[i] = 0xff
				}
			}
		}
		l = append(l, b)
	}
	return l
}

func TestField(t *testing.T) {
	ss := samples(60)
	for _, x := range ss {
		a, ba := fromBytes(x), m(new(big.Int).SetBytes(x))
		check := func(what string, got fe, want *big.Int) {
			t.Helper()
			if !bytes.Equal(got.bytes(), fb(want)) {
				t.Fatalf("%s %x: got %x want %x", what, x, got.bytes(), want)
			}
		}
		check("id", a, ba)
		check("neg", neg(a), bsub(b0, ba))
		check("inv", inv(a), binv(ba))
		check("isr", isr(a), misqrt(ba))
		check("abs", abs(a), bneg(ba, ba))
		for _, y := range ss {
			b, bb := fromBytes(y), m(new(big.Int).SetBytes(y))
			check("add", add(a, b), badd(ba, bb))
			check("sub", sub(a, b), bsub(ba, bb))
			check("mul", mul(a, b), bmul(ba, bb))
			check("mix", mul(sub(add(a, b), mul(a, a)), sub(b, a)), bmul(bsub(badd(ba, bb), bmul(ba, ba)), bsub(bb, ba)))
		}
	}
}

func TestPoints(t *testing.T) {
	ok, bad := 0, 0
	gb := bpoint{new(big.Int).SetBytes(gx.bytes()), big.NewInt(19), b1, nil}
	gb[3] = bmul(gb[0], gb[1])
	same(t, "base", base, gb)
	prev, bprev := base, gb
	for _, x := range samples(25) {
		bx := new(big.Int).SetBytes(x)
		p, q := elligator(x), belligator(bx)
		same(t, "elligator", p, q)
		if !bytes.Equal(p.encode(), fb(q.encode())) {
			t.Fatal("encode")
		}
		// the ladders differ, so compare encodings (projective)
		if !bytes.Equal(p.scale(x).encode(), fb(q.scale(bx).encode())) {
			t.Fatal("scale")
		}
		prev, bprev = prev.add(p), bprev.add(q)
		same(t, "add", prev, bprev)
		r, isok := decode(p.encode())
		if !isok || !bytes.Equal(r.encode(), p.encode()) {
			t.Fatal("decode(encode)")
		}
		half := new(big.Int).Rsh(bx, 1)
		for _, s := range []*big.Int{bx, half} {
			r, isok := decode(fb(s))
			br, want := bdecode(s)
			if isok != want {
				t.Fatalf("decode %x: %v want %v", s, isok, want)
			}
			if isok {
				ok++
				same(t, "decode", r, br)
			} else {
				bad++
			}
		}
	}
	if ok < 5 || bad < 5 {
		t.Fatalf("weak test: %d ok, %d bad", ok, bad)
	}
}

func TestExchange(t *testing.T) {
	run := func(a, b *Hash) ([]byte, []byte) {
		c, s := New(a, true), New(b, false)
		k1, err1 := c.Finish(s.Y)
		k2, err2 := s.Finish(c.Y)
		if err1 != nil || err2 != nil {
			t.Fatal(err1, err2)
		}
		return k1, k2
	}
	k := []byte("0123456789abcdef")
	for range 5 {
		if a, b := run(NewHash(k, "glenda"), NewHash(k, "glenda")); !bytes.Equal(a, b) || len(a) != KeyLen {
			t.Fatal("keys differ")
		}
	}
	if a, b := run(NewHash(k, "glenda"), NewHash(k, "bootes")); bytes.Equal(a, b) {
		t.Fatal("other user, same key")
	}
	if a, b := run(NewHash(k, "glenda"), NewHash([]byte("0123456789abcdeF"), "glenda")); bytes.Equal(a, b) {
		t.Fatal("other password, same key")
	}
	if _, err := New(NewHash(k, "x"), true).Finish(make([]byte, 55)); err == nil {
		t.Fatal("short key accepted")
	}
}

func BenchmarkExchange(b *testing.B) {
	h := NewHash(make([]byte, 16), "glenda")
	y := New(h, false).Y
	for b.Loop() {
		New(h, true).Finish(y)
	}
}
