package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

// A keyboard and a mouse of our own, by the protocols that wlroots' compositors
// and Hyprland have: zwp_virtual_keyboard_v1 and zwlr_virtual_pointer_v1. No
// library: it takes a dozen messages.
type inputs struct {
	c     *net.UnixConn
	start time.Time

	mu      sync.Mutex
	next    uint32
	waiting map[uint32]chan struct{} // by wl_callback
	globals map[string]uint32
	err     error
	ended   chan struct{}

	seat, kbds uint32 // to make a keyboard
	kbd, ptr   uint32
	extra      []rune // in the keymap, beside those of a US keyboard
}

const (
	wlDisplay  = 1
	wlRegistry = 2
)

func dialInputs(display string) (*inputs, error) {
	if !filepath.IsAbs(display) {
		display = filepath.Join(os.Getenv("XDG_RUNTIME_DIR"), display)
	}
	c, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: display, Net: "unix"})
	if err != nil {
		return nil, err
	}
	w := &inputs{c: c, start: time.Now(), next: 3, waiting: map[uint32]chan struct{}{},
		globals: map[string]uint32{}, ended: make(chan struct{})}
	go w.read()
	w.send(wlDisplay, 1, -1, wlRegistry) // get_registry
	if err := w.sync(); err != nil {
		return nil, err
	}
	for _, g := range []string{"wl_seat", "zwp_virtual_keyboard_manager_v1", "zwlr_virtual_pointer_manager_v1"} {
		if w.globals[g] == 0 {
			c.Close()
			return nil, errors.New("the compositor has no " + g)
		}
	}
	w.seat, w.kbds = w.bind("wl_seat"), w.bind("zwp_virtual_keyboard_manager_v1")
	ptrs := w.bind("zwlr_virtual_pointer_manager_v1")
	w.ptr = w.id()
	w.send(ptrs, 0, -1, w.seat, w.ptr)
	if err := w.setKeymap(nil); err != nil {
		return nil, err
	}
	return w, w.sync()
}

func (w *inputs) id() uint32 { w.next++; return w.next - 1 }

func (w *inputs) bind(name string) uint32 {
	id := w.id()
	b := binary.LittleEndian.AppendUint32(nil, uint32(len(name)+1))
	b = append(append(b, name...), 0)
	for len(b)%4 != 0 {
		b = append(b, 0)
	}
	n := []uint32{w.globals[name]}
	for i := 0; i < len(b); i += 4 {
		n = append(n, binary.LittleEndian.Uint32(b[i:]))
	}
	w.send(wlRegistry, 0, -1, append(n, 1, id)...)
	return id
}

// send is a request; fd, if not -1, goes with it.
func (w *inputs) send(object, opcode uint32, fd int, args ...uint32) error {
	b := binary.LittleEndian.AppendUint32(nil, object)
	b = binary.LittleEndian.AppendUint32(b, uint32(8+4*len(args))<<16|opcode)
	for _, a := range args {
		b = binary.LittleEndian.AppendUint32(b, a)
	}
	var oob []byte
	if fd >= 0 {
		oob = syscall.UnixRights(fd)
	}
	_, _, err := w.c.WriteMsgUnix(b, oob, nil)
	return err
}

func (w *inputs) read() {
	defer close(w.ended)
	defer w.c.Close()
	var b []byte
	buf := make([]byte, 65536)
	for {
		n, err := w.c.Read(buf)
		if err != nil {
			w.fail(errors.New("the compositor is gone"))
			return
		}
		b = append(b, buf[:n]...)
		for len(b) >= 8 {
			object, size := binary.LittleEndian.Uint32(b), int(binary.LittleEndian.Uint32(b[4:])>>16)
			if size < 8 || len(b) < size {
				break
			}
			w.event(object, binary.LittleEndian.Uint32(b[4:])&0xffff, b[8:size])
			b = b[size:]
		}
	}
}

func (w *inputs) fail(err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.err == nil {
		w.err = err
	}
}

