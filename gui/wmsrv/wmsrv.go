// Package wmsrv is what the services of a p9wm desktop share (p9settings,
// p9notify, p9session): programs whose files are in p9wm's /wm (gui/p9wm/services.go).
package wmsrv

import (
	"context"
	"log"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"plan9linux/9p/client9p"
	"plan9linux/9p/proto"
	"plan9linux/9p/srv9p"
)

// SrvDir is where p9wm posts wsys.
func SrvDir() string {
	if d := os.Getenv("P9SRV"); d != "" {
		return d
	}
	if d := os.Getenv("XDG_RUNTIME_DIR"); d != "" {
		return filepath.Join(d, "p9", "srv")
	}
	return filepath.Join(os.TempDir(), "p9-"+os.Getenv("USER"), "srv")
}

// WM is the p9wm that a service is for; nil if there is none.
type WM struct {
	root  *client9p.Fid
	ended chan struct{}
}

// Dial finds it. told, if not nil, is given each line of its event.
func Dial(told func(line string)) (*WM, error) {
	nc, err := net.Dial("unix", filepath.Join(SrvDir(), "wsys"))
	if err != nil {
		return nil, err
	}
	c, err := client9p.Dial(nc)
	if err != nil {
		nc.Close()
		return nil, err
	}
	root, err := c.Attach(srv9p.Owner, "")
	if err != nil {
		c.Close()
		return nil, err
	}
	ctx := context.Background()
	ev, err := root.OpenPath(ctx, "event", proto.OREAD)
	if err != nil {
		c.Close()
		return nil, err
	}
	w := &WM{root, make(chan struct{})}
	go func() { // to know when it goes
		buf := make([]byte, 8000)
		for {
			n, err := ev.ReadAt(ctx, buf, 0)
			if err != nil || n == 0 {
				break
			}
			if told == nil {
				continue
			}
			for l := range strings.Lines(string(buf[:n])) {
				told(strings.TrimSuffix(l, "\n"))
			}
		}
		c.Close()
		close(w.ended)
	}()
	return w, nil
}

// Ctl writes m to p9wm's ctl.
func (w *WM) Ctl(m string) error { return w.Write("ctl", m) }

// Read is what is in one of its files, if that is short.
func (w *WM) Read(file string) (string, error) {
	ctx := context.Background()
	f, err := w.root.OpenPath(ctx, file, proto.OREAD)
	if err != nil {
		return "", err
	}
	defer f.Clunk()
	buf := make([]byte, 8000)
	n, err := f.ReadAt(ctx, buf, 0)
	if n > 0 {
		err = nil
	}
	return string(buf[:n]), err
}

// Write writes m to one of its files. Without a p9wm it does nothing.
func (w *WM) Write(file, m string) error {
	if w == nil {
		return nil
	}
	ctx := context.Background()
	f, err := w.root.OpenPath(ctx, file, proto.OWRITE)
	if err != nil {
		return err
	}
	defer f.Clunk()
	_, err = f.WriteAt(ctx, []byte(m), 0)
	return err
}

// Serve is the service name, until w ends: full is its tree, view what any
// program may have of it, or nil: nothing.
func Serve(w *WM, name string, full, view srv9p.Node) error {
	dir := filepath.Join(SrvDir(), "wm")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	sock := filepath.Join(dir, name)
	l, err := srv9p.Listen("unix!" + sock)
	if err != nil {
		return err
	}
	l.(*net.UnixListener).SetUnlinkOnClose(false) // it may be another's by then
	os.Chmod(sock, 0600)
	at, _ := os.Stat(sock)
	srv := &srv9p.Server{Attach: func(_, spec string) (srv9p.Node, error) {
		switch spec {
		case "":
			return full, nil
		case "view":
			if view != nil {
				return view, nil
			}
		}
		return nil, srv9p.ErrPerm
	}}
	failed := make(chan error, 1)
	go func() { failed <- srv.Serve(l) }()
	var ended chan struct{}
	if w != nil {
		ended = w.ended
	} else {
		log.Print("no p9wm here")
	}
	select {
	case err = <-failed:
	case <-ended:
	}
	if now, err := os.Stat(sock); err == nil && os.SameFile(at, now) {
		os.Remove(sock)
	}
	return err
}

// Events is an event file: each reader has the lines from its open on. One
// that is waiting for a reader isn't put there again.
type Events struct {
	mu   sync.Mutex
	open map[*eventHandle]bool
}

const maxQueue = 1000 // lines behind; then the oldest are lost

type eventHandle struct {
	of    *Events
	lines []string // guarded by of.mu
	wake  chan struct{}
}

// Open is a new reader, which first gets lines.
func (e *Events) Open(lines ...string) srv9p.Handle {
	h := &eventHandle{of: e, lines: lines, wake: make(chan struct{}, 1)}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.open == nil {
		e.open = map[*eventHandle]bool{}
	}
	e.open[h] = true
	return h
}

func (e *Events) Send(line string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for h := range e.open {
		if slices.Contains(h.lines, line) {
			continue
		}
		if len(h.lines) == maxQueue {
			h.lines = h.lines[1:]
		}
		h.lines = append(h.lines, line)
		select {
		case h.wake <- struct{}{}:
		default:
		}
	}
}

func (h *eventHandle) IsStream() {}

// Read waits for a line, and returns the whole ones that fit.
func (h *eventHandle) Read(ctx context.Context, p []byte, _ int64) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for {
		h.of.mu.Lock()
		n := 0
		for len(h.lines) > 0 && n+len(h.lines[0])+1 <= len(p) {
			n += copy(p[n:], h.lines[0]+"\n")
			h.lines = h.lines[1:]
		}
		if n == 0 && len(h.lines) > 0 { // longer than the read: cut it
			n = copy(p, h.lines[0])
			h.lines[0] = h.lines[0][n:]
		}
		h.of.mu.Unlock()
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
	h.of.mu.Lock()
	defer h.of.mu.Unlock()
	delete(h.of.open, h)
	return nil
}
