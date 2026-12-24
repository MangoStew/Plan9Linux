// P9menu is a launcher in a panel of p9wm's: type some of a name, and return
// runs it. It needs no Wayland.
//
//	p9menu                  the applications, and the commands in $PATH
//	ls | p9menu -dmenu      choose a line of standard input; it is printed
//
// The letters needn't be next to each other (ffx: Firefox), and what is used
// often comes first. If nothing matches, return runs what was typed, by sh
// (with -dmenu, prints it); ctrl-t does so whatever matches.
//
// Up, down, ctrl-p, ctrl-n, tab, page up and down, the wheel: choose. ctrl-u:
// begin again; ctrl-w: a word less; ctrl-v: the snarf buffer. Escape, or a
// click elsewhere: nothing, and with -dmenu exit status 1. So does the event
// "tell menu quit" (wm.tell in Lua).
package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"image"
	"image/color"
	"log"
	"os"
	"os/exec"
	"strings"
	"syscall"

	"plan9linux/gui/panel"
)

var (
	dmenu   = flag.Bool("dmenu", false, "choose a line of standard input, and print it")
	prompt  = flag.String("prompt", "", "what to show when nothing is typed (default run, or choose)")
	output  = flag.String("output", "", "the `monitor` (default where the pointer is)")
	fontArg = flag.String("font", "sans", "as fontconfig names them, or a file")
	points  = flag.Float64("fontsize", 16, "in pixels")
	width   = flag.Int("width", 560, "in pixels")
	lines   = flag.Int("lines", 10, "how many to show")
	term    = flag.String("terminal", "kitty", "the `command` that runs another in a terminal")
	bg      = flag.String("bg", "1b1916d8", "`colour` of the background: RRGGBB or RRGGBBAA")
	fg      = flag.String("fg", "e8e4d0", "of the text")
	dim     = flag.String("dim", "948a7b", "of what matters less")
	border  = flag.String("border", "3d372f", "of the edge")
	accent  = flag.String("accent", "336b78", "behind the chosen one")
	ink     = flag.String("ink", "e8e4d0", "of the text on that")
)

func colour(s string) color.NRGBA {
	c, err := panel.ParseColor(s)
	if err != nil {
		log.Fatal(err)
	}
	return c
}

// lighter is c, halfway to white: the accent, as text on the dark.
func lighter(c color.NRGBA) color.NRGBA {
	up := func(v uint8) uint8 { return v + (255-v)/2 }
	return color.NRGBA{up(c.R), up(c.G), up(c.B), 255}
}

func main() {
	log.SetFlags(0)
	log.SetPrefix("p9menu: ")
	flag.Parse()
	if flag.NArg() > 0 || *lines < 1 || *width < 100 {
		flag.Usage()
		os.Exit(2)
	}
	if *prompt == "" {
		*prompt = "run"
		if *dmenu {
			*prompt = "choose"
		}
	}
	for _, c := range []*string{bg, fg, dim, border, accent, ink} {
		colour(*c)
	}
	var items []item
	used := usage{}
	load := func() []item {
		used = readUsage()
		items := append(applications(), commands(os.Getenv("PATH"))...)
		for i := range items {
			items[i].used = used[items[i].id]
		}
		byUse(items)
		return items
	}
	if *dmenu {
		in := bufio.NewScanner(os.Stdin)
		in.Buffer(nil, 1<<20)
		for in.Scan() {
			items = append(items, item{name: in.Text()})
		}
		if err := in.Err(); err != nil {
			log.Fatal(err)
		}
		load = func() []item { return items }
	}
	got, typed, err := ask(load)
	if err != nil {
		log.Fatal(err)
	}
	switch {
	case got == nil && typed == "":
		if *dmenu {
			os.Exit(1)
		}
	case *dmenu:
		if got != nil {
			typed = got.name
		}
		fmt.Println(typed)
	default:
		if got == nil {
			got = &item{argv: []string{"sh", "-c", typed}}
		} else if err := used.add(got.id); err != nil {
			log.Print(err) // it runs all the same
		}
		log.Fatal(run(got))
	}
}

// run becomes the program.
func run(it *item) error {
	argv := it.argv
	if it.terminal { // the terminal's command may have quotes
		argv = append([]string{"sh", "-c", "exec " + *term + ` "$@"`, "sh"}, argv...)
	}
	if it.dir != "" {
		if err := os.Chdir(it.dir); err != nil {
			log.Print(err)
		}
	}
	file, err := exec.LookPath(argv[0])
	if err != nil {
		return err
	}
	return fmt.Errorf("%s: %w", file, syscall.Exec(file, argv, os.Environ()))
}

// menu is what is on the screen.
type menu struct {
	items []item
	query []rune
	found []match
	sel   int // in found
	top   int // the first one shown

	p     *panel.Panel
	font  *panel.Font
	scale float64
	rows  int
}

func (m *menu) px(n int) int { return int(float64(n)*m.scale + 0.5) }

