//go:build cgo

package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"plan9linux/9p/proto"
	"plan9linux/9p/srv9p"
	"plan9linux/gui/p9wm/wm"
)

// The window view, posted as "wsyswin": what a program needs for its own
// windows and nothing of the others'. (The full tree, "wsys", is the whole
// session: the screen, everybody's keys, commands to run.) It has the
// window's files, and
//
//	win/      the program's windows only: its own and those from clone
//	wsys/     rio's name for that
//	clone     as in the full tree
//	event     those windows' events, and the outputs'; focus 0 is any other's
//	snarf     only while one of those windows has the focus
//	outputs
//	NAME/     what a service gives any program (services.go)
//
// A window's number is no secret, so it doesn't open the window: the attach
// name is "new", as in the full tree, or a pass, which p9wm makes for a
// program it starts. The first connection to show a pass has it; nobody
// else can use it after that.
//
// This limits what can be had here. A program that can also open wsys, or
// devdraw's socket, or our memory, isn't limited: hiding those is a
// sandbox's work.

const passTime = 30 * time.Second // for the program's mount to come

var (
	passMu sync.Mutex
	passes = map[string]int{} // pass -> window; 0: none yet, it will use clone
)

func newPass(id int) string {
	b := make([]byte, 16)
	rand.Read(b)
	s := "pass-" + hex.EncodeToString(b)
	passMu.Lock()
	passes[s] = id
	passMu.Unlock()
	time.AfterFunc(passTime, func() { takePass(s) })
	return s
}

func takePass(s string) (int, bool) {
	passMu.Lock()
	defer passMu.Unlock()
	id, ok := passes[s]
	delete(passes, s)
	return id, ok
}

// viewConn is one connection to wsyswin.
type viewConn struct {
	// mu is held while a window is made, so that nobody asks whose it is
	// before we know.
	mu   sync.Mutex
	own  map[int]bool
	hid  map[int]bool       // those that their program hid
	dirs map[int]srv9p.Node // win/N; wsys/N under -N
	// The kernel attaches again for each user of a mount: same pass, same root.
	pass string
	root srv9p.Node
}

func serveViews(path string) {
	l, err := srv9p.Listen("unix!" + path)
	if err != nil {
		log.Fatal(err)
	}
	os.Chmod(path, 0600)
	log.Printf("posted %s", path)
	for {
		c, err := l.Accept()
		if err != nil {
			if !srv9p.AcceptAgain(err) {
				log.Fatal(err)
			}
			continue
		}
		v := &viewConn{own: map[int]bool{}, hid: map[int]bool{}, dirs: map[int]srv9p.Node{}}
		s := &srv9p.Server{Attach: v.attach}
		if *verbose {
			s.Log = log.New(os.Stderr, "p9wm view ", log.Lmicroseconds)
		}
		go s.ServeConn(c)
	}
}

func (v *viewConn) attach(_, spec string) (srv9p.Node, error) {
	f := strings.FieldsFunc(spec, func(r rune) bool { return r == ' ' || r == ':' })
	if len(f) > 0 && f[0] == "new" {
		req, m, err := newRequest(f[1:])
		if err != nil {
			return nil, err
		}
		id, err := v.newWindow(req)
		if err != nil {
			return nil, err
		}
		if err := settle(id, m); err != nil {
			deleteOwn(id)
			return nil, err
		}
		if m.hide { // so it may show it
			v.mu.Lock()
			v.hid[id] = true
			v.mu.Unlock()
		}
		return &ownWindow{v.tree(id, false), id}, nil
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.pass != "" && spec == v.pass {
		return v.root, nil
	}
	if v.pass != "" { // before takePass: this mustn't use the other one up
		return nil, srv9p.ErrPerm
	}
	id, ok := takePass(spec)
	if !ok {
		return nil, srv9p.ErrPerm
	}
	if id != 0 {
		v.own[id] = true
	}
	v.pass, v.root = spec, v.tree(id, true)
	return v.root, nil
}

func (v *viewConn) newWindow(req string) (int, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	s, err := wm.Request(req)
	if err != nil {
		return 0, err
	}
	id, err := strconv.Atoi(s)
	if err != nil {
		return 0, err
	}
	v.own[id] = true
	// what a program that makes many windows leaves behind; own stays, for the
	// close events still to come
	if ids, err := windowIDs(); err == nil {
		for k := range v.dirs {
			if !slices.Contains(ids, max(k, -k)) {
				delete(v.dirs, k)
				delete(v.hid, max(k, -k))
			}
		}
	}
	return id, nil
}

func (v *viewConn) owns(id int) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.own[id]
}

var errNotCurrent = errors.New("window not current")

// current is the window with the focus, 0 for none.
func current() (int, error) {
	s, err := wm.Request("info")
	if err != nil {
		return 0, err
	}
	f := strings.Fields(s)
	if len(f) != 5 {
		return 0, errNotCurrent
	}
	return strconv.Atoi(f[4])
}

