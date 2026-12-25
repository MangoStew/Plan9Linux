// Command betterfs serves a running p9wm's files again, changed for whoever has
// never seen them: a README in each directory, fields with names, sizes instead
// of corners, and the last error in full. next-event alone still waits. For run.py.
//
//	betterfs FROM TO	directories: with p9wm's wsys, and to post wsys in
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"plan9linux/9p/proto"
	"plan9linux/9p/srv9p"
	"plan9linux/gui/wmsrv"
)

const top = `The window system, as files. Read with cat, write with echo. All reads end.

windows       every window, one line each, bottom to top
win/N/        one window, by its id: see win/README
screen        the monitors' places and sizes
clipboard     read or write the clipboard's text
new           write a command here to run it in a new window
events        what has happened so far, numbered, oldest first
next-event    waits until something happens and says what (at most 60 s)
error         why the last write failed, in full

All places and sizes are pixels; 0 0 is the top left corner.
`

const winText = `One directory per window, named by its id.

win/N/info    its title, place, size and state
win/N/title   its title; write to change it
win/N/ctl     write one of these:
    place X Y W H     move it and size it
    move X Y          move it, same size
    size W H          size it, same place
    focus             give it the keyboard, on top of the others
    top, bottom       only the stacking
    hide, show
    close
If a write fails, /wm/error says why.
`

var (
	wm     *wmsrv.WM
	mu     sync.Mutex
	last   = "no error so far\n"
	events []string
	more   = make(chan struct{}) // closed and made anew at each event
)

// did keeps err for the file error; the kernel passes on only its number.
func did(what string, err error) error {
	mu.Lock()
	defer mu.Unlock()
	if err == nil {
		return nil
	}
	last = fmt.Sprintf("%s: %v\n", strings.TrimSpace(what), err)
	return &srv9p.Error{Plan9: err.Error(), Errno: syscall.EINVAL}
}

type win struct {
	x, y, w, h      int
	focused, hidden bool
}

func state(id string) (win, error) {
	s, err := wm.Read("win/" + id + "/ctl")
	f := strings.Fields(s)
	if err != nil || len(f) < 6 {
		return win{}, fmt.Errorf("no window %s: see /wm/windows", id)
	}
	n := func(i int) int { v, _ := strconv.Atoi(f[i]); return v }
	return win{n(0), n(1), n(2) - n(0), n(3) - n(1), f[4] == "current", f[5] == "hidden"}, nil
}

