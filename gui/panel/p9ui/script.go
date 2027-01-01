package main

import (
	"bufio"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"

	lua "github.com/yuin/gopher-lua"

	"plan9linux/9p/client9p"
	"plan9linux/9p/proto"
	scripts "plan9linux/gui/lua"
	"plan9linux/gui/panel"
)

//go:embed ui.lua
var library string

// host runs a script. It is a client of /wm's files like any other; ui.lua
// makes the functions the script sees from the few in here (sys).
type host struct {
	desk  *panel.Desk
	told  bool // of p9wm's events, or a file's
	font  map[string]*panel.Font
	image *client9p.Fid
	open  map[int]*client9p.Fid // each canvas's clone
	draw  map[int]*client9p.Fid
	busy  map[int]*sending // the last picture of each
	buf   []byte           // line's
	what  chan [2]string   // for ui.lua's dispatch
	win   map[int]bool     // which of open are windows
	timer int              // that are to come
}

func run(file string, args []string) error {
	var src []byte
	var err error
	if name, ok := strings.CutPrefix(file, ":"); ok {
		src, err = scripts.UI.ReadFile(name + ".lua")
	} else {
		src, err = os.ReadFile(file)
	}
	if err != nil {
		return err
	}
	h := &host{font: map[string]*panel.Font{}, open: map[int]*client9p.Fid{}, draw: map[int]*client9p.Fid{}, busy: map[int]*sending{}, win: map[int]bool{}, what: make(chan [2]string, 1000)}
	if h.desk, err = panel.Dial(nil); err != nil {
		return err
	}
	defer h.desk.Close()
	L := lua.NewState()
	defer L.Close()
	sys := L.NewTable()
	for name, f := range map[string]func(*lua.LState) (int, error){
		"clone": h.clone, "close": h.close, "picture": h.picture,
		"read": h.read, "write": h.write, "listen": h.listen, "after": h.after, "spawn": h.spawn,
		"follow": h.follow, "json": h.json, "width": h.width, "line": h.line, "lines": h.lines,
		"imagesize": h.imagesize, "shot": h.shot, "words": h.words, "icon": h.icon, "files": h.files,
	} {
		sys.RawSetString(name, L.NewFunction(func(L *lua.LState) int {
			n, err := f(L)
			if err != nil {
				L.RaiseError("%s", err.Error())
			}
			return n
		}))
	}
	arg := L.NewTable()
	arg.RawSetInt(0, lua.LString(file))
	for i, a := range args {
		arg.RawSetInt(i+1, lua.LString(a))
	}
	L.SetGlobal("arg", arg)
	for name, src := range map[string]string{"widgets": scripts.Widgets, "modules": scripts.Modules, "emoji": scripts.Emoji} { // for require
		f, err := L.Load(strings.NewReader(src), name+".lua")
		if err != nil {
			return err
		}
		L.SetField(L.GetField(L.GetGlobal("package"), "preload"), name, f)
	}
	lib, err := L.Load(strings.NewReader(library), "ui.lua")
	if err != nil {
		return err
	}
	L.Push(lib)
	L.Push(sys)
	if err := L.PCall(1, 1, nil); err != nil {
		return err
	}
	dispatch := L.CheckFunction(-1)
	L.Pop(1)
	call := func(a [2]string) error {
		return L.CallByParam(lua.P{Fn: dispatch, Protect: true}, lua.LString(a[0]), lua.LString(a[1]))
	}
	main, err := L.Load(strings.NewReader(string(src)), file)
	if err != nil {
		return err
	}
	L.Push(main)
	if err := L.PCall(0, 0, nil); err != nil {
		return err
	}
	// An error ends the script, and its panels with it: one that is broken
	// mustn't stay there with the keyboard.
	for len(h.open) > 0 || h.timer > 0 || h.told {
		if err := call([2]string{"draw"}); err != nil {
			return err
		}
		select {
		case a := <-h.what:
			for more := true; more; { // all there is, then draw once
				if a[0] == "timer" {
					h.timer--
				}
				if a[0] == "failed" {
					id, _ := strconv.Atoi(a[1])
					if err := h.sent(id); err != nil {
						return err
					}
				} else {
					id, _ := strconv.Atoi(a[0])
					byuser := a[1] == "gone" && h.win[id]
					if err := call(a); err != nil {
						return err
					}
					// its timers alone would go on for ever, unseen
					if byuser && len(h.open) == 0 && !h.told {
						return nil
					}
				}
				select {
				case a = <-h.what:
				default:
					more = false
				}
			}
		case <-h.desk.Done():
			return nil
		}
	}
	return nil
}

