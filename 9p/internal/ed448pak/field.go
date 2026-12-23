package ed448pak

import "math/bits"

// fe is an element of GF(p), p = 2^448 - 2^224 - 1: eight limbs of 56 bits,
// little-endian. Between operations limbs may be a little over 56 bits.
// Nothing here branches on, or indexes by, a value.
type fe [8]uint64

const mask56 = 1<<56 - 1

var one = fe{1}

func carry(z *fe) {
	c := z[7] >> 56
	z[7] &= mask56
	z[4] += c // 2^448 = 2^224 + 1
	z[0] += c
	for i := 0; i < 7; i++ {
		z[i+1] += z[i] >> 56
		z[i] &= mask56
	}
}

func add(a, b fe) fe {
	for i := range a {
		a[i] += b[i]
	}
	carry(&a)
	return a
}

func sub(a, b fe) fe {
	for i := range a { // a + 2p - b
		a[i] += 2*mask56 - b[i]
	}
	a[4] -= 2
	carry(&a)
	return a
}

func neg(a fe) fe { return sub(fe{}, a) }

func mul(a, b fe) fe {
	var hi, lo [15]uint64
	acc := func(i int, h, l uint64) {
		var c uint64
		lo[i], c = bits.Add64(lo[i], l, 0)
		hi[i], _ = bits.Add64(hi[i], h, c)
	}
	for i := range a {
		for j := range b {
			h, l := bits.Mul64(a[i], b[j])
			acc(i+j, h, l)
		}
	}
	for i := 14; i >= 8; i-- {
		acc(i-4, hi[i], lo[i])
		acc(i-8, hi[i], lo[i])
	}
	var z fe
	var c uint64
	for i := range z {
		acc(i, 0, c)
		z[i] = lo[i] & mask56
		c = hi[i]<<8 | lo[i]>>56
	}
	// c < 2^64 - 2^57: limbs are under 2^57, so a column is under 2^119
	z[0] += c
	z[4] += c
	for i := 0; i < 7; i++ {
		z[i+1] += z[i] >> 56
		z[i] &= mask56
	}
	carry(&z)
	return z
}

// freeze returns the canonical form, below p.
func freeze(a fe) fe {
	for range 3 {
		carry(&a)
	}
	// a < 2^448 now; a >= p exactly if a + 2^224 + 1 reaches 2^448
	t := a
	t[0]++
	t[4]++
	for i := 0; i < 7; i++ {
		t[i+1] += t[i] >> 56
		t[i] &= mask56
	}
	ge := t[7] >> 56
	t[7] &= mask56
	return sel(ge, t, a)
}

// sel is a if c is 1, b if it is 0.
func sel(c uint64, a, b fe) fe {
	m := -c
	for i := range a {
		a[i] = a[i]&m | b[i]&^m
	}
	return a
}

// isZero is 1 if a is 0, else 0.
func isZero(a fe) uint64 {
	a = freeze(a)
	var x uint64
	for _, l := range a {
		x |= l
	}
	return 1 ^ (x|-x)>>63
}

func equal(a, b fe) uint64 { return isZero(sub(a, b)) }

// high is 1 if a > (p-1)/2, that is, if 2a mod p is odd.
func high(a fe) uint64 { return freeze(add(a, a))[0] & 1 }

// abs is a or -a, whichever is at most (p-1)/2.
func abs(a fe) fe { return sel(high(a), neg(a), a) }

func sqrn(a fe, n int) fe {
	for range n {
		a = mul(a, a)
	}
	return a
}

// isr is a^((p-3)/4): 1/sqrt(a) if a is a square, 0 if a is 0.
func isr(a fe) fe {
	// (p-3)/4 = 2^446 - 2^222 - 1 = (2^223 - 1)*2^223 + (2^222 - 1)
	// x(n) = a^(2^n - 1), and x(m+n) = x(m)^(2^n) * x(n)
	x := func(xm, xn fe, n int) fe { return mul(sqrn(xm, n), xn) }
	x1 := a
	x2 := x(x1, x1, 1)
	x3 := x(x2, x1, 1)
	x6 := x(x3, x3, 3)
	x12 := x(x6, x6, 6)
	x24 := x(x12, x12, 12)
	x27 := x(x24, x3, 3)
	x54 := x(x27, x27, 27)
	x108 := x(x54, x54, 54)
	x111 := x(x108, x3, 3)
	x222 := x(x111, x111, 111)
	x223 := x(x222, x1, 1)
	return mul(sqrn(x223, 223), x222)
}

// inv is 1/a, or 0 for 0: a^(p-2), and p-2 = 4*(p-3)/4 + 1.
func inv(a fe) fe { return mul(sqrn(isr(a), 2), a) }

// fromBytes takes 56 big-endian bytes; they may be p or more.
func fromBytes(b []byte) fe {
	_ = b[55]
	var z fe
	for i := range z {
		for _, c := range b[49-7*i : 56-7*i] {
			z[i] = z[i]<<8 | uint64(c)
		}
	}
	return z
}

func (a fe) bytes() []byte {
	a = freeze(a)
	b := make([]byte, 56)
	for i, l := range a {
		for j := range 7 {
			b[55-7*i-j] = byte(l >> (8 * j))
		}
	}
	return b
}
