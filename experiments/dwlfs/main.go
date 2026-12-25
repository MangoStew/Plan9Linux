// Command dwlfs serves p9wm's files for a running dwl that has wmsock.c in it
// (dwl/patch.sh): what windows there are, what happens to them, and the snarf
// buffer. The programs are Wayland ones as ever; the files are for whoever
// manages windows, here or on another machine.
//
// It posts its tree in the srv directory as "wsys", as p9wm does, so that p9msg
// and scripts for p9wm's files need no change:
//
//	ctl            read: screen rectangle and current window
//	               write: new [-cd dir] [command] | quit
//	event          read: a line per event, from the open on: new N, close N,
//	               focus N, label N text, geom N x0 y0 x1 y1, hide N, unhide N,
//	               output add|change|del NAME WxH x y
//	outputs        a line per monitor: name minx miny maxx maxy, then 1 if the
//	               pointer is on it, else 0
//	snarf          the clipboard, as text
//	win/N/ctl      read: minx miny maxx maxy current|notcurrent visible|hidden
//	               write: move x y | resize minx miny maxx maxy | top | bottom |
//	                      current | focus | hide | unhide | show | full [0|1] |
//	                      delete
//	win/N/label    the window's title; what is written stays until its program
//	               says another
//
// It ends when dwl does.
package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"

	"plan9linux/9p/proto"
	"plan9linux/9p/srv9p"
	"plan9linux/9p/usage"
	"plan9linux/gui/wmsrv"
)

const help = `usage: dwlfs [flags]

Serve p9wm's files (/srv/wsys) for the dwl of $WAYLAND_DISPLAY, if it was built
with experiments/dwlfs/dwl/patch.sh. Start it from dwl's autostart, or in a terminal.
`

func main() {
	log.SetFlags(0)
	log.SetPrefix("dwlfs: ")
	srvDir := flag.String("srv", wmsrv.SrvDir(), "directory to post wsys in")
	term := flag.String("term", "foot", "command that new runs without one")
	verbose := flag.Bool("v", false, "log every 9P message")
	usage.Parse(help)
	if flag.NArg() > 0 {
		usage.Fail(help)
	}

	sock, err := socketPath()
	if err != nil {
		log.Fatal(err)
	}
	d, err := dial(sock, func(line string) {
		events.add(line)
		if id, ok := strings.CutPrefix(line, "close "); ok {
			forget(id)
		}
	})
	if err != nil {
		log.Fatalf("%v (is this dwl built with wmsock.c?)", err)
	}
	if err := os.MkdirAll(*srvDir, 0700); err != nil {
		log.Fatal(err)
	}
	path := filepath.Join(*srvDir, "wsys")
	if c, err := net.Dial("unix", path); err == nil {
		c.Close()
		log.Fatalf("%s is another's, a running p9wm's perhaps: see -srv", path)
	}
	l, err := srv9p.Listen("unix!" + path)
	if err != nil {
		log.Fatal(err)
	}
	os.Chmod(path, 0600)
	log.Printf("posted %s", path)

	s := &srv9p.Server{Attach: attach(tree(d, *term))}
	if *verbose {
		s.Log = log.New(os.Stderr, "dwlfs ", log.Lmicroseconds)
	}
	go func() { log.Fatal(s.Serve(l)) }()
	<-d.gone
	os.Remove(path)
}

func socketPath() (string, error) {
	run, dpy := os.Getenv("XDG_RUNTIME_DIR"), os.Getenv("WAYLAND_DISPLAY")
	if dpy == "" || run == "" && !filepath.IsAbs(dpy) {
		return "", errors.New("no WAYLAND_DISPLAY or XDG_RUNTIME_DIR: start this in dwl")
	}
	if !filepath.IsAbs(dpy) {
		dpy = filepath.Join(run, dpy)
	}
	return dpy + ".wm", nil
}

func attach(root srv9p.Node) func(string, string) (srv9p.Node, error) {
	return func(_, spec string) (srv9p.Node, error) {
		if spec != "" { // p9wm makes windows and views of them by it
			return nil, errors.New("dwl's windows are its programs': no attach by name")
		}
		return root, nil
	}
}

func tree(d *dwl, term string) srv9p.Node {
	return srv9p.NewDir("/", 0555,
		&srv9p.TextFile{Name: "ctl", Perm: 0600,
			Get: func() (string, error) {
				s, err := d.ask("info")
				return s + "\n", err
			},
			Put: func(m string) error { return ctl(d, m, term) }},
		eventFile(),
		&srv9p.TextFile{Name: "outputs", Perm: 0400,
			Get: func() (string, error) { return d.ask("outputs") }},
		snarfFile(d),
		&winsDir{d: d, path: srv9p.NewPath()})
}

