package main

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strings"
	"sync"

	"plan9linux/9p/srv9p"
)

// maxMsg is the longest message, wmsock.c's Wmmax.
const maxMsg = 16 << 20

// errGone is for whoever asks when dwl has ended.
var errGone = errors.New("dwl is gone")

// dwl is the connection to wmsock.c, whose top has the messages.
type dwl struct {
	c    net.Conn
	gone chan struct{} // closed when the connection is

	wmu sync.Mutex // writing

	mu      sync.Mutex
	tag     uint32
	waiting map[uint32]chan string
	ended   bool
}

// dial connects to dwl; event gets each event's line, one after another, and
// is not to wait for anything.
func dial(path string, event func(string)) (*dwl, error) {
	c, err := net.Dial("unix", path)
	if err != nil {
		return nil, err
	}
	d := &dwl{c: c, gone: make(chan struct{}), waiting: map[uint32]chan string{}}
	go d.read(event)
	return d, nil
}

func (d *dwl) read(event func(string)) {
	r := bufio.NewReader(d.c)
	for {
		var h [8]byte
		if _, err := io.ReadFull(r, h[:]); err != nil {
			break
		}
		n, tag := binary.LittleEndian.Uint32(h[:]), binary.LittleEndian.Uint32(h[4:])
		if n > maxMsg {
			break
		}
		b := make([]byte, n)
		if _, err := io.ReadFull(r, b); err != nil {
			break
		}
		if tag == 0 {
			event(string(b))
			continue
		}
		d.mu.Lock()
		w := d.waiting[tag]
		delete(d.waiting, tag)
		d.mu.Unlock()
		if w != nil {
			w <- string(b)
		}
	}
	d.c.Close()
	d.mu.Lock()
	d.ended = true
	for _, w := range d.waiting {
		close(w)
	}
	clear(d.waiting)
	d.mu.Unlock()
	close(d.gone)
}

// ask does a request and waits for its answer.
func (d *dwl) ask(req string) (string, error) {
	if len(req) > maxMsg {
		return "", errors.New("message too long")
	}
	w := make(chan string, 1)
	d.mu.Lock()
	if d.ended {
		d.mu.Unlock()
		return "", errGone
	}
	for d.tag++; d.tag == 0 || d.waiting[d.tag] != nil; d.tag++ {
	}
	tag := d.tag
	d.waiting[tag] = w
	d.mu.Unlock()

	b := binary.LittleEndian.AppendUint32(nil, uint32(len(req)))
	b = append(binary.LittleEndian.AppendUint32(b, tag), req...)
	d.wmu.Lock()
	_, err := d.c.Write(b)
	d.wmu.Unlock()
	if err != nil {
		d.c.Close() // read ends, and tells everybody
	}
	s, ok := <-w
	if !ok {
		return "", errGone
	}
	if e, bad := strings.CutPrefix(s, "!"); bad {
		return "", errors.New(e)
	}
	return strings.TrimPrefix(s, "="), nil
}

// tell is ask for what has no answer but errors.
func (d *dwl) tell(req string) error {
	_, err := d.ask(req)
	return err
}

// ---- event ----

// Each open of event gets the lines from then on. A reader that falls more
// than maxQueue lines behind loses the oldest, as with p9wm.
const maxQueue = 4096

type lines struct {
	mu   sync.Mutex
	open map[*eventHandle]bool
}

var events = lines{open: map[*eventHandle]bool{}}

func (l *lines) add(line string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for h := range l.open {
		if len(h.lines) == maxQueue {
			h.lines = h.lines[1:]
		}
		h.lines = append(h.lines, line+"\n")
		select {
		case h.wake <- struct{}{}:
		default:
		}
	}
}

func eventFile() srv9p.Node {
	return &srv9p.OpenFile{Name: "event", Perm: 0400, New: func(context.Context, uint8) (srv9p.Handle, error) {
		h := &eventHandle{wake: make(chan struct{}, 1)}
		events.mu.Lock()
		events.open[h] = true
		events.mu.Unlock()
		return h, nil
	}}
}

type eventHandle struct {
	lines []string // under events.mu
	wake  chan struct{}
}

func (h *eventHandle) IsStream() {}

// Read waits for at least one line, and gives the whole lines that fit.
func (h *eventHandle) Read(ctx context.Context, p []byte, _ int64) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for {
		events.mu.Lock()
		n := 0
		for len(h.lines) > 0 && n+len(h.lines[0]) <= len(p) {
			n += copy(p[n:], h.lines[0])
			h.lines = h.lines[1:]
		}
		if n == 0 && len(h.lines) > 0 { // longer than the read: cut it
			n = copy(p, h.lines[0])
			h.lines[0] = h.lines[0][n:]
		}
		events.mu.Unlock()
		if n > 0 {
			return n, nil
		}
		select {
		case <-h.wake:
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
}

func (h *eventHandle) Write(context.Context, []byte, int64) (int, error) { return 0, srv9p.ErrPerm }

func (h *eventHandle) Close() error {
	events.mu.Lock()
	delete(events.open, h)
	events.mu.Unlock()
	return nil
}
