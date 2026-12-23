package main

import (
	"math"
	"strings"
	"testing"
	"time"

	"plan9linux/9p/srv9p"
)

func fakeRes(cpu string) srv9p.Node {
	return srv9p.NewDir("res", 0555, &srv9p.TextFile{Name: "cpu", Perm: 0444, Get: func() (string, error) { return cpu, nil }})
}

func TestBusy(t *testing.T) {
	now := time.Now()
	m := &machine{cores: 2, load: 3, at: now, jobs: map[*job]bool{}}
	if b := m.busy(); b != 2 {
		t.Error(b)
	}
	m.jobs[&job{now.Add(time.Second)}] = true // the load can't know it yet
	if b := m.busy(); b != 2.5 {
		t.Error(b)
	}
	m.jobs = map[*job]bool{{now.Add(-time.Hour)}: true} // it knows all of it
	if b := m.busy(); math.Abs(b-2) > 1e-6 {
		t.Error(b)
	}
}

func TestPick(t *testing.T) {
	one := serverRes(t, "/res ro glenda\n", fakeRes("cores 2\nload 0 0 0\n"))
	four := serverRes(t, "/res ro glenda\n", fakeRes("cores 4\nload 0 0 0\n"))
	hidden := serverRes(t, "/ rw glenda\n", fakeRes("cores 64\nload 0 0 0\n"))
	n := client(t, "bunny")
	if _, _, err := n.pick(""); err == nil {
		t.Error("no list, and yet a machine")
	}
	write(t, n.conf+"/cpus", "# mine\n"+hidden+"\n127.0.0.1!1\n"+one+"\n"+four+" glenda\n")
	count := map[string]int{}
	var ends []func()
	for range 6 {
		m, done, err := n.pick("")
		if err != nil {
			t.Fatal(err)
		}
		count[m.host]++
		ends = append(ends, done)
	}
	if count[one] != 2 || count[four] != 4 {
		t.Error("want 2 and 4 jobs:", count)
	}
	for _, f := range ends {
		f()
	}
	if m, _, err := n.pick(""); err != nil || m.host != four || len(m.jobs) != 1 {
		t.Error("after they ended:", m, err)
	}
	write(t, n.conf+"/cpus", hidden+"\n127.0.0.1!1\n")
	if _, _, err := n.pick(""); err == nil || !strings.Contains(err.Error(), "permission denied") || !strings.Contains(err.Error(), "refused") {
		t.Error("should say why for each:", err)
	}
	write(t, n.conf+"/cpus", "a b c\n")
	if _, _, err := n.pick(""); err == nil {
		t.Error("bad line taken")
	}
}
