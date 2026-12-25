// Command wmfs serves a running compositor as files, for agents and scripts:
// what windows there are, pictures of them, and back: moving, typing, clicking.
// The compositor is as it comes, without a patch or plugin. Its part here is a
// Host (host.go); so far that is Hyprland (hypr.go).
//
// It posts its tree in the srv directory as "wsys", so that p9msg -r, -w, -l and
// wait work, and mount /srv/wsys /wm. The files explain themselves: README and
// win/README, below. No read of them waits for something to happen.
package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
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
	"unicode/utf8"

	"plan9linux/9p/proto"
	"plan9linux/9p/srv9p"
	"plan9linux/9p/usage"
	"plan9linux/gui/wmsrv"
)

const help = `usage: wmfs [-srv DIR] [-term COMMAND] [-v]

Serve the running Hyprland (0.55 or later, configured in Lua) as files, for
agents and scripts. Start it from hyprland.lua, or in a terminal; then

  p9msg -r README
  p9msg -r windows
  p9msg -w win/1/type 'some text'

For the text of terminals, run setup.sh once. It needs grim for pictures, and wl-copy and wl-paste for the clipboard.
`

const top = `The desktop, as files. No read of them waits. Where they are mounted, cat and
echo do; else p9msg -r FILE, p9msg -w FILE TEXT, and for whole jobs:

p9msg run 'uname -r'       opens a terminal, types that where the user sees it,
                           waits for its end; prints the output, the window's
                           number and has its exit status. That is checked:
                           no need to look again. -in N: in window N, -b: for
                           what doesn't end (top): prints only the number
p9msg wait win/N/text RE   until a line there matches; also: wait windows RE
p9msg shot -in N a.jpg     a picture of window N; without -in N the screen

windows          every window, one line each
win/N/           one window, by its id: see win/README
screens          the monitors: places, sizes, what bars leave free (usable)
workspaces       the workspaces; write a name to go to one
clipboard        the clipboard's text; write to replace it, by exactly that
                 (printf: echo adds a line break)
new              write a command to run it: its window comes a little later
ctl              write "do terminal" for a new terminal, or "new COMMAND"
type             write text to type it where the keyboard focus is
keys             the same for keys: super-return ctrl-l esc. The desktop's own
                 shortcuts work here
screen.png, .jpg a picture of all monitors, a pixel for each unit of place
events           what happened so far, numbered, oldest first
error            why the last write failed, in full
host             which desktop this is, if its screen is locked, and which
                 programs it lacks for the above

All places are in the units of the desktop; 0 0 is the top left corner.
To wait for something, look again: until grep -q Report /wm/windows; do sleep 1; done
`

const winText = `One directory per window, named by its id. An id isn't used again.

win/N/info         its title, program, place, size and state. frame=L,T,R,B is
                   how far border and title bar reach beyond that place
win/N/type         write text to type it into this window; a line break is Return,
                   and echo adds one. The focus stays where it is
win/N/keys         write keys to press there: ctrl-l return shift-tab f5 a
win/N/window.png   a picture of it, covered or not; also window.jpg.
                   A pixel there is a unit of place, and of click
win/N/text         a terminal's text, with what has scrolled away
win/N/cmd          the last command in a terminal, as JSON: is the shell at its
                   prompt again, the exit status, the command, its output
win/N/paste        write text to put it there at once: a shell takes line breaks
                   in it as part of the one command, and doesn't start it
win/N/ctl          write one of these:
    fit X Y W H       move and size it so that it fills that with its title bar
                      and border: for halves, corners, grids, the usable part
                      of a screen
    place X Y W H     the same without them: its frame is outside of that
    move X Y          move it, same size
    size W H          size it, same place
    focus             give it the keyboard, on top of the others
    top, bottom       only the stacking
    hide, show        take it off the screen, and back
    close
    tile, float       have the desktop place it, or not
    fullscreen on     or off
    workspace NAME    send it there
    click X Y [left|right|middle]    X Y from its own top left corner; it
    double X Y                       comes to the front and gets the focus,
    scroll X Y N                     and the pointer stays there. N notches
                                     of the wheel, down; -N up
A tiled window (floating=no) floats once you fit, place, move or size it, and then
the other tiled ones share the room; so they do when one opens, hides or closes.
Their gaps are the desktop's. hidden=yes: its place is where it will show again.
text and cmd are for terminals (foot, with bash); others have only pictures.
p9msg run 'uname -r' does all of it at once: a new terminal, the command typed,
its output and status; p9msg run -h.
If a write fails, /wm/error says why.
`

