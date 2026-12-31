package main

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

// A program that plays; what it is asked is in heard.
func newFakePlayer(addr, name string) (*dbus.Conn, chan string, error) {
	c, _, err := dialBus(addr)
	if err != nil {
		return nil, nil, err
	}
	heard := make(chan string, 20)
	v := dbus.MakeVariant
	methods := map[string]any{"Seek": func(n int64) *dbus.Error { heard <- fmt.Sprint("Seek ", n); return nil }}
	for _, m := range []string{"PlayPause", "Play", "Pause", "Stop", "Next", "Previous"} {
		methods[m] = func() *dbus.Error { heard <- m; return nil }
	}
	c.ExportMethodTable(methods, mprisObj, mprisIface)
	c.ExportMethodTable(map[string]any{
		"Get": func(_, k string) (dbus.Variant, *dbus.Error) {
			if k == "Position" {
				return v(int64(61500000)), nil
			}
			return v("The " + name), nil
		},
		"GetAll": func(string) (props, *dbus.Error) {
			return props{"PlaybackStatus": v("Playing"), "CanGoNext": v(true), "Metadata": v(props{
				"xesam:title": v("A <song>"), "xesam:artist": v([]string{"One", "Two"}), "mpris:length": v(int64(125000000)),
				"mpris:artUrl": v("file:///tmp/a%20b.png")})}, nil
		},
	}, mprisObj, propIface)
	_, err = c.RequestName(mpris+name, 0)
	return c, heard, err
}

func change(c *dbus.Conn, d props) {
	c.Emit(mprisObj, propIface+".PropertiesChanged", mprisIface, d, []string{})
}

func TestMedia(t *testing.T) {
	addr := unixAddr(startBus(t))
	a, heard, err := newFakePlayer(addr, "first")
	if err != nil {
		t.Fatal(err)
	}
	m := &media{}
	go m.watch(addr)
	until := func(want string) {
		t.Helper()
		got := ""
		for range 200 {
			m.mu.Lock()
			got = m.state()
			m.mu.Unlock()
			if strings.Contains(got, want) {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Error(got, "has no", want)
	}
	until(`{"player":"first","name":"The first","status":"playing","title":"A <song>","artist":"One, Two","album":"","art":"/tmp/a b.png","length":125,"next":true,"previous":false}`)
	for l, want := range map[string]string{"toggle": "PlayPause", "next": "Next", "seek -5": "Seek -5000000"} {
		if err := m.ctl(l); err != nil {
			t.Error(l, err)
		} else if got := <-heard; got != want {
			t.Error(l, got)
		}
	}
	if m.ctl("dance") == nil || m.ctl("seek x") == nil || m.ctl("player none") == nil {
		t.Error("nonsense was taken")
	}
	if s, err := m.position(); s != "61.5\n" {
		t.Error("position", s, err)
	}
	change(a, props{"PlaybackStatus": dbus.MakeVariant("Paused")})
	until(`"status":"paused"`)
	b, _, err := newFakePlayer(addr, "second")
	if err != nil {
		t.Fatal(err)
	}
	until(`"player":"second"`)
	change(a, props{"PlaybackStatus": dbus.MakeVariant("Playing")})
	until(`"player":"first"`)
	m.ctl("player second")
	until(`"player":"second"`)
	b.Close()
	until(`"player":"first"`)
	a.Close()
	until("{}")
	if m.ctl("play") == nil {
		t.Error("nobody is there to play")
	}
}

// Not a test: test/step39-panels.sh has it be a player.
func TestBePlayer(t *testing.T) {
	if os.Getenv("P9_FAKE_PLAYER") == "" {
		t.Skip("for step 39")
	}
	_, heard, err := newFakePlayer(sessionBus(), "fake")
	if err != nil {
		t.Fatal(err)
	}
	for l := range heard {
		fmt.Println(l)
	}
}

func TestClips(t *testing.T) {
	c := &clips{}
	for _, s := range []string{"one", "two\nlines", " ", "one", "one"} {
		c.add(s)
	}
	if l, _ := c.list(); l != `{"id":1,"text":"one","size":3}`+"\n"+`{"id":2,"text":"two\nlines","size":9}`+"\n" {
		t.Error(l)
	}
	if c.ctl("forget 2") != nil || c.ctl("forget 2") == nil || c.ctl("use 9") == nil || c.ctl("x") == nil {
		t.Error("ctl")
	}
	for i := range 100 {
		c.add(fmt.Sprint(i))
	}
	if len(c.l) != maxClips || c.l[0].text != "99" {
		t.Error(len(c.l))
	}
}

func TestQuiet(t *testing.T) {
	s := &notes{}
	s.add("a", false)
	s.ctl("quiet 1")
	s.add("b", false)
	s.add("c", true)
	if len(s.shown) != 2 || s.state(false) != `{"unread":3,"quiet":true}` {
		t.Error(len(s.shown), s.state(false))
	}
	s.ctl("dismiss 3")
	if s.state(false) != `{"unread":2,"quiet":true}` {
		t.Error(s.state(false))
	}
	s.ctl("seen")
	s.ctl("quiet 0")
	if h, _ := s.history(); s.state(false) != `{"unread":0,"quiet":false}` || strings.Count(h, "\n") != 3 || !strings.Contains(h, `"title":"b"`) {
		t.Error(s.state(false), h)
	}
	if s.ctl("forget 2") != nil || s.ctl("forget 2") == nil || s.ctl("forget all") != nil || len(s.past) != 0 {
		t.Error("forget")
	}
}