// focused: one of ours has the focus.
func (v *viewConn) focused() error {
	id, err := current()
	if err == nil && (id == 0 || !v.owns(id)) {
		err = errNotCurrent
	}
	return err
}

// tree is the root for window id (0: none). shm takes memory of any process
// of ours by its number, so only a program that p9wm started has it.
func (v *viewConn) tree(id int, shm bool) *rootDir {
	kids := []srv9p.Node{
		&srv9p.TextFile{Name: "outputs", Perm: 0444,
			Get: func() (string, error) { return wm.Request("outputs") }},
		&srv9p.TextFile{Name: "scale", Perm: 0444,
			Get: func() (string, error) { return wm.Request("scale") }},
		&srv9p.TextFile{Name: "snarf", Perm: 0666,
			Get: func() (string, error) {
				if err := v.focused(); err != nil {
					return "", err
				}
				return wm.Request("snarf")
			},
			Put: func(m string) error {
				if err := v.focused(); err != nil {
					return err
				}
				_, err := wm.Request("setsnarf " + m)
				return err
			}},
		&eventFile{path: srv9p.NewPath(), filter: v.event},
		cloneFile(shm, func() (int, error) { return v.newWindow("new") }),
		&viewWins{winsDir{path: srv9p.NewPath()}, v, shm, false},
		&viewWins{winsDir{path: srv9p.NewPath()}, v, shm, true},
	}
	if id != 0 {
		kids = append(kids, v.files(id, "wctl", shm)...)
		kids = append(kids, winidFile(id))
	}
	return newRoot(viewServices, kids...)
}

func (v *viewConn) files(id int, ctl string, shm bool) []srv9p.Node {
	return slices.DeleteFunc(winFiles(id, ctl, func(m string) error {
		return windowCtl(id, m, v.wctl, v.owns, func(string) error {
			return errors.New("no new windows with a command here: use clone, or mount /srv/wsys")
		})
	}),
		func(n srv9p.Node) bool {
			d, err := n.Stat()
			return err != nil || d.Name == "shm" && !shm
		})
}

// wctl is what a program may do to its window. Taking the focus from
// another program isn't: with it come the snarf buffer and the keys. One
// that hid its window (SDL does, to make it anew) can show it again without.
func (v *viewConn) wctl(id int, m string) error {
	f := strings.Fields(m)
	if len(f) == 0 {
		return errors.New("empty wctl message")
	}
	switch f[0] {
	case "move", "resize", "top", "bottom", "full", "delete", "keys":
	case "hide", "show":
		v.mu.Lock()
		hid := v.hid[id]
		v.hid[id] = f[0] == "hide"
		v.mu.Unlock()
		if f[0] == "show" && !hid {
			return errors.New("not hidden by its program")
		}
	case "current", "unhide":
		if id, err := current(); err != nil {
			return err
		} else if id != 0 && !v.owns(id) {
			return errNotCurrent
		}
	default:
		return errors.New("bad wctl message")
	}
	_, err := wm.Request(fmt.Sprintf("wctl %d %s", id, strings.Join(f, " ")))
	return err
}

// event is what v is told of an event line: "" for nothing.
func (v *viewConn) event(line string) string {
	f := strings.Fields(line)
	if len(f) < 2 {
		return ""
	}
	switch f[0] {
	case "output":
		return line
	case "new", "close", "focus", "label", "geom", "hide", "unhide", "full":
		if id, err := strconv.Atoi(f[1]); err == nil && v.owns(id) {
			return line
		}
		if f[0] == "focus" {
			return "focus 0"
		}
	}
	return ""
}

// viewWins is win/ with v's windows only.
type viewWins struct {
	winsDir
	v   *viewConn
	shm bool
	rio bool // as wsys/
}

func (d *viewWins) Stat() (proto.Dir, error) {
	s, err := d.winsDir.Stat()
	if d.rio {
		s.Name = "wsys"
	}
	return s, err
}

func (d *viewWins) dir(id int) srv9p.Node {
	d.v.mu.Lock()
	defer d.v.mu.Unlock()
	k := id
	if d.rio {
		k = -id
	}
	n := d.v.dirs[k]
	if n == nil && d.rio {
		n = srv9p.NewDir(strconv.Itoa(id), 0500, append(d.v.files(id, "wctl", d.shm), winidFile(id))...)
	} else if n == nil {
		n = srv9p.NewDir(strconv.Itoa(id), 0555, d.v.files(id, "ctl", d.shm)...)
	}
	d.v.dirs[k] = n
	return n
}

func (d *viewWins) Walk(name string) (srv9p.Node, error) {
	id, err := windowID(name)
	if err != nil {
		return nil, err
	}
	if !d.v.owns(id) {
		return nil, srv9p.ErrNotFound
	}
	return d.dir(id), nil
}

func (d *viewWins) List() ([]srv9p.Node, error) {
	ids, err := windowIDs()
	if err != nil {
		return nil, err
	}
	var l []srv9p.Node
	for _, id := range ids {
		if d.v.owns(id) {
			l = append(l, d.dir(id))
		}
	}
	return l, nil
}
