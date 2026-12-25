//go:build cgo

package main

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"plan9linux/9p/proto"
	"plan9linux/9p/srv9p"
	"plan9linux/gui/p9wm/wm"
)

// rio(4)'s wctl messages, and the files that go with them. Our own short
// forms ("move x y", "resize minx miny maxx maxy", "full [0|1]", "show") work
// in the same places.

type rect struct{ x0, y0, x1, y1 int }

type wctlMsg struct {
	cmd      string
	r        rect
	placed   bool // a rectangle was asked for
	id, pid  int
	hide     bool
	cd, rest string
}

var wctlCmds = []string{"new", "resize", "move", "scroll", "noscroll", "set",
	"top", "bottom", "current", "hide", "unhide", "delete"}

// what takes a number, or changes one by it with a sign
var wctlNums = []string{"-dx", "-dy", "-id", "-maxx", "-maxy", "-minx", "-miny", "-pid"}

var (
	errWctlCmd   = errors.New("unrecognized wctl command")
	errWctlParam = errors.New("missing or bad wctl parameter")
	errWctlExtra = errors.New("extraneous text in wctl message")
	errInUse     = &srv9p.Error{Plan9: "file in use", Errno: syscall.EBUSY}
)

// word cuts the first word of s off.
func word(s string) (string, string) {
	s = strings.TrimLeft(s, " \t\n")
	if i := strings.IndexAny(s, " \t\n"); i >= 0 {
		return s[:i], s[i:]
	}
	return s, ""
}

// quoted is word, or a string in rc's quotes: 'a b', where a doubled quote is one.
func quoted(s string) (string, string) {
	s = strings.TrimLeft(s, " \t\n")
	if !strings.HasPrefix(s, "'") {
		return word(s)
	}
	var w strings.Builder
	for i := 1; i < len(s); i++ {
		if s[i] == '\'' {
			if i+1 == len(s) || s[i+1] != '\'' {
				return w.String(), s[i+1:]
			}
			i++
		}
		w.WriteByte(s[i])
	}
	return "", "" // no end
}

// number reads one, perhaps in %R's square brackets. sign is 0 without one.
func number(s string) (n, sign int, rest string, err error) {
	w, rest := word(s)
	for w == "[" { // "[ 10 20 ]"
		w, rest = word(rest)
	}
	w = strings.Trim(w, "[]")
	n, err = strconv.Atoi(w)
	if err != nil || n < -1<<20 || n > 1<<30 {
		return 0, 0, s, errWctlParam
	}
	switch w[0] {
	case '-':
		return -n, -1, rest, nil
	case '+':
		return n, 1, rest, nil
	}
	return n, 0, rest, nil
}

func signed(sign, neg, abs, pos int) int {
	switch {
	case sign < 0:
		return neg
	case sign > 0:
		return pos
	}
	return abs
}

// parseWctl reads a message for a window at r, on a screen, as rio does:
// parameters apply in order, and what follows new's is its command.
func parseWctl(s string, r, screen rect) (wctlMsg, error) {
	m := wctlMsg{}
	w, s := word(s)
	if !slices.Contains(wctlCmds, w) {
		return m, errWctlCmd
	}
	m.cmd = w
	if m.cmd == "new" { // rio's size; without -r and the like the policy decides
		r = rect{32, 32, 32 + min(600, screen.x1-screen.x0), 32 + min(400, screen.y1-screen.y0)}
	}
	for {
		p, rest := word(s)
		switch p {
		case "-hide":
			m.hide = true
			s = rest
			continue
		case "-scroll", "-noscroll": // the terminal's business here
			s = rest
			continue
		case "-cd":
			if m.cd, s = quoted(rest); m.cd == "" {
				return m, errWctlParam
			}
			continue
		case "-r":
			for _, v := range []*int{&r.x0, &r.y0, &r.x1, &r.y1} {
				n, sign, more, err := number(rest)
				if err != nil {
					return m, err
				}
				if sign < 0 {
					n = -n
				}
				*v, rest = n, more
			}
			m.placed = true
			s = strings.TrimLeft(rest, " \t]")
			continue
		}
		if !slices.Contains(wctlNums, p) {
			break
		}
		n, sign, more, err := number(rest)
		if err != nil {
			return m, err
		}
		s = more
		switch p {
		case "-minx":
			r.x0 = signed(sign, r.x0-n, n, r.x0+n)
		case "-miny":
			r.y0 = signed(sign, r.y0-n, n, r.y0+n)
		case "-maxx":
			r.x1 = signed(sign, r.x1-n, n, r.x1+n)
		case "-maxy":
			r.y1 = signed(sign, r.y1-n, n, r.y1+n)
		case "-dx":
			r.x1 = signed(sign, r.x1-n, r.x0+n, r.x1+n)
		case "-dy":
			r.y1 = signed(sign, r.y1-n, r.y0+n, r.y1+n)
		case "-id":
			m.id = n
			continue
		case "-pid":
			m.pid = n
			continue
		}
		m.placed = true
	}
	m.rest = strings.TrimSpace(s)
	if m.cmd != "new" && m.rest != "" {
		return m, errWctlExtra
	}
	m.r = r
	return m, nil
}

