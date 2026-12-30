package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"plan9linux/9p/srv9p"
	"plan9linux/gui/panel"
	"plan9linux/gui/wmsrv"
)

// server is /wm/ui.
type server struct {
	*srv9p.StaticDir // clone, window
	desk             *panel.Desk
	art              art
	mu               sync.Mutex
	all              map[int]*canvas
	focus            int            // the window that has the keyboard
	outs             []panel.Output // the monitors, or nil: not known now
	outsn            int            // changes at each event about them
	load             *load          // what is being dragged from one to another
}

func serve() error {
	lock, err := os.OpenFile(filepath.Join(wmsrv.SrvDir(), "p9ui.lock"), os.O_CREATE|os.O_RDWR|syscall.O_CLOEXEC, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		if os.Getenv("P9UI_FOR") == "" { // else a script started it, as others did just now
			log.Print("already running")
		}
		return nil
	}
	w, err := wmsrv.Dial(nil)
	if err != nil {
		return err
	}
	s := &server{all: map[int]*canvas{}}
	if s.desk, err = panel.Dial(s.told); err != nil {
		return err
	}
	s.StaticDir = srv9p.NewDir("/", 0500,
		&srv9p.OpenFile{Name: "image", Perm: 0600, New: func(context.Context, uint8) (srv9p.Handle, error) { return &imageHandle{}, nil }},
		&srv9p.OpenFile{Name: "clone", Perm: 0600, New: func(context.Context, uint8) (srv9p.Handle, error) { return s.clone(false) }},
		&srv9p.OpenFile{Name: "window", Perm: 0600, New: func(context.Context, uint8) (srv9p.Handle, error) { return s.clone(true) }})
	// panels cover all and take the keyboard: not for any program
	return wmsrv.Serve(w, "ui", s, nil)
}

// outputs asks only after a change: a window has to know at every resize.
func (s *server) outputs() ([]panel.Output, error) {
	s.mu.Lock()
	outs, n := s.outs, s.outsn
	s.mu.Unlock()
	if outs != nil {
		return outs, nil
	}
	outs, err := s.desk.Outputs()
	s.mu.Lock()
	if err == nil && s.outsn == n {
		s.outs = outs
	}
	s.mu.Unlock()
	return outs, err
}

// told is given p9wm's events: which window has the keyboard, and new monitors.
func (s *server) told(line string) {
	if strings.HasPrefix(line, "output ") {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.outs = nil
		s.outsn++
		for _, c := range s.all {
			if c.window || c.of != 0 {
				go c.rescale()
			}
		}
		return
	}
	var id int
	if n, _ := fmt.Sscanf(line, "geom %d", &id); n == 1 {
		s.mu.Lock()
		defer s.mu.Unlock()
		for _, c := range s.all {
			if c.of == id { // its title bar may be on another monitor now
				go c.rescale()
			}
		}
		return
	}
	if n, _ := fmt.Sscanf(line, "focus %d", &id); n != 1 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.focus = id
	for _, c := range s.all {
		c.focus()
	}
}

func (s *server) Walk(name string) (srv9p.Node, error) {
	if n, err := s.StaticDir.Walk(name); err == nil {
		return n, nil
	}
	id, err := strconv.Atoi(name)
	s.mu.Lock()
	defer s.mu.Unlock()
	if c := s.all[id]; err == nil && c != nil && strconv.Itoa(id) == name {
		return c.dir, nil
	}
	return nil, srv9p.ErrNotFound
}

func (s *server) List() ([]srv9p.Node, error) {
	l, err := s.StaticDir.List()
	s.mu.Lock()
	defer s.mu.Unlock()
	var ids []int
	for id := range s.all {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		l = append(l, s.all[id].dir)
	}
	return l, err
}

