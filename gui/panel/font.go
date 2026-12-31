package panel

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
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
	pic  *sized // in place of an outline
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
		if s, err = sfnt.Parse(goregular.TTF); err == nil {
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

type result struct {
	f   *sfnt.Font
	err error // kept too: else every size would try it again
}

var (
	knownMu sync.Mutex
	matches = map[string]source{} // by the pattern
	parsed  = map[source]result{}
	emoji   = map[*sfnt.Font]*pictures{} // of parsed, those that have them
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
	s, err := load(source{file, index})
	if err != nil {
		return err
	}
	return f.use(s, file)
}

// load opens a font, once. The file stays open: what is needed of it is read
// when it is, as a collection can be hundreds of megabytes.
func load(k source) (*sfnt.Font, error) {
	knownMu.Lock()
	defer knownMu.Unlock()
	if p, ok := parsed[k]; ok {
		return p.f, p.err
	}
	r, err := os.Open(k.file)
	if err != nil {
		return nil, err // not kept: it may be there later
	}
	s, err := parse(r, k.index)
	if err != nil {
		r.Close()
		err = fmt.Errorf("%s: %w", k.file, err)
		log.Print("font: ", err)
	}
	parsed[k] = result{s, err}
	if err == nil {
		if p := newPictures(r); p != nil {
			emoji[s] = p
		}
	}
	return s, err
}

func parse(r io.ReaderAt, index int) (*sfnt.Font, error) {
	var h [12]byte
	if _, err := r.ReadAt(h[:], 0); err != nil {
		return nil, err
	}
	if string(h[:4]) == "ttcf" {
		m, err := newMember(r, index, binary.BigEndian.Uint32(h[8:]))
		if err != nil {
			return nil, err
		}
		return sfnt.ParseReaderAt(m)
	}
	c, err := sfnt.ParseCollectionReaderAt(r)
	if err != nil {
		return nil, err
	}
	return c.Font(index)
}

// member is one font of a collection, as a file of its own: its table of
// contents, then the whole collection. sfnt's own way refuses a collection of
// more than 256 fonts, and Iosevka's has 324.
type member struct {
	head []byte
	r    io.ReaderAt
}

func newMember(r io.ReaderAt, index int, fonts uint32) (*member, error) {
	if index < 0 || int64(index) >= int64(fonts) {
		return nil, fmt.Errorf("no font %d in a collection of %d", index, fonts)
	}
	var b [12]byte
	if _, err := r.ReadAt(b[:4], 12+4*int64(index)); err != nil {
		return nil, err
	}
	at := int64(binary.BigEndian.Uint32(b[:]))
	if _, err := r.ReadAt(b[:], at); err != nil {
		return nil, err
	}
	head := make([]byte, 12+16*int(binary.BigEndian.Uint16(b[4:])))
	if _, err := r.ReadAt(head, at); err != nil {
		return nil, err
	}
	for t := head[12:]; len(t) > 0; t = t[16:] { // tag, checksum, offset, length
		o := uint64(binary.BigEndian.Uint32(t[8:])) + uint64(len(head))
		if o > math.MaxUint32 {
			return nil, errors.New("a table is too far into the file")
		}
		binary.BigEndian.PutUint32(t[8:], uint32(o))
	}
	return &member{head, r}, nil
}

func (m *member) ReadAt(b []byte, off int64) (int, error) {
	if off < 0 {
		return 0, errors.New("negative offset")
	}
	n := 0
	if off < int64(len(m.head)) {
		if n = copy(b, m.head[off:]); n == len(b) {
			return n, nil
		}
	}
	k, err := m.r.ReadAt(b[n:], off+int64(n)-int64(len(m.head)))
	return n + k, err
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
				g := glyph{face: c.Face, f: c.f, i: i, r: r, adv: float64(a) / 64}
				knownMu.Lock()
				p := emoji[c.f]
				knownMu.Unlock()
				if p != nil {
					g.pic, _ = p.sized(int(i), f.size)
				}
				return g, true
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
		g = glyph{face: f.faces[0].Face, f: f.faces[0].f, r: r, adv: float64(a) / 64}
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
		if r == 0xFE0F || r == 0x200D { // an emoji's: as a picture, and joined to the next
			continue
		}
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
