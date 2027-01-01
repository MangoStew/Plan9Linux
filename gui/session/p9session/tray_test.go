package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

// startBus gives the socket of a bus of our own.
func startBus(t *testing.T) string {
	if os.Getenv("P9_TEST_BUS") == "own" {
		sock := filepath.Join(t.TempDir(), "bus")
		l, err := listenBus(sock)
		if err != nil {
			t.Fatal(err)
		}
		go newBus(sock).Serve(l)
		t.Cleanup(func() { l.Close() })
		return sock
	}
	prog, err := exec.LookPath("dbus-daemon")
	if err != nil {
		t.Skip("no dbus-daemon")
	}
	sock := filepath.Join(t.TempDir(), "bus")
	conf := sock + ".conf"
	os.WriteFile(conf, []byte(`<busconfig><type>session</type><listen>unix:path=`+sock+`</listen><auth>EXTERNAL</auth>
<policy context="default"><allow send_destination="*" eavesdrop="true"/><allow eavesdrop="true"/><allow own="*"/></policy></busconfig>`), 0600)
	c := exec.Command(prog, "--config-file="+conf, "--nofork")
	c.Stderr = os.Stderr
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Process.Kill(); c.Wait() })
	for range 200 {
		if exists(sock) {
			return sock
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("no bus")
	return ""
}

// fake is a program with an icon.
type fake struct {
	c      *dbus.Conn
	mu     sync.Mutex
	status string
	heard  chan string
}

type props = map[string]dbus.Variant

// A menu's entry, (ia{sv}av).
type node struct {
	ID    int32
	Props props
	Kids  []dbus.Variant
}

func newFake(addr string) (*fake, error) {
	c, _, err := dialBus(addr)
	if err != nil {
		return nil, err
	}
	f := &fake{c: c, status: "Active", heard: make(chan string, 100)}
	hear := func(what string) func(x, y int32) *dbus.Error {
		return func(x, y int32) *dbus.Error { f.heard <- fmt.Sprint(what, []any{x, y}); return nil }
	}
	v := dbus.MakeVariant
	for _, e := range []struct {
		path    dbus.ObjectPath
		iface   string
		methods map[string]any
	}{
		{"/StatusNotifierItem", propIface, map[string]any{"GetAll": func(string) (props, *dbus.Error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			type pixmap struct {
				W, H int32
				Pix  []byte
			}
			return props{
				"Id": v("fake"), "Title": v("A <fake>"), "Status": v(f.status), "Menu": v(dbus.ObjectPath("/menu")),
				"IconName": v(""), "IconPixmap": v([]pixmap{{32, 32, bytes.Repeat([]byte{255, 0, 255, 0}, 32*32)}}), // green
				"ToolTip": v(struct {
					Icon string
					Pix  []pixmap
					A, B string
				}{"", nil, "two", "lines"}),
			}, nil
		}}},
		{"/StatusNotifierItem", itemIface, map[string]any{
			"Activate": hear("Activate"), "ContextMenu": hear("ContextMenu"), "SecondaryActivate": hear("SecondaryActivate"),
			"Scroll": func(n int32, way string) *dbus.Error { f.heard <- fmt.Sprint("Scroll", []any{n, way}); return nil },
		}},
		{"/menu", menuIface, map[string]any{
			"AboutToShow": func(int32) (bool, *dbus.Error) { return false, nil },
			"Event": func(id int32, what string, _ dbus.Variant, _ uint32) *dbus.Error {
				f.heard <- fmt.Sprintf("%v %v", id, what)
				return nil
			},
			"GetLayout": func(int32, int32, []string) (uint32, node, *dbus.Error) {
				return 1, node{0, props{}, []dbus.Variant{
					v(node{5, props{"label": v("_Open __x")}, nil}),
					v(node{6, props{"type": v("separator")}, nil}),
					v(node{7, props{"label": v("On"), "toggle-type": v("checkmark"), "toggle-state": v(int32(1)), "enabled": v(false)}, nil}),
					v(node{8, props{"label": v("hidden"), "visible": v(false)}, nil}),
					v(node{9, props{"label": v("More"), "children-display": v("submenu")}, []dbus.Variant{v(node{10, props{"label": v("Deep")}, nil})}}),
				}}, nil
			},
		}},
	} {
		if err := c.ExportMethodTable(e.methods, e.path, e.iface); err != nil {
			return nil, err
		}
	}
	return f, nil
}

// become has the item say that it is something else now.
func (f *fake) become(status string) {
	f.mu.Lock()
	f.status = status
	f.mu.Unlock()
	f.c.Emit("/StatusNotifierItem", itemIface+".NewStatus", status)
}

func (f *fake) register() error {
	for range 100 { // until the watcher is there
		if _, err := call(f.c, watcher, watcherObj, watcher+".RegisterStatusNotifierItem", "/StatusNotifierItem"); err == nil {
			return nil
		}
		time.Sleep(20 * time.Millisecond)
	}
	return fmt.Errorf("no watcher")
}

func TestTray(t *testing.T) {
	addr := unixAddr(startBus(t))
	tr := newTray()
	tr.icons = t.TempDir()
	go tr.watch(addr)
	f, err := newFake(addr)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.register(); err != nil {
		t.Fatal(err)
	}
	shown := func() string {
		tr.mu.Lock()
		defer tr.mu.Unlock()
		if len(tr.items) != 1 {
			return ""
		}
		return tr.items[0].shown
	}
	until := func(what string, ok func() bool) {
		t.Helper()
		for range 200 {
			if ok() {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal(what, shown())
	}
	until("it isn't there", func() bool { return shown() != "" })
	var i trayItem
	if err := json.Unmarshal([]byte(strings.TrimPrefix(shown(), "item ")), &i); err != nil {
		t.Fatal(err)
	}
	if i.ID != 1 || i.Name != "fake" || i.Title != "A <fake>" || i.Tip != "two\nlines" || !i.Menu || i.OnlyMenu || i.Urgent {
		t.Errorf("%+v", i)
	}
	r, err := os.Open(i.Icon)
	if err != nil {
		t.Fatal(err)
	}
	if m, err := png.Decode(r); err != nil || m.Bounds().Dx() != 32 {
		t.Error("the icon:", err)
	} else if r, g, b, a := m.At(3, 3).RGBA(); r != 0 || g != 0xFFFF || b != 0 || a != 0xFFFF {
		t.Error("the icon's colour", r, g, b, a)
	}
	menu, err := tr.menu(1)
	if want := `[{"id":5,"label":"Open _x"},{"id":6,"label":"","line":true},{"id":7,"label":"On","off":true,"check":true},{"id":9,"label":"More","sub":[{"id":10,"label":"Deep"}]}]` + "\n"; menu != want {
		t.Error(menu, err)
	}
	for m, want := range map[string]string{"click 1 20 30": "Activate[20 30]", "menu 1 2 3": "ContextMenu[2 3]", "scroll 1 -120": "Scroll[-120 vertical]", "choose 1 10": "10 clicked"} {
		if err := tr.ctl(m); err != nil {
			t.Error(m, err)
		}
		select {
		case got := <-f.heard:
			if got != want {
				t.Error(m, got)
			}
		case <-time.After(2 * time.Second):
			t.Error(m, "wasn't heard")
		}
	}
	for _, m := range []string{"", "click 1", "click 2 3 4", "click 1 a b", "choose 1", "dance 1 2 3"} {
		if tr.ctl(m) == nil {
			t.Error("taken:", m)
		}
	}
	v, err := call(f.c, watcher, watcherObj, propIface+".Get", watcher, "RegisteredStatusNotifierItems")
	if want := f.c.Names()[0] + "/StatusNotifierItem"; err != nil || !slices.Equal(v[0].(dbus.Variant).Value().([]string), []string{want}) {
		t.Error("the items it tells of:", v, err)
	}
	f.become("NeedsAttention")
	until("not urgent", func() bool { return strings.Contains(shown(), `"urgent":true`) })
	f.become("Passive")
	until("still seen", func() bool { return shown() == "" })
	f.c.Close()
	until("still there", func() bool { tr.mu.Lock(); defer tr.mu.Unlock(); return len(tr.items) == 0 })
	if l, _ := os.ReadDir(tr.icons); len(l) != 0 {
		t.Error("its icon stays")
	}
}

// Not a test: test/step37-desktop.sh has it be a program with an icon.
func TestBeFake(t *testing.T) {
	if os.Getenv("P9_FAKE_ITEM") == "" {
		t.Skip("for step 37")
	}
	f, err := newFake(sessionBus())
	if err == nil {
		err = f.register()
	}
	if err != nil {
		t.Fatal(err)
	}
	for l := range f.heard {
		fmt.Println(l)
	}
}
