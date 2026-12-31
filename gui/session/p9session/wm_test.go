package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
	"plan9linux/9p/srv9p"
	"plan9linux/gui/wmsrv"
)

// fakeWM is a p9wm's files, as far as we read them.
type fakeWM struct {
	mu    sync.Mutex
	since time.Time // the last input
	did   []string  // what ctl was told
	bad   string    // ctl refuses this
	snarf string
}

func newFakeWM(t *testing.T) (*fakeWM, *wmsrv.WM) {
	f := &fakeWM{since: time.Now()}
	dir := t.TempDir()
	l, err := srv9p.Listen("unix!" + filepath.Join(dir, "wsys"))
	if err != nil {
		t.Fatal(err)
	}
	root := srv9p.NewDir("/", 0555,
		&srv9p.TextFile{Name: "idle", Perm: 0444, Get: func() (string, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			return fmt.Sprintln(time.Since(f.since).Milliseconds(), 0), nil
		}},
		&srv9p.TextFile{Name: "snarf", Perm: 0444, Get: func() (string, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			return f.snarf, nil
		}},
		&srv9p.TextFile{Name: "ctl", Perm: 0222, Put: func(m string) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.did = append(f.did, m)
			if m == f.bad {
				return errors.New("no")
			}
			return nil
		}})
	go (&srv9p.Server{Attach: func(string, string) (srv9p.Node, error) { return root, nil }}).Serve(l)
	w, err := wmsrv.DialAt(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { w.Close(); l.Close() })
	return f, w
}

