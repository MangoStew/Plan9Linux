package main

import (
	"encoding/json"
	"fmt"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestValues(t *testing.T) {
	vals := []any{byte(7), true, int32(-3), "a", []any{"x", "yz"}, []any{[]any{"k", variant{"(is)", []any{int32(1), "b"}}}}, []any{}, "g"}
	sig := "ybisasa{sv}a(ii)s"
	b, err := put(nil, sig, vals...)
	if err != nil {
		t.Fatal(err)
	}
	got, err := (&reader{b: b}).get(sig)
	if err != nil || !reflect.DeepEqual(got, vals) {
		t.Errorf("%v %v", got, err)
	}
	for n := range b { // cut short, or wrong anywhere: an error or a value, no panic
		if _, err := (&reader{b: b[:n]}).get(sig); err == nil {
			t.Error("taken, cut at", n)
		}
		for _, x := range []byte{0, 1, 0x7F, 0xFF} {
			w := append([]byte(nil), b...)
			w[n] = x
			(&reader{b: w}).get(sig)
		}
	}
	for _, s := range []string{"a", "(", "a{", "z", ")", strings.Repeat("a", 200) + "y"} {
		if _, err := (&reader{b: make([]byte, 64)}).get(s); err == nil && s[0] != 'a' {
			t.Error("taken:", s)
		}
	}
	if _, err := (&reader{b: make([]byte, 1<<16)}).get("aaaaay"); err != nil {
		t.Error(err)
	}
}

func startBus(t *testing.T) string {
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
	c      *conn
	status string
	heard  chan string
}

func newFake(addr string) (*fake, error) {
	f := &fake{status: "Active", heard: make(chan string, 100)}
	var err error
	if f.c, err = dialConn(addr, f.told); err == nil {
		go f.c.run()
	}
	return f, err
}

func (f *fake) told(m *busMsg) {
	if m.kind != msgCall {
		return
	}
	v, _ := m.values()
	item := func(id int32, kids []any, props ...any) variant {
		return variant{"(ia{sv}av)", []any{id, props, kids}}
	}
	p := func(k, sig string, v any) any { return []any{k, variant{sig, v}} }
	switch m.name {
	case "GetAll":
		pix := []any{}
		for range 32 * 32 {
			pix = append(pix, byte(255), byte(0), byte(255), byte(0)) // green
		}
		f.c.answer(m, "a{sv}", []any{
			p("Id", "s", "fake"), p("Title", "s", "A <fake>"), p("Status", "s", f.status), p("Menu", "o", "/menu"),
			p("IconName", "s", ""), p("IconPixmap", "a(iiay)", []any{[]any{int32(32), int32(32), pix}}),
			p("ToolTip", "(sa(iiay)ss)", []any{"", []any{}, "two", "lines"}),
		})
	case "GetLayout":
		f.c.answer(m, "u(ia{sv}av)", uint32(1), []any{int32(0), []any{}, []any{
			item(5, []any{}, p("label", "s", "_Open __x")),
			item(6, []any{}, p("type", "s", "separator")),
			item(7, []any{}, p("label", "s", "On"), p("toggle-type", "s", "checkmark"), p("toggle-state", "i", int32(1)), p("enabled", "b", false)),
			item(8, []any{}, p("label", "s", "hidden"), p("visible", "b", false)),
			item(9, []any{item(10, []any{}, p("label", "s", "Deep"))}, p("label", "s", "More"), p("children-display", "s", "submenu")),
		}})
	case "Activate", "ContextMenu", "SecondaryActivate", "Scroll":
		f.heard <- fmt.Sprint(m.name, v)
		f.c.answer(m, "")
	case "Event":
		f.heard <- fmt.Sprintf("%v %v", v[0], v[1])
		f.c.answer(m, "")
	case "AboutToShow":
		f.c.answer(m, "b", false)
	default:
		f.c.refuse(m, "UnknownMethod")
	}
}

func (f *fake) register() error {
	for range 100 { // until the watcher is there
		if _, err := f.c.call(watcher, watcherObj, watcher, "RegisterStatusNotifierItem", "s", "/StatusNotifierItem"); err == nil {
			return nil
		}
		time.Sleep(20 * time.Millisecond)
	}
	return fmt.Errorf("no watcher")
}

func TestTray(t *testing.T) {
	addr := startBus(t)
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
	f.status = "NeedsAttention"
	f.c.signal("/StatusNotifierItem", itemIface, "NewStatus", "s", f.status)
	until("not urgent", func() bool { return strings.Contains(shown(), `"urgent":true`) })
	f.status = "Passive"
	f.c.signal("/StatusNotifierItem", itemIface, "NewStatus", "s", f.status)
	until("still seen", func() bool { return shown() == "" })
	f.c.b.c.Close()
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
