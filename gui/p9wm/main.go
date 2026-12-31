//go:build cgo

// Command p9wm is a window system for plan9port programs (9term, acme,
// sam): on a VT (-b kms), in a window of another p9wm by its files on /wm
// (-b win; that p9wm may be another machine's: p9desk) or headless. Its policy
// (menus, keys, placement, layout) is Lua: ~/.config/p9wm/init.lua, else the
// built-in warren (see -module).
//
// It posts its file tree in the srv directory as "wsys":
//
//	ctl            read: screen rectangle and current window
//	               write: new [-r minx miny maxx maxy] [-dx n] ... [command]
//	                      mouse x y buttons [mods] | key text | rune 0xF00E [mods]
//	                      press RUNE [mods] | release RUNE
//	                      outputs NAME WxH ... (headless: fake monitors) |
//	                      unfocus | dump file.ppm | redraw | reload | quit |
//	                      screen off | screen on (the monitors; any input
//	                      turns them on, and is for no program) |
//	                      touch (the event touched follows, once, at the next
//	                      input) | image FILE (a png, for Wayland programs to paste) | token T (a Wayland program with this activation token
//	                      may bring its window to the front) |
//	                      lock (then only the user's password unlocks: lock.go)
//	event          read: one line per event, from the open on: new N,
//	               close N, focus N, label N text, geom N x0 y0 x1 y1 (in a
//	               drag at most ten times a second, and at its end), dragend N
//	               move|size x y (the pointer), enter N (it went into that
//	               window; 0: none),
//	               panel new N, panel close N, hide N, unhide N, locked 0|1, nolock WHY, snarf (the buffer is new) or snarf secret,
//	               screen on|off, touched, released (a modifier, after a
//	               key that was bound with it), lid 1|0 (closed, open), output add|change|del NAME WxH x y
//	outputs        one line per monitor: name minx miny maxx maxy, then 1
//	               if the pointer is on it, else 0
//	scale          one line per monitor: name and how large things are to be,
//	               1 for normal; write the same to change it. All else
//	               here stays in pixels
//	idle           milliseconds since the last input; then the window whose
//	               program is watched (a film: that counts as input), or 0
//	backend        kms (it has the display), win or headless
//	pointer        what is under it: the id of a window or panel, or 0, and
//	               where in that it is; then where on the screen
//	locked         1 if the screen is, else 0
//	lockstate      for a lock screen's program, a line each time it changes:
//	               open, typing N (characters so far), checking, wrong, broken
//	status         a line the policy keeps for bars (warren: JSON)
//	snarf          the snarf buffer
//	win/N/ctl      read: minx miny maxx maxy current|notcurrent visible|hidden
//	               write: move x y | resize minx miny maxx maxy | top |
//	                      bottom | current | focus (current, but not on top) |
//	                      hide | unhide | show | delete | drag move | drag size
//	                      (while a button is pressed in it: it goes along) |
//	                      keys 1 (the window gets what is bound here too, until
//	                      super-escape; again: once more) | keys 0
//	               or rio(4)'s: resize -dx 300, top -id 3, new -cd /tmp cmd, ...
//	win/N/label    the window's label
//	win/N/wdir     its directory: as written, else its first program's
//	wsys/N/        rio's name for that: the files as window N's program has them
//	panel/         bars, wallpapers, launchers: what isn't a window: panel.go
//	kbdin          write: type into the current window
//	win/N/{mouse,cons,text,consctl,kbd,cursor,winname,window,shm,draw}
//	               the window's devices, see files.go
//	screen         the whole screen as a Plan 9 image(6)
//	screen.qoi     the same, compressed: a file of qoiformat.org, for a network
//	NAME/          the tree of another program, that serves it on the
//	               socket wm/NAME in the srv directory: services.go;
//	               settings/, notify/ and session/ are p9session
//
// Attached with a window's id as the attach name, the tree also has that
// window's own files:
//
//	wctl           rio(4)'s: as win/N/ctl, but a second read waits for a
//	               change; one reader at a time
//	label, wdir    as in win/N
//	winid          its id
//	mouse, cons, text, consctl, kbd, cursor, winname, window, shm, draw/
//	               as in win/N; a program can run with only these
//
// The attach name "new", or "new -r minx miny maxx maxy" (or with colons
// for the spaces, as p9 mount needs: new:-r:0:0:400:300), makes a window and
// is that window's view; the window goes when the connection (the mount)
// does. So a program, on this machine or another, needs no p9wm to start it.
//
// With -wl, Wayland programs run too: p9wl (gui/p9wl/p9wl.c) is started beside
// p9wm, and each of their windows is a window here like any other. X programs
// too, through xwayland-satellite (xwayland.go).
//
// That is all of the session, for window managers, panels and the like. A
// second tree, "wsyswin", has only what a program needs for its own windows:
// see view.go. Export that one to other machines, not wsys.
//
// With -ns, each window's programs run in their own namespace (p9 view)
// with their window's view from wsyswin mounted on /wm; this needs p9d and
// p9mountd. For the full tree there: p9 mount /srv/wsys /wm $winid
//
// Clients reach the draw server with wsysid=NAME/N (plan9port libdraw);
// p9wm sets it for the programs it starts.
package main

