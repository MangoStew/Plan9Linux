package panel

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
)

// Font is an outline font at a size, with others for what it hasn't got.
type Font struct {
	Ascent, Descent float64 // pixels, both positive

	name  string
	size  float64
	mu    sync.Mutex // a face is for one user at a time
	faces []face
	runes map[rune]glyph
	buf   sfnt.Buffer
}

type face struct {
	font.Face
	f    *sfnt.Font
	file string
}

type glyph struct {
	face font.Face
	f    *sfnt.Font
	i    sfnt.GlyphIndex
	r    rune
	adv  float64
}

// OpenFont finds a font by its name as fontconfig knows them ("Iosevka:bold"),
// or by its file's; size is in pixels. Without fontconfig, or a font, it is Go's own.
func OpenFont(name string, size float64) (*Font, error) {
	f := &Font{name: name, size: size, runes: map[rune]glyph{}}
	var err error
	if strings.HasPrefix(name, "/") {
		err = f.add(name, 0)
	} else {
		f.match("")
	}
	if len(f.faces) == 0 && err == nil {
		var s *sfnt.Font
		if s, err = parse(goregular.TTF, 0, ""); err == nil {
			err = f.use(s, "")
		}
	}
	if err != nil {
		return nil, err
	}
	m := f.faces[0].Metrics()
	f.Ascent, f.Descent = float64(m.Ascent)/64, float64(m.Descent)/64
	return f, nil
}

// What was found and read before: it is the same for every size, and an
// fc-match takes longer than drawing the text.
type source struct {
	file  string
	index int
}

var (
	knownMu sync.Mutex
	matches = map[string]source{} // by the pattern
	parsed  = map[source]*sfnt.Font{}
)

func fcMatch(pattern string) (source, bool) {
	knownMu.Lock()
	defer knownMu.Unlock()
	if s, ok := matches[pattern]; ok {
		return s, true
	}
	out, err := exec.Command("fc-match", "-f", "%{index} %{file}", pattern).Output()
	if err != nil {
		return source{}, false
	}
	var index int
	n, file, _ := strings.Cut(string(out), " ")
	if _, err := fmt.Sscan(n, &index); err != nil || file == "" {
		return source{}, false
	}
	s := source{file, index & 0xFFFF} // above are the named instances
	matches[pattern] = s
	return s, true
}

// match adds fontconfig's choice for f, given one more condition.
func (f *Font) match(more string) bool {
	s, ok := fcMatch(f.name + ":scalable=true" + more)
	if !ok {
		return false
	}
	for _, have := range f.faces {
		if have.file == s.file {
			return false
		}
	}
	return f.add(s.file, s.index) == nil
}

func (f *Font) add(file string, index int) error {
	k := source{file, index}
	knownMu.Lock()
	s := parsed[k]
	knownMu.Unlock()
	if s != nil {
		return f.use(s, file)
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	if s, err = parse(b, index, file); err != nil {
		return err
	}
	knownMu.Lock()
	parsed[k] = s
	knownMu.Unlock()
	return f.use(s, file)
}

func parse(b []byte, index int, file string) (*sfnt.Font, error) {
	c, err := opentype.ParseCollection(b)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	s, err := c.Font(index)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return s, nil
}

// use adds s, at f's size.
func (f *Font) use(s *sfnt.Font, file string) error {
	fc, err := opentype.NewFace(s, &opentype.FaceOptions{Size: f.size, DPI: 72, Hinting: font.HintingNone})
	if err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	f.faces = append(f.faces, face{fc, s, file})
	return nil
}

func (f *Font) find(r rune) (glyph, bool) {
	for _, c := range f.faces {
		if i, err := c.f.GlyphIndex(&f.buf, r); err == nil && i != 0 {
			if a, ok := c.GlyphAdvance(r); ok {
				return glyph{c.Face, c.f, i, r, float64(a) / 64}, true
			}
		}
	}
	return glyph{}, false
}

func (f *Font) glyph(r rune) glyph {
	if g, ok := f.runes[r]; ok {
		return g
	}
	g, ok := f.find(r)
	if !ok && r >= ' ' && f.match(fmt.Sprintf(":charset=%x", r)) {
		g, ok = f.find(r)
	}
	if !ok { // nobody has it: the first one's box
		a, _ := f.faces[0].GlyphAdvance(r)
		g = glyph{f.faces[0].Face, f.faces[0].f, 0, r, float64(a) / 64}
	}
	f.runes[r] = g
	return g
}

// each calls do for s's glyphs, and gives its width.
func (f *Font) each(s string, do func(g glyph, x float64)) float64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	x := 0.0
	var last glyph
	for _, r := range s {
		g := f.glyph(r)
		if last.face != nil && last.face == g.face {
			// not face.Kern: that is in the font's units, not pixels
			if k, err := g.f.Kern(&f.buf, last.i, g.i, fixed.Int26_6(f.size*64), font.HintingNone); err == nil {
				x += float64(k) / 64
			}
		}
		if do != nil {
			do(g, x)
		}
		x += g.adv
		last = g
	}
	return x
}

// Width is how far s goes.
func (f *Font) Width(s string) float64 { return f.each(s, nil) }

// Fit is s, or as much of it as is no wider than w, with a … for the rest.
func (f *Font) Fit(s string, w float64) string {
	if f.Width(s) <= w {
		return s
	}
	r := []rune(s)
	lo, hi := 0, len(r) // so many fit; so many don't
	for lo+1 < hi {
		if m := (lo + hi) / 2; f.Width(string(r[:m])+"…") <= w {
			lo = m
		} else {
			hi = m
		}
	}
	if lo == 0 {
		return ""
	}
	return strings.TrimRight(string(r[:lo]), " ") + "…"
}

// Middle is the baseline for text in the middle of y0 to y1.
func (f *Font) Middle(y0, y1 float64) float64 {
	return float64(int((y0+y1+f.Ascent-f.Descent)/2 + 0.5))
}
