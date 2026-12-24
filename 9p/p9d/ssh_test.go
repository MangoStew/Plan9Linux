package main

import (
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

func TestSSHArgs(t *testing.T) {
	a, err := sshArgs("ssh!me@box!2222", "", "", "/it's; rm x")
	if err != nil {
		t.Fatal(err)
	}
	if got := a[len(a)-3:]; !slices.Equal(got, []string{"--", "me@box", `p9 exportfs '/it'\''s; rm x'`}) {
		t.Errorf("%q", got)
	}
	if i := slices.Index(a, "-p"); i < 0 || a[i+1] != "2222" {
		t.Errorf("no port: %q", a)
	}
	for _, bad := range [][2]string{{"ssh!", "/x"}, {"ssh!-oProxyCommand=x", "/x"}, {"ssh!a b", "/x"},
		{"ssh!box!http", "/x"}, {"ssh!box!0", "/x"}, {"ssh!box", "x"}, {"ssh!box", "/x\ny"}} {
		if _, err := sshArgs(bad[0], "", "", bad[1]); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
	if _, err := address("ssh!box"); err == nil {
		t.Error("rcpu to ssh!box: no error")
	}
}

// What went wrong is what ssh said.
func TestSSHError(t *testing.T) {
	d := t.TempDir()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip(err)
	}
	os.WriteFile(d+"/ssh", []byte("#!"+sh+"\necho first >&2; echo 'Permission denied (publickey).' >&2; exit 255\n"), 0700)
	t.Setenv("PATH", d+":"+os.Getenv("PATH"))
	c, err := dialSSH("ssh!box", "", "", "/net", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = start9p(c); err == nil || !strings.Contains(err.Error(), "box: Permission denied") {
		t.Errorf("%v", err)
	}
}
