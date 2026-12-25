package main

import (
	"regexp"
	"strings"
	"testing"

	"plan9linux/gui/lua"
)

func TestTopics(t *testing.T) {
	for _, a := range []string{"-mh", "-rh", "-fh", "-wh", "do -h", "-r -h", "-w --help", "run -h", "wait -h", "shot --help", "script -h"} {
		if topic(strings.Fields(a)) == "" {
			t.Errorf("%s: no help", a)
		}
	}
	for _, a := range []string{"-h", "-r status", "do view 3", "lock", "-w notify/send -h"} {
		if s := topic(strings.Fields(a)); s != "" {
			t.Errorf("%s is no question, got %q", a, s)
		}
	}
}

// do -h has all that warren does.
func TestDo(t *testing.T) {
	_, s, _ := strings.Cut(lua.Warren, "\nlocal commands = {\n")
	s, _, ok := strings.Cut(s, "\n}\n")
	if !ok {
		t.Fatal("no commands in warren.lua")
	}
	for _, m := range regexp.MustCompile(`(?m)(?:^\t|, )(\w+) = (?:function|warren\.)`).FindAllStringSubmatch(s, -1) {
		if !regexp.MustCompile(`(?m)^  (.*, )?` + m[1] + `\b`).MatchString(topics["doh"]) {
			t.Errorf("do %s isn't in do -h", m[1])
		}
	}
}
