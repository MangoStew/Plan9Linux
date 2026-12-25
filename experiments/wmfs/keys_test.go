package main

import (
	"os/exec"
	"strings"
	"testing"
)

func TestKeys(t *testing.T) {
	for in, want := range map[string]Key{
		"ctrl-l": {modCtrl, 'l', 0}, "a": {0, 'a', 0}, "-": {0, '-', 0}, "ctrl--": {modCtrl, '-', 0},
		"Super-Shift-Return": {modSuper | modShift, 0, 36}, "f5": {0, 0, 71}, "é": {0, 'é', 0},
	} {
		if k, err := parseKeys(in); err != nil || len(k) != 1 || k[0] != want {
			t.Errorf("%s: %v %v", in, k, err)
		}
	}
	for _, in := range []string{"", "hello", "ctrl-foo", "hyper-a", "ctrl-"} {
		if k, err := parseKeys(in); err == nil {
			t.Errorf("%q: %v", in, k)
		}
	}
	if _, err := typed("a\x03"); err == nil {
		t.Error("ctrl-c as text")
	}
}

func TestSplit(t *testing.T) {
	s := ""
	for r := 'Ѐ'; r < 'Ѐ'+150; r++ {
		s += "x" + string(r)
	}
	k, _ := typed(s)
	n := 0
	for _, p := range split(k, 200) {
		var extra []rune
		for _, k := range p {
			var ok bool
			if extra, ok = more(extra, k); !ok {
				t.Fatal("too many in one part")
			}
		}
		for _, k := range p {
			if c, _ := where(k, extra); c < 9 || c > 255 {
				t.Errorf("%c: code %d", k.Char, c)
			}
		}
		n += len(p)
	}
	if n != len(k) || len(split(k, 200)) != 3 {
		t.Errorf("%d of %d keys, in %d parts", n, len(k), len(split(k, 200)))
	}
}

// Each printable character of ASCII has a place, and xkbcommon reads the keymap.
func TestKeymap(t *testing.T) {
	for r := ' '; r < 0x7f; r++ {
		if usSpots[r].code == 0 {
			t.Errorf("no key for %c", r)
		}
	}
	for r, s := range map[rune]spot{'a': {38, 0}, 'A': {38, 1}, '%': {14, 1}, '`': {49, 0}, '|': {51, 1}, '?': {61, 1}, 'z': {52, 0}, '"': {48, 1}} {
		if usSpots[r] != s {
			t.Errorf("%c: %v, not %v", r, usSpots[r], s)
		}
	}
	x, err := exec.LookPath("xkbcli")
	if err != nil {
		t.Skip("no xkbcli")
	}
	c := exec.Command(x, "compile-keymap", "--test", "--from-xkb")
	c.Stdin = strings.NewReader(keymap([]rune("é✓")))
	if out, err := c.CombinedOutput(); err != nil {
		t.Errorf("%v: %s", err, out)
	}
}

func TestCtl(t *testing.T) {
	for _, m := range []string{"place 1 2 3 4", "focus", "click 1 2", "click 1 2 right", "fullscreen on", "workspace my mail", "move -5 0"} {
		if _, _, _, err := parseCtl(m); err != nil {
			t.Errorf("%s: %v", m, err)
		}
	}
	for _, m := range []string{"", "dance", "place 1 2 3", "place 1 2 0 4", "move 1 x", "focus 3", "fullscreen", "workspace", "click 1 2 up", "move 1 2 3"} {
		if v, n, w, err := parseCtl(m); err == nil {
			t.Errorf("%s: %s %v %q", m, v, n, w)
		}
	}
}

func TestScale(t *testing.T) {
	for _, c := range []struct {
		s, want float64
		w, h    int
	}{{1.33, 160. / 120, 2560, 1440}, {1, 1, 1200, 720}, {1.67, 200. / 120, 2560, 1600}, {1.5, 1.5, 2256, 1504}} {
		if k := exactScale(c.s, c.w, c.h); k != c.want {
			t.Errorf("%g of %dx%d: %g", c.s, c.w, c.h, k)
		}
	}
}
