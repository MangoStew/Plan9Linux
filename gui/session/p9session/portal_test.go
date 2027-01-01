package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
	"plan9linux/9p/srv9p"
)

// open opens a file of a tree.
func open(t *testing.T, root srv9p.Node, path string, mode uint8) srv9p.Handle {
	t.Helper()
	n := root
	for _, e := range strings.Split(path, "/") {
		var err error
		if n, err = n.(srv9p.Dir).Walk(e); err != nil {
			t.Fatal(path, err)
		}
	}
	h, err := n.(srv9p.Opener).Open(context.Background(), mode)
	if err != nil {
		t.Fatal(path, err)
	}
	return h
}

func read(h srv9p.Handle) string {
	b := make([]byte, 8192)
	n, err := h.Read(context.Background(), b, 0)
	if err != nil {
		return "error: " + err.Error()
	}
	return string(b[:n])
}

func newTestChooser(t *testing.T) (*chooser, *settings, *fakeWM) {
	f, w := newFakeWM(t)
	set := &settings{dir: filepath.Join(t.TempDir(), "settings"), wm: w}
	c := newChooser(w, set)
	c.show = func(int) error { return nil }
	return c, set, f
}

// answers shows each question and gives it these files; none: closes it.
func answers(t *testing.T, c *chooser, files ...string) <-chan *question {
	asked := make(chan *question, 10)
	ev := open(t, c, "event", 0)
	t.Cleanup(func() { ev.Close() })
	go func() {
		for {
			l := read(ev)
			if strings.HasPrefix(l, "error") {
				return
			}
			id, ok := strings.CutPrefix(strings.TrimSpace(l), "ask ")
			if !ok || strings.Contains(id, "\n") {
				continue
			}
			e := open(t, c, id+"/event", 0)
			q := &question{}
			json.Unmarshal([]byte(read(open(t, c, id+"/question", 0))), q)
			ctl := open(t, c, id+"/ctl", 1)
			for _, f := range files {
				if _, err := ctl.Write(context.Background(), []byte("pick "+f), 0); err != nil {
					t.Error(f, err)
				}
			}
			if files != nil {
				ctl.Write(context.Background(), []byte("answer 2\n"), 0)
			}
			e.Close()
			asked <- q
		}
	}()
	return asked
}

func TestChoose(t *testing.T) {
	c, _, f := newTestChooser(t)
	c.askWait, c.showWait = 300*time.Millisecond, 300*time.Millisecond
	asked := answers(t, c, "/tmp/a b.png", "/tmp/../c")
	ask := func(text string) string {
		h := open(t, c.view(), "ask", 2)
		defer h.Close()
		h.Write(context.Background(), []byte(text), 0)
		s := read(h)
		if s != "" && !strings.HasPrefix(s, "error") && read(h) != "" {
			t.Error("it has no end")
		}
		return s
	}
	if s := ask("title Which\x1b?\nmany 1\nfolder /tmp\nfilter Pictures\t*.png *.jpg\nfilter All\n"); s != "/tmp/a b.png\n/c\n" {
		t.Errorf("%q", s)
	}
	q := <-asked
	if q.Kind != "open" || q.Title != "Which?" || !q.Many || q.Folder != "/tmp" || len(q.Filters) != 2 || q.Filter != 1 ||
		!slices.Equal(q.Filters[0].Globs, []string{"*.png", "*.jpg"}) || !slices.Equal(q.Filters[1].Globs, []string{"*"}) {
		t.Errorf("%+v", q)
	}
	eventually(t, "the window manager doesn't know", func() bool { return f.count("do choose 1") == 1 })
	for _, bad := range []string{"kind what", "colour red", "kind open\nfilter x\n" + strings.Repeat("filter x\n", maxFilters)} {
		if s := ask(bad); !strings.HasPrefix(s, "error") {
			t.Errorf("%.20q: %q", bad, s)
		}
	}
	if len(c.l) != 0 {
		t.Error("questions left")
	}
}

