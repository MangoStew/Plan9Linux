// P9panel shows a line of text as a bar of p9wm's, or a picture as its
// wallpaper: for scripts and window managers. No Wayland is involved.
//
//	while p9msg -r status; do sleep 1; done | p9panel
//	p9panel -anchor 'bottom' -size 400x32 -margin 0,0,8,0 -radius 16 -bg 222222c0 <pipe
//	p9panel -image ~/wall.jpg
//	p9panel -image :pines		a picture it has with it
//
// Each line on its standard input replaces the last. In it,
//
//	%{l} %{c} %{r}        what follows is at the left, in the middle, at the right
//	%{F#RRGGBB} %{B#RRGGBB}   its colour and what is behind it, with AA perhaps; %{F-} %{B-}: as before
//	%{P#RRGGBB}           a round label of that colour behind it, no narrower than high; %{P-}
//	%{G:dot} %{G:ring} %{G:line}   a small shape in the text's colour; a line
//	                      touches what is beside it, so they make a map
//	%{A:TEXT}...%{A}      a click on this prints TEXT; %{A3:TEXT} with button 3,
//	                      4 and 5 the wheel; they may be in one another
//	%{D:%a %d %b %H:%M}   the date, as strftime has it, kept right
//	%{S:NAME}             what follows is for monitor NAME alone; %{S}: for all
//	%%                    a %
//
// With -do, clicks go to the window manager, as p9msg do TEXT does. With -tell
// NAME the lines come from there: its events "tell NAME LINE" (wm.tell in
// Lua). Then "do NAME" asks for the first, and the line "quit" ends it.
//
// It is on every monitor, or that of -output, and of the size that is right there.
package main

import (
	"bufio"
	"bytes"
	_ "embed"
	"flag"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"log"
	"os"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"plan9linux/gui/panel"
)

// Fog over a forest, by Thomas Griesbeck; CC0.
// https://commons.wikimedia.org/wiki/File:Heavy_fog_above_a_forest_(Unsplash).jpg
//
//go:embed pines.jpg
var pines []byte

var (
	layer   = flag.String("layer", "", "background, bottom, top or overlay (default top; background with -image)")
	anchor  = flag.String("anchor", "top left right", "the `edges` it sticks to")
	size    = flag.String("size", "", "`WxH`; 0: all there is (default 0x26)")
	margin  = flag.String("margin", "0,0,0,0", "room round it: `top,right,bottom,left`")
	reserve = flag.Int("reserve", -2, "`pixels` that windows leave for it; -1: it minds no other bars (default its height, if it is at the top or the bottom)")
	output  = flag.String("output", "", "only on this monitor")
	fontArg = flag.String("font", "sans", "as fontconfig names them, or a file")
	points  = flag.Float64("fontsize", 14, "in pixels")
	fg      = flag.String("fg", "eeeeee", "the text's `colour`")
	bg      = flag.String("bg", "222222", "what is behind it: RRGGBB or RRGGBBAA")
	radius  = flag.Int("radius", 0, "of the corners")
	pad     = flag.Int("pad", 10, "room at both ends")
	do      = flag.Bool("do", false, "clicks are commands for the window manager")
	tell    = flag.String("tell", "", "show what the window manager tells `NAME`, not standard input")
	picture = flag.String("image", "", "show this `file` (png, jpeg, gif) and no text; a line is another's name")
)

func colour(s string) color.NRGBA {
	c, err := panel.ParseColor(s)
	if err != nil {
		log.Fatal(err)
	}
	return c
}

func numbers(s, sep string, n int) []int {
	var l []int
	for _, f := range strings.Split(s, sep) {
		v, err := strconv.Atoi(strings.TrimSpace(f))
		if err != nil {
			log.Fatalf("bad number in %q", s)
		}
		l = append(l, v)
	}
	if len(l) != n {
		log.Fatalf("%q: want %d numbers", s, n)
	}
	return l
}

// shows is a panel on one monitor.
type shows struct {
	out  panel.Output
	quit chan struct{}
	wake chan struct{} // there is another line
}

var (
	desk *panel.Desk
	mu   sync.Mutex
	line string
	on   = map[string]*shows{}
)

