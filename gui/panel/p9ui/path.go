package main

import (
	"errors"
	"fmt"
	"math"
	"strconv"

	"plan9linux/gui/panel"
)

type pt struct{ x, y float64 }

func (a pt) add(b pt) pt           { return pt{a.x + b.x, a.y + b.y} }
func (a pt) sub(b pt) pt           { return pt{a.x - b.x, a.y - b.y} }
func (a pt) mul(k float64) pt      { return pt{a.x * k, a.y * k} }
func (a pt) to(b pt, t float64) pt { return a.add(b.sub(a).mul(t)) }

// seg is a piece of an outline: a move, a line or a cubic, to p; or the end
// of a closed one.
type seg struct {
	kind    byte // M, L, C, Z
	b, c, p pt
}

// parsePath reads SVG's path data: all of its commands.
func parsePath(s string) ([]seg, error) {
	var out []seg
	var at, start, ctl pt // ctl: the last curve's, for S and T
	var cmd, last byte
	i := 0
	skip := func() {
		for i < len(s) && (s[i] == ' ' || s[i] == ',' || s[i] == '\t') {
			i++
		}
	}
	num := func() (float64, error) {
		skip()
		j, dot, exp := i, false, false
		for ; j < len(s); j++ {
			c := s[j]
			switch {
			case c >= '0' && c <= '9':
			case c == '.' && !dot && !exp:
				dot = true
			case (c == 'e' || c == 'E') && !exp && j > i:
				exp = true
			case (c == '-' || c == '+') && (j == i || s[j-1] == 'e' || s[j-1] == 'E'):
			default:
				goto end
			}
		}
	end:
		v, err := strconv.ParseFloat(s[i:j], 64)
		if err != nil || !(math.Abs(v) <= maxCoord) {
			return 0, fmt.Errorf("path: %c wants a number at %q", cmd, s[i:min(len(s), i+12)])
		}
		i = j
		return v, nil
	}
	flag := func() (bool, error) { // may have nothing after it
		skip()
		if i < len(s) && (s[i] == '0' || s[i] == '1') {
			i++
			return s[i-1] == '1', nil
		}
		return false, errors.New("path: A wants 0 or 1")
	}
	for {
		skip()
		if i == len(s) {
			return out, nil
		}
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z':
			cmd = c
			i++
		case cmd == 0 || cmd|32 == 'z':
			return nil, fmt.Errorf("path: a command, not %q", s[i:min(len(s), i+12)])
		}
		if len(out) == 0 && cmd|32 != 'm' {
			return nil, errors.New("path: it begins with M")
		}
		if len(out) >= maxOps {
			return nil, errors.New("path: too long")
		}
		rel := cmd >= 'a'
		up := cmd &^ 32
		var n [6]float64
		get := func(k int) error {
			for j := range k {
				var err error
				if n[j], err = num(); err != nil {
					return err
				}
			}
			return nil
		}
		p := func(j int) pt {
			q := pt{n[j], n[j+1]}
			if rel {
				q = q.add(at)
			}
			return q
		}
		if len(out) > 0 && out[len(out)-1].kind == 'Z' && up != 'M' && up != 'Z' {
			out = append(out, seg{kind: 'M', p: at})
		}
		cube := func(b, c, d pt) {
			out = append(out, seg{'C', b, c, d})
			at = d
		}
		quad := func(q, d pt) {
			ctl = q
			cube(at.to(q, 2./3), d.to(q, 2./3), d)
		}
		var err error
		switch up {
		case 'M':
			if err = get(2); err == nil {
				at = p(0)
				start = at
				out = append(out, seg{kind: 'M', p: at})
				cmd-- // more pairs are lines: L or l
			}
		case 'L':
			if err = get(2); err == nil {
				at = p(0)
				out = append(out, seg{kind: 'L', p: at})
			}
		case 'H', 'V':
			if err = get(1); err == nil {
				v := &at.x
				if up == 'V' {
					v = &at.y
				}
				if rel {
					n[0] += *v
				}
				*v = n[0]
				out = append(out, seg{kind: 'L', p: at})
			}
		case 'C':
			if err = get(6); err == nil {
				b, c, d := p(0), p(2), p(4)
				ctl = c
				cube(b, c, d)
			}
		case 'S':
			if err = get(4); err == nil {
				b := at
				if last == 'C' || last == 'S' {
					b = at.add(at.sub(ctl))
				}
				c, d := p(0), p(2)
				ctl = c
				cube(b, c, d)
			}
		case 'Q':
			if err = get(4); err == nil {
				quad(p(0), p(2))
			}
		case 'T':
			if err = get(2); err == nil {
				q := at
				if last == 'Q' || last == 'T' {
					q = at.add(at.sub(ctl))
				}
				quad(q, p(0))
			}
		case 'A':
			var large, sweep bool
			if err = get(3); err == nil {
				if large, err = flag(); err == nil {
					sweep, err = flag()
				}
			}
			r, turn := pt{math.Abs(n[0]), math.Abs(n[1])}, n[2]
			if err == nil {
				err = get(2)
			}
			if err == nil {
				arc(at, p(0), r, turn, large, sweep, func(s seg) { out = append(out, s) })
				at = p(0)
			}
		case 'Z':
			out = append(out, seg{kind: 'Z'})
			at = start
		default:
			err = fmt.Errorf("path: no command %c", cmd)
		}
		if err != nil {
			return nil, err
		}
		last = up
	}
}

