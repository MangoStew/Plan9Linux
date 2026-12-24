// Package panel makes the parts of a p9wm desktop that aren't windows: bars,
// wallpapers, launchers. It uses p9wm's files (gui/p9wm/panel.go) and no
// others, so it works over any 9P connection to them: on p9wm's own machine
// by shared memory, from another by images.
//
//	d, err := panel.Dial(nil)
//	p, err := d.Panel("layer top", "anchor top left right", "size 0 30", "reserve 30")
//	for e := range p.Events {
//		if e.Kind == panel.Resize { // the first is at once
//			c := p.Canvas()
//			c.Clear(bg)
//			c.Text(10, 20, "hello", font, fg)
//			p.Show()
//		}
//	}
package panel

import (
	"context"
	"errors"
	"fmt"
	"image"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"

	"plan9linux/9p/client9p"
	"plan9linux/9p/proto"
	"plan9linux/gui/wmsrv"
)

// Desk is a connection to p9wm.
type Desk struct {
	c    *client9p.Conn
	root *client9p.Fid
}

// Dial connects to the p9wm of this session. told, if not nil, is given each
// line of its event file, one after another; it mustn't wait for a panel.
func Dial(told func(line string)) (*Desk, error) {
	nc, err := net.Dial("unix", filepath.Join(wmsrv.SrvDir(), "wsys"))
	if err != nil {
		return nil, err
	}
	d, err := New(nc, told)
	if err != nil {
		nc.Close()
	}
	return d, err
}

// New is Dial on a connection there is, to wsys.
func New(nc net.Conn, told func(line string)) (*Desk, error) {
	c, err := client9p.Dial(nc)
	if err != nil {
		return nil, err
	}
	root, err := c.Attach(os.Getenv("USER"), "")
	if err != nil {
		return nil, err
	}
	d := &Desk{c, root}
	if told == nil {
		return d, nil
	}
	ev, err := d.open("event", proto.OREAD)
	if err != nil {
		return nil, err
	}
	go func() {
		buf := make([]byte, 64*1024)
		part := ""
		for {
			n, err := ev.ReadAt(context.Background(), buf, 0)
			if err != nil || n == 0 {
				return
			}
			part += string(buf[:n])
			for {
				l, rest, ok := strings.Cut(part, "\n")
				if !ok {
					break
				}
				told(l)
				part = rest
			}
		}
	}()
	return d, nil
}

// Done is closed when p9wm is gone.
func (d *Desk) Done() <-chan struct{} { return d.c.Done() }
func (d *Desk) Close() error          { return d.c.Close() }

func (d *Desk) open(name string, mode uint8) (*client9p.Fid, error) {
	return d.root.OpenPath(context.Background(), name, mode)
}

// Open opens one of p9wm's files.
func (d *Desk) Open(name string, mode uint8) (*client9p.Fid, error) { return d.open(name, mode) }

// Read is all of one of p9wm's files.
func (d *Desk) Read(name string) (string, error) {
	f, err := d.open(name, proto.OREAD)
	if err != nil {
		return "", err
	}
	defer f.Forget()
	b, err := f.ReadAll(context.Background())
	return string(b), err
}

// Write writes one message to one of them.
func (d *Desk) Write(name, m string) error {
	f, err := d.open(name, proto.OWRITE)
	if err != nil {
		return err
	}
	_, err = f.WriteAt(context.Background(), []byte(m), 0)
	return errors.Join(err, f.Clunk())
}

// Output is a monitor. How large it wants things is Scale, 1 for normal; the
// sizes that p9wm deals in are pixels whatever that is.
type Output struct {
	Name  string
	Rect  image.Rectangle
	Scale float64
}

func (d *Desk) Outputs() ([]Output, error) {
	s, err := d.Read("outputs")
	if err != nil {
		return nil, err
	}
	k, err := d.Read("scale")
	if err != nil {
		return nil, err
	}
	scale := map[string]float64{}
	for l := range strings.Lines(k) {
		if f := strings.Fields(l); len(f) == 2 {
			scale[f[0]], _ = strconv.ParseFloat(f[1], 64)
		}
	}
	var outs []Output
	for l := range strings.Lines(s) {
		o := Output{}
		if _, err := fmt.Sscan(l, &o.Name, &o.Rect.Min.X, &o.Rect.Min.Y, &o.Rect.Max.X, &o.Rect.Max.Y); err != nil {
			return nil, fmt.Errorf("outputs: %q: %w", l, err)
		}
		if o.Scale = scale[o.Name]; o.Scale <= 0 {
			o.Scale = 1
		}
		outs = append(outs, o)
	}
	return outs, nil
}

