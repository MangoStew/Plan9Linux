package main

import (
	"fmt"
	"image"
	"image/color"
	"log"
	"strings"
	"time"

	"plan9linux/gui/panel"
)

// bar draws lines, and knows what is where.
type bar struct {
	s     *shows
	font  *panel.Font
	areas []area
	ticks time.Duration // how often the date in it changes; 0: there is none
}

type area struct {
	x0, x1 int
	button int // as mouse has them
	text   string
}

// piece is text of one look. at is l, c or r.
type piece struct {
	at     byte
	text   string
	fg     color.NRGBA
	bg     *color.NRGBA
	pill   bool   // bg is a rounded label, not all of the bar's height
	shape  string // dot, ring or line, instead of text
	clicks []area // x0, x1 not set
}

// parse reads a line for monitor out, at time t.
func parse(l, out string, t time.Time) (ps []piece, ticks time.Duration) {
	cur := piece{at: 'l', fg: colour(*fg)}
	mine := true
	var text strings.Builder
	flush := func() {
		if text.Len() > 0 && mine {
			p := cur
			p.text = text.String()
			p.clicks = append([]area(nil), cur.clicks...)
			ps = append(ps, p)
		}
		text.Reset()
	}
	for i := 0; i < len(l); {
		if strings.HasPrefix(l[i:], "%%") {
			text.WriteByte('%')
			i += 2
			continue
		}
		end := strings.IndexByte(l[i:], '}')
		if !strings.HasPrefix(l[i:], "%{") || end < 3 {
			text.WriteByte(l[i])
			i++
			continue
		}
		tag := l[i+2 : i+end]
		i += end + 1
		arg := tag[1:]
		switch tag[0] {
		case 'l', 'c', 'r':
			flush()
			cur.at = tag[0]
		case 'F':
			flush()
			if c, err := panel.ParseColor(arg); err == nil {
				cur.fg = c
			} else {
				cur.fg = colour(*fg)
			}
		case 'B', 'P':
			flush()
			cur.pill = tag[0] == 'P' && arg != "-"
			if c, err := panel.ParseColor(arg); err == nil {
				cur.bg = &c
			} else {
				cur.bg = nil
			}
		case 'G':
			flush()
			s := strings.TrimPrefix(arg, ":")
			if mine && (s == "dot" || s == "ring" || s == "line") {
				p := cur
				p.shape = s
				p.clicks = append([]area(nil), cur.clicks...)
				ps = append(ps, p)
			}
		case 'S':
			flush()
			arg = strings.TrimPrefix(arg, ":")
			mine = arg == "" || arg == out
		case 'D':
			if s, tk := date(strings.TrimPrefix(arg, ":"), t); mine {
				text.WriteString(s)
				if ticks == 0 || tk < ticks {
					ticks = tk
				}
			}
		case 'A':
			flush()
			b, cmd, ok := strings.Cut(arg, ":")
			if !ok {
				if n := len(cur.clicks); n > 0 {
					cur.clicks = cur.clicks[:n-1]
				}
				continue
			}
			n := 1
			if len(b) == 1 && b[0] >= '1' && b[0] <= '5' {
				n = int(b[0] - '0')
			}
			cur.clicks = append(cur.clicks, area{button: 1 << (n - 1), text: cmd})
		}
	}
	flush()
	return ps, ticks
}

// date is strftime, as much as a bar needs, and how long it stays right.
func date(f string, t time.Time) (string, time.Duration) {
	if f == "" {
		f = "%H:%M"
	}
	ticks := time.Minute
	var b strings.Builder
	for i := 0; i < len(f); i++ {
		if f[i] != '%' || i+1 == len(f) {
			b.WriteByte(f[i])
			continue
		}
		i++
		layouts := map[byte]string{'H': "15", 'I': "03", 'M': "04", 'S': "05", 'p': "PM", 'd': "02", 'e': "_2",
			'm': "01", 'y': "06", 'Y': "2006", 'a': "Mon", 'A': "Monday", 'b': "Jan", 'B': "January",
			'F': "2006-01-02", 'T': "15:04:05", 'R': "15:04", 'Z': "MST"}
		if f[i] == 'S' || f[i] == 'T' {
			ticks = time.Second
		}
		if l, ok := layouts[f[i]]; ok {
			b.WriteString(t.Format(l))
		} else {
			b.WriteByte(f[i])
		}
	}
	return b.String(), ticks
}