// canvas is one panel, or window, and what is drawn in it.
type canvas struct {
	s       *server
	id      int
	window  bool
	focused bool // guarded by s.mu
	of      int  // the window it is the title bar of, or 0; s.mu too
	dir     srv9p.Node
	ev      events

	mu    sync.Mutex // for all below, and p's methods
	p     *panel.Panel
	k     float64  // the monitor's scale: pixels to a unit
	set   []string // the settings, in units, the last of each kind
	text  string   // the picture
	ops   []op
	at    pt // the pointer, in units
	in    bool
	over  string // the region it is in
	held  int    // buttons
	grab  string // the region they were pressed in
	load  *load  // the press became this
	begun bool   // that was in here
	drawn int    // how often it was
	gone  bool
	w, h  int  // pixels
	sized bool // w and h are right, until a Resize or a setting of ours
}

// focus tells a window whether it has the keyboard, if that is new. With
// s.mu held.
func (c *canvas) focus() {
	if on := c.id == c.s.focus; c.window && on != c.focused {
		c.focused = on
		c.ev.send(map[bool]string{true: "focus 1", false: "focus 0"}[on])
	}
}

func (s *server) clone(window bool) (srv9p.Handle, error) {
	var p *panel.Panel
	var err error
	if window {
		p, err = s.desk.Window("p9ui")
	} else {
		p, err = s.desk.Panel("size 1 1")
	}
	if err != nil {
		return nil, err
	}
	c := &canvas{s: s, id: p.ID, window: window, p: p, k: 1, ev: events{wake: make(chan struct{})}}
	if err := c.scale(""); err != nil {
		p.Close()
		return nil, err
	}
	c.dir = srv9p.NewDir(strconv.Itoa(c.id), 0500,
		&srv9p.TextFile{Name: "ctl", Perm: 0600, Get: c.state, Put: c.ctl},
		&srv9p.OpenFile{Name: "draw", Perm: 0600, New: c.openDraw},
		&srv9p.OpenFile{Name: "event", Perm: 0400, New: func(context.Context, uint8) (srv9p.Handle, error) {
			return eventHandle{&c.ev}, nil
		}})
	s.mu.Lock()
	s.all[c.id] = c
	c.focus()
	s.mu.Unlock()
	go c.run()
	return &cloneHandle{c: c}, nil
}

type cloneHandle struct{ c *canvas }

func (h *cloneHandle) Read(_ context.Context, b []byte, off int64) (int, error) {
	s := strconv.Itoa(h.c.id) + "\n"
	if off >= int64(len(s)) {
		return 0, nil
	}
	return copy(b, s[off:]), nil
}

func (h *cloneHandle) Write(_ context.Context, b []byte, _ int64) (int, error) {
	if err := h.c.ctl(string(b)); err != nil {
		return 0, err
	}
	return len(b), nil
}

func (h *cloneHandle) Close() error {
	c := h.c
	c.mu.Lock()
	defer c.mu.Unlock()
	c.p.Close() // ends run
	return nil
}

// scale finds the scale of the monitor called name; "" is the panel's own.
func (c *canvas) scale(name string) error {
	outs, err := c.s.outputs()
	if err != nil {
		return err
	}
	other := func(o panel.Output) bool { return o.Scale != outs[0].Scale }
	if name == "" && len(outs) > 0 && !slices.ContainsFunc(outs, other) {
		c.k = outs[0].Scale // wherever it is
		return nil
	}
	var at image.Point
	if name == "" {
		s, err := c.s.desk.Read(c.p.File("ctl"))
		if err != nil {
			return err
		}
		fmt.Sscan(s, &at.X, &at.Y)
	}
	c.scaleAt(outs, name, at)
	return nil // it isn't there now: as it was
}

// scaleOf finds that of the monitor that window id is on.
func (c *canvas) scaleOf(id int) error {
	outs, err := c.s.outputs()
	if err != nil {
		return err
	}
	s, err := c.s.desk.Read(fmt.Sprintf("win/%d/ctl", id))
	if err != nil {
		return fmt.Errorf("no window %d", id)
	}
	var at image.Point
	fmt.Sscan(s, &at.X, &at.Y)
	c.scaleAt(outs, "", at)
	return nil
}

func (c *canvas) scaleAt(outs []panel.Output, name string, at image.Point) {
	for _, o := range outs {
		if o.Name == name || name == "" && at.In(o.Rect) {
			c.k = o.Scale
			return
		}
	}
}

