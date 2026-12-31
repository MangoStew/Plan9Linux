package main

import (
	"io"
	"os"
	"syscall"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

// A bus of our own, with a logind on it that we play.
func TestBeforeSleep(t *testing.T) {
	addr := unixAddr(startBus(t))
	locked := make(chan bool, 1)
	if err := watchSleep(addr, func() {}); err == nil {
		t.Fatal("no logind, and no error")
	}
	logind, _, err := dialBus(addr)
	if err != nil {
		t.Fatal(err)
	}
	defer logind.Close()
	// it asks, and gets one end of a pipe; ours tells when it lets go
	pipes := make(chan [2]int, 1)
	if err := logind.ExportMethodTable(map[string]any{"Inhibit": func(what, _, _, mode string) (dbus.UnixFD, *dbus.Error) {
		var p [2]int
		if err := syscall.Pipe2(p[:], syscall.O_CLOEXEC); err != nil || what != "sleep" || mode != "delay" {
			return 0, dbus.MakeFailedError(err)
		}
		pipes <- p
		return dbus.UnixFD(p[1]), nil
	}}, loginObj, manager); err != nil {
		t.Fatal(err)
	}
	if _, err := logind.RequestName(login1, 0); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- watchSleep(addr, func() { locked <- true }) }()

	inhibited := func() *os.File {
		select {
		case p := <-pipes:
			time.Sleep(100 * time.Millisecond) // the answer goes out
			syscall.Close(p[1])
			return os.NewFile(uintptr(p[0]), "pipe")
		case err := <-ended:
			t.Fatal(err)
		case <-time.After(5 * time.Second):
			t.Fatal("it didn't ask")
		}
		return nil
	}
	signal := func(sleep bool) {
		if err := logind.Emit(loginObj, manager+".PrepareForSleep", sleep); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 { // to sleep, and awake again, and again
		r := inhibited()
		select {
		case <-locked:
			t.Fatal("locked for nothing")
		case <-time.After(50 * time.Millisecond):
		}
		signal(true)
		select {
		case <-locked:
		case <-time.After(5 * time.Second):
			t.Fatal("not locked")
		}
		gone := make(chan bool)
		go func() { io.ReadAll(r); close(gone) }()
		select {
		case <-gone:
		case <-time.After(5 * time.Second):
			t.Fatal("it didn't let go of the inhibitor")
		}
		r.Close()
		signal(false)
	}
	inhibited().Close()
}

func TestMinutes(t *testing.T) {
	for s, want := range map[string]time.Duration{"0": 0, "10": 10 * time.Minute, "0.5": 30 * time.Second} {
		if d, err := minutes(s); err != nil || d != want {
			t.Errorf("%q: %v, %v", s, d, err)
		}
	}
	for _, s := range []string{"", "x", "-1", "NaN", "Inf", "0.0001", "1e9"} {
		if d, err := minutes(s); err == nil {
			t.Errorf("%q: %v", s, d)
		}
	}
}
