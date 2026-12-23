package main

import (
	"context"
	"embed"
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
	"plan9linux/gui/panel"
)

//go:embed ui.lua
var library string

//go:embed power.lua osd.lua
var builtin embed.FS

// host runs a script. It is a client of /wm's files like any other; ui.lua
// makes the functions the script sees from the few in here (sys).
type host struct {
	desk  *panel.Desk
	told  bool // of p9wm's events, or a file's
	font  map[string]*panel.Font
	open  map[int]*client9p.Fid // each canvas's clone
	draw  map[int]*client9p.Fid
	what  chan [2]string // for ui.lua's dispatch
	timer int            // that are to come
}

func run(file string, args []string) error {
	var src []byte
	var err error
	if name, ok := strings.CutPrefix(file, ":"); ok {
		src, err = builtin.ReadFile(name + ".lua")
	} else {
		src, err = os.ReadFile(file)
	}
	if err != nil {
		return err
	}
	h := &host{font: map[string]*panel.Font{}, open: map[int]*client9p.Fid{}, draw: map[int]*client9p.Fid{}, what: make(chan [2]string, 1000)}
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
		"follow": h.follow, "json": h.json, "width": h.width,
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
				if err := call(a); err != nil {
					return err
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
	if _, e := h.desk.Read("ui"); e == nil { // it is there, and says no
		return nil, err
	}
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	c := exec.Command(self)
	c.Dir, c.Stderr = "/", os.Stderr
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
	h.open[id], h.draw[id] = f, draw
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
		h.draw[id].Clunk()
		f.Clunk()
		delete(h.open, id)
		delete(h.draw, id)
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

// picture(id, commands)
func (h *host) picture(L *lua.LState) (int, error) {
	f := h.draw[L.CheckInt(1)]
	if f == nil {
		return 0, nil
	}
	return 0, writeAll(f, []byte(L.CheckString(2)+"show\n"))
}

// read(file) is one of p9wm's files.
func (h *host) read(L *lua.LState) (int, error) {
	s, err := h.desk.Read(L.CheckString(1))
	L.Push(lua.LString(s))
	return 1, err
}

func (h *host) write(L *lua.LState) (int, error) {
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
