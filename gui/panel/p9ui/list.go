package main

import (
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"math"
	"os"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"

	"plan9linux/gui/panel"
)

// The drawing language, a command a line; see main.go. A picture is a list
// of these, drawn in order.

const (
	maxCoord = 1e4
	maxPixel = 3e4 // off the canvas costs time too
	maxPen   = 1000
	maxOps   = 20000
	maxSide  = 8192 // of an image, as shown
)

type op struct {
	kind       string
	x, y, w, h float64 // line: from x y to w h
	radius     float64
	border     float64 // rect: only the edge, so thick
	width      float64 // line, path: how thick, and 0 fills; text: it is cut at
	size       float64
	scale      float64
	color      color.NRGBA
	font       string
	align      string
	cover      bool
	once       bool   // the image isn't kept
	s          string // text, file or name
	path       []seg
	clip       *area // nothing of it is outside; nil: anywhere
}

type area struct{ x0, y0, x1, y1 float64 }

func (a *area) has(x, y float64) bool {
	return a == nil || x >= a.x0 && y >= a.y0 && x < a.x1 && y < a.y1
}

// words splits a line. "..." is one word, in which \ is for the next
// character; quoted says which were.
func words(l string) (w []string, quoted []bool, err error) {
	for {
		l = strings.TrimLeft(l, " \t\r")
		if l == "" {
			return w, quoted, nil
		}
		if l[0] != '"' {
			n := strings.IndexAny(l, " \t\r")
			if n < 0 {
				n = len(l)
			}
			w, quoted = append(w, l[:n]), append(quoted, false)
			l = l[n:]
			continue
		}
		var b strings.Builder
		i := 1
		for ; i < len(l) && l[i] != '"'; i++ {
			if l[i] == '\\' && i+1 < len(l) {
				i++
			}
			b.WriteByte(l[i])
		}
		if i >= len(l) {
			return nil, nil, errors.New(`no closing "`)
		}
		w, quoted = append(w, b.String()), append(quoted, true)
		l = l[i+1:]
	}
}

func number(s string) (float64, error) {
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || !(math.Abs(v) <= maxCoord) {
		return 0, fmt.Errorf("bad number %q", s)
	}
	return v, nil
}

// What each command has: its numbers, whether a string follows, its options.
var commands = map[string]struct {
	nums int
	str  string
	opts string
}{
	"rect":  {4, "", " radius color border "},
	"text":  {2, "the text", " color size font align width "},
	"image": {4, "a file", " cover once "},
	"line":  {4, "", " color width "},
	"path":  {0, "the path", " at scale color width "},
	"click": {4, "a name", ""},

	"clip":   {4, "", ""}, // for those after it; these two aren't ops, see drawHandle
	"unclip": {0, "", ""},
}

