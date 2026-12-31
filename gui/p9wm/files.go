//go:build cgo

package main

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf8"

	"plan9linux/9p/proto"
	"plan9linux/9p/srv9p"
	"plan9linux/gui/p9wm/wm"
	"plan9linux/gui/photo"
	"plan9linux/gui/qoi"
)

// Each window's own devices, as rio gives a Plan 9 program in /dev:
//
//	mouse    read: 'm' (or 'r': the window changed size) and four numbers,
//	         x y buttons msec, 49 bytes in all; x y are the window's.
//	         write: "m x y" moves the pointer there, in the current window;
//	         its record is read like any other
//	         Of a program that shows pictures by shm the last record, when
//	         the pointer leaves the window, is outside of it
//	cons     write: it appears in the terminal in the window, if there is one.
//	         read: what is typed: whole lines, or each key after rawon
//	consctl  "rawon", "holdon" (reads of cons wait for "holdoff"), as long
//	         as consctl is kept open; one open at a time, as of mouse to read
//	kbd      read: keys going down and up, as in 9front: one message a read,
//	         ending in a zero byte: 'k' (a key went down) or 'K' (up) and
//	         the keys now down, unshifted, or 'c' and a typed character.
//	         One open at a time; meanwhile cons gets nothing
//	cursor   write: a 72-byte Plan 9 cursor; anything shorter, or closing
//	         it: the arrow
//	draw/    draw(3): new, N/{ctl,data,refresh}
//	text     read: the text in the window, if a 9term is in it
//	winname  the window's image, for draw(3)'s 'n' message
//	window   read: the window as an image(6), uncompressed;
//	         write: such images, one after another; each is shown, whole,
//	         where its rectangle says. "qoi" for the kind of pixels: they
//	         are x8r8g8b8, compressed as qoiformat.org says, without its
//	         header and end (gui/qoi). "jpeg": 12 bytes follow, how long
//	         it is, and then the file
//
//	shm      the fast way to show pictures, for programs on this machine: they
//	         stay in memory the program shares, and p9wm copies them once.
//	         write: "buf PID FD width height stride": the memory is process
//	         PID's file descriptor FD, a memfd sealed against shrinking
//	         (F_SEAL_SHRINK), of x8r8g8b8 pixels;
//	         "show [minx miny maxx maxy]": show it, or that part; once the
//	         write returns, the memory may be drawn in again.
//	         read: the window's "width height msec ", 36 bytes; the first at
//	         once, later ones when what was shown is on the screen (or after
//	         a tenth of a second: the window may be hidden). A program that
//	         reads after each show draws at the monitor's rate.
//	         Closing it lets go of the memory; the picture stays.
//	         If p9wm draws on the GPU, a program that does too needs no memory:
//	         "dmabuf SLOT PID width height format modifier N FD offset stride
//	         ..." gives it one of 4 buffers (N planes; format and modifier
//	         are DRM's), "show SLOT" shows it whole. Draw in another one next;
//	         with 3, and a read after each show, never in one on the screen.
//	         An error means: use buf.
//	         "sock PID FD FD": two SOCK_SEQPACKET sockets of process PID's,
//	         instead of kbd, mouse, event and scale, which then say nothing
//	         (kbd is in use), and without 9P or a mount between. Each message
//	         ends with a zero byte. By the first p9wm sends what kbd would
//	         have said, "mX Y BUTTONS MSEC", and at once and when it changes
//	         "zWIDTH HEIGHT", "f0" or "f1" (whose the keyboard is), "dSCALE";
//	         the program "label TEXT", "cursor" alone (the arrow) or with
//	         cursor's 72 bytes in hex, "warp X Y", "alpha 0|1", "awake 0|1".
//	         By the second the program sends pictures, and the first of
//	         these messages is number 1: "buf WIDTH HEIGHT STRIDE" and
//	         "dmabuf SLOT width height format modifier N offset stride ...",
//	         with the descriptors as SCM_RIGHTS, "show ..." as here, "drop"
//	         (the buffers), "sync". p9wm answers "rN", number N is done, to
//	         all but "show SLOT"; "eN", it failed; "sN", that show is on the
//	         screen (for a hidden window, once it shows). Until shm is closed,
//	         or a socket is. clone takes this too, for the window it made
//	         "awake 1": a film is on, so the screen isn't to lock; until
//	         "awake 0", or it is closed
//	         "alpha 1": the pixels are a8r8g8b8, premultiplied, and what is
//	         behind shows through them, if the policy's look has alpha on and
//	         a GPU draws it. A panel's (panel.go) are always so, and need neither
//	         "mods 1": mouse's buttons have the modifiers held as well, 256
//	         shift, 512 ctl, 1024 alt, 2048 super; moves and the wheel come
//	         although another window is the current one; and a drag goes on
//	         outside the window. Before a "c", kbd has a "b": a character
//	         that is @ and those modifiers (1, 2, 4, 8), and the key, unshifted
//
// They work through a session: a devdraw client of the core, made when one
// of the files is first opened. It covers the window's other clients (the
// 9term a program was started from) and goes away with the last open file,
// but if it is the window's only client it stays, picture and all, until
// the window's program ends.

type session struct {
	id    int // draw/ID
	win   int
	dev   *devdraw
	paths [4]uint64 // qids: dir, ctl, data, refresh

	refs   int  // open files (sessMu)
	drawn  bool // somebody had draw/new (sessMu)
	orphan bool // the window's program ended (sessMu)

	ioMu  sync.Mutex // 'I' and its read; rename
	imgMu sync.Mutex // the image write's messages

	mu        sync.Mutex
	wake      chan struct{} // closed at every change
	dead      bool
	winname   string
	wantmouse bool
	mouse     []mouseEvent
	lastb     int32      // buttons in the last record read
	at        mouseEvent // where the pointer was last
	rsent     time.Time  // when an 'r' was queued that the program hasn't attached for
	rcount    int        // its attaches then
	rowed     bool       // another is due then, if it attaches to an older image
	warps     [][2]int32 // asked for, records not seen yet
	raw       int
	holding   int // typed lines wait
	mouseopen bool
	ctlopen   bool
	keys      []rune // down now
	kbdopen   bool
	kbd       [][]byte // kbd's messages
	line      []rune   // being edited
	typed     [][]byte // ready; an empty one is ^D
	nextimg   uint32
	mask      bool
	shmOwner  *devHandle // the open of shm whose buffer it is
	shown     uint32     // the last show of shm's that reached the screen
}