var bg = context.Background()

// server opens name, and starts p9ui's server if none is there.
func (h *host) server(name string) (*client9p.Fid, error) {
	f, err := h.desk.Open("ui/"+name, proto.ORDWR)
	if err == nil {
		return f, nil
	}
	if _, e := h.desk.Read("ui"); e == nil { // it is there, maybe only since: another script started it
		return h.desk.Open("ui/"+name, proto.ORDWR)
	}
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	c := exec.Command(self)
	c.Dir, c.Stderr = "/", os.Stderr
	c.Env = append(os.Environ(), "P9UI_FOR=script")
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := c.Start(); err != nil {
		return nil, err
	}
	go c.Wait()
	for range 100 {
		time.Sleep(20 * time.Millisecond)
		if f, err = h.desk.Open("ui/"+name, proto.ORDWR); err == nil {
			return f, nil
		}
	}
	return nil, fmt.Errorf("no /wm/ui: %w", err)
}

// clone(settings, file): a new canvas's number. file is clone or window.
func (h *host) clone(L *lua.LState) (int, error) {
	f, err := h.server(L.CheckString(2))
	if err != nil {
		return 0, err
	}
	var b [32]byte
	n, err := f.ReadAt(bg, b[:], 0)
	if err != nil {
		return 0, err
	}
	name := strings.TrimSpace(string(b[:n]))
	id, err := strconv.Atoi(name)
	if err != nil {
		return 0, err
	}
	if _, err := f.WriteAt(bg, []byte(L.CheckString(1)), 0); err != nil {
		f.Clunk()
		return 0, err
	}
	draw, err := h.desk.Open("ui/"+name+"/draw", proto.OWRITE)
	if err != nil {
		f.Clunk()
		return 0, err
	}
	ev, err := h.desk.Open("ui/"+name+"/event", proto.OREAD)
	if err != nil {
		f.Clunk()
		return 0, err
	}
	h.open[id], h.draw[id], h.win[id] = f, draw, L.CheckString(2) == "window"
	go func() {
		b := make([]byte, 8192)
		for {
			n, err := ev.ReadAt(bg, b, 0)
			if err != nil || n == 0 {
				h.what <- [2]string{name, "gone"}
				return
			}
			h.what <- [2]string{name, strings.TrimSuffix(string(b[:n]), "\n")}
		}
	}()
	L.Push(lua.LNumber(id))
	return 1, nil
}

func (h *host) close(L *lua.LState) (int, error) {
	id := L.CheckInt(1)
	if f := h.open[id]; f != nil {
		err := h.sent(id)
		h.draw[id].Clunk()
		f.Clunk()
		delete(h.open, id)
		delete(h.draw, id)
		delete(h.win, id)
		return 0, err
	}
	return 0, nil
}

func writeAll(f *client9p.Fid, b []byte) error {
	for len(b) > 0 {
		n, err := f.WriteAt(bg, b, 0)
		if err != nil {
			return err
		}
		if n <= 0 {
			return errors.New("short write")
		}
		b = b[n:]
	}
	return nil
}

// sending is a picture on its way. The write lasts until it is drawn, and
// meanwhile the script can make the next one: that takes as long, and there
// may be another core for it.
type sending struct {
	done chan struct{}
	err  error // after done
}

// sent waits until the picture of id is drawn, and gives its error, once.
func (h *host) sent(id int) error {
	s := h.busy[id]
	if s == nil {
		return nil
	}
	<-s.done
	delete(h.busy, id)
	if s.err != nil {
		if e, ok := strings.CutPrefix(s.err.Error(), badImageIs); ok { // the rest is there
			select {
			case h.what <- [2]string{strconv.Itoa(id), "bad " + e}:
			default: // it doesn't listen anyway
			}
			return nil
		}
	}
	return s.err
}