// How many numbers each verb takes, and which words after them.
var verbs = map[string]struct { // but fit, which is place for a host
	n     int
	words []string // nil: none; "" among them: it may be left out
}{
	"fit": {n: 4}, "place": {n: 4}, "move": {n: 2}, "size": {n: 2}, "focus": {}, "top": {}, "bottom": {}, "hide": {}, "show": {},
	"close": {}, "tile": {}, "float": {}, "fullscreen": {words: []string{"on", "off"}}, "workspace": {words: []string{"*"}},
	"click": {n: 2, words: []string{"", "left", "right", "middle"}}, "double": {n: 2}, "scroll": {n: 3},
}

func parseCtl(m string) (verb string, n []int, word string, err error) {
	f := strings.Fields(m)
	if len(f) == 0 {
		return "", nil, "", errors.New("empty message: see /wm/win/README")
	}
	verb = f[0]
	v, ok := verbs[verb]
	if !ok {
		var l []string
		for k := range verbs {
			l = append(l, k)
		}
		slices.Sort(l)
		return "", nil, "", fmt.Errorf("unknown message %q: one of %s", verb, strings.Join(l, " "))
	}
	if len(f)-1 < v.n {
		return "", nil, "", fmt.Errorf("%s takes %d numbers, not %d", verb, v.n, len(f)-1)
	}
	for _, s := range f[1 : 1+v.n] {
		i, err := strconv.Atoi(s)
		if err != nil || i < -100000 || i > 100000 {
			return "", nil, "", fmt.Errorf("%q is no whole number that fits", s)
		}
		n = append(n, i)
	}
	word = strings.Join(f[1+v.n:], " ")
	switch {
	case v.words == nil && word != "":
		return "", nil, "", fmt.Errorf("%s: %q is too much", verb, word)
	case v.words != nil && v.words[0] == "*" && word == "":
		return "", nil, "", fmt.Errorf("%s: which?", verb)
	case v.words != nil && v.words[0] != "*" && !slices.Contains(v.words, word):
		return "", nil, "", fmt.Errorf("%s takes one of %s, not %q", verb, strings.TrimSpace(strings.Join(v.words, " ")), word)
	case (verb == "place" || verb == "fit") && (n[2] < 1 || n[3] < 1) || verb == "size" && (n[0] < 1 || n[1] < 1):
		return "", nil, "", errors.New("a size must be more than 0")
	case verb == "scroll" && (n[2] < -100 || n[2] > 100):
		return "", nil, "", errors.New("at most 100 notches")
	}
	return verb, n, word, nil
}

const maxEvents = 2000

type desk struct {
	host Host
	term terminals
	open string // the command for a new terminal

	mu     sync.Mutex
	ids    map[string]int // a window's key -> its id, for good
	last   string
	events []string
	seen   int

	dirMu sync.Mutex
	dirs  map[string]srv9p.Node // made once, so that qids stay
	path  uint64
}

// did keeps err for the file error: the kernel passes on only its number.
func (d *desk) did(what string, err error) error {
	if err == nil {
		return nil
	}
	if what = strings.TrimSpace(what); len(what) > 200 {
		what = strings.ToValidUTF8(what[:200], "") + "..."
	}
	d.mu.Lock()
	d.last = fmt.Sprintf("%s: %v\n", what, err)
	d.mu.Unlock()
	return &srv9p.Error{Plan9: err.Error(), Errno: syscall.EINVAL}
}

func (d *desk) id(key string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.ids[key] == 0 {
		d.ids[key] = len(d.ids) + 1
	}
	return d.ids[key]
}

// win is the window with this id, as it is now.
func (d *desk) win(id string) (Win, error) {
	l, err := d.host.Windows()
	if err != nil {
		return Win{}, err
	}
	for _, w := range l {
		if strconv.Itoa(d.id(w.Key)) == id {
			return w, nil
		}
	}
	return Win{}, fmt.Errorf("no window %s: see /wm/windows", id)
}