type mouseEvent struct {
	x, y, b int32
	msec    uint32
	resized bool
	alone   bool // not to be merged with other moves: a warp's
}

var (
	sessMu   sync.Mutex
	sessions = map[int][]*session{} // window -> bottom to top
	sessID   int
)

func devdrawPath() string { return filepath.Join(namespace(), *drawname) }

// clients is how many devdraw clients window id has.
func clients(id int) (int, error) {
	s, err := wm.Request(fmt.Sprintf("clients %d", id))
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(s)
}

// openSession returns window id's top session, making one if there is none
// or if newdraw and the one there has been drawn in. release it after.
func openSession(id int, newdraw bool) (*session, error) {
	sessMu.Lock()
	defer sessMu.Unlock()
	var top *session
	if st := sessions[id]; len(st) > 0 {
		top = st[len(st)-1]
	}
	if top == nil || newdraw && top.drawn {
		if _, err := clients(id); err != nil {
			return nil, err
		}
		s, err := newSession(id)
		if err != nil {
			return nil, err
		}
		sessions[id] = append(sessions[id], s)
		if top != nil && top.refs == 0 {
			top.close()
		}
		top = s
	}
	top.refs++
	top.drawn = top.drawn || newdraw
	return top, nil
}

func (s *session) hold() {
	sessMu.Lock()
	s.refs++
	sessMu.Unlock()
}

func (s *session) release() {
	sessMu.Lock()
	defer sessMu.Unlock()
	if s.refs--; s.refs > 0 {
		return
	}
	if n, err := clients(s.win); s.orphan || err != nil || n > 1 {
		s.close()
	}
}

// close ends the session; the core shows the client below, or deletes the
// window if there is none. Called with sessMu held.
func (s *session) close() {
	s.dev.c.Close()
	st := sessions[s.win]
	for i, t := range st {
		if t == s {
			st = append(st[:i:i], st[i+1:]...)
			break
		}
	}
	if sessions[s.win] = st; len(st) == 0 {
		delete(sessions, s.win)
	}
}

// programEnded lets go of the sessions kept for window id's program.
func programEnded(id int) {
	sessMu.Lock()
	defer sessMu.Unlock()
	for _, s := range append([]*session(nil), sessions[id]...) {
		s.orphan = true
		if s.refs == 0 {
			s.close()
		}
	}
}

func newSession(id int) (*session, error) {
	d, err := dialDevdraw(devdrawPath())
	if err != nil {
		return nil, err
	}
	sessID++
	s := &session{id: sessID, win: id, dev: d, wake: make(chan struct{}), nextimg: 0x70000001}
	for i := range s.paths {
		s.paths[i] = srv9p.NewPath()
	}
	if _, err = d.rpc(mTctxt, dstring(fmt.Sprintf("%d keys %d", id, s.id))); err == nil {
		if _, err = d.rpc(mTinit, dstring(""), dstring("")); err == nil {
			err = s.bindScreen(1)
		}
	}
	if err != nil {
		d.c.Close()
		return nil, err
	}
	go s.mousePump()
	go s.kbdPump()
	return s, nil
}

// bindScreen makes image 0 the window's present image, under a new name.
func (s *session) bindScreen(vers int) error {
	s.ioMu.Lock()
	defer s.ioMu.Unlock()
	// libdraw keeps off the outer 4 pixels, rio's border, but for this name:
	// our borders aren't in the image
	name := fmt.Sprintf("noborder.%d.%d", s.id, vers)
	var m []byte
	if s.winname != "" {
		// The old image and its name stay until the program has freed what it
		// has of them. Without the name, what it is still drawing there would
		// be refused, and with it the rest of that write: rio, with windows
		// of its own, was left half drawn.
		m = append(m, 'f', 0, 0, 0, 0)
	}
	m = append(m, 'J', 'N', 0, 0, 0, 0, 1, byte(len(name)))
	m = append(m, name...)
	if err := s.dev.draw(m); err != nil {
		return err
	}
	s.mu.Lock()
	s.winname = name
	s.mu.Unlock()
	return nil
}

// changed wakes the readers. Called with s.mu held.
func (s *session) changed() {
	close(s.wake)
	s.wake = make(chan struct{})
}

func (s *session) died() {
	s.mu.Lock()
	if !s.dead {
		s.dead = true
		s.changed()
	}
	s.mu.Unlock()
	sessMu.Lock()
	s.close()
	sessMu.Unlock()
}

const maxMouse = 512

func (s *session) mousePump() {
	for vers := 2; ; {
		b, err := s.dev.rpc(mTrdmouse)
		if err != nil || len(b) < 17 {
			s.died()
			return
		}
		g := func(i int) uint32 { return binary.BigEndian.Uint32(b[i:]) }
		// the protocol puts the resized flag over a byte of the time
		e := mouseEvent{x: int32(g(0)), y: int32(g(4)), b: int32(g(8)), msec: wm.Msec(), resized: b[13] == 1}
		if e.resized {
			if err := s.bindScreen(vers); err != nil {
				s.died()
				return
			}
			vers++
		}
		var att int
		var now bool
		if e.resized {
			att, now = s.attached()
		}
		s.mu.Lock()
		if e.resized {
			e.resized = s.tellResize(att, now)
		}
		s.at = e
		if i := slices.Index(s.warps, [2]int32{e.x, e.y}); i >= 0 {
			s.warps = s.warps[i+1:]
			e.alone = true
		}
		if s.wantmouse || e.resized {
			q := s.mouse
			if n := len(q); n > 0 && !e.resized && !q[n-1].resized && !e.alone && !q[n-1].alone && q[n-1].b == e.b &&
				(n == 1 && s.lastb == e.b || n > 1 && q[n-2].b == e.b) {
				q[n-1] = e // only the last of a run of moves matters
			} else {
				q = append(q, e)
			}
			if len(q) > maxMouse {
				q = q[1:]
			}
			s.mouse = q
			s.changed()
		}
		s.mu.Unlock()
	}
}