// settle waits for all of them: what a script does with files comes after
// what it has drawn. Errors stay for sent.
func (h *host) settle() {
	for _, s := range h.busy {
		<-s.done
	}
}

// picture(id, commands): one is on its way at most, so a script is never
// more than that ahead. An error ends the script, with the next picture or
// by "failed".
func (h *host) picture(L *lua.LState) (int, error) {
	id := L.CheckInt(1)
	f := h.draw[id]
	if f == nil {
		return 0, nil
	}
	if err := h.sent(id); err != nil {
		return 0, err
	}
	b := []byte(L.CheckString(2) + "show\n")
	s := &sending{done: make(chan struct{})}
	h.busy[id] = s
	go func() {
		s.err = writeAll(f, b)
		close(s.done)
		if s.err != nil {
			h.what <- [2]string{"failed", strconv.Itoa(id)}
		}
	}()
	return 0, nil
}

// line(kind, options, names, n, values...) is a command: the values, of which
// the nth is text, then those of the options that are in names.
func (h *host) line(L *lua.LState) (int, error) {
	b := append(h.buf[:0], L.CheckString(1)...)
	text := L.CheckInt(4)
	for i := 5; i <= L.GetTop(); i++ {
		b = append(b, ' ')
		if v := L.Get(i); i-4 == text {
			b = quote(b, L.ToStringMeta(v).String())
		} else {
			b = value(b, v)
		}
	}
	names, _ := L.Get(3).(*lua.LTable)
	if opts := L.Get(2); names != nil && opts != lua.LNil {
		for i := 1; i <= names.Len(); i++ {
			name := names.RawGetInt(i).String()
			v := L.GetField(opts, name)
			if lua.LVIsFalse(v) {
				continue
			}
			b = append(append(b, ' '), name...)
			switch v := v.(type) {
			case lua.LBool:
			case lua.LString:
				b = quote(append(b, ' '), string(v))
			case *lua.LTable:
				for j := 1; j <= v.Len(); j++ {
					b = value(append(b, ' '), v.RawGetInt(j))
				}
			default:
				b = value(append(b, ' '), v)
			}
		}
	}
	h.buf = b
	L.Push(lua.LString(b))
	return 1, nil
}

func value(b []byte, v lua.LValue) []byte {
	if n, ok := v.(lua.LNumber); ok {
		return strconv.AppendFloat(b, float64(n), 'g', -1, 64)
	}
	return append(b, v.String()...)
}

func quote(b []byte, s string) []byte {
	b = append(b, '"')
	for i := range len(s) {
		switch c := s[i]; c {
		case '\r', '\n':
			b = append(b, ' ')
		case '\\', '"':
			b = append(b, '\\', c)
		default:
			b = append(b, c)
		}
	}
	return append(b, '"')
}

// read(file) is one of p9wm's files.
func (h *host) read(L *lua.LState) (int, error) {
	h.settle()
	s, err := h.desk.Read(L.CheckString(1))
	L.Push(lua.LString(s))
	return 1, err
}

func (h *host) write(L *lua.LState) (int, error) {
	h.settle()
	return 0, h.desk.Write(L.CheckString(1), L.CheckString(2))
}

// listen: from now on, p9wm's events too. ui.lua calls it once.
func (h *host) listen(*lua.LState) (int, error) {
	_, err := panel.Dial(func(l string) { h.what <- [2]string{"event", l} })
	h.told = h.told || err == nil
	return 0, err
}

// follow(file): each line that comes in it, as ("file NAME", line). When its
// server is there, or there again, first ("begin NAME").
func (h *host) follow(L *lua.LState) (int, error) {
	name := L.CheckString(1)
	h.told = true
	go func() {
		b := make([]byte, 8192)
		for ; ; time.Sleep(time.Second) {
			f, err := h.desk.Open(name, proto.OREAD)
			if err != nil {
				continue
			}
			h.what <- [2]string{"begin", name}
			for {
				n, err := f.ReadAt(bg, b, 0)
				if err != nil || n == 0 {
					break
				}
				for l := range strings.Lines(string(b[:n])) {
					h.what <- [2]string{"file " + name, strings.TrimSuffix(l, "\n")}
				}
			}
			f.Clunk()
		}
	}()
	return 0, nil
}