func (b *bar) draw(p *panel.Panel, l string) error {
	c, err := p.Canvas()
	if err != nil {
		return err
	}
	var ps []piece
	ps, b.ticks = parse(l, b.s.out.Name, time.Now())
	b.areas = nil
	c.Clear(color.Transparent)
	c.Rect(c.Bounds(), float32(b.s.px(*radius)), colour(*bg))

	width := func(at byte) (w float64) {
		for _, p := range ps {
			if p.at == at {
				w += b.width(p, float64(c.H))
			}
		}
		return w
	}
	// the ends have what they need, and the middle what is left
	end := float64(b.s.px(*pad))
	full := float64(c.W)
	lw, rw := width('l'), width('r')
	left := end + lw
	right := max(full-end-rw, left)
	gap := float64(b.s.px(16))
	mw := width('c')
	room := right - left - 2*gap
	mid := min(max((full-mw)/2, left+gap), max(right-gap-mw, left+gap))
	b.put(c, ps, 'l', end, full-end)
	b.put(c, ps, 'r', right, full-end)
	if room > 0 {
		b.put(c, ps, 'c', mid, left+gap+room)
	}
	return p.Show()
}

// inset is the room above and below a label in a bar h high.
func inset(h float64) float64 { return float64(int(h/6 + 0.5)) }

// width is what p needs; a label is never narrower than it is high, so that
// one digit has a circle, and they line up.
func (b *bar) width(p piece, h float64) float64 {
	if p.shape != "" {
		return shapeWidth(p.shape, h)
	}
	w := b.font.Width(p.text)
	if p.pill {
		h -= 2 * inset(h)
		w = max(w+h/2, h)
	}
	return w
}

// shapeWidth is in whole pixels, so that shapes touch.
func shapeWidth(shape string, h float64) float64 {
	if shape == "line" {
		return float64(int(h*0.4 + 0.5))
	}
	return float64(int(h/6+0.5) * 2)
}

func (b *bar) shape(c *panel.Canvas, p piece, r image.Rectangle) {
	thick := max(b.s.px(2), 1)
	d := r.Dx()
	if p.shape == "line" {
		d = thick
	}
	r.Min.Y = (c.H - d) / 2
	r.Max.Y = r.Min.Y + d
	switch p.shape {
	case "line":
		c.Rect(r, 0, p.fg)
	case "dot":
		c.Rect(r, float32(d)/2, p.fg)
	case "ring":
		c.Ring(r, float32(thick), p.fg)
	}
}

// put draws the pieces for one place from x on, as far as max.
func (b *bar) put(c *panel.Canvas, ps []piece, at byte, x, max float64) {
	y := b.font.Middle(0, float64(c.H))
	for _, p := range ps {
		if p.at != at || x >= max {
			continue
		}
		s := p.text
		if !p.pill {
			s = b.font.Fit(s, max-x)
		}
		w := b.width(piece{text: s, pill: p.pill, shape: p.shape}, float64(c.H))
		if x+w > max+1 {
			break
		}
		r := image.Rect(int(x), 0, int(x+w+0.5), c.H)
		at := x
		if p.pill {
			d := int(inset(float64(c.H)))
			l := image.Rect(int(x), d, int(x)+int(w+0.5), c.H-d)
			if p.bg != nil {
				c.Rect(l, float32(l.Dy())/2, *p.bg)
			}
			at = float64(l.Min.X) + (float64(l.Dx())-b.font.Width(s))/2
		} else if p.bg != nil {
			c.Rect(r, 0, *p.bg)
		}
		if p.shape != "" {
			b.shape(c, p, r)
		} else {
			c.Text(at, y, s, b.font, p.fg)
		}
		for _, a := range p.clicks {
			a.x0, a.x1 = r.Min.X, r.Max.X
			b.areas = append(b.areas, a)
		}
		x += w
	}
}

func (b *bar) click(at image.Point, buttons int) {
	for i := len(b.areas) - 1; i >= 0; i-- { // the innermost first
		a := b.areas[i]
		if at.X < a.x0 || at.X >= a.x1 || at.Y < 0 || buttons&a.button == 0 {
			continue
		}
		if !*do {
			fmt.Println(a.text)
		} else if err := desk.Write("ctl", "do "+a.text); err != nil {
			log.Print(err)
		}
		return
	}
}