func main() {
	log.SetFlags(0)
	log.SetPrefix("p9panel: ")
	flag.Parse()
	if flag.NArg() > 0 {
		flag.Usage()
		os.Exit(2)
	}
	given := map[string]bool{}
	flag.Visit(func(f *flag.Flag) { given[f.Name] = true })
	def := func(name string, p *string, v string) {
		if !given[name] {
			*p = v
		}
	}
	if *picture != "" {
		def("layer", layer, "background")
		def("size", size, "0x0")
		def("anchor", anchor, "")
		if !given["reserve"] {
			*reserve = -1
		}
	} else {
		def("layer", layer, "top")
		def("size", size, "0x26")
	}
	colour(*fg)
	colour(*bg)
	numbers(*size, "x", 2)
	numbers(*margin, ",", 4)

	changed := make(chan struct{}, 1)
	var err error
	lines := make(chan string, 64)
	desk, err = panel.Dial(func(l string) {
		if strings.HasPrefix(l, "output ") {
			select {
			case changed <- struct{}{}:
			default:
			}
		}
		if t, ok := strings.CutPrefix(l, "tell "+*tell+" "); ok && *tell != "" {
			select {
			case lines <- t:
			case <-time.After(time.Second): // we hang; don't hang the rest
			}
		}
	})
	if err != nil {
		log.Fatal(err)
	}
	line = *picture
	outputs()
	if *tell != "" {
		if err := desk.Write("ctl", "do "+*tell); err != nil {
			log.Fatal(err)
		}
	} else if *picture == "" {
		go func() {
			in := bufio.NewScanner(os.Stdin)
			in.Buffer(nil, 1<<20)
			for in.Scan() {
				lines <- in.Text()
			}
			close(lines)
		}()
	}
	for {
		select {
		case l, ok := <-lines:
			if !ok || *tell != "" && l == "quit" {
				return // and with the connection go the panels
			}
			mu.Lock()
			line = l
			for _, s := range on {
				s.poke()
			}
			mu.Unlock()
		case <-changed:
			outputs()
		case <-desk.Done():
			return
		}
	}
}

func (s *shows) poke() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// outputs has a panel on each monitor there is now.
func outputs() {
	outs, err := desk.Outputs()
	if err != nil {
		log.Print(err)
		return
	}
	mu.Lock()
	defer mu.Unlock()
	for name, s := range on {
		if !slices.ContainsFunc(outs, func(o panel.Output) bool { return o.Name == name && o.Scale == s.out.Scale }) {
			close(s.quit)
			delete(on, name)
		}
	}
	for _, o := range outs {
		if on[o.Name] != nil || *output != "" && *output != o.Name {
			continue
		}
		s := &shows{out: o, quit: make(chan struct{}), wake: make(chan struct{}, 1)}
		on[o.Name] = s
		go func() {
			if err := s.run(); err != nil {
				log.Printf("%s: %v", o.Name, err)
			}
		}()
	}
}

// px is n as large as this monitor has it.
func (s *shows) px(n int) int { return int(float64(n)*s.out.Scale + 0.5) }

func (s *shows) run() error {
	sz, m := numbers(*size, "x", 2), numbers(*margin, ",", 4)
	res := *reserve
	if res == -2 {
		res = 0
		if e := strings.Fields(*anchor); slices.Contains(e, "top") != slices.Contains(e, "bottom") {
			res = sz[1]
		}
	}
	if res > 0 {
		res = s.px(res)
	}
	set := []string{"layer " + *layer, "anchor " + *anchor, "output " + s.out.Name,
		fmt.Sprintf("size %d %d", s.px(sz[0]), s.px(sz[1])),
		fmt.Sprintf("margin %d %d %d %d", s.px(m[0]), s.px(m[1]), s.px(m[2]), s.px(m[3])),
		fmt.Sprintf("reserve %d", res)}
	if *picture != "" {
		set = append(set, "input none")
	}
	p, err := desk.Panel(set...)
	if err != nil {
		return err
	}
	defer p.Close()
	if *picture != "" {
		return s.wallpaper(p)
	}
	font, err := panel.OpenFont(*fontArg, *points*s.out.Scale)
	if err != nil {
		return err
	}
	b := &bar{s: s, font: font}
	clock := time.NewTimer(time.Hour)
	last := 0
	for {
		mu.Lock()
		l := line
		mu.Unlock()
		if err := b.draw(p, l); err != nil {
			return err
		}
		clock.Stop()
		if b.ticks > 0 { // the date is in it
			now := time.Now()
			clock.Reset(now.Truncate(b.ticks).Add(b.ticks).Sub(now))
		}
	wait:
		for {
			select {
			case <-s.quit:
				return nil
			case <-s.wake:
				break wait
			case <-clock.C:
				break wait
			case e, ok := <-p.Events:
				if !ok {
					return nil
				}
				if e.Kind == panel.Resize {
					break wait
				}
				if e.Kind == panel.Mouse {
					if down := e.Buttons &^ last; down != 0 {
						b.click(e.At, down)
					}
					last = e.Buttons
				}
			}
		}
	}
}

func (s *shows) wallpaper(p *panel.Panel) error {
	for {
		mu.Lock()
		name := line
		mu.Unlock()
		if err := show(p, name); err != nil {
			log.Print(err) // the old one stays
		}
	wait:
		for {
			select {
			case <-s.quit:
				return nil
			case <-s.wake:
				break wait
			case e, ok := <-p.Events:
				if !ok {
					return nil
				}
				if e.Kind == panel.Resize {
					break wait
				}
			}
		}
	}
}

func show(p *panel.Panel, name string) error {
	data, err := pines, error(nil)
	if name != ":pines" {
		data, err = os.ReadFile(name)
	}
	if err != nil {
		return err
	}
	m, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	c, err := p.Canvas()
	if err != nil {
		return err
	}
	c.Clear(color.Black)
	c.Cover(m, c.Bounds())
	m, data = nil, nil
	debug.FreeOSMemory() // it may be long until the next
	return p.Show()
}
