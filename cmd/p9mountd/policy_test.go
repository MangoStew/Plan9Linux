package main

import (
	"os"
	"strings"
	"syscall"
	"testing"
)

// The peer of a socketpair is this test binary: not named p9d, not
// root-owned, so the strict rule must refuse it; an explicit -p9d entry
// for it must be accepted; and a uid mismatch is refused either way.
func TestCheckServer(t *testing.T) {
	pair, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(pair[0])
	defer syscall.Close(pair[1])
	uid := uint32(os.Getuid())

	allowExe = nil
	if _, err := checkServer(pair[0], uid); err == nil || !strings.Contains(err.Error(), "not p9d") {
		t.Fatalf("strict rule accepted the test binary: %v", err)
	}

	var st syscall.Stat_t
	exe, _ := os.Executable()
	if err := syscall.Stat(exe, &st); err != nil {
		t.Fatal(err)
	}
	allowExe = []string{exe}
	defer func() { allowExe = nil }()
	if _, err := checkServer(pair[0], uid); err != nil {
		t.Fatalf("allow-listed binary refused: %v", err)
	}
	if _, err := checkServer(pair[0], uid+1); err == nil {
		t.Fatal("uid mismatch accepted")
	}

	f, _ := os.CreateTemp(t.TempDir(), "x")
	if _, err := checkServer(int(f.Fd()), uid); err == nil {
		t.Fatal("non-socket accepted")
	}
}
