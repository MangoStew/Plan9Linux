//go:build cgo

// Command p9wm is a window system for plan9port programs (9term, acme,
// sam): CPU rendering on a VT (-b kms), nested in a Wayland desktop
// (-tags nested) or headless. Its policy (menus, keys, placement, layout)
// is Lua: ~/.config/p9wm/init.lua, else the built-in dwl; rio is built in
// too (see -module).
//
// It posts its file tree in the srv directory as "wsys":
//
//	ctl            read: screen rectangle and current window
//	               write: new [-r minx miny maxx maxy] [command]
//	                      mouse x y buttons [mods] | key text | rune 0xF00E [mods]
//	                      press RUNE [mods] | release RUNE
//	                      outputs NAME WxH ... (headless: fake monitors) |
//	                      unfocus | dump file.ppm | redraw | reload | quit
//	event          read: one line per event, from the open on: new N,
//	               close N, focus N, label N text, geom N x0 y0 x1 y1,
//	               hide N, unhide N, output add|change|del NAME WxH x y
//	outputs        one line per monitor: name minx miny maxx maxy, then 1
//	               if the pointer is on it, else 0
//	status         a line the policy keeps for bars (ember: JSON)
//	snarf          the snarf buffer (nested: the desktop's clipboard)
//	win/N/ctl      read: minx miny maxx maxy current|notcurrent visible|hidden
//	               write: move x y | resize minx miny maxx maxy | top |
//	                      bottom | current | hide | unhide | show | delete
//	win/N/label    the window's label
//	win/N/{mouse,cons,text,consctl,kbd,cursor,winname,window,shm,draw}
//	               the window's devices, see files.go
//	screen         the whole screen as a Plan 9 image(6)
//
// Attached with a window's id as the attach name, the tree also has that
// window's own files:
//
//	wctl           as win/N/ctl
//	label          as win/N/label
//	winid          its id
//	mouse, cons, text, consctl, kbd, cursor, winname, window, shm, draw/
//	               as in win/N; a program can run with only these
//
// The attach name "new", or "new -r minx miny maxx maxy" (or with colons
// for the spaces, as p9 mount needs: new:-r:0:0:400:300), makes a window and
// is that window's view; the window goes when the connection (the mount)
// does. So a program, on this machine or another, needs no p9wm to start it.
//
// With -wl, Wayland programs run too: p9wl (p9wl/p9wl.c) is started beside
// p9wm, and each of their windows is a window here like any other. X programs too, through xwayland-satellite
// (xwayland.go).
//
// That is all of the session, for window managers, panels and the like. A
// second tree, "wsyswin", has only what a program needs for its own windows:
// see view.go. Export that one to other machines, not wsys.
//
// With -ns, each window's programs run in their own namespace (p9 rfork)
// with their window's view from wsyswin mounted on /wm; this needs p9d and
// p9mountd. For the full tree there: p9 mount /srv/wsys /wm $winid
//
// Clients reach the draw server with wsysid=NAME/N (plan9port libdraw);
// p9wm sets it for the programs it starts.
package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"plan9linux/proto"
	"plan9linux/srv9p"
	"plan9linux/wm"
)

var (
	drawname = flag.String("name", "p9wm", "devdraw socket name in plan9port's namespace dir")
	term     = flag.String("term", "9term", "command New runs in a window")
	ns       = flag.Bool("ns", false, "run each window's program in its own namespace, the window's files on /wm (no setuid programs there: sudo won't work)")
	wl       = flag.Bool("wl", false, "run Wayland programs too, through p9wl; dwl then uses foot and wmenu-run")
	xwl      = flag.Bool("x", true, "with -wl, X programs too, if "+xsat+" and Xwayland are installed")
	verbose  = flag.Bool("v", false, "log every 9P message")
)

// namespace is plan9port's namespace directory, as its getns finds it.
func namespace() string {
	if d := os.Getenv("NAMESPACE"); d != "" {
		return d
	}
	d := strings.TrimSuffix(os.Getenv("DISPLAY"), ".0")
	return filepath.Join("/tmp", "ns."+os.Getenv("USER")+"."+strings.ReplaceAll(d, "/", "_"))
}

func defaultSrv() string {
	if d := os.Getenv("P9SRV"); d != "" {
		return d
	}
	if d := os.Getenv("XDG_RUNTIME_DIR"); d != "" {
		return filepath.Join(d, "p9", "srv")
	}
	return filepath.Join(os.TempDir(), "p9-"+os.Getenv("USER"), "srv")
}