func (f *fakeWM) count(m string) (n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, d := range f.did {
		if d == m {
			n++
		}
	}
	return n
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for range 400 {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal(what)
}

func put(name, s string) {
	os.MkdirAll(filepath.Dir(name), 0755)
	os.WriteFile(name, []byte(s), 0644)
}

func TestWatchIdle(t *testing.T) {
	sysfs = t.TempDir()
	bright := filepath.Join(sysfs, "class/backlight/panel/brightness")
	mains := filepath.Join(sysfs, "class/power_supply/AC/online")
	put(bright, "200")
	put(filepath.Dir(mains)+"/type", "Mains\n")
	put(mains, "1\n")
	put(filepath.Join(sysfs, "class/power_supply/BAT0/type"), "Battery\n")
	slept := filepath.Join(sysfs, "slept")
	t.Setenv("P9_SUSPEND", "echo >>"+slept)
	naps := func() int { b, _ := os.ReadFile(slept); return len(b) }
	lookAgain = 300 * time.Millisecond // nobody else reads it: we are the only one that watches
	f, w := newFakeWM(t)
	f.bad = "lock"
	s := &session{wm: w, reidle: make(chan struct{}, 1), after: times{lock: 400 * time.Millisecond}}
	s.light.on = true
	go s.watchIdle()

	eventually(t, "a lock that fails is tried again", func() bool { return f.count("lock") >= 3 })
	if b := readLine(bright); b != "60" {
		t.Error("not dimmed:", b)
	}
	s.ctl("awake 1")
	eventually(t, "awake: bright again", func() bool { return readLine(bright) == "200" })
	f.mu.Lock()
	f.bad = ""
	f.mu.Unlock()
	s.ctl("awake 0")
	n := f.count("lock")
	eventually(t, "at last it locks", func() bool { return f.count("lock") > n })
	s.told("locked 1")

	s.mu.Lock()
	s.after = times{suspend: 500 * time.Millisecond, battery: true}
	s.mu.Unlock()
	s.poke()
	time.Sleep(700 * time.Millisecond)
	if naps() != 0 {
		t.Error("it sleeps on mains")
	}
	put(mains, "0\n")
	eventually(t, "unplugged, and nobody says so: it sleeps", func() bool { return naps() == 1 })
	at := time.Now()
	eventually(t, "awake by itself: it sleeps again", func() bool { return naps() == 2 })
	if d := time.Since(at); d < 300*time.Millisecond {
		t.Error("too soon:", d)
	}
}

func TestSecretClips(t *testing.T) {
	f, w := newFakeWM(t)
	c := &clips{wm: w}
	copies := func(s string) { f.mu.Lock(); f.snarf = s; f.mu.Unlock(); c.copies.Add(1) }
	copies("a word")
	c.told()
	copies("a password") // read before its event is
	c.copies.Add(-1)
	go func() { time.Sleep(clipWait / 2); c.copies.Add(1) }()
	c.told()
	if l, _ := c.list(); strings.Contains(l, "password") || !strings.Contains(l, "a word") {
		t.Error(l)
	}
}

// Files in a call, wherever they are, are closed.
func TestCloseFDs(t *testing.T) {
	var fds []int
	fd := func() dbus.UnixFD {
		n, err := syscall.Open("/dev/null", syscall.O_RDONLY|syscall.O_CLOEXEC, 0)
		if err != nil {
			t.Fatal(err)
		}
		fds = append(fds, n)
		return dbus.UnixFD(n)
	}
	v := dbus.MakeVariant
	one := fd()
	closeFDs(&dbus.Message{Type: dbus.TypeMethodReply, Body: []any{"x", one, one, []dbus.UnixFD{fd()}, int32(0), nil,
		props{"a": v(fd()), "b": v([]any{fd(), props{"c": v(fd())}}), "d": v([]byte{1})}}})
	for _, n := range fds {
		var st syscall.Stat_t
		if syscall.Fstat(n, &st) == nil {
			t.Error("open:", n)
		}
	}
	if len(fds) != 5 {
		t.Error(len(fds))
	}
}

// One that has its name before it can answer, and then answers nonsense.
func TestSlowPlayer(t *testing.T) {
	addr := unixAddr(startBus(t))
	m := &media{}
	go m.watch(addr)
	eventually(t, "no media", func() bool { m.mu.Lock(); defer m.mu.Unlock(); return m.c != nil })
	c, _, err := dialBus(addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.RequestName(mpris+"slow", 0); err != nil {
		t.Fatal(err)
	}
	eventually(t, "it came", func() bool { m.mu.Lock(); defer m.mu.Unlock(); return len(m.l) == 1 && !m.l[0].asked })
	if l, _ := m.players(); l != "" {
		t.Error("it said nothing yet:", l)
	}
	c.ExportMethodTable(map[string]any{
		"Get":    func(_, k string) *dbus.Error { return nil },
		"GetAll": func(string) (props, *dbus.Error) { return props{"PlaybackStatus": dbus.MakeVariant("Playing")}, nil },
	}, mprisObj, propIface)
	change(c, props{"PlaybackStatus": dbus.MakeVariant("Playing")})
	eventually(t, "it plays", func() bool { l, _ := m.players(); return l == "* slow playing\n" })
	if s, err := m.position(); err == nil {
		t.Error("position", s)
	}
}

// Programs that are gone as soon as they said that they have an icon.
func TestTrayGone(t *testing.T) {
	addr := unixAddr(startBus(t))
	tr := newTray()
	tr.icons = t.TempDir()
	go tr.watch(addr)
	var all sync.WaitGroup
	for range 60 {
		all.Go(func() {
			if f, err := newFake(addr); err == nil {
				f.register()
				f.c.Close()
			}
		})
	}
	all.Wait()
	time.Sleep(200 * time.Millisecond)
	eventually(t, "items of programs that are gone stay", func() bool { tr.mu.Lock(); defer tr.mu.Unlock(); return len(tr.items) == 0 })
}

func TestQuietReplace(t *testing.T) {
	s := &notes{}
	s.ctl("quiet 1")
	id := 0
	for i := range 20 {
		n, err := s.put(&note{from: ":1.5", Title: fmt.Sprint(i, " %")}, id, stay)
		if err != nil || id != 0 && n != id {
			t.Fatal(n, err)
		}
		id = n
	}
	if n, _ := s.put(&note{from: ":1.6", Title: "another's"}, id, stay); n == id {
		t.Error("of another program")
	}
	if len(s.past) != 2 || s.past[0].Title != "19 %" || s.state(false) != `{"unread":2,"quiet":true}` {
		t.Error(len(s.past), s.state(false))
	}
	s.ctl("quiet 0")
	if n, _ := s.put(&note{from: ":1.5", Title: "done"}, id, stay); n != id || len(s.shown) != 1 || len(s.past) != 2 {
		t.Error("not shown under its number", n, len(s.shown), len(s.past))
	}
}

func TestLogindAgain(t *testing.T) {
	addr := unixAddr(startBus(t))
	asked := make(chan bool, 5)
	var had []int
	logind := func() *dbus.Conn {
		c, _, err := dialBus(addr)
		if err != nil {
			t.Fatal(err)
		}
		c.ExportMethodTable(map[string]any{"Inhibit": func(_, _, _, _ string) (dbus.UnixFD, *dbus.Error) {
			n, _ := syscall.Open("/dev/null", syscall.O_RDONLY|syscall.O_CLOEXEC, 0)
			had = append(had, n)
			asked <- true
			return dbus.UnixFD(n), nil
		}}, loginObj, manager)
		if _, err := c.RequestName(login1, 0); err != nil {
			t.Fatal(err)
		}
		return c
	}
	hear := func() {
		t.Helper()
		select {
		case <-asked:
		case <-time.After(3 * time.Second):
			t.Fatal("it doesn't ask")
		}
	}
	c := logind()
	ended := make(chan error, 1)
	go func() { ended <- watchSleep(addr, func() {}) }()
	hear()
	time.Sleep(100 * time.Millisecond)
	c.Close()
	defer logind().Close()
	select {
	case err := <-ended: // then its caller begins anew
		t.Log(err)
	case <-asked:
	case <-time.After(3 * time.Second):
		t.Fatal("the new one isn't asked")
	}
	for _, n := range slices.Clone(had) {
		syscall.Close(n)
	}
}