func ctl(d *dwl, msg, term string) error {
	msg = strings.TrimSpace(msg)
	verb, rest, _ := strings.Cut(msg, " ")
	rest = strings.TrimSpace(rest)
	switch {
	case msg == "quit":
		return d.tell("quit")
	case verb != "new":
		return errors.New("unrecognized ctl message")
	}
	dir := ""
	if r, ok := strings.CutPrefix(rest, "-cd "); ok {
		dir, rest, _ = strings.Cut(strings.TrimSpace(r), " ")
	}
	rest = strings.TrimSpace(rest)
	if strings.HasPrefix(rest, "-") {
		return errors.New("dwl places new windows: move them when they are there")
	}
	if rest == "" {
		rest = term
	}
	c := exec.Command("sh", "-c", "exec "+rest)
	c.Dir = dir
	c.Stdout, c.Stderr = os.Stderr, os.Stderr
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := c.Start(); err != nil {
		return err
	}
	go func() {
		if err := c.Wait(); err != nil {
			log.Printf("%s: %v", rest, err)
		}
	}()
	return nil
}

// ---- snarf ----

// snarfFile is the clipboard. What is written in one open is one text, though a
// long one comes in many writes.
func snarfFile(d *dwl) srv9p.Node {
	return &srv9p.OpenFile{Name: "snarf", Perm: 0600, New: func(_ context.Context, mode uint8) (srv9p.Handle, error) {
		h := &snarfHandle{d: d}
		if mode&3 != proto.OWRITE {
			s, err := d.ask("snarf")
			if err != nil {
				return nil, err
			}
			h.was = s
		}
		return h, nil
	}}
}

type snarfHandle struct {
	d   *dwl
	was string

	mu    sync.Mutex
	text  []byte
	later bool // dwl hasn't all of text yet
}

func (h *snarfHandle) Read(_ context.Context, p []byte, off int64) (int, error) {
	if off >= int64(len(h.was)) {
		return 0, nil
	}
	return copy(p, h.was[off:]), nil
}

func (h *snarfHandle) Write(_ context.Context, p []byte, off int64) (int, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if off < 0 || off > int64(len(h.text)) {
		off = int64(len(h.text))
	}
	if off+int64(len(p)) > maxMsg-64 {
		return 0, errors.New("too long for the snarf buffer")
	}
	h.text = append(h.text[:off], p...)
	if h.later = len(h.text) > 64*1024; h.later {
		return len(p), nil // else all of it goes to dwl again and again
	}
	return len(p), h.d.tell("setsnarf " + string(h.text))
}

func (h *snarfHandle) Close() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.later {
		return nil
	}
	h.later = false
	return h.d.tell("setsnarf " + string(h.text))
}

// ---- win/ ----

// winsDir is a directory per window, listed as dwl has them now.
type winsDir struct {
	d    *dwl
	path uint64
}

var (
	winMu   sync.Mutex
	winDirs = map[string]*srv9p.StaticDir{} // made once, so that qids stay
)

func (w *winsDir) Stat() (proto.Dir, error) {
	return proto.Dir{Qid: proto.Qid{Type: proto.QTDIR, Path: w.path}, Mode: proto.DMDIR | 0555,
		Name: "win", Uid: srv9p.Owner, Gid: srv9p.Owner, Muid: srv9p.Owner}, nil
}

func (w *winsDir) ids() ([]string, error) {
	s, err := w.d.ask("list")
	return strings.Fields(s), err
}

func (w *winsDir) Walk(name string) (srv9p.Node, error) {
	ids, err := w.ids()
	if err != nil {
		return nil, err
	}
	if !slices.Contains(ids, name) {
		return nil, srv9p.ErrNotFound
	}
	return w.dir(name), nil
}

func (w *winsDir) List() ([]srv9p.Node, error) {
	ids, err := w.ids()
	var n []srv9p.Node
	for _, id := range ids {
		n = append(n, w.dir(id))
	}
	return n, err
}

func (w *winsDir) dir(id string) srv9p.Node {
	winMu.Lock()
	defer winMu.Unlock()
	if d := winDirs[id]; d != nil {
		return d
	}
	d := srv9p.NewDir(id, 0555,
		&srv9p.TextFile{Name: "ctl", Perm: 0600,
			Get: func() (string, error) { return w.d.ask("wread " + id) },
			Put: func(m string) error { return w.d.tell("wctl " + id + " " + strings.Join(strings.Fields(m), " ")) }},
		&srv9p.TextFile{Name: "label", Perm: 0600,
			Get: func() (string, error) { return w.d.ask("label " + id) },
			Put: func(m string) error { return w.d.tell("setlabel " + id + " " + strings.TrimRight(m, "\n")) }})
	winDirs[id] = d
	return d
}

func forget(id string) {
	if _, err := strconv.Atoi(id); err != nil {
		return
	}
	winMu.Lock()
	delete(winDirs, id)
	winMu.Unlock()
}
