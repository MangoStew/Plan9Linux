// Package ccpoly is ChaCha20-Poly1305 (RFC 8439), which Go's library has
// only inside TLS. 9front's tickets and TLS suite use it.
package ccpoly

import (
	"crypto/cipher"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"math/bits"
)

const (
	KeySize   = 32
	NonceSize = 12
	Overhead  = 16
)

type aead struct{ key [8]uint32 }

func New(key []byte) (cipher.AEAD, error) {
	if len(key) != KeySize {
		return nil, errors.New("ccpoly: bad key length")
	}
	a := new(aead)
	for i := range a.key {
		a.key[i] = binary.LittleEndian.Uint32(key[4*i:])
	}
	return a, nil
}

func (a *aead) NonceSize() int { return NonceSize }
func (a *aead) Overhead() int  { return Overhead }

func quarter(a, b, c, d uint32) (uint32, uint32, uint32, uint32) {
	a += b
	d = bits.RotateLeft32(d^a, 16)
	c += d
	b = bits.RotateLeft32(b^c, 12)
	a += b
	d = bits.RotateLeft32(d^a, 8)
	c += d
	b = bits.RotateLeft32(b^c, 7)
	return a, b, c, d
}

// block writes the key stream's block number n.
func (a *aead) block(out *[64]byte, nonce []byte, n uint32) {
	s := [16]uint32{0x61707865, 0x3320646e, 0x79622d32, 0x6b206574}
	copy(s[4:], a.key[:])
	s[12] = n
	for i := range 3 {
		s[13+i] = binary.LittleEndian.Uint32(nonce[4*i:])
	}
	x := s
	for range 10 {
		x[0], x[4], x[8], x[12] = quarter(x[0], x[4], x[8], x[12])
		x[1], x[5], x[9], x[13] = quarter(x[1], x[5], x[9], x[13])
		x[2], x[6], x[10], x[14] = quarter(x[2], x[6], x[10], x[14])
		x[3], x[7], x[11], x[15] = quarter(x[3], x[7], x[11], x[15])
		x[0], x[5], x[10], x[15] = quarter(x[0], x[5], x[10], x[15])
		x[1], x[6], x[11], x[12] = quarter(x[1], x[6], x[11], x[12])
		x[2], x[7], x[8], x[13] = quarter(x[2], x[7], x[8], x[13])
		x[3], x[4], x[9], x[14] = quarter(x[3], x[4], x[9], x[14])
	}
	for i := range x {
		binary.LittleEndian.PutUint32(out[4*i:], x[i]+s[i])
	}
}

// xor en- or decrypts src into dst, from block 1.
func (a *aead) xor(dst, src, nonce []byte) {
	var ks [64]byte
	for n := uint32(1); len(src) > 0; n++ {
		a.block(&ks, nonce, n)
		k := subtle.XORBytes(dst, src, ks[:])
		dst, src = dst[k:], src[k:]
	}
}

// poly is Poly1305: h = (h + block) * r mod 2^130 - 5.
type poly struct {
	h0, h1, h2 uint64
	r0, r1     uint64
	s0, s1     uint64
}

// block adds 16 bytes.
func (p *poly) block(b []byte) {
	var c uint64
	p.h0, c = bits.Add64(p.h0, binary.LittleEndian.Uint64(b), 0)
	p.h1, c = bits.Add64(p.h1, binary.LittleEndian.Uint64(b[8:]), c)
	p.h2 += c + 1

	// h2 is at most 7 and r is clamped, so nothing here overflows
	h00, l00 := bits.Mul64(p.h0, p.r0)
	h01, l01 := bits.Mul64(p.h0, p.r1)
	h10, l10 := bits.Mul64(p.h1, p.r0)
	h11, l11 := bits.Mul64(p.h1, p.r1)
	t0 := l00
	t1, c1 := bits.Add64(h00, l01, 0)
	t2, c2 := bits.Add64(h01, l11, c1)
	t3 := h11 + c2
	t1, c1 = bits.Add64(t1, l10, 0)
	t2, c2 = bits.Add64(t2, h10, c1)
	t3 += c2
	t2, c2 = bits.Add64(t2, p.h2*p.r0, 0)
	t3 += c2 + p.h2*p.r1

	// t = low 130 bits + 2^130 q; add 5q = 4q + q
	p.h0, p.h1, p.h2 = t0, t1, t2&3
	q0, q1 := t2&^3, t3 // 4q
	p.h0, c = bits.Add64(p.h0, q0, 0)
	p.h1, c = bits.Add64(p.h1, q1, c)
	p.h2 += c
	q0, q1 = q0>>2|q1<<62, q1>>2
	p.h0, c = bits.Add64(p.h0, q0, 0)
	p.h1, c = bits.Add64(p.h1, q1, c)
	p.h2 += c
}

// padded adds b, filled up with zeros.
func (p *poly) padded(b []byte) {
	for ; len(b) >= 16; b = b[16:] {
		p.block(b)
	}
	if len(b) > 0 {
		var t [16]byte
		copy(t[:], b)
		p.block(t[:])
	}
}

func (a *aead) tag(nonce, ct, ad []byte) (tag [16]byte) {
	var ks [64]byte
	a.block(&ks, nonce, 0)
	le := binary.LittleEndian
	p := poly{r0: le.Uint64(ks[:]) & 0x0FFFFFFC0FFFFFFF, r1: le.Uint64(ks[8:]) & 0x0FFFFFFC0FFFFFFC,
		s0: le.Uint64(ks[16:]), s1: le.Uint64(ks[24:])}
	p.padded(ad)
	p.padded(ct)
	var n [16]byte
	le.PutUint64(n[:], uint64(len(ad)))
	le.PutUint64(n[8:], uint64(len(ct)))
	p.block(n[:])

	// h - p if that isn't negative
	g0, b := bits.Sub64(p.h0, 0xFFFFFFFFFFFFFFFB, 0)
	g1, b := bits.Sub64(p.h1, 0xFFFFFFFFFFFFFFFF, b)
	_, b = bits.Sub64(p.h2, 3, b)
	h0 := p.h0&-b | g0&^-b
	h1 := p.h1&-b | g1&^-b
	h0, c := bits.Add64(h0, p.s0, 0)
	h1, _ = bits.Add64(h1, p.s1, c)
	le.PutUint64(tag[:], h0)
	le.PutUint64(tag[8:], h1)
	return tag
}

// Seal may work in place (dst = plaintext[:0]).
func (a *aead) Seal(dst, nonce, plaintext, ad []byte) []byte {
	if len(nonce) != NonceSize {
		panic("ccpoly: bad nonce length")
	}
	n := len(dst)
	dst = append(dst, plaintext...)
	a.xor(dst[n:], dst[n:], nonce)
	t := a.tag(nonce, dst[n:], ad)
	return append(dst, t[:]...)
}

func (a *aead) Open(dst, nonce, ciphertext, ad []byte) ([]byte, error) {
	if len(nonce) != NonceSize {
		panic("ccpoly: bad nonce length")
	}
	n := len(ciphertext) - Overhead
	if n < 0 {
		return nil, errors.New("ccpoly: message authentication failed")
	}
	t := a.tag(nonce, ciphertext[:n], ad)
	if subtle.ConstantTimeCompare(t[:], ciphertext[n:]) != 1 {
		return nil, errors.New("ccpoly: message authentication failed")
	}
	k := len(dst)
	dst = append(dst, ciphertext[:n]...)
	a.xor(dst[k:], dst[k:], nonce)
	return dst, nil
}