func yes(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

func (d *desk) line(w Win) string {
	return fmt.Sprintf("id=%d title=%q app=%q x=%d y=%d w=%d h=%d focused=%s visible=%s hidden=%s workspace=%q floating=%s fullscreen=%s frame=%d,%d,%d,%d pid=%d\n",
		d.id(w.Key), w.Title, w.App, w.X, w.Y, w.W, w.H, yes(w.Focused), yes(w.Visible), yes(w.Hidden), w.Workspace, yes(w.Floating), yes(w.Full), w.Frame[0], w.Frame[1], w.Frame[2], w.Frame[3], w.Pid)
}

func (d *desk) windows() (string, error) {
	l, err := d.host.Windows()
	s := ""
	for _, w := range l {
		s += d.line(w)
	}
	return s, err
}

func (d *desk) screens() (string, error) {
	l, err := d.host.Screens()
	s := ""
	for _, m := range l {
		s += fmt.Sprintf("name=%s x=%d y=%d w=%d h=%d usable=%d,%d,%d,%d scale=%g workspace=%q focused=%s on=%s\n",
			m.Name, m.X, m.Y, m.W, m.H, m.UseX, m.UseY, m.UseW, m.UseH, m.Scale, m.Workspace, yes(m.Focused), yes(!m.Off))
	}
	return s, err
}

func (d *desk) workspaces() (string, error) {
	l, err := d.host.Workspaces()
	s := ""
	for _, w := range l {
		s += fmt.Sprintf("name=%q screen=%s windows=%d shown=%s\n", w.Name, w.Screen, w.Windows, yes(w.Shown))
	}
	return s, err
}

func (d *desk) watch() error {
	return d.host.Events(func(e Event) {
		l := e.What
		if e.Key != "" {
			l += " " + strconv.Itoa(d.id(e.Key))
			if e.What == "close" {
				d.dirMu.Lock()
				delete(d.dirs, strconv.Itoa(d.id(e.Key)))
				d.dirMu.Unlock()
			}
		}
		if e.Text != "" {
			l += " " + strings.ReplaceAll(e.Text, "\n", " ")
		}
		d.mu.Lock()
		defer d.mu.Unlock()
		d.seen++
		d.events = append(d.events, fmt.Sprintf("%d %s\n", d.seen, l))
		if len(d.events) > maxEvents {
			d.events = slices.Clone(d.events[len(d.events)-maxEvents/2:])
		}
	})
}

var errLocked = errors.New("the screen is locked: no window can have the focus, clicks or keys for the desktop until the user unlocks it. Typing into a window, run, text, place, hide and workspaces still work")

// free is nil unless the screen is locked: what goes to the focus would go to
// the lock, perhaps as a password.
func (d *desk) free() error {
	if d.host.Locked() {
		return errLocked
	}
	return nil
}

func (d *desk) missing() (string, error) {
	s := d.host.About() + "\n"
	if err := d.free(); err != nil {
		s += err.Error() + "\n"
	}
	for prog, what := range map[string]string{"grim": "pictures", "wl-copy": "writing the clipboard", "wl-paste": "reading the clipboard"} {
		if _, err := exec.LookPath(prog); err != nil {
			s += "missing: " + what + " (the program " + prog + " isn't there)\n"
		}
	}
	if !strings.Contains(s, "missing") {
		s += "nothing is missing\n"
	}
	return s, nil
}

// ---- files ----

func get(name string, f func() (string, error)) srv9p.Node {
	return &srv9p.TextFile{Name: name, Perm: 0400, Get: f}
}

func fixed(name, s string) srv9p.Node {
	return get(name, func() (string, error) { return s, nil })
}

// written is a file that takes what is written as it comes.
func (d *desk) written(path string, read func() (string, error), put func(string) error) srv9p.Node {
	perm := uint32(0200)
	if read != nil {
		perm = 0600
	}
	return &srv9p.TextFile{Name: filepath.Base(path), Perm: perm, Get: read,
		Put: func(m string) error { return d.did(path+": "+m, put(m)) }}
}

func about(s string) func() (string, error) { return func() (string, error) { return s, nil } }

func (d *desk) typeFile(path string, w func() (*Win, error)) srv9p.Node {
	return &srv9p.OpenFile{Name: "type", Perm: 0200, New: func(context.Context, uint8) (srv9p.Handle, error) {
		return &typeHandle{d: d, path: path, win: w}, nil
	}}
}

// typeHandle is a text being typed. A long one comes in many writes, which may
// cut a character in two.
type typeHandle struct {
	d    *desk
	path string
	win  func() (*Win, error)
	mu   sync.Mutex
	rest []byte
}

func (h *typeHandle) Read(context.Context, []byte, int64) (int, error) { return 0, srv9p.ErrPerm }

func (h *typeHandle) Write(_ context.Context, p []byte, _ int64) (int, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	b := append(h.rest, p...)
	h.rest = nil
	for i := 1; i < utf8.UTFMax && i <= len(b); i++ {
		if utf8.RuneStart(b[len(b)-i]) {
			if !utf8.FullRune(b[len(b)-i:]) {
				h.rest = slices.Clone(b[len(b)-i:])
				b = b[:len(b)-i]
			}
			break
		}
	}
	err := func() error {
		keys, err := typed(string(b))
		if err != nil || len(keys) == 0 {
			return err
		}
		w, err := h.win()
		if err != nil {
			return err
		}
		return h.d.host.Keys(w, keys)
	}()
	if err != nil {
		return 0, h.d.did(h.path+": "+string(p), err)
	}
	return len(p), nil
}

func (h *typeHandle) Close() error { return nil }

func (d *desk) keysFile(path string, w func() (*Win, error)) srv9p.Node {
	return d.written(path, about("write keys here: ctrl-l return shift-f5 a\n"), func(m string) error {
		keys, err := parseKeys(m)
		if err != nil {
			return err
		}
		win, err := w()
		if err != nil {
			return err
		}
		return d.host.Keys(win, keys)
	})
}

func (d *desk) picture(path, format string, w func() (*Win, error)) srv9p.Node {
	return &srv9p.OpenFile{Name: filepath.Base(path), Perm: 0400, New: func(ctx context.Context, _ uint8) (srv9p.Handle, error) {
		win, err := w()
		var b []byte
		if err == nil {
			b, err = d.host.Picture(ctx, win, format)
		}
		if err != nil {
			if l, e := d.host.Screens(); e == nil && slices.ContainsFunc(l, func(s Screen) bool { return s.Off }) {
				err = errors.New("no picture: the screen is off, to save power, until the user is back. win/N/text and the rest still work")
			}
		}
		if err != nil {
			return nil, d.did(path, err)
		}
		return still{bytes.NewReader(b)}, nil
	}}
}

type still struct{ *bytes.Reader }

func (s still) Read(_ context.Context, p []byte, off int64) (int, error) {
	n, _ := s.ReadAt(p, off)
	return n, nil
}
func (s still) Write(context.Context, []byte, int64) (int, error) { return 0, srv9p.ErrPerm }
func (s still) Close() error                                      { return nil }

func (d *desk) Stat() (proto.Dir, error) {
	return proto.Dir{Qid: proto.Qid{Type: proto.QTDIR, Path: d.path}, Mode: proto.DMDIR | 0500,
		Name: "win", Uid: srv9p.Owner, Gid: srv9p.Owner, Muid: srv9p.Owner}, nil
}

func (d *desk) Walk(name string) (srv9p.Node, error) {
	if name != "README" {
		if _, err := d.win(name); err != nil {
			return nil, srv9p.ErrNotFound
		}
	}
	return d.dir(name), nil
}

func (d *desk) List() ([]srv9p.Node, error) {
	wins, err := d.host.Windows()
	l := []srv9p.Node{d.dir("README")}
	for _, w := range wins {
		l = append(l, d.dir(strconv.Itoa(d.id(w.Key))))
	}
	return l, err
}

func (d *desk) dir(id string) srv9p.Node {
	d.dirMu.Lock()
	defer d.dirMu.Unlock()
	if n := d.dirs[id]; n != nil {
		return n
	}
	at := "win/" + id + "/"
	win := func() (*Win, error) { w, err := d.win(id); return &w, err }
	d.dirs[id] = srv9p.NewDir(id, 0500,
		get("info", func() (string, error) {
			w, err := win()
			if err != nil {
				return "", err
			}
			return d.line(*w), nil
		}),
		d.written(at+"ctl", about(winText), func(m string) error {
			for _, l := range strings.Split(strings.TrimSpace(m), "\n") {
				verb, n, word, err := parseCtl(l)
				if err != nil {
					return err
				}
				w, err := win()
				if err != nil {
					return err
				}
				if (verb == "click" || verb == "double" || verb == "scroll") && (n[0] < 0 || n[1] < 0 || n[0] >= w.W || n[1] >= w.H) {
					return fmt.Errorf("%d %d is outside the window, which is %d by %d", n[0], n[1], w.W, w.H)
				}
				if verb == "fit" {
					if !w.Floating { // it may have another frame then
						if err := d.host.Do(*w, "float", nil, ""); err != nil {
							return err
						}
						if w, err = win(); err != nil {
							return err
						}
					}
					f := w.Frame
					verb, n = "place", []int{n[0] + f[0], n[1] + f[1], max(1, n[2]-f[0]-f[2]), max(1, n[3]-f[1]-f[3])}
				}
				if verb == "focus" || verb == "click" || verb == "double" || verb == "scroll" {
					if err := d.free(); err != nil {
						return err
					}
				}
				if err := d.host.Do(*w, verb, n, word); err != nil {
					return err
				}
			}
			return nil
		}),
		d.typeFile(at+"type", win),
		d.keysFile(at+"keys", win),
		d.written(at+"paste", about("write text here\n"), func(m string) error {
			w, err := win()
			if err != nil {
				return err
			}
			keys, err := typed(bracketed(*w, m))
			if err != nil {
				return err
			}
			return d.host.Keys(w, keys)
		}),
		get("text", func() (string, error) { return d.ofTerm(at+"text", win, d.term.text) }),
		get("cmd", func() (string, error) { return d.ofTerm(at+"cmd", win, d.term.command) }),
		d.picture(at+"window.png", "png", win),
		d.picture(at+"window.jpg", "jpeg", win))
	return d.dirs[id]
}

func (d *desk) ofTerm(path string, win func() (*Win, error), f func(Win) (string, error)) (string, error) {
	w, err := win()
	s := ""
	if err == nil {
		s, err = f(*w)
	}
	return s, d.did(path, err)
}

// ---- the clipboard ----

func paste() (string, error) {
	c := exec.Command("wl-paste", "-n", "-t", "text")
	var bad bytes.Buffer
	c.Stderr = &bad
	out, err := c.Output()
	if errors.Is(err, exec.ErrNotFound) {
		return "", errors.New("the clipboard needs the program wl-paste, of wl-clipboard")
	}
	if err != nil { // nothing there, or no text
		return "", nil
	}
	return string(out), nil
}

func copyText(s string) error {
	c := exec.Command("wl-copy", "-t", "text/plain") // it stays, in the background, with no output of ours
	c.Stdin = strings.NewReader(s)
	err := c.Run()
	if errors.Is(err, exec.ErrNotFound) {
		return errors.New("the clipboard needs the program wl-copy, of wl-clipboard")
	}
	return err
}

func (d *desk) clipboard() srv9p.Node {
	return &srv9p.OpenFile{Name: "clipboard", Perm: 0600, New: func(_ context.Context, mode uint8) (srv9p.Handle, error) {
		h := &clip{d: d}
		if mode&3 != proto.OWRITE {
			s, err := paste()
			if err != nil {
				return nil, d.did("clipboard", err)
			}
			h.was = s
		}
		return h, nil
	}}
}

// clip: what is written in one open is one text, though it comes in many writes.
type clip struct {
	d     *desk
	was   string
	mu    sync.Mutex
	text  []byte
	later bool
}

func (h *clip) Read(_ context.Context, p []byte, off int64) (int, error) {
	if off >= int64(len(h.was)) {
		return 0, nil
	}
	return copy(p, h.was[off:]), nil
}

func (h *clip) Write(_ context.Context, p []byte, _ int64) (int, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.text)+len(p) > 16<<20 {
		return 0, h.d.did("clipboard", errors.New("more than 16 MB"))
	}
	h.text = append(h.text, p...)
	if h.later = len(h.text) > 64<<10; h.later {
		return len(p), nil // all at the end, not again and again
	}
	return len(p), h.d.did("clipboard", copyText(string(h.text)))
}

