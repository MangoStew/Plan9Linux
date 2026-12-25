package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"plan9linux/9p/proto"
	"plan9linux/9p/srv9p"
)

func TestSSHArgs(t *testing.T) {
	for _, h := range []string{"", "-oProxyCommand=x", "a b", "a!0", "a!x", "a!70000", "a/b", "a\nb"} {
		if a, err := sshArgs(h, ""); err == nil {
			t.Errorf("%q: %q", h, a)
		}
	}
	a, err := sshArgs("me@box!2222", "/x/p9desk")
	if s := strings.Join(a, " "); err != nil || !strings.HasSuffix(s, " -p 2222 -- me@box /x/p9desk -there") {
		t.Error(s, err)
	}
}

func TestFind(t *testing.T) {
	d := t.TempDir()
	os.WriteFile(filepath.Join(d, "p9desk"), []byte("#!/bin/sh\necho found \"$@\"\n"), 0755)
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip(err)
	}
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip(err)
	}
	c := exec.Command(sh, "-c", find+" -there")
	c.Env = []string{"PATH=" + d + ":" + os.Getenv("PATH")}
	if b, err := c.CombinedOutput(); string(b) != "found -there\n" {
		t.Errorf("%s %v", b, err)
	}
}

// What the other machine gets is the window and one sound file, and of that
// only what is allowed.
func TestTree(t *testing.T) {
	wm, dev := t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(wm, "winid"), []byte("1"), 0600)
	for _, f := range []string{"audio", "cam"} {
		os.WriteFile(filepath.Join(dev, f), nil, 0600)
	}
	root, err := tree(wm, dev, request{Sound: true})
	if err != nil {
		t.Fatal(err)
	}
	names := ""
	kids, _ := root.(srv9p.Dir).List()
	for _, k := range kids {
		d, _ := k.Stat()
		names += d.Name + " "
	}
	if names != "wm desk audio " {
		t.Error(names)
	}
	for _, n := range []string{"..", "cam", ""} {
		if _, err := root.(srv9p.Dir).Walk(n); err == nil {
			t.Errorf("walk to %q", n)
		}
	}
	a, _ := root.(srv9p.Dir).Walk("audio")
	for mode, ok := range map[uint8]bool{proto.OWRITE: true, proto.OREAD: false, proto.ORDWR: false, proto.OEXEC: false} {
		h, err := a.(srv9p.Opener).Open(context.Background(), mode)
		if (err == nil) != ok {
			t.Errorf("no microphone, mode %d: %v", mode, err)
		}
		if h != nil {
			h.Close()
		}
	}
}
