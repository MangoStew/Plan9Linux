package main

import (
	"strings"
	"testing"
)

func TestHelp(t *testing.T) {
	for name := range cmds {
		if name == "nsrun" { // newns's own
			continue
		}
		if !strings.HasPrefix(help[name], "usage: "+name) {
			t.Errorf("%s: no help", name)
		}
		if !strings.Contains(p9Help, "\n  "+name+" ") {
			t.Errorf("%s isn't in p9 -h", name)
		}
	}
}