func (h *clip) Close() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.later {
		return nil
	}
	h.later = false
	return h.d.did("clipboard", copyText(string(h.text)))
}

func newDesk(h Host) *desk {
	d := &desk{host: h, open: terminalCommand(), ids: map[string]int{}, last: "no error so far\n", dirs: map[string]srv9p.Node{"README": fixed("README", winText)}, path: srv9p.NewPath()}
	d.term.press = func(w Win, k []Key) error { return h.Keys(&w, k) }
	return d
}

func (d *desk) tree() srv9p.Node {
	none := func() (*Win, error) { return nil, nil }
	free := func() (*Win, error) { return nil, d.free() }
	return srv9p.NewDir("/", 0500,
		fixed("README", top),
		get("windows", d.windows),
		d,
		get("screens", d.screens),
		d.written("workspaces", d.workspaces, func(m string) error {
			if m = strings.TrimSpace(m); m == "" {
				return errors.New("which?")
			}
			return d.host.GoTo(m)
		}),
		d.clipboard(),
		d.written("new", about("write a command here\n"), func(m string) error {
			if m = strings.TrimSpace(m); m == "" {
				return errors.New("no command")
			}
			return d.host.Run(m)
		}),
		d.written("ctl", about("write \"do terminal\" or \"new COMMAND\" here; for windows: win/N/ctl\n"), func(m string) error {
			switch what, rest, _ := strings.Cut(strings.TrimSpace(m), " "); {
			case what == "do" && rest == "terminal":
				return d.host.Run(d.open)
			case what == "do" && strings.HasPrefix(rest, "view "):
				return d.host.GoTo(strings.TrimSpace(rest[5:]))
			case what == "new" && rest != "":
				return d.host.Run(rest)
			}
			return errors.New("only: do terminal, do view WORKSPACE, new COMMAND. Windows have their own: win/README")
		}),
		d.typeFile("type", free),
		d.keysFile("keys", free),
		d.picture("screen.png", "png", none),
		d.picture("screen.jpg", "jpeg", none),
		get("events", func() (string, error) { d.mu.Lock(); defer d.mu.Unlock(); return strings.Join(d.events, ""), nil }),
		get("error", func() (string, error) { d.mu.Lock(); defer d.mu.Unlock(); return d.last, nil }),
		get("host", d.missing))
}