func yes(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

func line(id string) (string, error) {
	w, err := state(id)
	if err != nil {
		return "", err
	}
	t, _ := wm.Read("win/" + id + "/label")
	return fmt.Sprintf("id=%s title=%q x=%d y=%d w=%d h=%d focused=%s hidden=%s\n",
		id, t, w.x, w.y, w.w, w.h, yes(w.focused), yes(w.hidden)), nil
}

func ids() []string {
	f, err := wm.Open("win", proto.OREAD)
	if err != nil {
		return nil
	}
	defer f.Forget()
	b, _ := f.ReadAll(context.Background())
	var l []string
	for len(b) > 2 {
		n := 2 + int(b[0]) + int(b[1])<<8
		if n > len(b) {
			break
		}
		if d, err := proto.UnmarshalDir(b[:n]); err == nil {
			l = append(l, d.Name)
		}
		b = b[n:]
	}
	return l
}

func ctl(id, m string) error {
	f := strings.Fields(m)
	w, err := state(id)
	if err != nil {
		return err
	}
	if len(f) == 0 {
		return fmt.Errorf("empty message: see /wm/win/README")
	}
	want := map[string]int{"place": 4, "move": 2, "size": 2, "focus": 0, "top": 0, "bottom": 0, "hide": 0, "show": 0, "close": 0}
	k, ok := want[f[0]]
	if !ok {
		return fmt.Errorf("unknown message %q: place, move, size, focus, top, bottom, hide, show or close", f[0])
	}
	if len(f)-1 != k {
		return fmt.Errorf("%s takes %d numbers, not %d", f[0], k, len(f)-1)
	}
	v := make([]int, k)
	for i := range v {
		if v[i], err = strconv.Atoi(f[i+1]); err != nil {
			return fmt.Errorf("%q is no whole number", f[i+1])
		}
	}
	out := ""
	switch f[0] {
	case "place":
		w.x, w.y, w.w, w.h = v[0], v[1], v[2], v[3]
	case "move":
		w.x, w.y = v[0], v[1]
	case "size":
		w.w, w.h = v[0], v[1]
	case "focus":
		out = "current"
	case "show":
		out = "unhide"
	case "close":
		out = "delete"
	default:
		out = f[0]
	}
	if out == "" {
		out = fmt.Sprintf("resize %d %d %d %d", w.x, w.y, w.x+w.w, w.y+w.h)
	}
	return wm.Write("win/"+id+"/ctl", out)
}

func get(name string, f func() (string, error)) srv9p.Node {
	return &srv9p.TextFile{Name: name, Perm: 0444, Get: f}
}

func fixed(name, s string) srv9p.Node {
	return get(name, func() (string, error) { return s, nil })
}

type winsDir struct{ path uint64 }

var dirs = map[string]srv9p.Node{"README": fixed("README", winText)}

func (d *winsDir) Stat() (proto.Dir, error) {
	return proto.Dir{Qid: proto.Qid{Type: proto.QTDIR, Path: d.path}, Mode: proto.DMDIR | 0555,
		Name: "win", Uid: srv9p.Owner, Gid: srv9p.Owner, Muid: srv9p.Owner}, nil
}

func (d *winsDir) Walk(name string) (srv9p.Node, error) {
	if name != "README" {
		if _, err := state(name); err != nil {
			return nil, srv9p.ErrNotFound
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if n := dirs[name]; n != nil {
		return n, nil
	}
	id := name
	dirs[id] = srv9p.NewDir(id, 0555,
		get("info", func() (string, error) { return line(id) }),
		&srv9p.TextFile{Name: "ctl", Perm: 0644,
			Get: func() (string, error) { return winText, nil },
			Put: func(m string) error { return did("win/"+id+"/ctl: "+m, ctl(id, m)) }},
		&srv9p.TextFile{Name: "title", Perm: 0644,
			Get: func() (string, error) { s, err := wm.Read("win/" + id + "/label"); return s + "\n", err },
			Put: func(m string) error {
				return did("win/"+id+"/title", wm.Write("win/"+id+"/label", strings.TrimRight(m, "\n")))
			}})
	return dirs[id], nil
}

func (d *winsDir) List() ([]srv9p.Node, error) {
	var l []srv9p.Node
	for _, id := range append([]string{"README"}, ids()...) {
		if n, err := d.Walk(id); err == nil {
			l = append(l, n)
		}
	}
	return l, nil
}

func watch() {
	ev, err := wm.Open("event", proto.OREAD)
	if err != nil {
		log.Fatal(err)
	}
	go func() {
		buf := make([]byte, 8192)
		for {
			n, err := ev.ReadAt(context.Background(), buf, 0)
			if err != nil || n == 0 {
				os.Exit(0)
			}
			mu.Lock()
			for _, l := range strings.Split(strings.TrimRight(string(buf[:n]), "\n"), "\n") {
				events = append(events, fmt.Sprintf("%d %s\n", len(events)+1, l))
			}
			close(more)
			more = make(chan struct{})
			mu.Unlock()
		}
	}()
}

func since(n int) string {
	mu.Lock()
	defer mu.Unlock()
	return strings.Join(events[n:], "")
}

func nextEvent() (string, error) {
	mu.Lock()
	n, ch := len(events), more
	mu.Unlock()
	select {
	case <-ch:
		time.Sleep(200 * time.Millisecond) // a new window's title comes with it
	case <-time.After(60 * time.Second):
		return "nothing happened in 60 seconds\n", nil
	}
	return since(n), nil
}

func windows() (string, error) {
	s := ""
	for _, id := range ids() {
		l, _ := line(id)
		s += l
	}
	return s, nil
}

func screen() (string, error) {
	s, err := wm.Read("outputs")
	out := ""
	for _, l := range strings.Split(strings.TrimSpace(s), "\n") {
		var name string
		var a, b, c, d int
		fmt.Sscan(l, &name, &a, &b, &c, &d)
		out += fmt.Sprintf("name=%s x=%d y=%d w=%d h=%d\n", name, a, b, c-a, d-b)
	}
	return out, err
}

func main() {
	if len(os.Args) != 3 {
		log.Fatal("usage: betterfs FROM TO")
	}
	var err error
	if wm, err = wmsrv.DialAt(os.Args[1]); err != nil {
		log.Fatal(err)
	}
	watch()
	root := srv9p.NewDir("/", 0555,
		fixed("README", top),
		get("windows", windows),
		get("screen", screen),
		&srv9p.TextFile{Name: "clipboard", Perm: 0644,
			Get: func() (string, error) { return wm.Read("snarf") },
			Put: func(m string) error { return did("clipboard", wm.Write("snarf", m)) }},
		&srv9p.TextFile{Name: "new", Perm: 0200,
			Put: func(m string) error { return did("new", wm.Write("ctl", "new "+strings.TrimSpace(m))) }},
		get("events", func() (string, error) { return since(0), nil }),
		get("next-event", nextEvent),
		get("error", func() (string, error) { mu.Lock(); defer mu.Unlock(); return last, nil }),
		&winsDir{path: srv9p.NewPath()})
	l, err := srv9p.Listen("unix!" + os.Args[2] + "/wsys")
	if err != nil {
		log.Fatal(err)
	}
	log.Fatal((&srv9p.Server{Attach: func(_, _ string) (srv9p.Node, error) { return root, nil }}).Serve(l))
}