import (
	"cmp"
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"plan9linux/9p/proto"
	"plan9linux/9p/srv9p"
	"plan9linux/9p/usage"
	"plan9linux/gui/p9wm/wm"
	"plan9linux/gui/wmsrv"
)

var (
	drawname = flag.String("name", "p9wm", "devdraw socket name in plan9port's namespace dir")
	term     = flag.String("term", "9term", "command New runs in a window")
	ns       = flag.Bool("ns", false, "run each window's program in its own namespace, the window's files on /wm (sudo works there only if p9view is installed, setuid root)")
	wl       = flag.Bool("wl", false, "run Wayland programs too, through p9wl; warren's terminal is then kitty")
	xwl      = flag.Bool("x", true, "with -wl, X programs too, if "+xsat+" and Xwayland are installed")
	auth     = flag.String("auth", "", "program that checks the password to unlock (default: p9auth)")
	lockFile = flag.String("lockfile", "", "file that exists while the screen is locked; with it there, start locked")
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

const help = `usage: p9wm [flags]

A window system whose interface is files. On a text VT start it with p9run,
which starts p9d too. Its keys, menus and layouts are Lua:
~/.config/p9wm/init.lua, else the built-in warren.
`

var backendName string

func main() {
	backend := flag.String("b", "headless", "backend: kms (own a VT), win (the p9wm window on /wm; implies -ns) or headless")
	size := flag.String("size", "1024x768", "screen size (headless)")
	out := flag.String("o", "", "headless: write each frame to this PPM file")
	srvDir := flag.String("srv", wmsrv.SrvDir(), "directory to post wsys in")
	gpu := flag.String("gpu", cmp.Or(os.Getenv("P9WM_GPU"), "auto"), "draw on the GPU: auto (kms only, if it has one), on, off; default: $P9WM_GPU")
	probe := flag.Bool("probe", false, "kms: list the outputs, try the GPU, and exit, showing nothing")
	timeout := flag.Duration("timeout", 0, "quit after this long (a safety net when trying -b kms)")
	init := flag.String("init", "", "policy file instead of ~/.config/p9wm/init.lua (none: no policy)")
	module := flag.String("module", "", "print a built-in policy module (prelude, warren), or init: the init.lua made for who has none; and exit")
	usage.Parse(help)

	if *module != "" {
		src, err := wm.Module(*module)
		if err != nil {
			log.Fatalf("no built-in module %s", *module)
		}
		os.Stdout.WriteString(src)
		return
	}
	if *init != "" {
		os.Setenv("P9WM_INIT", *init)
	}
	// p9run's own p9wm, not one for a test or inside it
	if srv := os.Getenv("P9SRV"); os.Getenv("P9WM_INIT") == "" && srv != "" && os.Getenv("P9WM_SESSION") == srv {
		if name, err := wm.WriteInit(); err != nil {
			log.Printf("no init.lua made: %v", err)
		} else if name != "" {
			log.Printf("made %s", name)
		}
	}
	if *backend == "win" {
		*ns = true // else programs here find the other p9wm's window on /wm, and take it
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

	if *lockFile != "" {
		if _, err := os.Stat(*lockFile); !os.IsNotExist(err) {
			log.Printf("starting locked: %s", *lockFile)
			wm.StartLocked()
			setLockState("typing 0")
		}
	}
	done := make(chan error, 1)
	backendName = *backend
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
	initServices(filepath.Join(*srvDir, "wm"))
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
			switch ev {
			case "status ", // the policy cleared it
				"touched", "released", "snarf":
				broadcast(ev)
			}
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
		if f[0] == "auth" { // a password was typed: not for the log, nor /event
			go unlock(f[1])
			continue
		}
		if f[0] == "lock" { // the policy's
			go func() {
				if err := lock(); err != nil {
					log.Print(err)
					broadcast("nolock " + err.Error())
				}
			}()
			continue
		}
		if f[0] == "lockstate" { // for /wm/lockstate only
			setLockState(strings.TrimPrefix(ev, "lockstate "))
			continue
		}
		if f[0] == "tap" { // what is typed: for kbdtap's reader only
			tapEvent(f[1:])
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
			if err := start(id, cmd, ""); err != nil {
				log.Printf("window %d: %v", id, err)
				wm.Request(fmt.Sprintf("wctl %d delete", id))
			}
		case "close":
			closed(id)
		case "panel": // panel new|close N
			if f[1] == "close" && len(f) == 3 {
				id, _ = strconv.Atoi(f[2])
				closed(id)
			}
		}
	}
}

// closed: window or panel id is gone, and its program is to go.
func closed(id int) {
	procMu.Lock()
	c := procs[id]
	delete(procs, id)
	procMu.Unlock()
	if c != nil && c.Process != nil {
		syscall.Kill(-c.Process.Pid, syscall.SIGHUP)
	}
	forget(id)
}

// command is cmd, by a shell. With -ns it sees its own windows on /wm
// (view.go), through p9 view (9p/p9/view.go).
func command(cmd string) *exec.Cmd {
	if *ns {
		return exec.Command("p9", "view", "sh", "-c", "exec "+cmd)
	}
	return exec.Command("sh", "-c", "exec "+cmd)
}

// start runs cmd (a shell command; default: -term) in window id, in dir.
func start(id int, cmd, dir string) error {
	if cmd == "" {
		cmd = *term
	}
	c := command(cmd)
	c.Env = append(childEnv(), fmt.Sprintf("wsysid=%s/%d", *drawname, id), fmt.Sprintf("winid=%d", id))
	if *ns {
		c.Env = append(c.Env, "wmpass="+newPass(id))
	}
	if *ns { // SDL programs use /wm if their SDL can (gui/ports/sdl/), whatever the desktop chose
		for _, k := range []string{"SDL_VIDEO_DRIVER", "SDL_VIDEODRIVER"} {
			if v := os.Getenv(k); v != "" && !strings.HasPrefix(v, "plan9") {
				c.Env = append(c.Env, k+"=plan9,"+v)
			}
		}
	}
	c.Dir = dir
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
		&srv9p.TextFile{Name: "scale", Perm: 0644, // a line a monitor: name, and how large things are; write the same
			Get: func() (string, error) { return wm.Request("scale") },
			Put: func(m string) error { _, err := wm.Request("scale " + strings.ReplaceAll(m, "\n", " ")); return err }},
		&srv9p.TextFile{Name: "input", Perm: 0644, // mice and touchpads: "touchpad natural 1", a line each; write the same
			Get: func() (string, error) { return wm.Request("input") },
			Put: func(m string) error { _, err := wm.Request("input " + strings.ReplaceAll(m, "\n", " ")); return err }},
		&srv9p.TextFile{Name: "locked", Perm: 0444,
			Get: func() (string, error) { return wm.Request("lock") }},
		&srv9p.OpenFile{Name: "lockstate", Perm: 0400, // lock.go
			New: func(context.Context, uint8) (srv9p.Handle, error) { return &lockReader{}, nil }},
		&srv9p.TextFile{Name: "backend", Perm: 0444, // kms, win or headless
			Get: func() (string, error) { return backendName + "\n", nil }},
		&srv9p.TextFile{Name: "idle", Perm: 0444, // milliseconds since the last input; the window that is watched
			Get: func() (string, error) { return wm.Request("idle") }},
		&srv9p.TextFile{Name: "pointer", Perm: 0444, // what is under it: a window's or a panel's id (0: neither), where in that, where on the screen
			Get: func() (string, error) { return wm.Request("pointer") }},
		&srv9p.TextFile{Name: "status", Perm: 0444,
			Get: func() (string, error) { return wm.Request("status") }},
		&srv9p.TextFile{Name: "screen", Perm: 0400,
			Get: func() (string, error) { return readImage(0) }},
		&srv9p.TextFile{Name: "screen.qoi", Perm: 0400, Get: screenQOI},
		&winsDir{path: srv9p.NewPath()},
		&wsysDir{winsDir{path: srv9p.NewPath()}},
		newPanelsDir(),
		kbdinFile(),
		kbdtapFile(),
		cloneFile(true, func() (int, error) {
			s, err := wm.Request("new")
			if err != nil {
				return 0, err
			}
			return strconv.Atoi(s)
		}),
		&eventFile{path: srv9p.NewPath()},
	}
	root := newRoot(allServices, shared...)
	none := newRoot(allServices, append(shared[:len(shared):len(shared)], noWindowWctl())...)
	s := &srv9p.Server{Attach: func(_, spec string) (srv9p.Node, error) {
		if spec == "" {
			return root, nil
		}
		if spec == "none" { // rio's for no window: wctl makes them
			return none, nil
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
		return newWindow(msg)
	}
	if msg == "lock" {
		return lock()
	}
	_, err := wm.Request("ctl " + msg)
	return err
}

// newWindow does rio's wctl message new: a window, and its program unless
// it has one already (-pid).
func newWindow(msg string) error {
	req, m, err := newArgs(msg)
	if err != nil {
		return err
	}
	s, err := wm.Request(req)
	if err != nil {
		return err
	}
	id, _ := strconv.Atoi(s)
	if m.pid == 0 {
		if err := start(id, m.rest, m.cd); err != nil {
			wm.Request(fmt.Sprintf("wctl %d delete", id))
			return err
		}
	}
	if m.hide {
		_, err = wm.Request(fmt.Sprintf("wctl %d hide", id))
	}
	return err
}

// winsDir is /win: one directory per window, listed live from the core.
type winsDir struct{ path uint64 }

var (
	winMu    sync.Mutex
	winDirs  = map[int]*srv9p.StaticDir{}
	wsysDirs = map[int]*srv9p.StaticDir{}

	winViews = map[int]*rootDir{} // roots for window attaches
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
	if !slices.Contains(ids, id) {
		return 0, srv9p.ErrNotFound
	}
	return id, nil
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

func windowIDs() ([]int, error) { return listIDs("list") }

// listIDs is the numbers in the core's answer to req.
func listIDs(req string) ([]int, error) {
	s, err := wm.Request(req)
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
		return windowCtl(id, m, func(id int, m string) error {
			_, err := wm.Request(fmt.Sprintf("wctl %d %s", id, m))
			return err
		}, func(int) bool { return true }, newWindow)
	}
}

// wsysDir is rio's name for win: the same windows, each with the files its
// own program has.
type wsysDir struct{ winsDir }

func (d *wsysDir) Stat() (proto.Dir, error) {
	s, err := d.winsDir.Stat()
	s.Name = "wsys"
	return s, err
}

func (d *wsysDir) Walk(name string) (srv9p.Node, error) {
	id, err := windowID(name)
	if err != nil {
		return nil, err
	}
	return wsysWin(id), nil
}

func (d *wsysDir) List() ([]srv9p.Node, error) {
	ids, err := windowIDs()
	var n []srv9p.Node
	for _, id := range ids {
		n = append(n, wsysWin(id))
	}
	return n, err
}

func wsysWin(id int) *srv9p.StaticDir {
	winMu.Lock()
	defer winMu.Unlock()
	d := wsysDirs[id]
	if d == nil {
		d = srv9p.NewDir(strconv.Itoa(id), 0500, append(winFiles(id, "wctl", wctl(id)), winidFile(id))...)
		wsysDirs[id] = d
	}
	return d
}

func winidFile(id int) srv9p.Node {
	return &srv9p.TextFile{Name: "winid", Perm: 0444,
		Get: func() (string, error) { return fmt.Sprintf("%11d ", id), nil }}
}

// winFiles are window id's own files; ctl names the control file, whose
// messages go to put.
func winFiles(id int, ctl string, put func(string) error) []srv9p.Node {
	var control srv9p.Node = &srv9p.TextFile{Name: ctl, Perm: 0666,
		Get: func() (string, error) { return wm.Request(fmt.Sprintf("wread %d", id)) },
		Put: put}
	if ctl == "wctl" {
		control = wctlFile(id, put)
	}
	return append([]srv9p.Node{
		control,
		&srv9p.TextFile{Name: "wdir", Perm: 0600,
			Get: func() (string, error) { return windowDir(id) },
			Put: func(m string) error { return setWindowDir(id, m) }},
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
	d := newRoot(allServices, kids...)
	winViews[id] = d
	return d, nil
}

// ownWindow is the view of a window made by its attach.
type ownWindow struct {
	*rootDir
	id int
}

func (w *ownWindow) Detach() { deleteOwn(w.id) }

// deleteOwn deletes a window whose program is whoever made it by its files.
func deleteOwn(id int) {
	wm.Request(fmt.Sprintf("wctl %d delete", id))
	programEnded(id)
}

// newRequest is the core's request for an attach as new, whose parameters
// are wctl's. There is no command: the program is the one that attaches.
func newRequest(args []string) (string, wctlMsg, error) {
	req, m, err := newArgs("new " + strings.Join(args, " "))
	if err == nil && m.rest != "" {
		err = errWctlExtra
	}
	return req, m, err
}

// settle does the rest of the attach's parameters to its window.
func settle(id int, m wctlMsg) error {
	if m.cd != "" {
		if err := setWindowDir(id, m.cd); err != nil {
			return err
		}
	}
	if !m.hide {
		return nil
	}
	_, err := wm.Request(fmt.Sprintf("wctl %d hide", id))
	return err
}

func newView(args []string, shared []srv9p.Node) (srv9p.Node, error) {
	req, m, err := newRequest(args)
	if err != nil {
		return nil, err
	}
	s, err := wm.Request(req)
	if err != nil {
		return nil, err
	}
	id, _ := strconv.Atoi(s)
	if err := settle(id, m); err != nil {
		deleteOwn(id)
		return nil, err
	}
	v, err := winView(s, shared)
	if err != nil {
		deleteOwn(id)
		return nil, err
	}
	return &ownWindow{v.(*rootDir), id}, nil
}

func forget(id int) {
	winMu.Lock()
	delete(winDirs, id)
	delete(wsysDirs, id)
	delete(winViews, id)
	winMu.Unlock()
	wdirMu.Lock()
	delete(wdirs, id)
	wdirMu.Unlock()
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
	return subscribe(e.filter), nil
}

func subscribe(filter func(string) string) *eventHandle {
	h := &eventHandle{filter: filter, wake: make(chan struct{}, 1)}
	subMu.Lock()
	subs[h] = true
	subMu.Unlock()
	return h
}

// drain forgets the lines so far; wait waits for one. For those who only
// need to know that something happened.
func (h *eventHandle) drain() {
	select {
	case <-h.wake:
	default:
	}
	h.mu.Lock()
	h.lines = nil
	h.mu.Unlock()
}

func (h *eventHandle) wait(ctx context.Context) error {
	select {
	case <-h.wake:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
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