// arc is SVG's elliptical arc from a to d, as cubics (SVG 1.1, F.6).
func arc(a, d, r pt, turn float64, large, sweep bool, do func(seg)) {
	if a == d {
		return
	}
	if r.x < 1e-9 || r.y < 1e-9 {
		do(seg{kind: 'L', p: d})
		return
	}
	sin, cos := math.Sincos(turn * math.Pi / 180)
	h := a.sub(d).mul(0.5)
	u := pt{cos*h.x + sin*h.y, -sin*h.x + cos*h.y}
	if l := u.x*u.x/(r.x*r.x) + u.y*u.y/(r.y*r.y); l > 1 { // too small to reach
		r = r.mul(math.Sqrt(l))
	}
	q := r.x*r.x*u.y*u.y + r.y*r.y*u.x*u.x
	k := math.Sqrt(max(0, r.x*r.x*r.y*r.y-q) / q)
	if large == sweep {
		k = -k
	}
	m := pt{k * r.x * u.y / r.y, -k * r.y * u.x / r.x} // the middle, turned
	mid := pt{cos*m.x - sin*m.y, sin*m.x + cos*m.y}.add(a.to(d, 0.5))
	t0 := math.Atan2((u.y-m.y)/r.y, (u.x-m.x)/r.x)
	dt := math.Atan2((-u.y-m.y)/r.y, (-u.x-m.x)/r.x) - t0
	if sweep && dt < 0 {
		dt += 2 * math.Pi
	} else if !sweep && dt > 0 {
		dt -= 2 * math.Pi
	}
	n := max(1, int(math.Ceil(math.Abs(dt)/(math.Pi/2)-1e-9)))
	dt /= float64(n)
	at := func(x, y float64) pt { // on the unit circle, to here
		x, y = x*r.x, y*r.y
		return pt{cos*x - sin*y, sin*x + cos*y}.add(mid)
	}
	f := 4. / 3 * math.Tan(dt/4)
	for i := range n {
		s0, c0 := math.Sincos(t0 + float64(i)*dt)
		s1, c1 := math.Sincos(t0 + float64(i+1)*dt)
		s := seg{'C', at(c0-f*s0, s0+f*c0), at(c1+f*s1, s1-f*c1), at(c1, s1)}
		if i == n-1 {
			s.p = d
		}
		do(s)
	}
}

// placed is the path k times as large, then moved by o.
func placed(l []seg, o pt, k float64) []seg {
	r := make([]seg, len(l))
	for i, s := range l {
		r[i] = seg{s.kind, s.b.mul(k).add(o), s.c.mul(k).add(o), s.p.mul(k).add(o)}
	}
	return r
}

// bounds is where the path is, at most.
func bounds(l []seg) (lo, hi pt) {
	lo, hi = pt{math.Inf(1), math.Inf(1)}, pt{math.Inf(-1), math.Inf(-1)}
	in := func(p pt) {
		lo = pt{min(lo.x, p.x), min(lo.y, p.y)}
		hi = pt{max(hi.x, p.x), max(hi.y, p.y)}
	}
	for _, s := range l {
		switch s.kind {
		case 'C':
			in(s.b)
			in(s.c)
			fallthrough
		case 'M', 'L':
			in(s.p)
		}
	}
	return
}

func fill(l []seg, z panel.Path) {
	open := false
	for _, s := range l {
		switch s.kind {
		case 'M':
			if open {
				z.Close()
			}
			z.Move(float32(s.p.x), float32(s.p.y))
			open = true
		case 'L':
			z.Line(float32(s.p.x), float32(s.p.y))
		case 'C':
			z.Cube(float32(s.b.x), float32(s.b.y), float32(s.c.x), float32(s.c.y), float32(s.p.x), float32(s.p.y))
		case 'Z':
			z.Close()
			open = false
		}
	}
}

// lines is the path as straight pieces, those of a curve too short to see.
// The closed ones end where they begin.
func lines(l []seg) (all [][]pt, closed []bool) {
	var cur []pt
	end := func(z bool) {
		if len(cur) > 0 {
			all, closed = append(all, cur), append(closed, z)
		}
		cur = nil
	}
	to := func(p pt) {
		if n := len(cur); n == 0 || math.Hypot(p.x-cur[n-1].x, p.y-cur[n-1].y) > 1e-3 {
			cur = append(cur, p)
		}
	}
	for _, s := range l {
		switch s.kind {
		case 'M':
			end(false)
			to(s.p)
		case 'L':
			to(s.p)
		case 'C':
			a := cur[len(cur)-1]
			long := math.Hypot(s.b.x-a.x, s.b.y-a.y) + math.Hypot(s.c.x-s.b.x, s.c.y-s.b.y) + math.Hypot(s.p.x-s.c.x, s.p.y-s.c.y)
			n := int(max(4, min(100, math.Sqrt(long)*2)))
			for i := 1; i <= n; i++ {
				t := float64(i) / float64(n)
				ab, bc, cd := a.to(s.b, t), s.b.to(s.c, t), s.c.to(s.p, t)
				to(ab.to(bc, t).to(bc.to(cd, t), t))
			}
		case 'Z':
			if len(cur) > 0 { // not twice
				to(cur[0])
				end(true)
			}
		}
	}
	end(false)
	return
}

