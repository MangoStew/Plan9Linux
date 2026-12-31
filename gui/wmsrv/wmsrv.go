// Package wmsrv is p9wm's files for Go programs: the connection to them that
// all of ours use, and, for the services of a desktop (p9session, p9greet,
// p9ui), files of their own in p9wm's /wm (gui/p9wm/services.go).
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

// WM is a connection to a p9wm's files. A service's may be nil: no p9wm.
type WM struct {
	c    *client9p.Conn
	Root *client9p.Fid
}

// Dial connects to the p9wm of this session. told, if not nil, is given each
// line of its event file, one after another.
func Dial(told func(line string)) (*WM, error) {
	w, err := DialAt(SrvDir())
	if err != nil || told == nil {
		return w, err
	}
	ev, err := w.Open("event", proto.OREAD)
	if err != nil {
		w.Close()
		return nil, err
	}
	go func() {
		defer w.Close()
		buf := make([]byte, 64*1024)
		part := "" // a read may end within a line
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
	return w, nil
}

// DialAt connects to the p9wm that posted wsys in the directory srv.
func DialAt(srv string) (*WM, error) {
	nc, err := net.Dial("unix", filepath.Join(srv, "wsys"))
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
	return &WM{c, root}, nil
}

// Done is closed when p9wm is gone.
func (w *WM) Done() <-chan struct{} { return w.c.Done() }
func (w *WM) Close() error          { return w.c.Close() }

// Open opens one of p9wm's files.
func (w *WM) Open(file string, mode uint8) (*client9p.Fid, error) {
	return w.Root.OpenPath(context.Background(), file, mode)
}

// Ctl writes m to p9wm's ctl.
func (w *WM) Ctl(m string) error { return w.Write("ctl", m) }

// Read is all of one of its files.
func (w *WM) Read(file string) (string, error) {
	f, err := w.Open(file, proto.OREAD)
	if err != nil {
		return "", err
	}
	defer f.Forget()
	b, err := f.ReadAll(context.Background())
	return string(b), err
}

// Write writes one message to one of them. Without a p9wm it does nothing.
func (w *WM) Write(file, m string) error {
	if w == nil {
		return nil
	}
	f, err := w.Open(file, proto.OWRITE)
	if err != nil {
		return err
	}
	_, err = f.WriteAt(context.Background(), []byte(m), 0)
	// text files act on the close; after "quit" nobody answers it
	if e := f.Clunk(); err == nil && w.c.Err() == nil {
		err = e
	}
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
	var ended <-chan struct{}
	if w != nil {
		ended = w.Done()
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

// Events is an event file: each reader has the lines from its open on. A line
// that still waits for a reader is there once, where it was said last: the end
// is what is.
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
		if i := slices.Index(h.lines, line); i >= 0 {
			h.lines = slices.Delete(h.lines, i, i+1)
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