// Nobody shows it: p9session starts one; that fails: no file.
func TestChooseAlone(t *testing.T) {
	c, _, _ := newTestChooser(t)
	c.askWait, c.showWait = 50*time.Millisecond, 50*time.Millisecond
	shown := make(chan int, 1)
	c.show = func(id int) error { shown <- id; return nil }
	h := open(t, c, "ask", 2)
	defer h.Close()
	h.Write(context.Background(), []byte("name a/b\nkind save"), 0)
	if s := read(h); s != "" {
		t.Errorf("%q", s)
	}
	if id := <-shown; id != 1 {
		t.Error(id)
	}

	// taken back while it shows
	c.askWait = 5 * time.Second
	h = open(t, c, "ask", 2)
	h.Write(context.Background(), []byte("name a/b\nkind save"), 0)
	ctx, flush := context.WithCancel(context.Background())
	got := make(chan error, 1)
	go func() { _, err := h.Read(ctx, make([]byte, 10), 0); got <- err }()
	eventually(t, "not asked", func() bool { return len(c.asks()) == 1 })
	e := open(t, c, "2/event", 0)
	if q := read(open(t, c, "2/question", 0)); !strings.Contains(q, `"name":"b"`) {
		t.Error(q)
	}
	flush()
	if err := <-got; err == nil {
		t.Error("a flushed read ended well")
	}
	h.Close()
	if s := read(e); s != "gone\n" {
		t.Errorf("%q", s)
	}
	e.Close()
}

// asker is a program that uses the portals.
type asker struct {
	*testing.T
	c    *dbus.Conn
	told <-chan *dbus.Signal
}