func main() {
	backend := flag.String("b", defaultBackend(), "backend: kms (own a VT), nested (Wayland window) or headless")
	size := flag.String("size", "1024x768", "screen size (headless; first nested size)")
	out := flag.String("o", "", "headless: write each frame to this PPM file")
	srvDir := flag.String("srv", defaultSrv(), "directory to post wsys in")
	gpu := flag.String("gpu", cmp.Or(os.Getenv("P9WM_GPU"), "auto"), "draw on the GPU: auto (kms only, if it has one), on, off; default: $P9WM_GPU")
	probe := flag.Bool("probe", false, "kms: list the outputs, try the GPU, and exit, showing nothing")
	timeout := flag.Duration("timeout", 0, "quit after this long (a safety net when trying -b kms)")
	init := flag.String("init", "", "policy file instead of ~/.config/p9wm/init.lua (none: no policy)")
	module := flag.String("module", "", "print a built-in policy module (prelude, rio, dwl, ember) and exit")
	flag.Parse()

	if *module != "" {
		src, err := wm.Module(*module)
		if err != nil {
			log.Fatalf("no built-in module %s", *module)
		}
		os.Stdout.Write(src)
		return
	}
	if *init != "" {
		os.Setenv("P9WM_INIT", *init)
	}

	switch *gpu {
	case "auto", "on", "off":
		os.Setenv("P9WM_GPU", *gpu)
	default:
		log.Fatalf("bad -gpu %q: auto, on or off", *gpu)
	}

	if *probe {
		if err := wm.ProbeKMS(); err != nil {
			log.Fatal(err)
		}
		return
	}
	if *backend == "kms" && (os.Getenv("WAYLAND_DISPLAY") != "" || os.Getenv("DISPLAY") != "") && os.Getenv("P9WM_FORCE_KMS") == "" {
		log.Fatal("-b kms is for a text VT; this shell is in a graphical session (set P9WM_FORCE_KMS=1 to try anyway)")
	}
	// plan9port finds the devdraw socket in $NAMESPACE, else
	// /tmp/ns.$USER.$DISPLAY. On a VT there is no DISPLAY: pick a
	// directory, which the programs p9wm starts inherit.
	if os.Getenv("NAMESPACE") == "" && os.Getenv("DISPLAY") == "" {
		ns := filepath.Join(os.TempDir(), "ns."+os.Getenv("USER")+".p9wm")
		if d := os.Getenv("XDG_RUNTIME_DIR"); d != "" {
			ns = filepath.Join(d, "ns")
		}
		if err := os.MkdirAll(ns, 0700); err != nil {
			log.Fatal(err)
		}
		os.Setenv("NAMESPACE", ns)
	}
	if *timeout > 0 {
		time.AfterFunc(*timeout, func() { wm.Request("ctl quit") })
	}

	var w, h int
	if _, err := fmt.Sscanf(*size, "%dx%d", &w, &h); err != nil {
		log.Fatalf("bad -size %q", *size)
	}
	if err := os.MkdirAll(*srvDir, 0700); err != nil {
		log.Fatal(err)
	}

	if *wl {
		os.Setenv("P9WM_WL", "1") // for the policy: wm.wayland
	} else {
		os.Unsetenv("P9WM_WL")
	}

	done := make(chan error, 1)
	go func() { done <- wm.Run(*backend, w, h, *drawname, *out) }()

	if d, err := filepath.Abs(*srvDir); err == nil {
		os.Setenv("P9SRV", d) // rfork binds it on /srv
	}
	if *wl {
		if *xwl {
			go runXwayland()
		} else {
			close(xReady)
		}
		go runWayland(filepath.Join(namespace(), *drawname+".wl"))
	}
	go events()
	go serve(filepath.Join(*srvDir, "wsys"))
	go serveViews(filepath.Join(*srvDir, "wsyswin"))

	term := make(chan os.Signal, 1)
	signal.Notify(term, syscall.SIGTERM)
	go func() {
		<-term
		wm.Request("ctl quit")
	}()

	err := <-done
	killAll()
	stopX()
	if err != nil {
		log.Fatal(err)
	}
}

// ---- programs in windows ----

var (
	procMu sync.Mutex
	procs  = map[int]*exec.Cmd{} // window id -> program started for it
)