// lines: each of standard input's as ("line", text), and then "end".
func (h *host) lines(*lua.LState) (int, error) {
	h.told = true
	go func() {
		in := bufio.NewScanner(os.Stdin)
		in.Buffer(nil, 1<<20)
		for in.Scan() {
			h.what <- [2]string{"line", in.Text()}
		}
		h.what <- [2]string{"end"}
	}()
	return 0, nil
}

// json(text): the value; null is nil.
func (h *host) json(L *lua.LState) (int, error) {
	var v any
	if err := json.Unmarshal([]byte(L.CheckString(1)), &v); err != nil {
		return 0, err
	}
	L.Push(luaValue(L, v))
	return 1, nil
}

func luaValue(L *lua.LState, v any) lua.LValue {
	switch v := v.(type) {
	case bool:
		return lua.LBool(v)
	case float64:
		return lua.LNumber(v)
	case string:
		return lua.LString(v)
	case []any:
		t := L.NewTable()
		for i, e := range v {
			t.RawSetInt(i+1, luaValue(L, e))
		}
		return t
	case map[string]any:
		t := L.NewTable()
		for k, e := range v {
			t.RawSetString(k, luaValue(L, e))
		}
		return t
	}
	return lua.LNil
}

// words(line): each word or "quoted string" of it.
func (h *host) words(L *lua.LState) (int, error) {
	w, _, err := words(L.CheckString(1))
	for _, s := range w {
		L.Push(lua.LString(s))
	}
	return len(w), err
}

// imagesize(file): its width and height; or nil, and what is wrong with it.
// The server says it, which will have to draw it.
func (h *host) imagesize(L *lua.LState) (int, error) {
	var err error
	if h.image == nil {
		if h.image, err = h.server("image"); err != nil {
			h.image = nil
			return 0, err
		}
	}
	bad := func(err error) (int, error) {
		L.Push(lua.LNil)
		L.Push(lua.LString(err.Error()))
		return 2, nil
	}
	if _, err = h.image.WriteAt(bg, []byte(L.CheckString(1)), 0); err != nil {
		var e client9p.Error
		if !errors.As(err, &e) { // the server went: ask the next
			h.image.Forget()
			h.image = nil
		}
		return bad(err)
	}
	var b [64]byte
	n, err := h.image.ReadAt(bg, b[:], 0)
	if err != nil {
		return bad(err)
	}
	var x, y int
	if _, err := fmt.Sscan(string(b[:n]), &x, &y); err != nil {
		return bad(err)
	}
	L.Push(lua.LNumber(x))
	L.Push(lua.LNumber(y))
	return 2, nil
}

// width(text, size, font)
func (h *host) width(L *lua.LState) (int, error) {
	size, name := float64(L.CheckNumber(2)), L.CheckString(3)
	k := fmt.Sprintf("%g %s", size, name)
	f := h.font[k]
	if f == nil {
		var err error
		if f, err = panel.OpenFont(name, size); err != nil {
			return 0, err
		}
		if len(h.font) >= 64 {
			clear(h.font)
		}
		h.font[k] = f
	}
	L.Push(lua.LNumber(f.Width(L.CheckString(1))))
	return 1, nil
}

// after(ms, id)
func (h *host) after(L *lua.LState) (int, error) {
	id := L.CheckString(2)
	h.timer++
	time.AfterFunc(time.Duration(float64(L.CheckNumber(1))*float64(time.Millisecond)), func() {
		h.what <- [2]string{"timer", id}
	})
	return 0, nil
}

// spawn(command) by sh; it goes on when the script ends.
func (h *host) spawn(L *lua.LState) (int, error) {
	c := exec.Command("sh", "-c", L.CheckString(1))
	c.Stdout, c.Stderr = os.Stdout, os.Stderr
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := c.Start(); err != nil {
		return 0, err
	}
	go func() {
		if err := c.Wait(); err != nil {
			log.Print(c.Args[2], ": ", err)
		}
	}()
	return 0, nil
}