// shift moves lo to hi into min to max.
func shift(lo, hi *int, min, max int) {
	if *lo < min {
		*hi += min - *lo
		*lo = min
	}
	if *hi > max {
		*lo += max - *hi
		*hi = max
	}
}

func (r rect) on(screen rect) rect {
	shift(&r.x0, &r.x1, screen.x0, screen.x1)
	shift(&r.y0, &r.y1, screen.y0, screen.y1)
	return r
}

func (r rect) String() string { return fmt.Sprintf("%d %d %d %d", r.x0, r.y0, r.x1, r.y1) }

func askRect(req string) (r rect, err error) {
	s, err := wm.Request(req)
	if err == nil {
		_, err = fmt.Sscan(s, &r.x0, &r.y0, &r.x1, &r.y1)
	}
	return r, err
}

// newArgs is the core's request for "new [parameters] [command]".
func newArgs(msg string) (req string, m wctlMsg, err error) {
	screen, err := askRect("info")
	if err != nil {
		return "", m, err
	}
	if m, err = parseWctl(msg, rect{}, screen); err != nil {
		return "", m, err
	}
	if m.cmd != "new" {
		return "", m, errWctlCmd
	}
	if m.placed {
		return "new " + m.r.on(screen).String(), m, nil
	}
	return "new", m, nil
}

// short: a message in our own form, not rio's.
func short(f []string) bool {
	switch f[0] {
	case "full", "show", "keys", "drag", "focus":
		return true
	case "move", "resize":
		return len(f) > 1 && !strings.HasPrefix(f[1], "-") || len(f) > 1 && isNumber(f[1])
	}
	return false
}

func isNumber(s string) bool { _, err := strconv.Atoi(s); return err == nil }

// windowCtl does message msg to window id. Each command goes to do, which
// may refuse it; may says whether -id may name a window, and making one is
// create's.
func windowCtl(id int, msg string, do func(id int, m string) error, may func(int) bool, create func(string) error) error {
	f := strings.Fields(msg)
	if len(f) == 0 {
		return errWctlCmd
	}
	if id != 0 && short(f) {
		return do(id, strings.Join(f, " "))
	}
	if f[0] == "new" {
		return create(msg)
	}
	screen, err := askRect("info")
	if err != nil {
		return err
	}
	r := rect{}
	if id != 0 {
		if r, err = askRect(fmt.Sprintf("wread %d", id)); err != nil {
			return err
		}
	}
	m, err := parseWctl(msg, r, screen)
	if err != nil {
		return err
	}
	if m.id != 0 && m.id != id {
		none := errors.New("no such window id")
		if !may(m.id) {
			return none
		}
		// as rio: relative numbers were of the window written to
		id = m.id
		if r, err = askRect(fmt.Sprintf("wread %d", id)); err != nil {
			return none
		}
	}
	if id == 0 {
		return errors.New("command needs to be run within a window")
	}
	switch m.cmd {
	case "hide", "unhide":
		s, err := wm.Request(fmt.Sprintf("wread %d", id))
		if err != nil {
			return err
		}
		if hidden := strings.Contains(s, "hidden"); hidden && m.cmd == "hide" {
			return errors.New("window already hidden")
		} else if !hidden && m.cmd == "unhide" {
			return errors.New("window not hidden")
		}
	case "move":
		m.r.x1, m.r.y1 = m.r.x0+r.x1-r.x0, m.r.y0+r.y1-r.y0
		m.r = m.r.on(screen)
		return do(id, fmt.Sprintf("move %d %d", m.r.x0, m.r.y0))
	case "resize":
		return do(id, "resize "+m.r.on(screen).String())
	case "scroll", "noscroll", "set": // rio's own terminal; ours are programs
		return nil
	}
	return do(id, m.cmd)
}

