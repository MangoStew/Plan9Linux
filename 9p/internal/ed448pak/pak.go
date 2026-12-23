// Package ed448pak is 9front's AuthPAK: SPAKE2EE on Ed448-Goldilocks, with
// Decaf encoding and Elligator2. The password never becomes guessable
// offline from what is sent. It computes what 9front's libauthsrv/authpak.c
// does (from which it was written, MIT licence), in constant time.
package ed448pak

import (
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"errors"
)

const (
	KeyLen = 32 // the shared key
	YLen   = 56 // a public key
)

// point is in extended coordinates: x = X/Z, y = Y/Z, T = XY/Z.
type point struct{ x, y, z, t fe }

var (
	// a = 1, d = -39081
	d = neg(fe{39081})
	// base point
	gx = fromBytes([]byte{
		0x29, 0x7E, 0xA0, 0xEA, 0x26, 0x92, 0xFF, 0x1B, 0x4F, 0xAF, 0xF4, 0x60, 0x98, 0x45,
		0x3A, 0x6A, 0x26, 0xAD, 0xF7, 0x33, 0x24, 0x5F, 0x06, 0x5C, 0x3C, 0x59, 0xD0, 0x70,
		0x9C, 0xEC, 0xFA, 0x96, 0x14, 0x7E, 0xAA, 0xF3, 0x93, 0x2D, 0x94, 0xC6, 0x3D, 0x96,
		0xC1, 0x70, 0x03, 0x3F, 0x4B, 0xA0, 0xC7, 0xF0, 0xDE, 0x84, 0x0A, 0xED, 0x93, 0x9F})
	gy   = fe{19}
	base = point{gx, gy, one, mul(gx, gy)}

	nonsquare = fe{leastNonsquare()}
)

func leastNonsquare() uint64 {
	for n := uint64(2); ; n++ {
		if r := isr(fe{n}); equal(mul(mul(r, r), fe{n}), one) == 0 {
			return n
		}
	}
}

func (p point) add(q point) point {
	a := mul(p.x, q.x)
	b := mul(p.y, q.y)
	c := mul(mul(d, p.t), q.t)
	dd := mul(p.z, q.z)
	e := sub(sub(mul(add(p.x, p.y), add(q.x, q.y)), a), b)
	f := sub(dd, c)
	g := add(dd, c)
	h := sub(b, a)
	return point{mul(e, f), mul(g, h), mul(f, g), mul(e, h)}
}

func (p point) neg() point { return point{neg(p.x), p.y, p.z, neg(p.t)} }

func selPoint(c uint64, p, q point) point {
	return point{sel(c, p.x, q.x), sel(c, p.y, q.y), sel(c, p.z, q.z), sel(c, p.t, q.t)}
}

// scale is s*p; s is 56 big-endian bytes.
func (p point) scale(s []byte) point {
	r := point{fe{}, one, one, fe{}}
	for _, b := range s {
		for i := 7; i >= 0; i-- {
			r = r.add(r)
			r = selPoint(uint64(b>>i&1), r.add(p), r)
		}
	}
	return r
}

// encode is Decaf's.
func (p point) encode() []byte {
	ad := sub(one, d)
	r := isr(mul(mul(ad, add(p.z, p.y)), sub(p.z, p.y)))
	u := mul(ad, r)
	r = sel(high(neg(mul(add(u, u), p.z))), neg(r), r)
	s := mul(u, add(mul(r, sub(mul(p.z, p.x), mul(mul(d, p.y), p.t))), p.y))
	return abs(s).bytes()
}

func decode(b []byte) (point, bool) {
	s := fromBytes(b)
	ok := 1 ^ high(s)
	for i, l := range freeze(s) { // canonical?
		ok &= 1 ^ ((l^s[i])|-(l^s[i]))>>63
	}
	ss := mul(s, s)
	z := add(one, ss)
	u := sub(mul(z, z), mul(mul(fe{4}, d), ss))
	v := mul(u, ss)
	r := isr(v)
	ok &= equal(mul(mul(r, r), v), one) | isZero(v)
	v = sel(high(mul(u, r)), neg(r), r)
	w := mul(mul(v, s), sub(fe{2}, z))
	w = sel(isZero(s), add(w, one), w)
	x := add(s, s)
	return point{x, mul(w, z), z, mul(w, x)}, ok == 1
}

// elligator maps any 56 bytes to a point.
func elligator(h []byte) point {
	r0 := fromBytes(h)
	r := mul(mul(nonsquare, r0), r0)
	dr := mul(d, r)
	D := mul(sub(add(dr, one), d), sub(sub(dr, r), d))
	a2d := sub(one, add(d, d))
	N := mul(add(r, one), a2d)
	nd := mul(N, D)
	e := isr(nd)
	square := equal(mul(mul(e, e), nd), one) | isZero(nd)
	e = sel(square, e, mul(mul(nonsquare, r0), isr(mul(nonsquare, nd))))
	cN := sel(square, N, neg(N))
	s := mul(cN, e)
	k := mul(a2d, e)
	t := sub(neg(mul(mul(cN, sub(r, one)), mul(k, k))), one)
	ss := mul(s, s)
	s2 := add(s, s)
	m, q := sub(one, ss), add(one, ss)
	return point{mul(s2, t), mul(m, q), mul(q, t), mul(s2, m)}
}

// Hash is what a password key and a user name become (9front's pakhash).
type Hash struct{ m, n point }

// NewHash takes the 16-byte key made from the password.
func NewHash(aes []byte, user string) *Hash {
	salt := sha256.Sum256([]byte(user))
	h, err := hkdf.Key(sha256.New, aes, salt[:], "Plan 9 AuthPAK hash", 2*YLen)
	if err != nil {
		panic(err)
	}
	return &Hash{elligator(h[:YLen]), elligator(h[YLen:])}
}

// Exchange is one side of a key agreement.
type Exchange struct {
	h      *Hash
	client bool
	x      []byte
	Y      []byte // to send to the other side
}

func New(h *Hash, client bool) *Exchange {
	x := make([]byte, YLen)
	for { // below p, as 9front has it
		rand.Read(x)
		s := fromBytes(x)
		if freeze(s) == s {
			break
		}
	}
	return newExchange(h, client, x)
}

func newExchange(h *Hash, client bool, x []byte) *Exchange {
	mine := h.n
	if client {
		mine = h.m
	}
	return &Exchange{h: h, client: client, x: x, Y: base.scale(x).add(mine).encode()}
}

// Finish takes the other side's public key and returns the shared key. The
// two sides get different ones if their passwords differ.
func (e *Exchange) Finish(y []byte) ([]byte, error) {
	if len(y) != YLen {
		return nil, errors.New("bad public key")
	}
	p, ok := decode(y)
	if !ok {
		return nil, errors.New("bad public key")
	}
	theirs, ya, yb := e.h.m, y, e.Y
	if e.client {
		theirs, ya, yb = e.h.n, e.Y, y
	}
	z := p.add(theirs.neg()).scale(e.x).encode()
	salt := sha256.New()
	salt.Write(ya)
	salt.Write(yb)
	return hkdf.Key(sha256.New, z, salt.Sum(nil), "Plan 9 AuthPAK key", KeyLen)
}