// A program that attaches twice to one image, as its getwindow does for each
// 'r', has the windows it made on the first one paint over the second when
// they go. So after a quick run of resizes it gets a single 'r', and another
// only if it attached to an image that was already old. This is for libdraw's
// programs, which attach by name; others get every 'r'.

// attached: how often the program attached to the window's image, and is it to
// the present one.
func (s *session) attached() (n int, now bool) {
	a, err := wm.Request(fmt.Sprintf("attached %d", s.id))
	if err == nil {
		var cur int
		fmt.Sscan(a, &n, &cur)
		now = cur != 0
	}
	return n, now
}

const attachTime = 2 * time.Second // for a program that heeds an 'r'

// tellResize: is a resize to be told now? Called with s.mu held.
func (s *session) tellResize(att int, now bool) bool {
	switch {
	case att == 0:
		return true
	case now: // it saw the new image before we could say
		return false
	case att == s.rcount && time.Since(s.rsent) < attachTime:
		s.rowed = true
		return false
	}
	s.waitAttach(att)
	return true
}

// waitAttach: an 'r' was just queued. Called with s.mu held.
func (s *session) waitAttach(att int) {
	t := time.Now()
	s.rsent, s.rcount, s.rowed = t, att, false
	time.AfterFunc(attachTime, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.rsent == t && s.rowed && !s.dead {
			s.resizeNow(att)
		}
	})
}

// resizeNow queues an 'r' without the core's asking. Called with s.mu held.
func (s *session) resizeNow(att int) {
	e := s.at
	e.resized, e.alone, e.msec = true, false, wm.Msec()
	s.waitAttach(att)
	s.mouse = append(s.mouse, e)
	s.changed()
}

// drew is called after the program's draw messages: did it attach?
func (s *session) drew() {
	s.mu.Lock()
	waiting := !s.rsent.IsZero()
	s.mu.Unlock()
	if !waiting {
		return
	}
	n, now := s.attached()
	s.mu.Lock()
	defer s.mu.Unlock()
	if n == s.rcount || s.rsent.IsZero() {
		return
	}
	if s.rowed && !now {
		s.resizeNow(n)
	} else {
		s.rsent, s.rowed = time.Time{}, false
	}
}

func (s *session) kbdPump() {
	for {
		b, err := s.dev.rpc(mTrdkbd4)
		if err != nil || len(b) < 4 {
			s.died()
			return
		}
		s.mu.Lock()
		r := rune(binary.BigEndian.Uint32(b))
		switch r >> 24 { // core.c, Keydown
		case 1:
			s.keys = append(s.keys, r&0xFFFFFF)
			s.keyState('k')
		case 2: // not there: it went down in another window
			if i := slices.Index(s.keys, r&0xFFFFFF); i >= 0 {
				s.keys = slices.Delete(s.keys, i, i+1)
				s.keyState('K')
			}
		case 3:
			if len(s.keys) > 0 {
				s.keys = nil
				s.keyState('K')
			}
		case 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19: // Keymods
			s.putKbd(string([]rune{'b', '@' + r>>24 - 4, r & 0xFFFFFF}))
		default:
			if s.kbdopen {
				s.putKbd(string([]rune{'c', r}))
			} else {
				s.key(r)
			}
		}
		s.mu.Unlock()
	}
}

// keyState tells kbd's reader which keys are down. Called with s.mu held.
func (s *session) keyState(t rune) {
	m := []rune{t}
	for _, r := range s.keys {
		if !slices.Contains(m[1:], r) { // both shifts, say
			m = append(m, r)
		}
	}
	s.putKbd(string(m))
}

const maxKbd = 512

func (s *session) putKbd(m string) {
	if !s.kbdopen {
		return
	}
	if len(s.kbd) == maxKbd { // the next 'k' or 'K' has the whole state
		s.kbd = s.kbd[1:]
	}
	s.kbd = append(s.kbd, append([]byte(m), 0))
	s.changed()
}

// key takes a typed rune: as it is when raw, else into the line. There is
// no echo: see text.go.
func (s *session) key(r rune) {
	if len(s.typed) > 4096 || len(s.line) > 4096 {
		return
	}
	if s.raw > 0 {
		s.typed = append(s.typed, utf8.AppendRune(nil, r))
		s.changed()
		return
	}
	n := len(s.line)
	switch r {
	case 8: // backspace
		if n > 0 {
			s.line = s.line[:n-1]
		}
		return
	case 0x15: // ^U
		s.line = nil
		return
	case 0x17: // ^W
		for n > 0 && s.line[n-1] == ' ' {
			n--
		}
		for n > 0 && s.line[n-1] != ' ' {
			n--
		}
		s.line = s.line[:n]
		return
	case 4: // ^D
	default:
		if s.line = append(s.line, r); r != '\n' {
			return
		}
	}
	s.typed = append(s.typed, []byte(string(s.line)))
	s.line = nil
	s.changed()
}

func (s *session) setRaw(d int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.raw += d; s.raw == 1 && d == 1 && len(s.line) > 0 {
		s.typed = append(s.typed, []byte(string(s.line)))
		s.line = nil
		s.changed()
	}
}