func (c *canvas) state() (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.resized(); err != nil {
		return "", err
	}
	return fmt.Sprintf("%s\nscale %g\n%s", c.size(), c.k, strings.Join(append(slices.Clone(c.set), ""), "\n")), nil
}

func (c *canvas) size() string {
	return fmt.Sprintf("size %g %g", round(float64(c.w)/c.k), round(float64(c.h)/c.k))
}

// rescale: the monitors changed, and perhaps a window's scale.
func (c *canvas) rescale() {
	c.mu.Lock()
	defer c.mu.Unlock()
	was := c.k
	if c.gone || c.scale("") != nil || c.k == was || c.w == 0 {
		return
	}
	if !c.window { // so many units high, still
		c.sized = false
		if px, err := c.allPixels(c.set); err == nil {
			c.p.Set(px...)
		}
	}
	c.ev.send(c.size())
	c.show()
}

// allPixels is a panel's settings as p9wm has them.
func (c *canvas) allPixels(set []string) ([]string, error) {
	px := make([]string, len(set))
	for i, l := range set {
		var err error
		if px[i], err = c.pixels(l); err != nil {
			return nil, err
		}
	}
	return px, nil
}

// resized asks for the size; canvas is the picture, as large as it was then.
func (c *canvas) resized() (err error) {
	c.w, c.h, err = c.p.Size()
	c.sized = err == nil
	return err
}

func (c *canvas) canvas() (*panel.Canvas, error) {
	if !c.sized {
		if err := c.resized(); err != nil {
			return nil, err
		}
	}
	return c.p.CanvasOf(c.w, c.h)
}

func round(v float64) float64 {
	r, _ := strconv.ParseFloat(strconv.FormatFloat(v, 'f', 1, 64), 64)
	return r
}

// pixels is a setting for p9wm, whose numbers are pixels.
func (c *canvas) pixels(l string) (string, error) {
	f := strings.Fields(l)
	switch f[0] {
	case "size", "margin", "reserve", "input":
		for i, s := range f[1:] {
			if s == "all" || s == "none" || s == "-1" && f[0] == "reserve" {
				continue
			}
			v, err := number(s)
			if err != nil {
				return "", err
			}
			n := int(v*c.k + 0.5)
			if v < 0 {
				n = -int(-v*c.k + 0.5)
			}
			f[i+1] = strconv.Itoa(n)
		}
	case "layer", "anchor", "output", "keyboard", "window":
	default:
		return "", fmt.Errorf("no setting %q", f[0])
	}
	return strings.Join(f, " "), nil
}

func (c *canvas) ctl(m string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.window {
		return c.winctl(m)
	}
	switch m = strings.TrimSpace(m); m {
	case "":
		return nil
	case "hide", "show", "delete", "drag", "drag move", "drag size":
		c.sized = false
		return c.p.Set(m)
	}
	if cmd, rest, _ := strings.Cut(m, " "); cmd == "carry" {
		return c.carry(rest)
	}
	set, k := slices.Clone(c.set), c.k
	fail := func(err error) error { c.k = k; return err }
	for l := range strings.Lines(m) {
		f := strings.Fields(l)
		if len(f) == 0 {
			continue
		}
		set = slices.DeleteFunc(set, func(o string) bool { return strings.Fields(o)[0] == f[0] })
		set = append(set, strings.Join(f, " "))
		if f[0] == "output" && len(f) == 2 {
			if err := c.scale(f[1]); err != nil {
				return fail(err)
			}
		}
		if id := 0; f[0] == "window" && len(f) == 2 {
			fmt.Sscan(f[1], &id)
			if err := c.scaleOf(id); err != nil {
				return fail(err)
			}
			c.s.mu.Lock()
			c.of = id
			c.s.mu.Unlock()
		}
	}
	px, err := c.allPixels(set)
	if err == nil {
		c.sized = false
		err = c.p.Set(px...)
	}
	if err != nil {
		return fail(err)
	}
	c.set = set
	// drawn before there was a size, or for another
	return c.show()
}