func newAsker(t *testing.T, addr string) *asker {
	c, told, err := dialBus(addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	c.AddMatchSignal(dbus.WithMatchObjectPath(portalObj))
	return &asker{t, c, told}
}

func (a *asker) ask(method string, args ...any) dbus.ObjectPath {
	a.Helper()
	v, err := call(a.c, portalName, portalObj, portalIface+method, args...)
	if err != nil {
		a.Fatal(method, err)
	}
	return v[0].(dbus.ObjectPath)
}

func (a *asker) response(path dbus.ObjectPath) (uint32, vardict) {
	a.Helper()
	for {
		select {
		case s := <-a.told:
			if s.Name == requestIface+".Response" {
				if s.Path != path {
					a.Fatal("of", s.Path, "not", path)
				}
				return s.Body[0].(uint32), s.Body[1].(vardict)
			}
		case <-time.After(5 * time.Second):
			a.Fatal("no response")
		}
	}
}

func startPortal(t *testing.T, files ...string) (*portal, string, <-chan *question) {
	c, set, _ := newTestChooser(t)
	c.askWait, c.showWait = 5*time.Second, 5*time.Second
	addr := unixAddr(startBus(t))
	p := newPortal(c, set)
	go p.watch(addr)
	a := newAsker(t, addr)
	eventually(t, "no portal", func() bool {
		v, err := call(a.c, busName, busObj, busName+".NameHasOwner", portalName)
		return err == nil && v[0] == true
	})
	return p, addr, answers(t, c, files...)
}

func TestPortalFiles(t *testing.T) {
	t.Setenv("XDG_DATA_DIRS", t.TempDir())
	t.Setenv("XDG_DATA_HOME", "/nonexistent")
	put(os.Getenv("XDG_DATA_DIRS")+"/mime/globs2", "# x\n50:image/png:*.png\n50:image/jpeg:*.jpg\n50:text/x-y:*.y\n")
	p, addr, asked := startPortal(t, "/tmp/a b#.png")
	a, other := newAsker(t, addr), newAsker(t, addr)
	v := dbus.MakeVariant
	fs := []busFilter{{"Pictures", []busRule{{1, "image/*"}}}, {"Y", []busRule{{0, "*.[yY]"}, {1, "text/x-y"}}}, {"What", []busRule{{1, "a/b"}}}}
	path := a.ask("FileChooser.OpenFile", "", "Upload", vardict{
		"handle_token": v("tok1"), "multiple": v(true), "accept_label": v("_Up"), "filters": v(fs), "current_filter": v(fs[1]),
		"current_folder": v([]byte("/tmp\x00")),
		"choices": v([]struct {
			A, B string
			C    []struct{ A, B string }
			D    string
		}{{"enc", "Encoding", []struct{ A, B string }{{"u", "UTF-8"}}, ""}, {"ro", "Read only", nil, "true"}}),
	})
	if want := portalObj + "/request/" + strings.ReplaceAll(a.c.Names()[0][1:], ".", "_") + "/tok1"; string(path) != want {
		t.Error(path, want)
	}
	code, r := a.response(path)
	uris, _ := r["uris"].Value().([]string)
	if code != done || !slices.Equal(uris, []string{"file:///tmp/a%20b%23.png"}) {
		t.Error(code, r)
	}
	var f busFilter
	if !option(r, "current_filter", &f) || f.Name != "Y" {
		t.Error(r["current_filter"])
	}
	if s := r["choices"].String(); !strings.Contains(s, `"enc", "u"`) || !strings.Contains(s, `"ro", "true"`) {
		t.Error(s)
	}
	q := <-asked
	if !q.Many || q.Title != "Upload" || q.Accept != "Up" || q.Folder != "/tmp" || q.Filter != 2 ||
		!slices.Equal(q.Filters[0].Globs, []string{"*.jpg", "*.png"}) || !slices.Equal(q.Filters[1].Globs, []string{"*.[yY]", "*.y"}) ||
		!slices.Equal(q.Filters[2].Globs, []string{"*"}) {
		t.Errorf("%+v", q)
	}
	select {
	case s := <-other.told:
		if strings.HasSuffix(s.Name, "Response") {
			t.Error("another program heard it", s)
		}
	case <-time.After(100 * time.Millisecond):
	}

	path = a.ask("FileChooser.SaveFile", "", "", vardict{"current_file": v([]byte("/home/x/y.txt\x00"))})
	if code, _ := a.response(path); code != done {
		t.Error(code)
	}
	if q := <-asked; q.Kind != "save" || q.Name != "y.txt" || q.Folder != "/home/x/" {
		t.Errorf("%+v", q)
	}
	path = a.ask("FileChooser.SaveFiles", "", "", vardict{"files": v([][]byte{[]byte("../../1\x00"), []byte("1\x00")})})
	_, r = a.response(path)
	if uris, _ := r["uris"].Value().([]string); !slices.Equal(uris, []string{"file:///tmp/a%20b%23.png/1", "file:///tmp/a%20b%23.png/1%20%281%29"}) {
		t.Error(uris)
	}
	if q := <-asked; q.Kind != "folder" {
		t.Errorf("%+v", q)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.reqs) != 0 {
		t.Error("requests left")
	}
}

func TestPortalNone(t *testing.T) {
	_, addr, _ := startPortal(t)
	a := newAsker(t, addr)
	code, r := a.response(a.ask("FileChooser.OpenFile", "", "", vardict{}))
	if uris, ok := r["uris"].Value().([]string); code != cancelled || !ok || len(uris) != 0 {
		t.Error(code, r)
	}
}

// Programs that take it back, or leave.
func TestPortalGone(t *testing.T) {
	c, set, _ := newTestChooser(t)
	c.askWait = 5 * time.Second
	addr := unixAddr(startBus(t))
	p := newPortal(c, set)
	go p.watch(addr)
	a, b := newAsker(t, addr), newAsker(t, addr)
	eventually(t, "no portal", func() bool {
		_, err := call(a.c, portalName, portalObj, portalIface+"Settings.ReadAll", []string{})
		return err == nil
	})
	path := a.ask("FileChooser.OpenFile", "", "", vardict{})
	eventually(t, "not asked", func() bool { return len(c.asks()) == 1 })
	if _, err := call(b.c, portalName, path, requestIface+".Close"); err == nil {
		t.Error("another program closed it")
	}
	if _, err := call(a.c, portalName, path, requestIface+".Close"); err != nil {
		t.Error(err)
	}
	eventually(t, "it still asks", func() bool { return len(c.asks()) == 0 })
	b.ask("FileChooser.OpenFile", "", "", vardict{})
	eventually(t, "not asked", func() bool { return len(c.asks()) == 1 })
	b.c.Close()
	eventually(t, "it still asks for one that left", func() bool { return len(c.asks()) == 0 })
}

func TestPortalLooks(t *testing.T) {
	p, addr, _ := startPortal(t)
	a := newAsker(t, addr)
	v, err := call(a.c, portalName, portalObj, portalIface+"Settings.Read", looksSpace, "color-scheme")
	if err != nil || v[0].(dbus.Variant).Value().(dbus.Variant).Value() != uint32(1) {
		t.Error(v, err)
	}
	if _, err := call(a.c, portalName, portalObj, portalIface+"Settings.ReadOne", "org.gnome.x", "y"); err == nil {
		t.Error("a setting that isn't there")
	}
	for space, n := range map[string]int{"org.freedesktop.*": 1, "": 1, "org.gnome.*": 0} {
		v, err := call(a.c, portalName, portalObj, portalIface+"Settings.ReadAll", []string{space})
		if err != nil || len(v[0].(map[string]vardict)) != n {
			t.Error(space, v, err)
		}
	}
	if v, err := call(a.c, portalName, portalObj, propIface+".Get", portalIface+"FileChooser", "version"); err != nil || v[0].(dbus.Variant).Value() != uint32(4) {
		t.Error(v, err)
	}
	p.set.putColors("bg=ffffff accent=ff0000")
	is := map[string]string{}
	for len(is) < 2 {
		select {
		case s := <-a.told:
			if strings.HasSuffix(s.Name, "SettingChanged") {
				is[s.Body[1].(string)] = s.Body[2].(dbus.Variant).String()
			}
		case <-time.After(3 * time.Second):
			t.Fatal("not told", is)
		}
	}
	if is["color-scheme"] != "@u 2" || is["accent-color"] != "@(ddd) [1, 0, 0]" {
		t.Error(is)
	}
}

func TestPortalShot(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	p, addr, _ := startPortal(t)
	a := newAsker(t, addr)
	escape := make(chan bool, 1)
	escape <- false
	p.mu.Lock() // it is on the bus already
	p.shot = func(_ context.Context, f string) error {
		if <-escape { // it ends well, without a file
			return nil
		}
		return os.WriteFile(f, []byte("png"), 0600)
	}
	p.mu.Unlock()
	code, r := a.response(a.ask("Screenshot.Screenshot", "", vardict{}))
	uri, _ := r["uri"].Value().(string)
	if b, err := os.ReadFile(strings.TrimPrefix(uri, "file://")); code != done || string(b) != "png" {
		t.Error(code, r, err)
	}
	escape <- true
	if code, _ := a.response(a.ask("Screenshot.Screenshot", "", vardict{})); code != cancelled {
		t.Error(code)
	}
}

// TestBeAsker is a program for test/step40-choose.sh: what it asks, and what
// it is told.
func TestBeAsker(t *testing.T) {
	what := os.Getenv("P9_FAKE_ASKER")
	if what == "" {
		t.Skip("for step 40")
	}
	a := newAsker(t, sessionBus())
	v := dbus.MakeVariant
	o := vardict{"current_folder": v([]byte(os.Getenv("HOME") + "\x00"))}
	var path dbus.ObjectPath
	switch what {
	case "looks":
		fmt.Println("looks", call1(a, "Settings.ReadOne", looksSpace, "color-scheme"))
		return
	case "shot":
		path = a.ask("Screenshot.Screenshot", "", vardict{})
	case "save":
		o["current_name"] = v("new.txt")
		path = a.ask("FileChooser.SaveFile", "", "Keep it", o)
	default:
		o["multiple"], o["filters"] = v(true), v([]busFilter{{"Pictures", []busRule{{0, "*.png"}}}, {"All", []busRule{{0, "*"}}}})
		path = a.ask("FileChooser.OpenFile", "", "Send a picture", o)
		if what == "leave" {
			time.Sleep(time.Second)
			return
		}
	}
	for s := range a.told {
		if s.Path == path {
			fmt.Println(append([]any{what}, s.Body...)...)
			return
		}
	}
}

func call1(a *asker, method string, args ...any) any {
	v, err := call(a.c, portalName, portalObj, portalIface+method, args...)
	if err != nil {
		return err
	}
	return v[0]
}