// wait calls ready, with s.mu held, until it returns true.
func (s *session) wait(ctx context.Context, ready func() bool) error {
	for {
		s.mu.Lock()
		ok, dead, wake := ready(), s.dead, s.wake
		s.mu.Unlock()
		if ok {
			return nil
		}
		if dead {
			return errHungup
		}
		select {
		case <-wake:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// ---- files ----

// devFile is a file whose opens are handled by a function.
type devFile struct {
	name string
	perm uint32
	path uint64
	open func(mode uint8) (srv9p.Handle, error)
}

func (f *devFile) Stat() (proto.Dir, error) {
	return proto.Dir{Qid: proto.Qid{Path: f.path}, Mode: f.perm, Name: f.name,
		Uid: srv9p.Owner, Gid: srv9p.Owner, Muid: srv9p.Owner}, nil
}

func (f *devFile) Open(_ context.Context, mode uint8) (srv9p.Handle, error) {
	m := mode & 3
	if m != proto.OWRITE && f.perm&0400 == 0 || (m == proto.OWRITE || m == proto.ORDWR) && f.perm&0200 == 0 {
		return nil, srv9p.ErrPerm
	}
	return f.open(m)
}

// WStat allows what `>file` does.
func (f *devFile) WStat(d proto.Dir) error {
	nd := proto.NullDir()
	if d.Length == 0 && f.perm&0200 != 0 {
		d.Length = nd.Length
	}
	d.Atime, d.Mtime = nd.Atime, nd.Mtime
	if d != nd {
		return srv9p.ErrPerm
	}
	return nil
}

// devHandle is an open devFile. A read that a record doesn't fit in gets
// the rest of it next, so byte-at-a-time readers (sh's read) work.
type devHandle struct {
	mu    sync.Mutex
	rest  []byte
	read  func(ctx context.Context, n int, off int64) ([]byte, error)
	write func(p []byte) error
	close func()
}

func (h *devHandle) IsStream() {}

func (h *devHandle) Read(ctx context.Context, p []byte, off int64) (int, error) {
	if h.read == nil {
		return 0, srv9p.ErrPerm
	}
	h.mu.Lock()
	rest := h.rest
	h.rest = nil
	h.mu.Unlock()
	if len(rest) == 0 {
		var err error
		if rest, err = h.read(ctx, len(p), off); err != nil {
			return 0, err
		}
	}
	n := copy(p, rest)
	h.mu.Lock()
	h.rest = rest[n:]
	h.mu.Unlock()
	return n, nil
}

func (h *devHandle) Write(_ context.Context, p []byte, _ int64) (int, error) {
	if h.write == nil {
		return 0, srv9p.ErrPerm
	}
	if err := h.write(p); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (h *devHandle) Close() error {
	if h.close != nil {
		h.close()
	}
	return nil
}

// deviceFiles are window id's devices.
func deviceFiles(id int) []srv9p.Node {
	file := func(name string, perm uint32, open func(s *session, mode uint8) (*devHandle, error)) srv9p.Node {
		return &devFile{name: name, perm: perm, path: srv9p.NewPath(), open: func(mode uint8) (srv9p.Handle, error) {
			s, err := openSession(id, false)
			if err != nil {
				return nil, err
			}
			h, err := open(s, mode)
			if err != nil {
				s.release()
				return nil, err
			}
			if c := h.close; c != nil {
				h.close = func() { c(); s.release() }
			} else {
				h.close = s.release
			}
			return h, nil
		}}
	}
	return []srv9p.Node{
		file("mouse", 0600, openMouse),
		// writing takes no session: that would cover the terminal
		&devFile{name: "cons", perm: 0600, path: srv9p.NewPath(), open: func(mode uint8) (srv9p.Handle, error) {
			h := &devHandle{}
			if mode&3 != proto.OWRITE {
				s, err := openSession(id, false)
				if err != nil {
					return nil, err
				}
				h = openCons(s, mode)
				h.close = s.release
			}
			if mode&3 == proto.OWRITE || mode&3 == proto.ORDWR {
				h.write = func(p []byte) error { return writeCons(id, p) }
			}
			return h, nil
		}},
		&srv9p.TextFile{Name: "text", Perm: 0400, Get: func() (string, error) { return windowText(id) }},
		file("consctl", 0200, openConsctl),
		&devFile{name: "kbd", perm: 0400, path: srv9p.NewPath(), open: func(uint8) (srv9p.Handle, error) {
			return openKbd(id)
		}},
		file("cursor", 0600, openCursor), // libdraw opens it to read too
		&srv9p.TextFile{Name: "winname", Perm: 0400, Get: func() (string, error) {
			sessMu.Lock()
			defer sessMu.Unlock()
			st := sessions[id]
			if len(st) == 0 {
				return "", errors.New("window has no draw client")
			}
			s := st[len(st)-1]
			s.mu.Lock()
			defer s.mu.Unlock()
			return s.winname, nil
		}},
		&devFile{name: "window", perm: 0600, path: srv9p.NewPath(), open: func(mode uint8) (srv9p.Handle, error) {
			return openWindow(id, mode)
		}},
		file("shm", 0600, openShm),
		&drawDir{win: id, path: srv9p.NewPath(), newpath: srv9p.NewPath()},
	}
}

func openMouse(s *session, mode uint8) (*devHandle, error) {
	if mode == proto.OWRITE {
		// rio refuses this one too, but on Linux a write waits for a read of
		// the same open file, so programs open it again to move the pointer
		return &devHandle{write: s.moveMouse}, nil
	}
	att, now := s.attached()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.mouseopen {
		return nil, errInUse
	}
	// what happened before isn't for this program
	s.mouseopen, s.wantmouse, s.mouse, s.lastb = true, true, nil, 0
	s.rsent, s.rowed = time.Time{}, false
	if att > 0 && !now { // but this is: it was resized between its getwindow and here
		s.resizeNow(att)
	}
	return &devHandle{
		close: func() {
			s.mu.Lock()
			s.mouseopen, s.wantmouse, s.mouse = false, false, nil
			s.mu.Unlock()
		},
		read: func(ctx context.Context, _ int, _ int64) ([]byte, error) {
			var e mouseEvent
			err := s.wait(ctx, func() bool {
				if len(s.mouse) == 0 {
					return false
				}
				e, s.mouse = s.mouse[0], s.mouse[1:]
				s.lastb = e.b
				return true
			})
			if err != nil {
				return nil, err
			}
			t := 'm'
			if e.resized {
				t = 'r'
			}
			return fmt.Appendf(nil, "%c%11d %11d %11d %11d ", t, e.x, e.y, e.b, e.msec), nil
		},
		write: s.moveMouse,
	}, nil
}

const maxWarps = 64

func (s *session) moveMouse(p []byte) error {
	var x, y int32
	if _, err := fmt.Sscan(strings.TrimPrefix(string(p), "m"), &x, &y); err != nil {
		return errors.New("bad mouse message (want: m x y)")
	}
	w := [2]int32{x, y}
	s.mu.Lock()
	if len(s.warps) == maxWarps { // no record came: the pointer was there already, say
		s.warps = s.warps[1:]
	}
	s.warps = append(s.warps, w)
	s.mu.Unlock()
	_, err := wm.Request(fmt.Sprintf("warp %d %d %d", s.win, x, y))
	if err != nil {
		s.mu.Lock()
		if i := slices.Index(s.warps, w); i >= 0 {
			s.warps = slices.Delete(s.warps, i, i+1)
		}
		s.mu.Unlock()
	}
	return err
}

func openCons(s *session, _ uint8) *devHandle {
	return &devHandle{read: func(ctx context.Context, n int, _ int64) ([]byte, error) {
		var b []byte
		err := s.wait(ctx, func() bool {
			if len(s.typed) == 0 || s.holding > 0 {
				return false
			}
			b, s.typed = s.typed[0], s.typed[1:]
			for s.raw > 0 && len(s.typed) > 0 && len(b)+len(s.typed[0]) <= n {
				b, s.typed = append(b, s.typed[0]...), s.typed[1:]
			}
			return true
		})
		return b, err
	}}
}

func openKbd(id int) (srv9p.Handle, error) {
	s, err := openSession(id, false)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	busy := s.kbdopen
	s.kbdopen = true
	s.mu.Unlock()
	if busy {
		s.release()
		return nil, errInUse
	}
	return &devHandle{
		read: func(ctx context.Context, _ int, _ int64) ([]byte, error) {
			var b []byte
			err := s.wait(ctx, func() bool {
				if len(s.kbd) == 0 {
					return false
				}
				b, s.kbd = s.kbd[0], s.kbd[1:]
				return true
			})
			return b, err
		},
		close: func() {
			s.mu.Lock()
			s.kbdopen, s.kbd = false, nil
			s.mu.Unlock()
			s.release()
		},
	}, nil
}

func openConsctl(s *session, _ uint8) (*devHandle, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctlopen {
		return nil, errInUse
	}
	s.ctlopen = true
	var mu sync.Mutex
	raws := 0 // ours of s.raw; both nest, as in 9front
	set := func(d int) {
		if raws+d >= 0 {
			raws += d
			s.setRaw(d)
		}
	}
	hold := func(d int) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.holding = max(0, s.holding+d)
		s.changed()
	}
	const all = -1 << 30
	return &devHandle{
		write: func(p []byte) error {
			mu.Lock()
			defer mu.Unlock()
			m := string(p)
			switch {
			case strings.HasPrefix(m, "holdon"):
				hold(1)
			case strings.HasPrefix(m, "holdoff"):
				hold(-1)
			case strings.HasPrefix(m, "rawon"):
				hold(all)
				set(1)
			case strings.HasPrefix(m, "rawoff"):
				set(-1)
			default:
				return errors.New("unknown control message")
			}
			return nil
		},
		close: func() {
			mu.Lock()
			defer mu.Unlock()
			hold(all)
			set(-raws)
			s.mu.Lock()
			s.ctlopen = false
			s.mu.Unlock()
		},
	}, nil
}

func openCursor(s *session, mode uint8) (*devHandle, error) {
	arrow := append(make([]byte, 72), 1)
	h := &devHandle{read: func(context.Context, int, int64) ([]byte, error) {
		return nil, errors.New("cursor read not implemented")
	}}
	if mode == proto.OREAD {
		return h, nil
	}
	h.close = func() { s.dev.rpc(mTcursor, arrow) }
	h.write = func(p []byte) error {
		m := make([]byte, 73)
		if len(p) < 72 {
			m[72] = 1 // the arrow
		} else {
			for i := 0; i < 8; i += 4 { // ours is little-endian, the protocol big
				binary.BigEndian.PutUint32(m[i:], binary.LittleEndian.Uint32(p[i:]))
			}
			copy(m[8:], p[8:72])
		}
		_, err := s.dev.rpc(mTcursor, m)
		return err
	}
	return h, nil
}

// ---- shm ----

// shmShown takes the core's "shown WINDOW SESSION SEQ".
func shmShown(f []string) {
	if len(f) != 3 {
		return
	}
	win, _ := strconv.Atoi(f[0])
	id, _ := strconv.Atoi(f[1])
	seq, _ := strconv.ParseUint(f[2], 10, 32)
	sessMu.Lock()
	defer sessMu.Unlock()
	for _, s := range sessions[win] {
		if s.id == id {
			s.mu.Lock()
			s.shown = uint32(seq)
			s.changed()
			s.mu.Unlock()
		}
	}
}

const shmTimeout = 100 * time.Millisecond

func openShm(s *session, _ uint8) (*devHandle, error) {
	req := func(m string) (string, error) {
		return wm.Request(fmt.Sprintf("shm %d %d %s", s.win, s.id, m))
	}
	// with s.mu held:
	var last, told uint32 // our last show; the last one a read told of
	first := true
	kbd := false // it has the keyboard, by its sockets
	var awake atomic.Bool
	h := &devHandle{}
	command := func(line string) error {
		f := strings.Fields(line)
		for i, a := range f[1:] {
			_, err := strconv.ParseInt(a, 10, 32)
			if err != nil && f[0] == "dmabuf" && i >= 4 { // modifiers are large
				_, err = strconv.ParseUint(a, 10, 64)
			}
			if err != nil {
				return errors.New("bad number in shm message")
			}
		}
		switch {
		case f[0] == "buf" && len(f) == 6:
			m, err := openMemfd(f[1], f[2])
			if err != nil {
				return err
			}
			defer m.Close()
			if _, err = req(fmt.Sprintf("buf %d %s", m.Fd(), strings.Join(f[3:], " "))); err != nil {
				return err
			}
			s.mu.Lock()
			s.shmOwner = h
			s.mu.Unlock()
			return nil
		case f[0] == "dmabuf" && len(f) >= 11 && len(f) <= 20 && len(f)%3 == 2:
			m := fmt.Sprintf("dmabuf %s %s", f[1], strings.Join(f[3:8], " "))
			for i := 8; i < len(f); i += 3 {
				b, err := openDmabuf(f[2], f[i])
				if err != nil {
					return err
				}
				defer b.Close()
				m += fmt.Sprintf(" %d %s %s", b.Fd(), f[i+1], f[i+2])
			}
			if _, err := req(m); err != nil {
				return err
			}
			s.mu.Lock()
			s.shmOwner = h
			s.mu.Unlock()
			return nil
		case f[0] == "sock" && len(f) == 4:
			ev, err := openSock(f[1], f[2])
			if err != nil {
				return err
			}
			defer ev.Close()
			pic, err := openSock(f[1], f[3])
			if err != nil {
				return err
			}
			defer pic.Close()
			s.mu.Lock()
			busy := s.kbdopen && !kbd
			if !busy {
				kbd, s.kbdopen = true, true
			}
			s.mu.Unlock()
			if busy {
				return errInUse
			}
			if _, err = req(fmt.Sprintf("sock %d %d", ev.Fd(), pic.Fd())); err != nil {
				return err
			}
			s.mu.Lock()
			s.shmOwner = h
			s.mu.Unlock()
			return nil
		case f[0] == "awake" && len(f) == 2: // a film: until 0, or h closes
			awake.Store(f[1] != "0")
			_, err := req("awake " + f[1])
			return err
		case (f[0] == "alpha" || f[0] == "mods") && len(f) == 2:
			_, err := req(f[0] + " " + f[1])
			return err
		case f[0] == "show" && (len(f) == 1 || len(f) == 2 || len(f) == 5):
			r, err := req(strings.Join(f, " "))
			if err != nil {
				return err
			}
			seq, _ := strconv.ParseUint(r, 10, 32)
			s.mu.Lock()
			last = uint32(seq)
			s.changed()
			s.mu.Unlock()
			return nil
		}
		return errors.New("bad shm message (want: buf pid fd width height stride, show [minx miny maxx maxy], dmabuf slot pid ..., show slot, sock pid fd fd, awake 0|1, alpha 0|1, or mods 0|1)")
	}
	*h = devHandle{
		write: func(p []byte) error {
			for line := range strings.Lines(string(p)) {
				if strings.TrimSpace(line) == "" {
					continue
				}
				if err := command(line); err != nil {
					return err
				}
			}
			return nil
		},
		read: func(ctx context.Context, _ int, _ int64) ([]byte, error) {
			// something to tell of, then that it is on the screen
			err := s.wait(ctx, func() bool { return first || last != told })
			if err != nil {
				return nil, err
			}
			tctx, cancel := context.WithTimeout(ctx, shmTimeout)
			defer cancel()
			err = s.wait(tctx, func() bool {
				if !first && int32(s.shown-last) < 0 {
					return false
				}
				first, told = false, last
				return true
			})
			if err != nil && (ctx.Err() != nil || tctx.Err() == nil) {
				return nil, err
			}
			if err != nil {
				s.mu.Lock()
				told = last
				s.mu.Unlock()
			}
			r, err := req("size")
			if err != nil {
				return nil, err
			}
			var w, h int
			fmt.Sscan(r, &w, &h)
			return fmt.Appendf(nil, "%11d %11d %11d ", w, h, wm.Msec()), nil
		},
		close: func() {
			s.mu.Lock()
			mine := s.shmOwner == h
			s.mu.Unlock()
			if mine {
				req("drop")
			}
			s.mu.Lock()
			if kbd {
				s.kbdopen = false
			}
			s.mu.Unlock()
			if awake.Load() {
				req("awake 0")
			}
		},
	}
	return h, nil
}

// openMemfd opens another process's memfd, and nothing else: opening some
// files does things. The kernel allows it for our own user's processes.
func openMemfd(pid, fd string) (*os.File, error) {
	path := "/proc/" + pid + "/fd/" + fd
	l, err := os.Readlink(path)
	if err != nil {
		return nil, errors.New("no such buffer on this machine")
	}
	if !strings.HasPrefix(l, "/memfd:") {
		return nil, errors.New("buffer is not a memfd")
	}
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOCTTY, 0)
}

// openDmabuf takes another process's dmabuf, openSock its socket.
func openDmabuf(pid, fd string) (*os.File, error) { return takeFile(pid, fd, "/dmabuf:", "dmabuf") }
func openSock(pid, fd string) (*os.File, error)   { return takeFile(pid, fd, "socket:[", "socket") }

// takeFile takes a descriptor that /proc shows as prefix... These can't be
// opened through /proc; the kernel lets us have a descriptor of a process we
// could debug: our own user's, unless Yama forbids it (then only of our
// descendants).
func takeFile(pid, fd, prefix, what string) (*os.File, error) {
	const sysPidfdOpen, sysPidfdGetfd = 434, 438 // on every architecture but alpha
	p, _ := strconv.Atoi(pid)
	n, _ := strconv.Atoi(fd)
	l, err := os.Readlink("/proc/" + strconv.Itoa(p) + "/fd/" + strconv.Itoa(n))
	if err != nil || !strings.HasPrefix(l, prefix) {
		return nil, errors.New("no such " + what + " on this machine")
	}
	pfd, _, e := syscall.Syscall(sysPidfdOpen, uintptr(p), 0, 0)
	if e != 0 {
		return nil, fmt.Errorf("pidfd_open: %w", e)
	}
	defer syscall.Close(int(pfd))
	b, _, e := syscall.Syscall(sysPidfdGetfd, pfd, uintptr(n), 0)
	if e != 0 {
		return nil, fmt.Errorf("pidfd_getfd: %w", e)
	}
	f := os.NewFile(b, what)
	// it may be another file by now
	if l, err = os.Readlink("/proc/self/fd/" + strconv.Itoa(int(b))); err != nil || !strings.HasPrefix(l, prefix) {
		f.Close()
		return nil, errors.New("not a " + what)
	}
	return f, nil
}

// ---- draw/ ----

type drawDir struct {
	win           int
	path, newpath uint64
}

func dirStat(name string, path uint64) (proto.Dir, error) {
	return proto.Dir{Qid: proto.Qid{Type: proto.QTDIR, Path: path}, Mode: proto.DMDIR | 0500,
		Name: name, Uid: srv9p.Owner, Gid: srv9p.Owner, Muid: srv9p.Owner}, nil
}

func (d *drawDir) Stat() (proto.Dir, error) { return dirStat("draw", d.path) }

func (d *drawDir) List() ([]srv9p.Node, error) {
	l := []srv9p.Node{d.newFile()}
	sessMu.Lock()
	defer sessMu.Unlock()
	for _, s := range sessions[d.win] {
		if s.drawn {
			l = append(l, &drawClient{s})
		}
	}
	return l, nil
}

func (d *drawDir) Walk(name string) (srv9p.Node, error) {
	if name == "new" {
		return d.newFile(), nil
	}
	sessMu.Lock()
	defer sessMu.Unlock()
	for _, s := range sessions[d.win] {
		if s.drawn && strconv.Itoa(s.id) == name {
			return &drawClient{s}, nil
		}
	}
	return nil, srv9p.ErrNotFound
}

// newFile: opening it makes a draw client and opens its ctl.
func (d *drawDir) newFile() srv9p.Node {
	return &devFile{name: "new", perm: 0600, path: d.newpath, open: func(uint8) (srv9p.Handle, error) {
		s, err := openSession(d.win, true)
		if err != nil {
			return nil, err
		}
		return s.ctlHandle(), nil
	}}
}

type drawClient struct{ s *session }

func (c *drawClient) Stat() (proto.Dir, error) { return dirStat(strconv.Itoa(c.s.id), c.s.paths[0]) }

func (c *drawClient) List() ([]srv9p.Node, error) {
	s := c.s
	file := func(name string, perm uint32, path uint64, h func() *devHandle) srv9p.Node {
		return &devFile{name: name, perm: perm, path: path, open: func(uint8) (srv9p.Handle, error) {
			s.hold()
			return h(), nil
		}}
	}
	return []srv9p.Node{
		file("ctl", 0600, s.paths[1], s.ctlHandle),
		file("data", 0600, s.paths[2], func() *devHandle {
			return &devHandle{
				read: func(_ context.Context, n int, _ int64) ([]byte, error) { return s.dev.drawRead(n) },
				write: func(p []byte) error {
					err := s.dev.draw(p)
					s.drew()
					return err
				},
				close: s.release,
			}
		}),
		file("refresh", 0400, s.paths[3], func() *devHandle {
			return &devHandle{ // windows keep their pixels: nothing to say
				read: func(ctx context.Context, _ int, _ int64) ([]byte, error) {
					return nil, s.wait(ctx, func() bool { return false })
				},
				close: s.release,
			}
		}),
	}, nil
}

func (c *drawClient) Walk(name string) (srv9p.Node, error) {
	l, _ := c.List()
	for _, n := range l {
		if n.(*devFile).name == name {
			return n, nil
		}
	}
	return nil, srv9p.ErrNotFound
}

// ctlHandle reads as 12 numbers about the image last named with 'n', at
// first the window's: client id, image id, channels, repl, r, clipr.
func (s *session) ctlHandle() *devHandle {
	return &devHandle{
		read: func(_ context.Context, _ int, off int64) ([]byte, error) {
			s.ioMu.Lock()
			defer s.ioMu.Unlock()
			err := s.dev.draw([]byte{'I'})
			if err == errHungup {
				return nil, err
			}
			if err != nil {
				return nil, nil // told already
			}
			b, err := s.dev.drawRead(12 * 12)
			if err == nil && len(b) >= 12 {
				copy(b, fmt.Sprintf("%11d ", s.id))
			}
			return b, err
		},
		close: s.release,
	}
}

// ---- window, screen: images ----

const imgHeader = 5 * 12

// readImage is the image(6) of window id, or of the whole screen (0).
func readImage(id int) (string, error) {
	f, err := os.CreateTemp(os.Getenv("XDG_RUNTIME_DIR"), "p9wm-image")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if _, err := wm.Request(fmt.Sprintf("image %d %s", id, f.Name())); err != nil {
		return "", err
	}
	b, err := os.ReadFile(f.Name())
	return string(b), err
}

// screenQOI is the whole screen as a .qoi file.
func screenQOI() (string, error) {
	img, err := readImage(0)
	if err != nil {
		return "", err
	}
	var kind string
	var r [4]int
	if _, err := fmt.Sscan(img[:min(len(img), imgHeader)], &kind, &r[0], &r[1], &r[2], &r[3]); err != nil {
		return "", err
	}
	w, h := r[2]-r[0], r[3]-r[1]
	if kind != "x8r8g8b8" || w <= 0 || h <= 0 || len(img) < imgHeader+4*w*h {
		return "", errors.New("no picture of the screen")
	}
	return string(qoi.File([]byte(img[imgHeader:]), w, h)), nil
}

func openWindow(id int, mode uint8) (srv9p.Handle, error) {
	h := &devHandle{}
	if mode != proto.OWRITE {
		img, err := readImage(id)
		if err != nil {
			return nil, err
		}
		h.read = func(_ context.Context, n int, off int64) ([]byte, error) {
			if off >= int64(len(img)) {
				return nil, nil
			}
			return []byte(img[off:min(int64(len(img)), off+int64(n))]), nil
		}
	}
	if mode != proto.OREAD {
		s, err := openSession(id, false)
		if err != nil {
			return nil, err
		}
		w := &imageWriter{s: s}
		h.write = w.write
		h.close = func() { w.drop(); s.release() }
	}
	return h, nil
}

// imageWriter loads images into the window as they are written.
type imageWriter struct {
	mu   sync.Mutex
	s    *session
	buf  []byte
	id   uint32 // the image being loaded; 0: a header comes next
	r    [4]int
	y    int          // next row
	line int          // bytes in one
	qoi  *qoi.Decoder // for that kind
	jpeg bool         // it is one, not yet decoded
	pix  []byte       // what these made of buf, not yet loaded; nil: buf is the pixels
}

func le32(b []byte, v ...int) []byte {
	for _, x := range v {
		b = binary.LittleEndian.AppendUint32(b, uint32(x))
	}
	return b
}

// strtochan parses "x8r8g8b8" and the like: draw(3)'s number, and depth.
func strtochan(s string) (uint32, int) {
	var c uint32
	depth, n := 0, 0
	for i := 0; i+1 < len(s); i += 2 {
		t := strings.IndexByte("rgbkamx", s[i])
		b := int(s[i+1] - '0')
		if t < 0 || b < 1 || b > 8 || n == 4 {
			return 0, 0
		}
		c = c<<8 | uint32(t)<<4 | uint32(b)
		depth += b
		n++
	}
	if len(s)%2 != 0 || depth == 0 || depth > 32 || depth > 8 && depth%8 != 0 || depth < 8 && 8%depth != 0 {
		return 0, 0
	}
	return c, depth
}

func (w *imageWriter) write(p []byte) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf = append(w.buf, p...)
	for {
		if w.id == 0 {
			if len(w.buf) < imgHeader {
				return nil
			}
			if err := w.header(string(w.buf[:imgHeader])); err != nil {
				w.buf = nil
				return err
			}
			w.buf = w.buf[imgHeader:]
		}
		if w.jpeg {
			n := 12
			if len(w.buf) >= n {
				l, err := strconv.Atoi(strings.TrimSpace(string(w.buf[:n])))
				if err != nil || l <= 0 || l > 64<<20 {
					w.buf = nil
					return errors.New("bad length of a jpeg")
				}
				n += l
			}
			if len(w.buf) < n || n == 12 {
				return nil
			}
			var err error
			if w.pix, err = photo.Decode(w.buf[12:n], w.r[2]-w.r[0], w.r[3]-w.r[1]); err != nil {
				w.buf = nil
				return err
			}
			w.buf = w.buf[n:]
			w.jpeg = false
		}
		from := &w.buf
		if w.pix != nil {
			from = &w.pix
		}
		if w.qoi != nil {
			var n int
			w.pix, n = w.qoi.Decode(w.pix, w.buf, min(w.r[3]-w.y, max(1, 1<<20/w.line))*w.line)
			w.buf = w.buf[n:]
			from = &w.pix
		}
		rows := min(len(*from)/w.line, w.r[3]-w.y, max(1, 1<<20/w.line))
		if rows == 0 {
			return nil
		}
		m := le32(append(make([]byte, 0, 21+rows*w.line), 'y'), int(w.id), w.r[0], w.y, w.r[2], w.y+rows)
		if err := w.s.dev.draw(append(m, (*from)[:rows*w.line]...)); err != nil {
			w.buf = nil
			return err
		}
		if w.pix != nil {
			w.pix = append(w.pix[:0], w.pix[rows*w.line:]...)
		} else {
			w.buf = w.buf[rows*w.line:]
		}
		if w.y += rows; w.y == w.r[3] {
			err := w.show()
			if err == nil && w.qoi != nil {
				err = w.qoi.End()
			}
			if err != nil {
				w.buf = nil
				return err
			}
		}
	}
}

func (w *imageWriter) header(h string) error {
	bad := errors.New("bad image header (want: channels minx miny maxx maxy, uncompressed)")
	f := strings.Fields(h)
	if len(f) != 5 {
		return bad
	}
	w.qoi, w.jpeg, w.pix = nil, false, nil
	switch f[0] {
	case "qoi":
		w.qoi = qoi.NewDecoder()
		f[0] = "x8r8g8b8"
	case "jpeg":
		w.jpeg = true
		f[0] = "x8r8g8b8"
	}
	ch, depth := strtochan(f[0])
	if depth == 0 {
		return bad
	}
	for i := range w.r {
		v, err := strconv.Atoi(f[i+1])
		if err != nil || v < -1<<20 || v > 1<<20 {
			return bad
		}
		w.r[i] = v
	}
	r := w.r
	if r[2] <= r[0] || r[3] <= r[1] || r[2]-r[0] > 16384 || r[3]-r[1] > 16384 {
		return bad
	}
	// rows start on a byte that holds x, counted from 0 as draw(3) does
	w.line = (r[2]*depth+7)>>3 - (r[0]*depth)>>3
	w.y = r[1]

	s := w.s
	s.imgMu.Lock()
	defer s.imgMu.Unlock()
	var m []byte
	if !s.mask { // opaque, 1x1, repeated
		m = alloc(m, maskID, 0x31, 1, [4]int{0, 0, 1, 1}, [4]int{-1 << 29, -1 << 29, 1 << 29, 1 << 29}, 0xFFFFFFFF)
	}
	m = alloc(m, s.nextimg, ch, 0, r, r, 0xFFFFFFFF)
	if err := s.dev.draw(m); err != nil {
		return err
	}
	s.mask = true
	w.id = s.nextimg
	s.nextimg++
	return nil
}

const maskID = 0x70000000

func alloc(m []byte, id, ch uint32, repl byte, r, clipr [4]int, color uint32) []byte {
	m = le32(append(m, 'b'), int(id), 0)
	m = le32(append(m, 0), int(ch))
	m = append(m, repl)
	m = le32(le32(m, r[:]...), clipr[:]...)
	return le32(m, int(color))
}

// show draws the finished image and frees it.
func (w *imageWriter) show() error {
	r := w.r
	m := le32([]byte{'O', 10, 'd'}, 0, int(w.id), maskID) // op S: replace, alpha too
	m = le32(m, r[0], r[1], r[2], r[3], r[0], r[1], 0, 0)
	m = le32(append(m, 'f'), int(w.id))
	w.id = 0
	return w.s.dev.draw(append(m, 'v'))
}

func (w *imageWriter) drop() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.id != 0 {
		w.s.dev.draw(le32([]byte{'f'}, int(w.id)))
		w.id = 0
	}
}