func (w *inputs) event(object, opcode uint32, b []byte) {
	text := func(at int) string {
		if len(b) < at+4 {
			return ""
		}
		n := int(binary.LittleEndian.Uint32(b[at:]))
		if n == 0 || at+4+n > len(b) {
			return ""
		}
		return string(b[at+4 : at+3+n])
	}
	switch {
	case object == wlDisplay && opcode == 0: // error
		w.fail(fmt.Errorf("the compositor says: %s", text(8)))
		w.c.Close()
	case object == wlRegistry && opcode == 0 && len(b) > 8: // global
		w.mu.Lock()
		w.globals[text(4)] = binary.LittleEndian.Uint32(b)
		w.mu.Unlock()
	default:
		w.mu.Lock()
		if ch := w.waiting[object]; ch != nil {
			close(ch)
			delete(w.waiting, object)
		}
		w.mu.Unlock()
	}
}

// sync returns when the compositor has done all that was sent.
func (w *inputs) sync() error {
	ch := make(chan struct{})
	w.mu.Lock()
	id := w.id()
	w.waiting[id] = ch
	w.mu.Unlock()
	w.send(wlDisplay, 0, -1, id)
	select {
	case <-ch:
		return nil
	case <-w.ended:
		w.mu.Lock()
		defer w.mu.Unlock()
		return w.err
	case <-time.After(5 * time.Second):
		return errors.New("the compositor doesn't answer")
	}
}

func (w *inputs) ms() uint32 { return uint32(time.Since(w.start).Milliseconds()) }

// setKeymap has a new keyboard with extra take the place of ours: Hyprland
// doesn't tell an input method (fcitx) when the keymap of one changes.
func (w *inputs) setKeymap(extra []rune) error {
	f, err := os.CreateTemp(os.Getenv("XDG_RUNTIME_DIR"), "wmfs-keymap")
	if err != nil {
		return err
	}
	defer f.Close()
	os.Remove(f.Name())
	s := keymap(extra) + "\x00"
	if _, err := f.WriteString(s); err != nil {
		return err
	}
	old := w.kbd
	w.extra, w.kbd = extra, w.id()
	w.send(w.kbds, 0, -1, w.seat, w.kbd)
	w.send(w.kbd, 0, int(f.Fd()), 1, uint32(len(s)))
	err = w.send(w.kbd, 2, -1, 0, 0, 0, 0)
	if old != 0 { // after, so that programs always see one
		err = w.send(old, 3, -1)
	}
	return err
}

// ready makes ours the seat's keyboard, until another has a key pressed, with
// a keymap that has all of keys, which are a part of split's.
func (w *inputs) ready(keys []Key) error {
	var need []rune
	full, fits := false, true // fits: beside those that it has
	have := w.extra
	for _, k := range keys {
		need, _ = more(need, k)
		h, ok := more(have, k)
		full = full || !ok || len(h) > len(w.extra)
		have, fits = h, fits && ok
	}
	if full {
		if len(have) == len(w.extra) || !fits {
			have = need
		}
		if err := w.setKeymap(have); err != nil {
			return err
		}
	}
	w.send(w.kbd, 2, -1, 0, 0, 0, 0)
	return w.sync()
}

// press is keys as if at the keyboard: the compositor's own bindings see them.
func (w *inputs) press(keys []Key) error {
	for _, k := range keys {
		code, mods := where(k, w.extra)
		w.send(w.kbd, 2, -1, mods, 0, 0, 0)
		w.send(w.kbd, 1, -1, w.ms(), code-8, 1)
		w.send(w.kbd, 1, -1, w.ms(), code-8, 0)
	}
	w.send(w.kbd, 2, -1, 0, 0, 0, 0)
	return w.sync()
}

func (w *inputs) click(button uint32, times int) error {
	for range times {
		for _, down := range []uint32{1, 0} {
			w.send(w.ptr, 2, -1, w.ms(), button, down)
			w.send(w.ptr, 4, -1)
			if err := w.sync(); err != nil {
				return err
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	return nil
}

// scroll turns the wheel by notches, down if they are more than 0.
func (w *inputs) scroll(notches int) error {
	step := 1
	if notches < 0 {
		step, notches = -1, -notches
	}
	for range notches {
		w.send(w.ptr, 7, -1, w.ms(), 0, uint32(int32(step*15*256)), uint32(int32(step))) // axis_discrete
		w.send(w.ptr, 5, -1, 0)                                                          // from a wheel
		w.send(w.ptr, 4, -1)
	}
	return w.sync()
}