// Sizes, before the scale.
const (
	padding = 12
	inputH  = 40
	rowH    = 32
)

func (m *menu) search() {
	m.found = search(m.items, string(m.query))
	m.sel, m.top = 0, 0
}

func (m *menu) move(d int) {
	m.sel = max(0, min(m.sel+d, len(m.found)-1))
	m.top = max(m.sel-m.rows+1, min(m.top, m.sel))
}

// at is which of found is at p, or -1.
func (m *menu) at(p image.Point) int {
	c, err := m.p.Canvas()
	if err != nil || p.X < 0 || p.X >= c.W {
		return -1
	}
	y := p.Y - m.px(padding+inputH)
	if y < 0 || y/m.px(rowH) >= m.rows || m.top+y/m.px(rowH) >= len(m.found) {
		return -1
	}
	return m.top + y/m.px(rowH)
}

// ask shows the menu until something is chosen: an item, or what was typed.
func ask(load func() []item) (*item, string, error) {
	desk, err := panel.Dial(func(l string) {
		if l == "tell menu quit" { // another takes over
			if *dmenu {
				os.Exit(1)
			}
			os.Exit(0)
		}
	})
	if err != nil {
		return nil, "", err
	}
	defer desk.Close()
	set := []string{"layer overlay", "anchor", "keyboard exclusive", "reserve -1", "size 1 1"}
	if *output != "" {
		set = append(set, "output "+*output)
	}
	m := &menu{scale: 1, rows: *lines}
	if m.p, err = desk.Panel(set...); err != nil {
		return nil, "", err
	}
	defer m.p.Close()
	room, err := m.monitor(desk)
	if err != nil {
		return nil, "", err
	}
	m.rows = max(1, min(m.rows, (room.Y-m.px(2*padding+inputH))/m.px(rowH)))
	if err := m.p.Set(fmt.Sprintf("size %d %d", min(m.px(*width), room.X), m.px(2*padding+inputH)+m.rows*m.px(rowH))); err != nil {
		return nil, "", err
	}
	// there before all is found: it has the keyboard only then, and people
	// type at once. What they type waits in m.p.Events
	c, err := m.p.Canvas()
	if err != nil {
		return nil, "", err
	}
	m.frame(c)
	if err := m.p.Show(); err != nil {
		return nil, "", err
	}
	loaded := make(chan []item, 1)
	go func() { loaded <- load() }()
	if m.font, err = panel.OpenFont(*fontArg, *points*m.scale); err != nil {
		return nil, "", err
	}
	m.items = <-loaded
	m.search()
	pressed := false // here, so that its release counts
	for e := range m.p.Events {
		for more := true; more; { // all there is, then draw once
			switch e.Kind {
			case panel.Key:
				if done, it, typed := m.key(e.Rune, desk); done {
					return it, typed, nil
				}
			case panel.Mouse:
				c, err := m.p.Canvas()
				if err != nil {
					return nil, "", err
				}
				in := e.At.In(c.Bounds())
				i := m.at(e.At)
				switch {
				case e.Buttons&7 != 0 && !in && !pressed:
					return nil, "", nil
				case e.Buttons == 8:
					m.move(-1)
				case e.Buttons == 16:
					m.move(1)
				case e.Buttons&7 != 0:
					pressed = true
					if i >= 0 {
						m.sel = i
					}
				case pressed:
					pressed = false
					if i >= 0 && i == m.sel {
						return m.found[i].item, "", nil
					}
				case i >= 0:
					m.sel = i
				}
			}
			select {
			case next, ok := <-m.p.Events:
				if !ok {
					return nil, "", errors.New("p9wm took the panel away")
				}
				e = next
			default:
				more = false
			}
		}
		if err := m.draw(); err != nil {
			return nil, "", err
		}
	}
	return nil, "", errors.New("p9wm took the panel away")
}

// monitor finds the scale of the panel's monitor, and how large it is.
func (m *menu) monitor(desk *panel.Desk) (image.Point, error) {
	outs, err := desk.Outputs()
	if err != nil || len(outs) == 0 {
		return image.Point{}, errors.Join(err, errors.New("no monitor"))
	}
	s, err := desk.Read(fmt.Sprintf("panel/%d/ctl", m.p.ID))
	if err != nil {
		return image.Point{}, err
	}
	var at image.Point
	fmt.Sscan(s, &at.X, &at.Y)
	o := outs[0]
	for _, x := range outs {
		if x.Name == *output || *output == "" && at.In(x.Rect) {
			o = x
		}
	}
	m.scale = o.Scale
	return o.Rect.Size(), nil
}

// Plan 9's names for keys.
const (
	keyHome  = 0xF00D
	keyUp    = 0xF00E
	keyPgUp  = 0xF00F
	keyPgDn  = 0xF013
	keyEnd   = 0xF018
	keyDown  = 0xF800
	keyDown9 = 0x80 // in plan9port
)

func ctrl(r rune) rune { return r & 0x1F }