// stroke draws along the path with a round pen, w thick. A piece of the way
// is a rectangle, and a turn a sector on its outer side; they meet at their
// edges, for where two overlap there the edge isn't smooth. Only what is left
// of those outlines when they are added up is drawn: the left side on the way
// there, the right one on the way back.
func stroke(l []seg, w float64, z panel.Path) {
	w /= 2
	line := func(p pt) { z.Line(float32(p.x), float32(p.y)) }
	// arc goes round p, from p+d on, clockwise by turn, without its first point
	arc := func(p, d pt, turn float64) {
		n := max(1, int(math.Ceil(turn*(1+math.Sqrt(w)))))
		for i := 1; i <= n; i++ {
			sin, cos := math.Sincos(turn * float64(i) / float64(n))
			line(pt{p.x + d.x*cos - d.y*sin, p.y + d.x*sin + d.y*cos})
		}
	}
	// side goes along one side, the left one of ps. ds are the ways to it,
	// of each piece, and turns what is between a piece and the next.
	side := func(ps, ds []pt, turns []float64, k float64) {
		n := len(ds)
		for i := range n {
			j := i
			if k < 0 {
				j = n - 1 - i
			}
			a, b := ps[j], ps[j+1]
			if k < 0 {
				a, b = b, a
			}
			d := ds[j].mul(k)
			line(a.add(d))
			line(b.add(d))
			if i == n-1 {
				return
			}
			turn := turns[j]
			if k < 0 {
				turn = -turns[j-1]
			}
			if turn > 0 {
				arc(b, d, turn)
			} else if -turn*w*w > 0.01 { // else it is too little to see
				line(b)
			}
		}
	}
	var ds []pt
	var turns []float64
	all, closed := lines(l)
	for i, ps := range all {
		n := len(ps) - 1
		if n == 0 {
			d := pt{w, 0}
			z.Move(float32(ps[0].x+w), float32(ps[0].y))
			arc(ps[0], d, 2*math.Pi)
			z.Close()
			continue
		}
		ds, turns = ds[:0], turns[:0]
		for j := range n {
			d := ps[j+1].sub(ps[j])
			ds = append(ds, pt{d.y, -d.x}.mul(w/math.Hypot(d.x, d.y)))
		}
		for j := range n { // the last one: to the first, if it is closed
			d0, d1 := ds[j], ds[(j+1)%n]
			turns = append(turns, math.Atan2(d0.x*d1.y-d0.y*d1.x, d0.x*d1.x+d0.y*d1.y))
		}
		start := ps[0].add(ds[0])
		z.Move(float32(start.x), float32(start.y))
		side(ps, ds, turns, 1)
		if !closed[i] {
			arc(ps[n], ds[n-1], math.Pi)
			side(ps, ds, turns, -1)
			arc(ps[0], ds[0].mul(-1), math.Pi)
			z.Close()
			continue
		}
		// two rings, joined where they began
		if t := turns[n-1]; t > 0 {
			arc(ps[n], ds[n-1], t)
		} else {
			line(ps[n])
		}
		z.Close()
		start = ps[n].sub(ds[n-1])
		z.Move(float32(start.x), float32(start.y))
		side(ps, ds, turns, -1)
		if t := -turns[n-1]; t > 0 {
			arc(ps[0], ds[0].mul(-1), t)
		} else {
			line(ps[0])
		}
		z.Close()
	}
}

// box is a rectangle with round corners, the one way round or the other.
func box(x, y, w, h, r float64, back bool) []seg {
	r = max(0, min(r, w/2, h/2))
	const q = 0.5522847
	b := r * (1 - q)
	l := []seg{
		{kind: 'M', p: pt{r, 0}},
		{kind: 'L', p: pt{w - r, 0}}, {'C', pt{w - b, 0}, pt{w, b}, pt{w, r}},
		{kind: 'L', p: pt{w, h - r}}, {'C', pt{w, h - b}, pt{w - b, h}, pt{w - r, h}},
		{kind: 'L', p: pt{r, h}}, {'C', pt{b, h}, pt{0, h - b}, pt{0, h - r}},
		{kind: 'L', p: pt{0, r}}, {'C', pt{0, b}, pt{b, 0}, pt{r, 0}},
		{kind: 'Z'},
	}
	for i := range l {
		for _, p := range []*pt{&l[i].b, &l[i].c, &l[i].p} {
			if back {
				p.x = w - p.x
			}
			*p = p.add(pt{x, y})
		}
	}
	return l
}