func events() {
	for {
		ev, ok := wm.Event()
		if !ok {
			return
		}
		f := strings.Fields(ev)
		if len(f) < 2 {
			continue
		}
		if f[0] == "spawn" { // spawn command: a Wayland program, usually
			cmd := strings.TrimPrefix(ev, "spawn ")
			go func() { // it may wait for p9wl
				if err := spawn(cmd); err != nil {
					log.Printf("%s: %v", cmd, err)
				}
			}()
			continue
		}
		if f[0] == "shown" {
			shmShown(f[1:])
			continue
		}
		if f[0] != "exec" {
			broadcast(ev)
		}
		id, _ := strconv.Atoi(f[1])
		switch f[0] {
		case "exec": // exec N [command]: the policy made a window
			cmd := strings.Join(f[2:], " ")
			if err := start(id, cmd); err != nil {
				log.Printf("window %d: %v", id, err)
				wm.Request(fmt.Sprintf("wctl %d delete", id))
			}
		case "close":
			procMu.Lock()
			c := procs[id]
			delete(procs, id)
			procMu.Unlock()
			if c != nil && c.Process != nil {
				syscall.Kill(-c.Process.Pid, syscall.SIGHUP)
			}
			forget(id)
		}
	}
}

// mountView has a program see its own windows on /wm (view.go), then runs
// it. A failed mount is reported, and the program runs without /wm.
const mountView = `p9 mount /srv/wsyswin /wm "$wmpass"; unset wmpass; exec `

// start runs cmd (a shell command; default: -term) in window id.
func start(id int, cmd string) error {
	if cmd == "" {
		cmd = *term
	}
	c := exec.Command("sh", "-c", "exec "+cmd)
	if *ns {
		c = exec.Command("p9", "rfork", "sh", "-c", mountView+cmd)
	}
	c.Env = append(childEnv(), fmt.Sprintf("wsysid=%s/%d", *drawname, id), fmt.Sprintf("winid=%d", id))
	if *ns {
		c.Env = append(c.Env, "wmpass="+newPass(id))
	}
	if *ns { // SDL programs use /wm if their SDL can (sdl/), whatever the desktop chose
		for _, k := range []string{"SDL_VIDEO_DRIVER", "SDL_VIDEODRIVER"} {
			if v := os.Getenv(k); v != "" && !strings.HasPrefix(v, "plan9") {
				c.Env = append(c.Env, k+"=plan9,"+v)
			}
		}
	}
	c.Stdout, c.Stderr = os.Stderr, os.Stderr
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := c.Start(); err != nil {
		return err
	}
	procMu.Lock()
	procs[id] = c
	procMu.Unlock()
	go func() {
		if err := c.Wait(); err != nil {
			log.Printf("window %d: %s: %v", id, cmd, err)
		}
		programEnded(id)
	}()
	return nil
}

func killAll() {
	procMu.Lock()
	defer procMu.Unlock()
	for _, c := range procs {
		if c.Process != nil {
			syscall.Kill(-c.Process.Pid, syscall.SIGHUP)
		}
	}
}

// ---- the file tree ----

func serve(path string) {
	shared := []srv9p.Node{
		&srv9p.TextFile{Name: "ctl", Perm: 0666, Get: readCtl, Put: writeCtl},
		&srv9p.TextFile{Name: "snarf", Perm: 0666,
			Get: func() (string, error) { return wm.Request("snarf") },
			Put: func(m string) error { _, err := wm.Request("setsnarf " + m); return err }},
		&srv9p.TextFile{Name: "outputs", Perm: 0444,
			Get: func() (string, error) { return wm.Request("outputs") }},
		&srv9p.TextFile{Name: "status", Perm: 0444,
			Get: func() (string, error) { return wm.Request("status") }},
		&srv9p.TextFile{Name: "screen", Perm: 0400,
			Get: func() (string, error) { return readImage(0) }},
		&winsDir{path: srv9p.NewPath()},
		cloneFile(func() (int, error) {
			s, err := wm.Request("new")
			if err != nil {
				return 0, err
			}
			return strconv.Atoi(s)
		}),
		&eventFile{path: srv9p.NewPath()},
	}
	root := srv9p.NewDir("/", 0555, shared...)
	s := &srv9p.Server{Attach: func(_, spec string) (srv9p.Node, error) {
		if spec == "" {
			return root, nil
		}
		// p9mountd takes no spaces in a spec, so colons do as well
		if f := strings.FieldsFunc(spec, func(r rune) bool { return r == ' ' || r == ':' }); len(f) > 0 && f[0] == "new" {
			return newView(f[1:], shared)
		}
		return winView(spec, shared)
	}}
	if *verbose {
		s.Log = log.New(os.Stderr, "p9wm ", log.Lmicroseconds)
	}
	l, err := srv9p.Listen("unix!" + path)
	if err != nil {
		log.Fatal(err)
	}
	os.Chmod(path, 0600)
	log.Printf("posted %s", path)
	log.Fatal(s.Serve(l))
}

