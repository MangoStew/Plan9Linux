package main

import (
	"encoding/binary"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// A bus of our own, with a logind on it that we play.
func TestBeforeSleep(t *testing.T) {
	prog, err := exec.LookPath("dbus-daemon")
	if err != nil {
		t.Skip("no dbus-daemon")
	}
	dir := t.TempDir()
	sock := filepath.Join(dir, "bus")
	conf := filepath.Join(dir, "conf")
	os.WriteFile(conf, []byte(`<busconfig><type>session</type><listen>unix:path=`+sock+`</listen><auth>EXTERNAL</auth>
<policy context="default"><allow send_type="signal"/><allow send_destination="*"/><allow receive_type="method_return"/><allow receive_type="error"/><allow receive_type="signal"/><allow receive_type="method_call"/><allow own="*"/></policy></busconfig>`), 0600)
	c := exec.Command(prog, "--config-file="+conf, "--nofork")
	c.Stderr = os.Stderr
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { c.Process.Kill(); c.Wait() }()
	for i := 0; i < 200; i++ {
		if _, err := os.Stat(sock); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	locked := make(chan bool, 1)
	if err := watchSleep(sock, func() {}); err == nil {
		t.Fatal("no logind, and no error")
	}
	logind, err := dialBus(sock)
	if err != nil {
		t.Fatal(err)
	}
	// RequestName wants a number as well
	body := binary.LittleEndian.AppendUint32(pad(putString(nil, login1), 4), 0)
	if _, err := logind.send(msgCall, body, map[byte]field{1: {'o', busObj}, 2: {'s', busName}, 3: {'s', "RequestName"}, 6: {'s', busName}, 8: {'g', "su"}}); err != nil {
		t.Fatal(err)
	}
	logind.c.SetDeadline(time.Now().Add(10 * time.Second))
	go watchSleep(sock, func() { locked <- true })

	// inhibited: it asks, and gets one end of a pipe; ours tells when it lets go
	inhibited := func() *os.File {
		for {
			m, err := logind.read()
			if err != nil {
				t.Fatal(err)
			}
			if m.kind != msgCall || m.name != "Inhibit" {
				continue
			}
			if m.sig != "ssss" || m.iface != manager || m.path != loginObj {
				t.Fatalf("it asked %+v", m)
			}
			var p [2]int
			if err := syscall.Pipe2(p[:], syscall.O_CLOEXEC); err != nil {
				t.Fatal(err)
			}
			answerFD(t, logind, m, p[1])
			syscall.Close(p[1])
			return os.NewFile(uintptr(p[0]), "pipe")
		}
	}
	signal := func(sleep uint32) {
		if _, err := logind.send(msgSignal, binary.LittleEndian.AppendUint32(nil, sleep),
			map[byte]field{1: {'o', loginObj}, 2: {'s', manager}, 3: {'s', "PrepareForSleep"}, 8: {'g', "b"}}); err != nil {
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
		signal(1)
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
		signal(0)
	}
	inhibited().Close()
}

func answerFD(t *testing.T, b *bus, m *busMsg, fd int) {
	// send can't pass one: take its bytes through a socket of our own
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(t.TempDir(), "s"), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	c, err := net.DialUnix("unix", nil, l.Addr().(*net.UnixAddr))
	if err != nil {
		t.Fatal(err)
	}
	in, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	b2 := &bus{c: c, serial: b.serial}
	b2.send(msgReturn, []byte{0, 0, 0, 0}, map[byte]field{5: {'u', m.serial}, 6: {'s', m.sender}, 8: {'g', "h"}, 9: {'u', uint32(1)}})
	b.serial = b2.serial
	c.Close()
	p, _ := io.ReadAll(in)
	in.Close()
	if _, _, err := b.c.WriteMsgUnix(p, syscall.UnixRights(fd), nil); err != nil {
		t.Fatal(err)
	}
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
