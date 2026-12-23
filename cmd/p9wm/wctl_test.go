//go:build cgo

package main

import "testing"

func TestParseWctl(t *testing.T) {
	win, screen := rect{100, 100, 400, 300}, rect{0, 0, 1000, 800}
	for _, c := range []struct {
		in, cmd string
		r       rect
		id      int
		rest    string
		bad     bool
	}{
		{in: "move -minx 20 -miny 30", cmd: "move", r: rect{20, 30, 400, 300}},
		{in: "move -minx +20\n", cmd: "move", r: rect{120, 100, 400, 300}},
		{in: "resize -dx 100 -dy +50", cmd: "resize", r: rect{100, 100, 200, 350}},
		{in: "resize -maxx -50", cmd: "resize", r: rect{100, 100, 350, 300}},
		{in: "resize -r 1 2 303 404", cmd: "resize", r: rect{1, 2, 303, 404}},
		{in: "resize -r [1 2] [303 404]", cmd: "resize", r: rect{1, 2, 303, 404}},
		{in: "top -id 7", cmd: "top", r: win, id: 7},
		{in: "new", cmd: "new", r: rect{32, 32, 632, 432}},
		{in: "new -dx 200 -dy 100 -cd /tmp -hide acme -c 1", cmd: "new", r: rect{32, 32, 232, 132}, rest: "acme -c 1"},
		{in: "new -minx 5 echo -dx 9", cmd: "new", r: rect{5, 32, 632, 432}, rest: "echo -dx 9"},
		{in: "resize -r 1 2 3", bad: true},
		{in: "move -minx", bad: true},
		{in: "top now", bad: true},
		{in: "frob", bad: true},
		{in: "", bad: true},
	} {
		m, err := parseWctl(c.in, win, screen)
		if (err != nil) != c.bad {
			t.Errorf("%q: error %v", c.in, err)
		}
		if err == nil && (m.cmd != c.cmd || m.r != c.r || m.id != c.id || m.rest != c.rest) {
			t.Errorf("%q: %+v", c.in, m)
		}
	}
	if r := (rect{-10, 900, 90, 1000}).on(screen); r != (rect{0, 700, 100, 800}) {
		t.Errorf("on: %v", r)
	}
}
