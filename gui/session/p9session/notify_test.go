package main

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

func TestNotifyBus(t *testing.T) {
	addr := unixAddr(startBus(t))
	s := &notes{}
	go s.watch(addr)
	dial := func() (*dbus.Conn, <-chan *dbus.Signal) {
		c, told, err := dialBus(addr)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		return c, told
	}
	c, told := dial()
	other, _ := dial()
	if _, err := call(c, busName, busObj, busName+".AddMatch", "type='signal',interface='"+notifier+"'"); err != nil {
		t.Fatal(err)
	}
	for i := 0; ; i++ {
		if _, err := call(c, notifier, notifierObj, notifier+".GetServerInformation"); err == nil {
			break
		} else if i == 100 {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	send := func(c *dbus.Conn, old uint32, title, body string, actions []string, hints props, ms int32) uint32 {
		t.Helper()
		v, err := call(c, notifier, notifierObj, notifier+".Notify", "app", old, "", title, body, actions, hints, ms)
		if err != nil {
			t.Fatal(err)
		}
		return v[0].(uint32)
	}
	hear := func(want string) {
		t.Helper()
		for {
			select {
			case m := <-told:
				if m.Path != notifierObj {
					continue // the bus's own
				}
				if got := fmt.Sprint(m.Name[len(notifier)+1:], m.Body); got != want {
					t.Error("heard", got, "not", want)
				}
			case <-time.After(2 * time.Second):
				t.Error("not heard:", want)
			}
			return
		}
	}
	event := func(id uint32, want string) {
		t.Helper()
		s.mu.Lock()
		defer s.mu.Unlock()
		got := ""
		if n := s.find(int(id)); n != nil {
			got = n.event()
		}
		if got != want {
			t.Error(got, "not", want)
		}
	}
	ctl := func(m string, ok bool) {
		t.Helper()
		if err := s.ctl(m); (err == nil) != ok {
			t.Error(m, err)
		}
	}

	acts := []string{"default", "Open", "re ply", "Reply", "x", "", "odd"}
	id := send(c, 0, "mail", `<b>A</b> &amp; <a href="x">B</a> 1 < 2 <c>`, acts, nil, 0)
	event(id, `new {"id":1,"urgent":false,"title":"mail","body":"A & B 1 < 2 <c>","app":"app","default":true,"choices":["Reply"]}`)
	ctl("choose 1 2", false)
	ctl("choose 1 -1", false)
	ctl("choose 1 1", true)
	hear("ActionInvoked[1 re ply]")
	hear("NotificationClosed[1 2]")
	event(id, "")

	id = send(c, 0, "call", "", acts, props{"resident": dbus.MakeVariant(true), "urgency": dbus.MakeVariant(byte(2))}, -1)
	ctl("choose 2 0", true)
	hear("ActionInvoked[2 default]")
	event(id, `new {"id":2,"urgent":true,"title":"call","body":"","app":"app","default":true,"choices":["Reply"]}`)

	// another program can neither replace nor close it
	if n := send(other, id, "mine", "", nil, nil, 0); n != 3 {
		t.Error("another's was replaced:", n)
	}
	call(other, notifier, notifierObj, notifier+".CloseNotification", id)
	if n := send(c, id, "", "only\na body", nil, nil, 0); n != id {
		t.Error("it was not replaced:", n)
	}
	event(id, `new {"id":2,"urgent":false,"title":"only","body":"a body","app":"app"}`)
	ctl("choose 2 0", false)
	call(c, notifier, notifierObj, notifier+".CloseNotification", id)
	hear("NotificationClosed[2 3]")

	// the time of the one that was replaced is not that of the new one
	id = send(c, 0, "short", "", nil, nil, 150)
	send(c, id, "long", "", nil, nil, 600)
	time.Sleep(300 * time.Millisecond)
	event(id, `new {"id":4,"urgent":false,"title":"long","body":"","app":"app"}`)
	hear("NotificationClosed[4 1]")
	if n := send(c, id, "late", "", nil, nil, -1); n != 5 {
		t.Error("one that is gone came back:", n)
	}
	ctl("dismiss 5", true)
	hear("NotificationClosed[5 2]")

	s.add("a file's", true)
	ctl("choose 6 0", false)
	if ids := func() (l []int) {
		for _, n := range s.shown {
			l = append(l, n.ID)
		}
		return
	}(); !slices.Equal(ids, []int{3, 6}) {
		t.Error("there are", ids)
	}
}