func parseOp(line string) (op, error) {
	w, quoted, err := words(line)
	if err != nil {
		return op{}, err
	}
	if len(w) == 0 {
		return op{}, errors.New("empty")
	}
	k, ok := commands[w[0]]
	if !ok {
		return op{}, fmt.Errorf("no command %q (rect, text, image, line, path, click, clip, unclip, show)", w[0])
	}
	o := op{kind: w[0], size: 14, scale: 1, font: "sans", color: color.NRGBA{0xe8, 0xe4, 0xd0, 0xff}}
	if o.kind == "line" {
		o.width = 1
	}
	fail := func(err error) (op, error) { return op{}, fmt.Errorf("%s: %w", o.kind, err) }
	w, quoted = w[1:], quoted[1:]
	if len(w) < k.nums {
		return fail(fmt.Errorf("wants %d numbers", k.nums))
	}
	for i, p := range []*float64{&o.x, &o.y, &o.w, &o.h}[:k.nums] {
		if *p, err = number(w[i]); err != nil {
			return fail(err)
		}
	}
	w, quoted = w[k.nums:], quoted[k.nums:]
	if k.str != "" {
		if len(w) == 0 {
			return fail(errors.New("wants " + k.str))
		}
		o.s = w[0]
		w, quoted = w[1:], quoted[1:]
	}
	for len(w) > 0 {
		name := w[0]
		if quoted[0] || !strings.Contains(k.opts, " "+name+" ") {
			return fail(fmt.Errorf("no option %q", name))
		}
		w, quoted = w[1:], quoted[1:]
		if name == "cover" || name == "once" {
			o.cover, o.once = o.cover || name == "cover", o.once || name == "once"
			continue
		}
		n := 1
		if name == "at" {
			n = 2
		}
		if len(w) < n {
			return fail(errors.New(name + " wants a value"))
		}
		switch name {
		case "color":
			o.color, err = panel.ParseColor(w[0])
		case "font":
			if o.font = w[0]; o.font == "" || o.font[0] == '-' {
				err = errors.New("bad font")
			}
		case "align":
			if o.align = w[0]; o.align != "left" && o.align != "center" && o.align != "right" {
				err = errors.New("align left, center or right")
			}
		case "at":
			if o.x, err = number(w[0]); err == nil {
				o.y, err = number(w[1])
			}
		default:
			p := map[string]*float64{"radius": &o.radius, "border": &o.border, "width": &o.width, "size": &o.size, "scale": &o.scale}[name]
			if *p, err = number(w[0]); err == nil && *p < 0 {
				err = errors.New(name + " is less than 0")
			}
		}
		if err != nil {
			return fail(err)
		}
		w, quoted = w[n:], quoted[n:]
	}
	switch o.kind {
	case "path", "line":
		if o.width > maxPen {
			return fail(errors.New("too wide"))
		}
		if o.kind == "line" {
			break
		}
		if o.path, err = parsePath(o.s); err != nil {
			return op{}, err
		}
	case "text":
		if o.size < 1 || o.size > 1000 {
			return fail(errors.New("size is from 1 to 1000"))
		}
	case "click":
		if o.s == "" || strings.ContainsAny(o.s, " \t\r") {
			return fail(errors.New("a name is one word"))
		}
	case "image":
		if o.w > maxSide || o.h > maxSide {
			return fail(errors.New("too large"))
		}
	}
	return o, nil
}

// art keeps fonts and images between pictures.
type art struct {
	mu     sync.Mutex
	fonts  map[fontKey]*panel.Font
	images map[imageKey]*panel.Canvas
}

type fontKey struct {
	name string
	size float64
}

type imageKey struct {
	file  string
	at    time.Time
	size  int64
	w, h  int
	cover bool
}

func (a *art) font(name string, size float64) (*panel.Font, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	k := fontKey{name, size}
	if f := a.fonts[k]; f != nil {
		return f, nil
	}
	f, err := panel.OpenFont(name, size)
	if err != nil {
		return nil, err
	}
	if a.fonts == nil || len(a.fonts) >= 64 {
		a.fonts = map[fontKey]*panel.Font{}
	}
	a.fonts[k] = f
	return f, nil
}

// Fog over a forest, by Thomas Griesbeck; CC0.
// https://commons.wikimedia.org/wiki/File:Heavy_fog_above_a_forest_(Unsplash).jpg
//
//go:embed pines.jpg
var pines []byte

// header opens an image file, and says how large it is.
func header(file string) (f io.ReadSeekCloser, w, h int, err error) {
	if file == ":pines" {
		f = struct {
			io.ReadSeeker
			io.Closer
		}{bytes.NewReader(pines), io.NopCloser(nil)}
	} else {
		// a pipe would have us wait
		if st, err := os.Stat(file); err != nil {
			return nil, 0, 0, err
		} else if !st.Mode().IsRegular() {
			return nil, 0, 0, fmt.Errorf("%s: not a file", file)
		}
		if f, err = os.Open(file); err != nil {
			return nil, 0, 0, err
		}
	}
	conf, _, err := image.DecodeConfig(f)
	if err == nil && (conf.Width <= 0 || conf.Height <= 0 || conf.Width > 1<<26/conf.Height) {
		err = errors.New("too large")
	}
	if err != nil {
		f.Close()
		return nil, 0, 0, fmt.Errorf("%s: %w", file, err)
	}
	return f, conf.Width, conf.Height, nil
}