type Kind int

const (
	Resize Kind = iota // it has another size, or this is the start: draw
	Mouse              // At, Buttons
	Key                // Rune was typed
)

type Event struct {
	Kind    Kind
	At      image.Point // not in the panel: the pointer left, or pressed elsewhere
	Buttons int         // 1, 2, 4; 8 and 16 are the wheel
	Rune    rune
}

// Panel is one panel, or a window. Its methods are for one goroutine at a time.
type Panel struct {
	ID     int
	Events <-chan Event // closed when it is gone

	dir   string        // panel/ID or win/ID
	clone *client9p.Fid // a window's: it lasts as long as this

	d     *Desk
	ctl   *client9p.Fid
	shm   *client9p.Fid // nil: no shared memory with p9wm
	win   *client9p.Fid // then: images
	mem   *os.File
	c     *Canvas
	data  []byte // the mapping
	sized bool   // it had a canvas before
	quit  chan struct{}
	once  sync.Once
}

// Panel makes one; the settings are lines for its ctl.
func (d *Desk) Panel(settings ...string) (*Panel, error) {
	ctx := context.Background()
	ctl, err := d.open("panel/clone", proto.ORDWR)
	if err != nil {
		return nil, err
	}
	p := &Panel{d: d, ctl: ctl, quit: make(chan struct{})}
	fail := func(err error) (*Panel, error) {
		p.Close()
		return nil, err
	}
	var buf [32]byte
	n, err := ctl.ReadAt(ctx, buf[:], 0)
	if err != nil {
		return fail(err)
	}
	if p.ID, err = strconv.Atoi(strings.TrimSpace(string(buf[:n]))); err != nil {
		return fail(err)
	}
	p.dir = fmt.Sprintf("panel/%d/", p.ID)
	if err := p.Set(settings...); err != nil {
		return fail(err)
	}
	if err := p.start(); err != nil {
		return fail(err)
	}
	return p, nil
}

// Window makes an ordinary window, which the window manager puts where it
// likes. It is used as a panel is; Set is for win/N/ctl, a message at a time.
func (d *Desk) Window(title string) (*Panel, error) {
	ctx := context.Background()
	clone, err := d.open("clone", proto.OREAD)
	if err != nil {
		return nil, err
	}
	p := &Panel{d: d, clone: clone, quit: make(chan struct{})}
	fail := func(err error) (*Panel, error) {
		p.Close()
		return nil, err
	}
	var buf [32]byte
	n, err := clone.ReadAt(ctx, buf[:], 0)
	if err != nil {
		return fail(err)
	}
	if p.ID, err = strconv.Atoi(strings.TrimSpace(string(buf[:n]))); err != nil {
		return fail(err)
	}
	p.dir = fmt.Sprintf("win/%d/", p.ID)
	if err := d.Write(p.dir+"label", title); err != nil {
		return fail(err)
	}
	if p.ctl, err = d.open(p.dir+"ctl", proto.OWRITE); err != nil {
		return fail(err)
	}
	if err := p.start(); err != nil {
		return fail(err)
	}
	return p, nil
}

// start begins with the events, and opens what pictures need.
func (p *Panel) start() error {
	ctx, d := context.Background(), p.d
	mouse, err := d.open(p.File("mouse"), proto.OREAD)
	if err != nil {
		return err
	}
	kbd, err := d.open(p.File("kbd"), proto.OREAD)
	if err != nil {
		return err
	}
	if p.shm, err = d.open(p.File("shm"), proto.ORDWR); err != nil {
		return err
	}
	ev := make(chan Event, 64)
	p.Events = ev
	send := func(e Event) bool {
		select {
		case ev <- e:
			return true
		case <-p.quit:
			return false
		}
	}
	var wg sync.WaitGroup
	wg.Go(func() {
		defer p.stop()
		if !send(Event{Kind: Resize}) {
			return
		}
		buf := make([]byte, 49)
		for {
			n, err := mouse.ReadAt(ctx, buf, 0)
			if err != nil || n < 1 {
				return
			}
			e := Event{Kind: Resize}
			if buf[0] == 'm' {
				e.Kind = Mouse
				var ms int
				fmt.Sscan(string(buf[1:n]), &e.At.X, &e.At.Y, &e.Buttons, &ms)
			}
			if !send(e) {
				return
			}
		}
	})
	wg.Go(func() {
		defer p.stop()
		buf := make([]byte, 256)
		for {
			n, err := kbd.ReadAt(ctx, buf, 0)
			if err != nil || n < 1 {
				return
			}
			if buf[0] != 'c' {
				continue
			}
			for _, r := range strings.TrimRight(string(buf[1:n]), "\x00") {
				if !send(Event{Kind: Key, Rune: r}) {
					return
				}
			}
		}
	})
	go func() {
		wg.Wait()
		close(ev)
	}()
	return nil
}