func readCtl() (string, error) {
	s, err := wm.Request("info")
	if err != nil {
		return "", err
	}
	return s + "\n", nil
}

func writeCtl(msg string) error {
	msg = strings.TrimRight(msg, "\n")
	if msg == "new" || strings.HasPrefix(msg, "new ") {
		return newWindow(strings.TrimSpace(strings.TrimPrefix(msg, "new")))
	}
	if strings.HasPrefix(msg, "key ") || strings.HasPrefix(msg, "do ") {
		_, err := wm.Request("ctl " + msg) // keep the text as is
		return err
	}
	_, err := wm.Request("ctl " + msg)
	return err
}

// newWindow: [-r minx miny maxx maxy] [command]
func newWindow(args string) error {
	req := "new"
	if rest, ok := strings.CutPrefix(args, "-r "); ok {
		f := strings.Fields(rest)
		if len(f) < 4 {
			return fmt.Errorf("usage: new [-r minx miny maxx maxy] [command]")
		}
		req = "new " + strings.Join(f[:4], " ")
		args = strings.Join(f[4:], " ")
	}
	s, err := wm.Request(req)
	if err != nil {
		return err
	}
	id, _ := strconv.Atoi(s)
	if err := start(id, args); err != nil {
		wm.Request(fmt.Sprintf("wctl %d delete", id))
		return err
	}
	return nil
}

// winsDir is /win: one directory per window, listed live from the core.
type winsDir struct{ path uint64 }

var (
	winMu   sync.Mutex
	winDirs = map[int]*srv9p.StaticDir{}

	winViews = map[int]*srv9p.StaticDir{} // roots for window attaches
)

func (d *winsDir) Stat() (proto.Dir, error) {
	return proto.Dir{Qid: proto.Qid{Type: proto.QTDIR, Path: d.path}, Mode: proto.DMDIR | 0555,
		Name: "win", Uid: srv9p.Owner, Gid: srv9p.Owner, Muid: srv9p.Owner}, nil
}

func (d *winsDir) Walk(name string) (srv9p.Node, error) {
	id, err := windowID(name)
	if err != nil {
		return nil, err
	}
	return winDir(id), nil
}

// windowID parses the id of a window that exists.
func windowID(name string) (int, error) {
	id, err := strconv.Atoi(name)
	if err != nil || strconv.Itoa(id) != name {
		return 0, srv9p.ErrNotFound
	}
	ids, err := windowIDs()
	if err != nil {
		return 0, err
	}
	for _, i := range ids {
		if i == id {
			return id, nil
		}
	}
	return 0, srv9p.ErrNotFound
}

func (d *winsDir) List() ([]srv9p.Node, error) {
	ids, err := windowIDs()
	if err != nil {
		return nil, err
	}
	var n []srv9p.Node
	for _, id := range ids {
		n = append(n, winDir(id))
	}
	return n, nil
}