func main() {
	log.SetFlags(0)
	log.SetPrefix("wmfs: ")
	srvDir := flag.String("srv", wmsrv.SrvDir(), "directory to post wsys in")
	verbose := flag.Bool("v", false, "log every 9P message")
	term := flag.String("term", "", "the command for a new terminal")
	piped := flag.String("pipe", "", "")
	usage.Parse(help)
	if *piped != "" {
		if err := pipe(*piped); err != nil {
			log.Fatal(err)
		}
		return
	}
	if flag.NArg() > 0 {
		usage.Fail(help)
	}
	h, err := openHypr()
	if err != nil {
		log.Fatal(err)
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
	d := newDesk(h)
	if *term != "" {
		d.open = *term
	}
	if err := d.term.listen(); err != nil {
		log.Printf("no text of terminals: %v", err)
	}
	root := d.tree()
	s := &srv9p.Server{Attach: func(_, spec string) (srv9p.Node, error) {
		if spec != "" {
			return nil, errors.New("no attach by name: the windows are the programs' own")
		}
		return root, nil
	}}
	if *verbose {
		s.Log = log.New(os.Stderr, "wmfs ", log.Lmicroseconds)
	}
	go func() { log.Fatal(s.Serve(l)) }()
	log.Printf("%s, posted %s", h.About(), path)
	err = d.watch()
	os.Remove(path)
	log.Fatal(err)
}