// File is the name of one of its files, for Desk's Read, Write and Open.
func (p *Panel) File(name string) string { return p.dir + name }
func (p *Panel) stop()                   { p.once.Do(func() { close(p.quit) }) }

// Set changes settings: all of these or, with an error, none.
func (p *Panel) Set(settings ...string) error {
	if len(settings) == 0 {
		return nil
	}
	_, err := p.ctl.WriteAt(context.Background(), []byte(strings.Join(settings, "\n")), 0)
	return err
}

// Close removes the panel.
func (p *Panel) Close() {
	p.stop()
	if p.shm != nil {
		p.shm.Clunk()
	}
	if p.ctl != nil {
		p.ctl.Clunk()
	}
	if p.clone != nil {
		p.clone.Clunk()
	}
	p.drop()
}

func (p *Panel) drop() {
	p.c = nil
	if p.data != nil {
		syscall.Munmap(p.data)
		p.data = nil
	}
	if p.mem != nil {
		p.mem.Close()
		p.mem = nil
	}
}

// Resize asks for a window's inside to be w by h, in the middle of its
// monitor. The window manager has the last word.
func (p *Panel) Resize(w, h int) error {
	s, err := p.d.Read(p.File("ctl"))
	if err != nil {
		return err
	}
	var r image.Rectangle
	if _, err := fmt.Sscan(s, &r.Min.X, &r.Min.Y, &r.Max.X, &r.Max.Y); err != nil {
		return err
	}
	iw, ih, err := p.size()
	if err != nil {
		return err
	}
	outs, err := p.d.Outputs()
	if err != nil {
		return err
	}
	mid := r.Min.Add(r.Max).Div(2)
	for _, o := range outs {
		if mid.In(o.Rect) {
			mid = o.Rect.Min.Add(o.Rect.Max).Div(2)
			break
		}
	}
	w, h = w+r.Dx()-iw, h+r.Dy()-ih // the border
	r.Min = mid.Sub(image.Pt(w/2, h/2))
	return p.Set(fmt.Sprintf("resize %d %d %d %d", r.Min.X, r.Min.Y, r.Min.X+w, r.Min.Y+h))
}

func (p *Panel) size() (w, h int, err error) {
	if p.clone != nil { // ctl has the border too; shm's first record is the inside
		f, err := p.d.open(p.File("shm"), proto.OREAD)
		if err != nil {
			return 0, 0, err
		}
		defer f.Forget()
		var b [36]byte
		n, err := f.ReadAt(context.Background(), b[:], 0)
		if err != nil {
			return 0, 0, err
		}
		_, err = fmt.Sscan(string(b[:n]), &w, &h)
		return w, h, err
	}
	s, err := p.d.Read(p.File("ctl"))
	if err != nil {
		return 0, 0, err
	}
	var x0, y0, x1, y1 int
	_, err = fmt.Sscan(s, &x0, &y0, &x1, &y1)
	return x1 - x0, y1 - y0, err
}

// Canvas is the panel's picture, in its present size: to draw in, then Show.
// It keeps what was drawn, until the size changes.
func (p *Panel) Canvas() (*Canvas, error) {
	w, h, err := p.size()
	if err != nil {
		return nil, err
	}
	return p.CanvasOf(w, h)
}

// Size is the size that Canvas would have. For who asks once and then has
// CanvasOf: each question waits for p9wm, which is busy during a drag.
func (p *Panel) Size() (w, h int, err error) { return p.size() }