func windowIDs() ([]int, error) {
	s, err := wm.Request("list")
	if err != nil {
		return nil, err
	}
	var ids []int
	for _, f := range strings.Fields(s) {
		if id, err := strconv.Atoi(f); err == nil {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// winDir returns window id's directory, made once so its qids stay put.
func winDir(id int) *srv9p.StaticDir {
	winMu.Lock()
	defer winMu.Unlock()
	if d := winDirs[id]; d != nil {
		return d
	}
	d := srv9p.NewDir(strconv.Itoa(id), 0555, winFiles(id, "ctl", wctl(id))...)
	winDirs[id] = d
	return d
}

func wctl(id int) func(string) error {
	return func(m string) error {
		_, err := wm.Request(fmt.Sprintf("wctl %d %s", id, strings.TrimRight(m, "\n")))
		return err
	}
}

func winidFile(id int) srv9p.Node {
	return &srv9p.TextFile{Name: "winid", Perm: 0444,
		Get: func() (string, error) { return fmt.Sprintf("%11d ", id), nil }}
}

// winFiles are window id's own files; ctl names the control file, whose
// messages go to put.
func winFiles(id int, ctl string, put func(string) error) []srv9p.Node {
	return append([]srv9p.Node{
		&srv9p.TextFile{Name: ctl, Perm: 0666,
			Get: func() (string, error) { return wm.Request(fmt.Sprintf("wread %d", id)) },
			Put: put},
		&srv9p.TextFile{Name: "label", Perm: 0666,
			Get: func() (string, error) { return wm.Request(fmt.Sprintf("label %d", id)) },
			Put: func(m string) error {
				_, err := wm.Request(fmt.Sprintf("setlabel %d %s", id, strings.TrimRight(m, "\n")))
				return err
			}},
	}, deviceFiles(id)...)
}

// winView is the root a program in window spec attaches to: the shared
// tree and the window's own files.
func winView(spec string, shared []srv9p.Node) (srv9p.Node, error) {
	id, err := windowID(spec)
	if err != nil {
		return nil, fmt.Errorf("no window %q", spec)
	}
	winMu.Lock()
	defer winMu.Unlock()
	if d := winViews[id]; d != nil {
		return d, nil
	}
	kids := append(append([]srv9p.Node(nil), shared...), winFiles(id, "wctl", wctl(id))...)
	kids = append(kids, winidFile(id))
	d := srv9p.NewDir("/", 0555, kids...)
	winViews[id] = d
	return d, nil
}

// ownWindow is the view of a window made by its attach.
type ownWindow struct {
	*srv9p.StaticDir
	id int
}

func (w *ownWindow) Detach() {
	wm.Request(fmt.Sprintf("wctl %d delete", w.id))
	programEnded(w.id)
}

// newRequest is the core's request for: [-r minx miny maxx maxy]
func newRequest(args []string) (string, error) {
	if len(args) == 5 && args[0] == "-r" {
		return "new " + strings.Join(args[1:], " "), nil
	} else if len(args) != 0 {
		return "", errors.New("usage: new [-r minx miny maxx maxy]")
	}
	return "new", nil
}

func newView(args []string, shared []srv9p.Node) (srv9p.Node, error) {
	req, err := newRequest(args)
	if err != nil {
		return nil, err
	}
	s, err := wm.Request(req)
	if err != nil {
		return nil, err
	}
	id, _ := strconv.Atoi(s)
	v, err := winView(s, shared)
	if err != nil {
		return nil, err
	}
	return &ownWindow{v.(*srv9p.StaticDir), id}, nil
}

func forget(id int) {
	winMu.Lock()
	delete(winDirs, id)
	delete(winViews, id)
	winMu.Unlock()
}

// ---- /event ----

// Each open of event gets the lines from then on. A reader that falls
// more than maxQueue lines behind loses the oldest.
const maxQueue = 4096

type eventFile struct {
	path   uint64
	filter func(string) string // what the reader is told of a line; nil: it
}

type eventHandle struct {
	filter func(string) string

	mu    sync.Mutex
	lines []string
	wake  chan struct{}
}

var (
	subMu sync.Mutex
	subs  = map[*eventHandle]bool{}
)

func broadcast(line string) {
	subMu.Lock()
	defer subMu.Unlock()
	for h := range subs {
		line := line
		if h.filter != nil {
			if line = h.filter(line); line == "" {
				continue
			}
		}
		h.mu.Lock()
		if len(h.lines) == maxQueue {
			h.lines = h.lines[1:]
		}
		h.lines = append(h.lines, line+"\n")
		h.mu.Unlock()
		select {
		case h.wake <- struct{}{}:
		default:
		}
	}
}

func (e *eventFile) Stat() (proto.Dir, error) {
	return proto.Dir{Qid: proto.Qid{Path: e.path}, Mode: 0444, Name: "event",
		Uid: srv9p.Owner, Gid: srv9p.Owner, Muid: srv9p.Owner}, nil
}

func (e *eventFile) Open(_ context.Context, mode uint8) (srv9p.Handle, error) {
	if mode&3 != proto.OREAD {
		return nil, srv9p.ErrPerm
	}
	h := &eventHandle{filter: e.filter, wake: make(chan struct{}, 1)}
	subMu.Lock()
	subs[h] = true
	subMu.Unlock()
	return h, nil
}

func (h *eventHandle) IsStream() {}

// Read blocks for at least one line and returns the whole lines that fit.
func (h *eventHandle) Read(ctx context.Context, p []byte, _ int64) (int, error) {
	for {
		h.mu.Lock()
		n := 0
		for len(h.lines) > 0 && n+len(h.lines[0]) <= len(p) {
			n += copy(p[n:], h.lines[0])
			h.lines = h.lines[1:]
		}
		if n == 0 && len(h.lines) > 0 { // a line longer than the read: cut it
			n = copy(p, h.lines[0])
			h.lines[0] = h.lines[0][n:]
		}
		h.mu.Unlock()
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

func (h *eventHandle) Write(context.Context, []byte, int64) (int, error) {
	return 0, srv9p.ErrPerm
}

func (h *eventHandle) Close() error {
	subMu.Lock()
	delete(subs, h)
	subMu.Unlock()
	return nil
}