// decode reads an image file; ":pines" is ours.
func decode(file string) (image.Image, error) {
	f, _, _, err := header(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if _, err := f.Seek(0, 0); err != nil {
		return nil, err
	}
	m, _, err := image.Decode(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return m, nil
}

// once draws an image that isn't kept: a wallpaper. A photo takes a second or
// more and 100 MB, so others can draw meanwhile, and the memory goes back.
func once(c *panel.Canvas, file string, r image.Rectangle, cover bool) error {
	if st, err := os.Stat(file); file != ":pines" && (err != nil || !st.Mode().IsRegular()) {
		return fmt.Errorf("%s: not a file", file)
	}
	m, err := decode(file)
	if err != nil {
		return err
	}
	if cover {
		c.Cover(m, r)
	} else {
		c.Image(m, r)
	}
	m = nil
	debug.FreeOSMemory()
	return nil
}

func (a *art) image(file string, w, h int, cover bool) (*panel.Canvas, error) {
	k := imageKey{file: file, w: w, h: h, cover: cover}
	if file != ":pines" {
		st, err := os.Stat(file)
		if err != nil {
			return nil, err
		}
		if !st.Mode().IsRegular() {
			return nil, fmt.Errorf("%s: not a file", file)
		}
		k.at, k.size = st.ModTime(), st.Size()
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if c := a.images[k]; c != nil {
		return c, nil
	}
	m, err := decode(file)
	if err != nil {
		return nil, err
	}
	c := panel.NewCanvas(w, h)
	if cover {
		c.Cover(m, c.Bounds())
	} else {
		c.Image(m, c.Bounds())
	}
	if w*h <= 1<<22 {
		if a.images == nil || len(a.images) >= 32 {
			a.images = map[imageKey]*panel.Canvas{}
		}
		a.images[k] = c
	}
	return c, nil
}

// paint draws the list, k pixels to a unit. What can't be drawn is left out,
// and the first such error returned; one of an image only if there is no other.
func (a *art) paint(c *panel.Canvas, ops []op, k float64) error {
	var first error
	c.Clear(color.Transparent)
	for i := range ops {
		err := a.draw(c, &ops[i], k)
		if err != nil && (first == nil || errors.As(first, new(badImage)) && !errors.As(err, new(badImage))) {
			first = err
		}
	}
	return first
}

// around is the pixels a path touches, given a pen w thick.
func around(l []seg, w float64) image.Rectangle {
	lo, hi := bounds(l)
	if lo.x > hi.x {
		return image.Rectangle{}
	}
	at := func(v float64) int { return int(max(-1e6, min(1e6, v))) }
	return image.Rect(at(math.Floor(lo.x-w)), at(math.Floor(lo.y-w)), at(math.Ceil(hi.x+w)), at(math.Ceil(hi.y+w)))
}

func (a *art) draw(c *panel.Canvas, o *op, k float64) error {
	whole := func(v float64) float64 { return math.Floor(v + 0.5) }
	x, y := o.x*k, o.y*k
	if q := o.clip; q != nil {
		c.Clip = image.Rect(int(whole(q.x0*k)), int(whole(q.y0*k)), int(whole(q.x1*k)), int(whole(q.y1*k)))
		if q.x1 <= q.x0 || q.y1 <= q.y0 || c.Clip.Empty() {
			c.Clip = image.Rectangle{}
			return nil
		}
		defer func() { c.Clip = image.Rectangle{} }()
	}
	switch o.kind {
	case "rect":
		// on whole pixels, for sharp edges
		x0, y0, x1, y1 := whole(x), whole(y), whole((o.x+o.w)*k), whole((o.y+o.h)*k)
		if x1 <= x0 || y1 <= y0 {
			return nil
		}
		w, h := x1-x0, y1-y0
		l := box(x0, y0, w, h, o.radius*k, false)
		if o.border > 0 {
			if b := max(1, whole(o.border*k)); 2*b < w && 2*b < h {
				l = append(l, box(x0+b, y0+b, w-2*b, h-2*b, o.radius*k-b, true)...)
			}
		}
		// Only the corners need the outline: it goes through every pixel
		// of what it is in. The rest is rectangles.
		all := image.Rect(int(x0), int(y0), int(x1), int(y1)).Intersect(c.Bounds())
		edge := int(math.Ceil(o.radius * k))
		b := 0
		if o.border > 0 {
			b = int(max(1, whole(o.border*k)))
			edge = max(edge, b)
		}
		top, bottom := int(y0)+edge, int(y1)-edge
		if top >= bottom || max(math.Abs(x0), math.Abs(y0), math.Abs(x1), math.Abs(y1)) > 1e6 {
			c.FillIn(around(l, 0), o.color, func(z panel.Path) { fill(l, z) })
			return nil
		}
		if edge > 0 {
			for _, r := range []image.Rectangle{
				image.Rect(all.Min.X, int(y0), all.Max.X, top), image.Rect(all.Min.X, bottom, all.Max.X, int(y1)),
			} {
				c.FillIn(r, o.color, func(z panel.Path) { fill(l, z) })
			}
		}
		if b == 0 || 2*b >= int(w) {
			c.FillRect(image.Rect(int(x0), top, int(x1), bottom), o.color)
		} else {
			c.FillRect(image.Rect(int(x0), top, int(x0)+b, bottom), o.color)
			c.FillRect(image.Rect(int(x1)-b, top, int(x1), bottom), o.color)
		}
	case "line", "path":
		l := []seg{{kind: 'M', p: pt{x, y}}, {kind: 'L', p: pt{o.w * k, o.h * k}}}
		if o.kind == "path" {
			l = placed(o.path, pt{x, y}, o.scale*k)
		}
		w := o.width * k
		r := around(l, w/2)
		if r.Min.X < -maxPixel || r.Min.Y < -maxPixel || r.Max.X > maxPixel || r.Max.Y > maxPixel {
			return fmt.Errorf("%s: too large", o.kind)
		}
		c.FillIn(r, o.color, func(z panel.Path) {
			if w > 0 {
				stroke(l, w, z)
			} else {
				fill(l, z)
			}
		})
	case "text":
		f, err := a.font(o.font, o.size*k)
		if err != nil {
			return err
		}
		s := o.s
		if o.width > 0 {
			s = f.Fit(s, o.width*k)
		}
		switch o.align {
		case "center":
			x -= f.Width(s) / 2
		case "right":
			x -= f.Width(s)
		}
		c.Text(x, f.Middle(y, y), s, f, o.color)
	case "image":
		w, h := int(whole(o.w*k)), int(whole(o.h*k))
		if w <= 0 || h <= 0 {
			return nil
		}
		if o.once {
			at := image.Pt(int(whole(x)), int(whole(y)))
			if err := once(c, o.s, image.Rectangle{at, at.Add(image.Pt(w, h))}, o.cover); err != nil {
				return badImage{o.s, err}
			}
			return nil
		}
		m, err := a.image(o.s, w, h, o.cover)
		if err != nil {
			return badImage{o.s, err}
		}
		c.Over(m, image.Pt(int(whole(x)), int(whole(y))))
	}
	return nil
}

// badImage is the error of a picture that is there but for an image.
type badImage struct {
	file string
	err  error
}

func (b badImage) Error() string {
	return badImageIs + string(quote(append(quote(nil, b.file), ' '), strings.TrimPrefix(b.err.Error(), b.file+": ")))
}

const badImageIs = "image: " // a script goes on after such an error: see host.sent

// under is the name of the last click region that p is in, or "".
func under(ops []op, x, y float64) string {
	for i := len(ops) - 1; i >= 0; i-- {
		if o := &ops[i]; o.kind == "click" && x >= o.x && y >= o.y && x < o.x+o.w && y < o.y+o.h && o.clip.has(x, y) {
			return o.s
		}
	}
	return ""
}