func (m *menu) key(r rune, desk *panel.Desk) (done bool, it *item, typed string) {
	edit := func(q []rune) {
		m.query = q
		m.search()
	}
	switch r {
	case 0x1B, ctrl('c'), ctrl('g'):
		return true, nil, ""
	case '\n', '\r':
		if len(m.found) > 0 {
			return true, m.found[m.sel].item, ""
		}
		if q := strings.TrimSpace(string(m.query)); q != "" {
			return true, nil, q
		}
	case ctrl('t'):
		if q := strings.TrimSpace(string(m.query)); q != "" {
			return true, nil, q
		}
	case keyUp, ctrl('p'):
		m.move(-1)
	case keyDown, keyDown9, ctrl('n'), '\t':
		m.move(1)
	case keyPgUp:
		m.move(-m.rows)
	case keyPgDn:
		m.move(m.rows)
	case keyHome:
		m.move(-len(m.found))
	case keyEnd:
		m.move(len(m.found))
	case '\b', 0x7F:
		if n := len(m.query); n > 0 {
			edit(m.query[:n-1])
		}
	case ctrl('u'):
		edit(nil)
	case ctrl('w'):
		q := strings.TrimRight(string(m.query), " ")
		edit([]rune(q[:strings.LastIndexByte(q, ' ')+1]))
	case ctrl('v'):
		s, err := desk.Read("snarf")
		if err != nil {
			log.Print(err)
			break
		}
		s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
		edit(append(m.query, []rune(s)...))
	default:
		if r >= ' ' && (r < 0xE000 || r > 0xF8FF) {
			edit(append(m.query, r))
		}
	}
	return false, nil, ""
}

func (m *menu) frame(c *panel.Canvas) {
	rad := float32(m.px(16))
	c.Clear(color.Transparent)
	c.Rect(c.Bounds(), rad, colour(*bg))
	c.Border(c.Bounds(), rad, float32(max(1, m.px(2))), colour(*border))
}

func (m *menu) draw() error {
	c, err := m.p.Canvas()
	if err != nil {
		return err
	}
	text, less, hit := colour(*fg), colour(*dim), lighter(colour(*accent))
	m.frame(c)

	pad := m.px(padding)
	left, right := float64(2*pad), float64(c.W-2*pad)
	y0, y1 := pad, pad+m.px(inputH)
	base := m.font.Middle(float64(y0), float64(y1))

	// what is typed, and how many match
	d := m.px(12)
	c.Ring(image.Rect(int(left), (y0+y1-d)/2, int(left)+d, (y0+y1-d)/2+d), float32(max(1, m.px(3))), hit)
	x := left + float64(m.px(22))
	count := fmt.Sprintf("%d/%d", min(m.sel+1, len(m.found)), len(m.found))
	cw := m.font.Width(count)
	c.Text(right-cw, base, count, m.font, less)
	room := right - cw - float64(pad) - x
	q := m.query
	for len(q) > 0 && m.font.Width(string(q)) > room { // its end is what matters
		q = q[1:]
	}
	end := c.Text(x, base, string(q), m.font, text)
	if len(m.query) == 0 {
		c.Text(x+float64(m.px(5)), base, *prompt, m.font, less)
	}
	h := int(m.font.Ascent + m.font.Descent)
	c.Rect(image.Rect(int(end)+1, (y0+y1-h)/2, int(end)+1+max(1, m.px(2)), (y0+y1+h)/2), 0, hit)

	for i := 0; i < m.rows && m.top+i < len(m.found); i++ {
		f := m.found[m.top+i]
		r := image.Rect(pad, y1+i*m.px(rowH), c.W-pad, y1+(i+1)*m.px(rowH))
		plain, bright, hint := text, hit, less
		if m.top+i == m.sel {
			c.Rect(r, float32(m.px(8)), colour(*accent))
			plain, bright, hint = colour(*ink), colour(*ink), colour(*ink)
			hint.A = 170
		}
		m.row(c, f, left, right, m.font.Middle(float64(r.Min.Y), float64(r.Max.Y)), plain, bright, hint)
	}
	return m.p.Show()
}

// row writes an item, the letters that matched in another colour.
func (m *menu) row(c *panel.Canvas, f match, left, right, base float64, plain, bright, hint color.NRGBA) {
	name := []rune(m.font.Fit(f.item.name, right-left))
	hits := map[int]bool{}
	for _, i := range f.at {
		hits[i] = true
	}
	x := left
	for i := 0; i < len(name); {
		j := i + 1
		for j < len(name) && hits[j] == hits[i] {
			j++
		}
		k := plain
		if hits[i] {
			k = bright
		}
		x = c.Text(x, base, string(name[i:j]), m.font, k)
		i = j
	}
	gap := float64(m.px(24))
	if f.item.about != "" && right-x > 3*gap {
		s := m.font.Fit(f.item.about, right-x-gap)
		c.Text(right-m.font.Width(s), base, s, m.font, hint)
	}
}