// winctl is ctl for a window, whose place is the window manager's to choose.
func (c *canvas) winctl(m string) error {
	for l := range strings.Lines(m) {
		cmd, rest, _ := strings.Cut(strings.TrimSpace(l), " ")
		rest = strings.TrimSpace(rest)
		var err error
		switch cmd {
		case "":
		case "label":
			if err = c.s.desk.Write(c.p.File("label"), rest); err == nil {
				c.set = []string{"label " + rest}
			}
		case "size":
			var px string
			if px, err = c.pixels(cmd + " " + rest); err != nil {
				break
			}
			var w, h int
			if n, _ := fmt.Sscanf(px, "size %d %d", &w, &h); n != 2 || w < 1 || h < 1 {
				return errors.New("want size W H")
			}
			err = c.p.Resize(w, h)
		case "carry":
			err = c.carry(rest)
		case "full", "current", "focus", "top", "bottom", "hide", "unhide", "show", "delete", "drag":
			err = c.p.Set(strings.TrimSpace(cmd + " " + rest))
		default:
			err = fmt.Errorf("no setting %q for a window", cmd)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// show draws the picture. With mu held.
func (c *canvas) show() error {
	if c.text == "" {
		return nil
	}
	v, err := c.canvas()
	if err == nil {
		err = errors.Join(c.s.art.paint(v, c.ops, c.k), c.p.Show())
	}
	if err != nil {
		if _, e := c.s.desk.Read(c.p.File("ctl")); e != nil {
			return nil // it was closed just now; event says so
		}
	}
	return err
}

// drawsoon is how long a program has to draw its window at a new size. Until
// then p9wm shows the old picture, continued; after it, we draw that anew.
const drawsoon = 600 * time.Millisecond

// run turns the panel's events into ours, until it is gone.
func (c *canvas) run() {
	var next *panel.Event
	for {
		var e panel.Event
		if next != nil {
			e, next = *next, nil
		} else {
			var ok bool
			if e, ok = <-c.p.Events; !ok {
				break
			}
		}
		// in a drag they come faster than pictures: only the last size matters
		for e.Kind == panel.Resize && next == nil && len(c.p.Events) > 0 {
			if n, ok := <-c.p.Events; ok && n.Kind != panel.Resize {
				next = &n
			}
		}
		c.mu.Lock()
		switch e.Kind {
		case panel.Resize:
			if c.window { // perhaps on another monitor
				c.scale("")
			}
			err := c.resized()
			if err == nil {
				if s := c.size(); s != "size 1 1" || c.text != "" || c.window {
					c.ev.send(s)
				}
				if n := c.drawn; c.window && n > 0 {
					// it is about to be drawn for the new size; if not,
					// this will do
					time.AfterFunc(drawsoon, func() {
						c.mu.Lock()
						defer c.mu.Unlock()
						if c.drawn == n && !c.gone {
							if err := c.show(); err != nil {
								log.Print(c.id, ": ", err)
							}
						}
					})
				} else {
					err = c.show()
				}
			}
			if err != nil {
				log.Print(c.id, ": ", err)
			}
		case panel.Key:
			c.ev.send("key " + keyName(e) + held(e.Mods))
		case panel.Mouse:
			c.mouse(e)
		}
		c.mu.Unlock()
	}
	c.mu.Lock()
	c.gone = true
	c.unload(false)
	c.mu.Unlock()
	c.s.mu.Lock()
	delete(c.s.all, c.id)
	c.s.mu.Unlock()
	c.ev.end()
}

func orNone(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// held is the modifiers, as what follows in an event.
func held(m panel.Mods) string {
	if m == 0 {
		return ""
	}
	return " " + strings.Join(m.Words(), " ")
}

func (c *canvas) mouse(e panel.Event) {
	if c.load != nil && c.held != 0 {
		c.carried(e)
		return
	}
	mods := held(e.Mods)
	at := pt{round(float64(e.At.X) / c.k), round(float64(e.At.Y) / c.k)}
	moved := at != c.at
	c.at, c.in = at, e.At.In(image.Rect(0, 0, c.w, c.h))
	where := fmt.Sprintf("%g %g", at.x, at.y)
	switch {
	case e.Buttons == 8 || e.Buttons == 16:
		way := "up"
		if e.Buttons == 16 {
			way = "down"
		}
		c.hover()
		c.ev.send("wheel " + orNone(under(c.ops, at.x, at.y)) + " " + way + mods)
		return
	case e.Buttons&7 != 0 && c.held == 0:
		c.hover() // first: held, it stays where it was, and a tap comes from nowhere
		c.held, c.begun = e.Buttons&7, c.in
		if !c.in {
			c.ev.send("away")
			break
		}
		c.grab = c.over
		c.ev.send(fmt.Sprintf("press %s %s %d%s", orNone(c.grab), where, button(c.held), mods))
	case e.Buttons&7 != 0:
		if moved && c.begun {
			c.ev.send(fmt.Sprintf("drag %s %s %d%s", orNone(c.grab), where, button(c.held), mods))
		}
	case c.held != 0:
		b, begun := button(c.held), c.begun
		c.held, c.begun = 0, false
		if begun {
			c.ev.send(fmt.Sprintf("release %s %s %d%s", orNone(c.grab), where, b, mods))
			if c.in && under(c.ops, at.x, at.y) == c.grab {
				c.ev.send(fmt.Sprintf("click %s %s %d%s", orNone(c.grab), where, b, mods))
			}
		}
	}
	c.hover()
}

func button(b int) int {
	switch {
	case b&1 != 0:
		return 1
	case b&2 != 0:
		return 2
	}
	return 3
}

// hover tells which region the pointer is in, if that is another: it moved,
// or the picture is new.
func (c *canvas) hover() {
	if c.held != 0 {
		return
	}
	now := ""
	if c.in {
		now = under(c.ops, c.at.x, c.at.y)
	}
	if now == c.over {
		return
	}
	if c.over != "" {
		c.ev.send("leave " + c.over)
	}
	if now != "" {
		c.ev.send("enter " + now)
	}
	c.over = now
}

// drawHandle is an open draw. What is written is a picture when it closes,
// or at a line "show"; a bad line is the write's error, and there is no
// picture then.
type drawHandle struct {
	c    *canvas
	mu   sync.Mutex
	old  string // to read
	part []byte // of a line
	text strings.Builder
	ops  []op
	clip []*area // the last of these is for what comes
	bad  bool
}

func (c *canvas) openDraw(context.Context, uint8) (srv9p.Handle, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return &drawHandle{c: c, old: c.text}, nil
}

// IsStream: where in the file a write is doesn't matter.
func (h *drawHandle) IsStream() {}

func (h *drawHandle) Read(_ context.Context, b []byte, _ int64) (int, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := copy(b, h.old)
	h.old = h.old[n:]
	return n, nil
}

func (h *drawHandle) Write(_ context.Context, b []byte, _ int64) (int, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.part = append(h.part, b...)
	for {
		i := bytes.IndexByte(h.part, '\n')
		if i < 0 {
			break
		}
		l := string(h.part[:i])
		h.part = h.part[i+1:]
		if err := h.line(l); err != nil {
			h.reset()
			h.bad = true
			return 0, err
		}
	}
	if len(h.part) > 1<<20 {
		h.reset()
		h.bad = true
		return 0, errors.New("line too long")
	}
	return len(b), nil
}

func (h *drawHandle) reset() {
	h.part, h.ops, h.clip, h.bad = nil, nil, nil, false
	h.text.Reset()
}

func (h *drawHandle) line(l string) error {
	l = strings.TrimSpace(l)
	switch {
	case l == "" || l[0] == '#':
		return nil
	case l == "show":
		return h.show()
	}
	o, err := parseOp(l)
	if err != nil {
		return err
	}
	if len(h.ops) >= maxOps || h.text.Len() > 1<<26 {
		return errors.New("too many commands")
	}
	n := len(h.clip)
	switch o.kind {
	case "clip":
		a := &area{o.x, o.y, o.x + o.w, o.y + o.h}
		if n > 0 {
			b := h.clip[n-1]
			a = &area{max(a.x0, b.x0), max(a.y0, b.y0), min(a.x1, b.x1), min(a.y1, b.y1)}
		}
		if n >= maxOps {
			return errors.New("too many clips")
		}
		h.clip = append(h.clip, a)
	case "unclip":
		if n == 0 {
			return errors.New("unclip: there is no clip")
		}
		h.clip = h.clip[:n-1]
	default:
		if n > 0 {
			o.clip = h.clip[n-1]
		}
		h.ops = append(h.ops, o)
	}
	h.text.WriteString(l + "\n")
	return nil
}

func (h *drawHandle) show() error {
	c := h.c
	c.mu.Lock()
	defer c.mu.Unlock()
	c.text, c.ops = h.text.String(), h.ops
	if c.text == "" {
		c.text = "\n" // nothing, and that is to be seen
	}
	c.drawn++
	h.ops, h.clip = nil, nil
	h.text.Reset()
	err := c.show()
	c.hover()
	return err
}

func (h *drawHandle) Close() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.bad {
		return nil
	}
	err := h.line(string(h.part))
	if err == nil && len(h.ops) > 0 {
		err = h.show()
	}
	if err != nil { // 9P has no way to say it
		log.Printf("%d: draw: %v", h.c.id, err)
	}
	return nil
}

// events are a canvas's, from its start on: each goes to one reader, a line a
// read, so that a shell's read takes one and leaves the others.
type events struct {
	mu    sync.Mutex
	lines []string
	wake  chan struct{} // closed, and another made, when there is more
	ended bool
}

func (e *events) send(l string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if n := len(e.lines); n > 0 { // only the last size, or place, matters
		w, _, _ := strings.Cut(l, " ")
		if last, _, _ := strings.Cut(e.lines[n-1], " "); w == last && (w == "size" || w == "drag" || w == "dragover") {
			e.lines = e.lines[:n-1]
		}
	}
	if len(e.lines) >= 1000 {
		e.lines = e.lines[1:]
	}
	e.lines = append(e.lines, l+"\n")
	close(e.wake)
	e.wake = make(chan struct{})
}

func (e *events) end() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.ended = true
	close(e.wake)
	e.wake = make(chan struct{})
}

type eventHandle struct{ e *events }

func (h eventHandle) IsStream() {}

func (h eventHandle) Read(ctx context.Context, b []byte, _ int64) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	e := h.e
	for {
		e.mu.Lock()
		if len(e.lines) > 0 {
			n := copy(b, e.lines[0])
			if e.lines[0] = e.lines[0][n:]; e.lines[0] == "" {
				e.lines = e.lines[1:]
			}
			e.mu.Unlock()
			return n, nil
		}
		ended, wake := e.ended, e.wake
		e.mu.Unlock()
		if ended {
			return 0, nil
		}
		select {
		case <-wake:
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
}

func (h eventHandle) Write(context.Context, []byte, int64) (int, error) { return 0, srv9p.ErrPerm }
func (h eventHandle) Close() error                                      { return nil }

var keyNames = map[rune]string{
	0x1B: "escape", '\n': "return", '\r': "return", '\t': "tab", '\b': "backspace", ' ': "space", 0x7F: "delete",
	0xF00D: "home", 0xF00E: "up", 0xF00F: "pageup", 0xF011: "left", 0xF012: "right", 0xF013: "pagedown",
	0xF014: "insert", 0xF018: "end", 0xF800: "down", 0x80: "down",
}

// Ctrl with i, h, j, m or [ is tab, backspace, return or escape, but the key
// itself tells.
func keyName(e panel.Event) string {
	r := e.Rune
	if b := e.Base; e.Mods&panel.Ctrl != 0 && (r < ' ' || r == b) && (b >= 'a' && b <= 'z' || b == '[') {
		return "ctrl-" + string(b)
	}
	if s := keyNames[r]; s != "" {
		return s
	}
	switch {
	case r >= 1 && r <= 26:
		return "ctrl-" + string('a'+r-1)
	case r > 0xF000 && r <= 0xF00C:
		return fmt.Sprintf("f%d", r-0xF000)
	case r < ' ' || r >= 0xE000 && r <= 0xF8FF:
		return fmt.Sprintf("0x%X", r)
	}
	return string(r)
}
