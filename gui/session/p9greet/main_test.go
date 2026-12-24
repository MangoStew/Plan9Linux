package main

import (
	"strings"
	"testing"
)

func TestPeople(t *testing.T) {
	got := people("root:x:0:0:root:/root:/bin/sh\nglenda:x:1001:100:Glenda,,,:/home/glenda:/bin/rc\n" +
		"nobody:x:65534:1::/:/bin/sh\nftp:x:1002:1:F:/:/sbin/nologin\nbroken:x\n")
	if want := "glenda\tGlenda\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestEntry(t *testing.T) {
	c, ok := entry("[Desktop Entry]\nName=Sway\nExec=sway --x %U\n[Desktop Action a]\nName=No\nExec=no\n")
	if !ok || c != (choice{"Sway", "exec sway --x"}) {
		t.Errorf("got %q, %v", c, ok)
	}
	for _, s := range []string{"[Desktop Entry]\nName=X\n", "[Desktop Entry]\nName=X\nExec=x\nHidden=true\n",
		"[Desktop Entry]\nName=X\nExec=x\nTryExec=/no/such\n"} {
		if c, ok := entry(s); ok {
			t.Errorf("%q offered", c)
		}
	}
}

func TestCtl(t *testing.T) {
	g := &greeter{todo: make(chan string, 5), sessions: []choice{{"A", "exec a"}}}
	for _, m := range []string{"user glenda\n", "answer  pw \n", "answer", "start A", "cancel now"} {
		if err := g.ctl(m); err != nil {
			t.Errorf("%q: %v", m, err)
		}
	}
	for _, m := range []string{"", "user", "user a\nstart rm", "start exec a", "run x"} {
		if g.ctl(m) == nil {
			t.Errorf("%q taken", m)
		}
	}
	if g.ctl("cancel") == nil {
		t.Error("it waited for greetd")
	}
	close(g.todo)
	var sent []string
	for l := range g.todo {
		sent = append(sent, l)
	}
	if got, want := strings.Join(sent, "|"), "user glenda|answer  pw |answer|start exec a|cancel"; got != want {
		t.Errorf("sent %q, want %q", got, want)
	}
}
