package main

import (
	"os"
	"slices"
	"strings"
	"testing"
)

func TestScripts(t *testing.T) {
	d := t.TempDir()
	put := func(name, s string, mode os.FileMode) {
		if err := os.WriteFile(d+"/"+name, []byte(s), mode); err != nil {
			t.Fatal(err)
		}
	}
	put("tidy", "#!/bin/sh\n\n# tidy N: close all but N windows\nexit\n", 0755)
	put("clock.lua", "-- a clock\nquit()\n", 0644)
	put("bare", "#!/bin/sh\necho a # b\n", 0644)
	s, err := scripts(d)
	if err != nil {
		t.Fatal(err)
	}
	l := strings.Split(strings.TrimSpace(s), "\n")
	if len(l) != 3 || !strings.HasPrefix(l[0], "bare ") || !strings.Contains(l[0], "no comment") ||
		!strings.HasPrefix(l[1], "clock ") || !strings.HasSuffix(l[1], " a clock") || !strings.HasSuffix(l[2], " tidy N: close all but N windows") {
		t.Errorf("got %q", l)
	}
	for _, c := range []struct{ args, want string }{
		{"tidy 3", d + "/tidy 3"}, {"clock x", "p9ui " + d + "/clock.lua x"}, {"clock.lua", "p9ui " + d + "/clock.lua"},
		{"bare", ""}, {"../tidy", ""}, {"nosuch", ""}, {".", ""}, {"..", ""},
	} {
		got, err := scriptArgv(d, strings.Fields(c.args))
		if (err == nil) != (c.want != "") || !slices.Equal(got, strings.Fields(c.want)) {
			t.Errorf("%s: got %q, %v", c.args, got, err)
		}
	}
}