// CanvasOf is Canvas for a size already known.
func (p *Panel) CanvasOf(w, h int) (*Canvas, error) {
	var err error
	if p.c != nil && p.c.W == w && p.c.H == h {
		return p.c, nil
	}
	p.c = nil
	if p.win == nil {
		if err = p.share(w, h); err == nil {
			return p.c, nil
		}
		p.drop()
		var e client9p.Error
		if !errors.As(err, &e) {
			return nil, err
		}
		// it can't have our memory: another machine
		if p.win, err = p.d.open(p.File("window"), proto.OWRITE); err != nil {
			return nil, err
		}
	}
	p.c = NewCanvas(w, h)
	return p.c, nil
}

// share gets memory that p9wm maps too.
func (p *Panel) share(w, h int) error {
	n := 4 * w * h
	if len(p.data) >= n && len(p.data) <= 8*n {
		clear(p.data[:n]) // p9wm copied what it showed
	} else {
		p.drop()
		room := n
		if p.sized { // it changes size: more, for the next ones
			room += n / 2
		}
		f, err := memfd(room)
		if err != nil {
			return err
		}
		p.mem = f
		if p.data, err = syscall.Mmap(int(f.Fd()), 0, room, syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_SHARED); err != nil {
			return err
		}
	}
	m := fmt.Sprintf("buf %d %d %d %d %d", os.Getpid(), p.mem.Fd(), w, h, 4*w)
	if _, err := p.shm.WriteAt(context.Background(), []byte(m), 0); err != nil {
		return err
	}
	if p.clone != nil && !p.sized { // once does
		if _, err := p.shm.WriteAt(context.Background(), []byte("alpha 1"), 0); err != nil {
			return err
		}
	}
	p.sized = true
	p.c = &Canvas{Pix: p.data[:n], W: w, H: h}
	return nil
}

func memfd(size int) (*os.File, error) {
	nr, ok := map[string]uintptr{"amd64": 319, "386": 356, "arm64": 279, "arm": 385,
		"riscv64": 279, "loong64": 279, "ppc64le": 360, "s390x": 350}[runtime.GOARCH]
	if !ok {
		return nil, client9p.Error("no memfd_create on " + runtime.GOARCH)
	}
	const cloexec, allowSealing, addSeals, sealShrink = 1, 2, 1033, 2
	name := []byte("p9panel\x00")
	fd, err := memfdCreate(nr, name, cloexec|allowSealing)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(fd, "p9panel")
	if err := f.Truncate(int64(size)); err != nil {
		f.Close()
		return nil, err
	}
	if _, _, e := syscall.Syscall(syscall.SYS_FCNTL, fd, addSeals, sealShrink); e != 0 {
		f.Close()
		return nil, e
	}
	return f, nil
}

// Show has p9wm show the canvas, or only these parts of it.
func (p *Panel) Show(parts ...image.Rectangle) error {
	if p.c == nil {
		return errors.New("panel: nothing drawn")
	}
	if len(parts) == 0 {
		parts = []image.Rectangle{image.Rect(0, 0, p.c.W, p.c.H)}
	}
	for _, r := range parts {
		r = r.Intersect(image.Rect(0, 0, p.c.W, p.c.H))
		if r.Empty() {
			continue
		}
		if p.win != nil {
			if err := p.image(r); err != nil {
				return err
			}
			continue
		}
		m := fmt.Sprintf("show %d %d %d %d", r.Min.X, r.Min.Y, r.Max.X, r.Max.Y)
		if _, err := p.shm.WriteAt(context.Background(), []byte(m), 0); err != nil {
			return err
		}
	}
	return nil
}

func (p *Panel) image(r image.Rectangle) error {
	b := fmt.Appendf(nil, "%11s %11d %11d %11d %11d ", "a8r8g8b8", r.Min.X, r.Min.Y, r.Max.X, r.Max.Y)
	for y := r.Min.Y; y < r.Max.Y; y++ {
		b = append(b, p.c.Pix[4*(y*p.c.W+r.Min.X):4*(y*p.c.W+r.Max.X)]...)
	}
	for len(b) > 0 {
		n, err := p.win.WriteAt(context.Background(), b, 0)
		if err != nil {
			return err
		}
		if n <= 0 {
			return errors.New("panel: short write")
		}
		b = b[n:]
	}
	return nil
}

// Shown waits until what was last shown is on the screen, or a tenth of a
// second if it can't be. Between two frames of something that moves.
func (p *Panel) Shown() error {
	var b [36]byte
	_, err := p.shm.ReadAt(context.Background(), b[:], 0)
	return err
}
