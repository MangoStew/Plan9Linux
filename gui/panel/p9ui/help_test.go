package main

import (
	"strings"
	"testing"

	scripts "plan9linux/gui/lua"
)

func TestScriptHelp(t *testing.T) {
	l, err := scripts.UI.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range l {
		name := ":" + strings.TrimSuffix(e.Name(), ".lua")
		if !strings.Contains(scriptHelp(name), "p9ui "+name) {
			t.Errorf("%s -h doesn't say how to call it", name)
		}
		if !strings.Contains(help, "\n  "+name+" ") {
			t.Errorf("%s isn't in p9ui -h", name)
		}
	}
	if s := scriptHelp("my.lua"); s != "" {
		t.Errorf("a user's script: %q", s)
	}
}