// ---- wctl ----

// wctlFile is rio's: a read gives the rectangle and state, the next one
// waits for them to change. One reader at a time.
func wctlFile(id int, put func(string) error) srv9p.Node {
	var mu sync.Mutex
	busy := false
	return &devFile{name: "wctl", perm: 0600, path: srv9p.NewPath(), open: func(mode uint8) (srv9p.Handle, error) {
		h := &devHandle{}
		if mode != proto.OREAD {
			h.write = func(p []byte) error { return put(string(p)) }
		}
		if mode == proto.OWRITE {
			return h, nil
		}
		mu.Lock()
		defer mu.Unlock()
		if busy {
			return nil, errInUse
		}
		busy = true
		ev := subscribe(nil)
		last := ""
		h.read = func(ctx context.Context, n int, _ int64) ([]byte, error) {
			if n < 4*12 {
				return nil, errors.New("read count too small")
			}
			for {
				ev.drain()
				s, err := wm.Request(fmt.Sprintf("wread %d", id))
				if err != nil { // deleted
					return nil, nil
				}
				if s != last {
					last = s
					return []byte(s[:min(n, len(s))]), nil
				}
				if err := ev.wait(ctx); err != nil {
					return nil, err
				}
			}
		}
		h.close = func() {
			ev.Close()
			mu.Lock()
			busy = false
			mu.Unlock()
		}
		return h, nil
	}}
}

// noWindowWctl is wctl where there is no window (attach "none"): for new,
// and for others by -id.
func noWindowWctl() srv9p.Node {
	return &srv9p.TextFile{Name: "wctl", Perm: 0600,
		Get: func() (string, error) {
			r, err := askRect("info")
			return fmt.Sprintf("%11d %11d %11d %11d nowindow    nowindow    ", r.x0, r.y0, r.x1, r.y1), err
		},
		Put: wctl(0)}
}

// ---- wdir ----

var (
	wdirMu sync.Mutex
	wdirs  = map[int]string{}
)

// windowDir is what was last written to wdir, else where the window's first
// program is.
func windowDir(id int) (string, error) {
	wdirMu.Lock()
	d := wdirs[id]
	wdirMu.Unlock()
	if d != "" {
		return d, nil
	}
	l, err := programs(id)
	if err != nil {
		return "", err
	}
	for _, p := range l {
		if d, err := os.Readlink(fmt.Sprintf("/proc/%d/cwd", p.pid)); err == nil {
			return d, nil
		}
	}
	return os.Getwd()
}

func setWindowDir(id int, s string) error {
	s = strings.TrimSuffix(s, "\n")
	if s == "" {
		return nil
	}
	if s[0] != '/' {
		d, err := windowDir(id)
		if err != nil {
			return err
		}
		s = path.Join(d, s)
	}
	wdirMu.Lock()
	wdirs[id] = s
	wdirMu.Unlock()
	return nil
}

// ---- kbdin ----

// kbdinFile types what is written into the current window: for an on-screen
// keyboard. It is only in the session's own tree.
func kbdinFile() srv9p.Node {
	return &devFile{name: "kbdin", perm: 0200, path: srv9p.NewPath(), open: func(uint8) (srv9p.Handle, error) {
		return &devHandle{write: func(p []byte) error {
			return typeText(0, string(p))
		}}, nil
	}}
}

// typeFile types what is written into window id, whichever is current. As
// kbdin, it is only in the session's own tree.
func typeFile(id int) srv9p.Node {
	return &devFile{name: "type", perm: 0200, path: srv9p.NewPath(), open: func(uint8) (srv9p.Handle, error) {
		return &devHandle{write: func(p []byte) error {
			return typeText(id, string(p))
		}}, nil
	}}
}

// typeText types s into window id, or into the current one (0) with p9wm's
// key bindings. A program has room for some 85 keys that it hasn't read, and
// more would be lost: so a few at a time.
func typeText(id int, s string) error {
	r := []rune(strings.ReplaceAll(s, "\x00", ""))
	req, slow := "ctl key ", false
	if id != 0 {
		req = fmt.Sprintf("type %d ", id)
	}
	for len(r) > 0 {
		n := min(len(r), 25)
		if _, err := wm.Request(req + string(r[:n])); err != nil {
			return err
		}
		if r = r[n:]; len(r) == 0 || slow {
			continue
		}
		for end := time.Now().Add(3 * time.Second); !keysTaken(id); time.Sleep(time.Millisecond) {
			if time.Now().After(end) {
				slow = true // it doesn't read keys
				break
			}
		}
	}
	return nil
}

