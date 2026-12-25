package main

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"strconv"
	"strings"
	"sync"

	"plan9linux/gui/panel"
)

// Drag and drop between canvases, whosever they are. A program that has a
// button pressed in it says what it gives ("carry"); from then on the pointer's
// moves are told to the canvas it is over, and so is the drop.

type load struct {
	kind  string
	data  []string
	label *panel.Panel // what follows the pointer, or nil
	font  *panel.Font
	size  image.Point
	over  *canvas
	at    string // where in that
}

// carry is ctl's: TYPE "LABEL" "DATA"...; nothing calls it off. With mu held.
func (c *canvas) carry(args string) error {
	w, _, err := words(args)
	if err != nil {
		return err
	}
	if len(w) == 0 {
		c.unload(false)
		return nil
	}
	if len(w) < 3 || w[0] == "" || strings.ContainsAny(w[0], " \t\r\n") {
		return errors.New("want carry TYPE LABEL DATA...")
	}
	if c.held == 0 || c.load != nil {
		return nil // it was let go just now, or is on its way
	}
	l := &load{kind: w[0], data: w[2:]}
	c.s.mu.Lock()
	busy := c.s.load != nil
	if !busy {
		c.s.load = l
	}
	c.s.mu.Unlock()
	if busy {
		return errors.New("something else is being dragged")
	}
	c.load = l
	if w[1] != "" {
		l.name(c.s.desk, w[1], c.k)
	}
	c.follow(panel.Event{})
	return nil
}

// name makes the label. Without one it works too.
func (l *load) name(d *panel.Desk, s string, k float64) {
	f, err := panel.OpenFont("sans", 13*k)
	if err != nil {
		return
	}
	s = f.Fit(s, 240*k)
	pad := int(8 * k)
	l.size = image.Pt(int(f.Width(s))+2*pad, int(24*k))
	p, err := d.Panel("layer overlay", "input none", "keyboard none", "reserve -1", "anchor top left", fmt.Sprintf("size %d %d", l.size.X, l.size.Y))
	if err != nil {
		return
	}
	go func() {
		for range p.Events {
		}
	}()
	c, err := p.CanvasOf(l.size.X, l.size.Y)
	if err != nil {
		p.Close()
		return
	}
	c.Clear(color.NRGBA{0x1b, 0x19, 0x16, 0xe8})
	c.Text(float64(pad), f.Middle(float64(l.size.Y)/2, float64(l.size.Y)/2), s, f, color.NRGBA{0xe8, 0xe4, 0xd0, 0xff})
	l.label = p
}

// follow finds what is under the pointer, tells it, and brings the label.
func (c *canvas) follow(e panel.Event) {
	l := c.load
	s, err := c.s.desk.Read("pointer")
	var id int
	var in, at image.Point
	if n, _ := fmt.Sscan(s, &id, &in.X, &in.Y, &at.X, &at.Y); err != nil || n != 5 {
		return
	}
	if l.label != nil {
		if outs, err := c.s.outputs(); err == nil {
			for _, o := range outs {
				if at.In(o.Rect) {
					p := at.Sub(o.Rect.Min).Add(image.Pt(14, 10))
					p.X = max(0, min(p.X, o.Rect.Dx()-l.size.X))
					p.Y = max(0, min(p.Y, o.Rect.Dy()-l.size.Y))
					l.label.Set("output "+o.Name, fmt.Sprintf("margin %d 0 0 %d", p.Y, p.X))
				}
			}
			if l.at == "" {
				l.label.Show()
			}
		}
	}
	c.s.mu.Lock()
	to := c.s.all[id]
	c.s.mu.Unlock()
	if to != l.over && l.over != nil {
		l.over.ev.send("dragout")
	}
	l.over, l.at = to, "-"
	if to == nil {
		return
	}
	// Only one carries at a time, so that no two wait for each other here.
	if to != c {
		to.mu.Lock()
		defer to.mu.Unlock()
	}
	x, y := round(float64(in.X)/to.k), round(float64(in.Y)/to.k)
	l.at = fmt.Sprintf("%s %g %g %s%s", orNone(under(to.ops, x, y)), x, y, l.kind, held(e.Mods))
	if e.Buttons&7 != 0 || e.Kind != panel.Mouse {
		to.ev.send("dragover " + l.at)
	}
}

// carried is mouse, for a press that became a load.
func (c *canvas) carried(e panel.Event) {
	if e.Buttons&7 != 0 {
		if len(c.p.Events) == 0 { // else there is a newer place
			c.follow(e)
		}
		return
	}
	c.follow(e)
	c.unload(true)
	c.held, c.begun = 0, false
	at := pt{round(float64(e.At.X) / c.k), round(float64(e.At.Y) / c.k)}
	c.at, c.in = at, e.At.In(image.Rect(0, 0, c.w, c.h))
	c.hover()
}

// unload ends it: a drop, or not. The one that gave it hears which took it.
func (c *canvas) unload(drop bool) {
	l := c.load
	if l == nil {
		return
	}
	c.load = nil
	c.begun = false // if a button is still held, that is over for the program
	c.s.mu.Lock()
	c.s.load = nil
	c.s.mu.Unlock()
	if l.label != nil {
		l.label.Close()
	}
	id := 0
	if l.over != nil {
		if drop {
			id = l.over.id
			var b []byte
			for _, d := range l.data {
				b = quote(append(b, ' '), d)
			}
			l.over.ev.send("drop " + l.at + string(b))
		} else {
			l.over.ev.send("dragout")
		}
	}
	c.ev.send("dropped " + strconv.Itoa(id))
}

// imageHandle is /wm/ui/image, open: write a file's name, and read what it is:
// WIDTH HEIGHT, or the write is an error.
type imageHandle struct {
	mu  sync.Mutex
	out string
}

func (h *imageHandle) IsStream() {}

func (h *imageHandle) Write(_ context.Context, b []byte, _ int64) (int, error) {
	f, w, y, err := header(strings.TrimSuffix(string(b), "\n"))
	h.mu.Lock()
	defer h.mu.Unlock()
	h.out = ""
	if err != nil {
		return 0, err
	}
	f.Close()
	h.out = fmt.Sprintf("%d %d\n", w, y)
	return len(b), nil
}

func (h *imageHandle) Read(_ context.Context, b []byte, _ int64) (int, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := copy(b, h.out)
	h.out = h.out[n:]
	return n, nil
}

func (h *imageHandle) Close() error { return nil }