func keysTaken(id int) bool {
	if id == 0 {
		s, _ := readCtl() // the screen, and the current window
		f := strings.Fields(s)
		if len(f) == 5 {
			id, _ = strconv.Atoi(f[4])
		}
		if id == 0 {
			return true
		}
	}
	if s, err := wm.Request(fmt.Sprintf("typed %d", id)); err == nil && s == "0" {
		return false
	}
	sessMu.Lock()
	defer sessMu.Unlock()
	for _, s := range sessions[id] {
		s.mu.Lock()
		n := len(s.kbd)
		s.mu.Unlock()
		if n > 0 {
			return false
		}
	}
	return true
}

// pasteFile puts text into the terminal in window id at once, as pasted: with
// tabs and many lines a shell then takes it for one command. Without a kitty
// that listens it is typed.
func pasteFile(id int) srv9p.Node {
	return &srv9p.TextFile{Name: "paste", Perm: 0200, Put: func(s string) error {
		if locked, err := wm.Request("lock"); err != nil || locked != "0" {
			return errors.New("locked")
		}
		sock, w, err := findKitty(id)
		if err != nil {
			return typeText(id, s)
		}
		_, err = kittyAsk(sock, "send-text", map[string]any{"match": fmt.Sprintf("id:%d", w.ID),
			"data": "base64:" + base64.StdEncoding.EncodeToString([]byte(s)), "bracketed_paste": "auto"})
		return err
	}}
}

// ---- kbdtap ----

// kbdtap is 9front's: while it is open to read, what is typed for a Plan 9
// window goes there instead, as kbd's messages; what is written to it is
// typed. Input methods (ktrans) and programs with keys of their own use it.
// The session's own tree only. One reader, one writer.
var tap struct {
	sync.Mutex
	from, to bool
	msgs     chan []byte
}

const maxTap = 32 // as rio; what a reader doesn't take goes on to the window

func kbdtapFile() srv9p.Node {
	return &devFile{name: "kbdtap", perm: 0600, path: srv9p.NewPath(), open: func(mode uint8) (srv9p.Handle, error) {
		rd, wr := mode != proto.OWRITE, mode != proto.OREAD
		tap.Lock()
		defer tap.Unlock()
		if rd && tap.to || wr && tap.from {
			return nil, errInUse
		}
		h := &devHandle{}
		if rd {
			if _, err := wm.Request("tap 1"); err != nil {
				return nil, err
			}
			msgs := make(chan []byte, maxTap)
			tap.to, tap.msgs = true, msgs
			h.read = func(ctx context.Context, _ int, _ int64) ([]byte, error) {
				select {
				case b := <-msgs:
					return b, nil
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
		}
		if wr {
			tap.from = true
			h.write = tapWrite
		}
		h.close = func() {
			tap.Lock()
			defer tap.Unlock()
			if wr {
				tap.from = false
			}
			if rd {
				tap.to, tap.msgs = false, nil
				wm.Request("tap 0")
			}
		}
		return h, nil
	}}
}

// tapEvent is a message from the core: its type, then runes as numbers, or
// a window's id after z.
func tapEvent(f []string) {
	b := []byte(f[0])
	if f[0] == "z" {
		b = append(b, f[1]...)
	} else {
		for _, s := range f[1:] {
			r, _ := strconv.Atoi(s)
			b = utf8.AppendRune(b, rune(r))
		}
	}
	tap.Lock()
	msgs := tap.msgs
	tap.Unlock()
	select {
	case msgs <- append(b, 0): // never, if nil
	default:
		if f[0] != "z" {
			wm.Request("tapkey " + strings.Join(f, " "))
		}
	}
}

func tapWrite(p []byte) error {
	if len(p) < 2 {
		return errors.New("malformed key")
	}
	for _, m := range strings.Split(strings.TrimSuffix(string(p), "\x00"), "\x00") {
		if m == "" {
			return errors.New("null message type")
		}
		if m[0] != 'c' && m[0] != 'k' && m[0] != 'K' {
			continue // z: whose keys they were
		}
		req := "tapkey " + m[:1]
		for _, r := range m[1:] {
			req += fmt.Sprintf(" %d", r)
		}
		if _, err := wm.Request(req); err != nil {
			return err
		}
	}
	return nil
}
