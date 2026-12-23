package proc

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"plan9linux/9p/proto"
	"plan9linux/9p/srv9p"
)

func open(t *testing.T, pid int, name string, mode uint8) srv9p.Handle {
	t.Helper()
	d, err := New().(srv9p.Dir).Walk(strconv.Itoa(pid))
	if err != nil {
		t.Fatal(err)
	}
	f, err := d.(srv9p.Dir).Walk(name)
	if err != nil {
		t.Fatal(err)
	}
	h, err := f.(srv9p.Opener).Open(context.Background(), mode)
	if err != nil {
		t.Fatal(name, err)
	}
	return h
}

func read(t *testing.T, pid int, name string) string {
	h := open(t, pid, name, proto.OREAD)
	defer h.Close()
	b := make([]byte, 8192)
	n, err := h.Read(context.Background(), b, 0)
	if err != nil {
		t.Error(name, err)
	}
	return string(b[:n])
}

func TestProc(t *testing.T) {
	c := exec.Command("sleep", "60")
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	pid := c.Process.Pid
	for i := 0; i < 1000 && !strings.HasPrefix(read(t, pid, "args"), "sleep"); i++ { // still in exec, or before it: our name
		time.Sleep(time.Millisecond)
	}
	if s := read(t, pid, "status"); len(s) != 28+28+12+9*12 || !strings.HasPrefix(s, "sleep ") || len(strings.Fields(s)) != 12 {
		t.Errorf("status %d %q", len(s), s)
	}
	if s := read(t, pid, "args"); s != "sleep 60" {
		t.Errorf("args %q", s)
	}
	if s := read(t, pid, "noteid"); s != strconv.Itoa(pid) {
		t.Errorf("noteid %q", s)
	}
	if s := read(t, pid, "fd"); !strings.HasPrefix(s, "/") || strings.Count(s, "\n") < 4 {
		t.Errorf("fd %q", s)
	}
	if s := read(t, pid, "text"); !strings.HasPrefix(s, "\x7fELF") {
		t.Errorf("text %.8q", s)
	}
	put := func(name, m string) error {
		h := open(t, pid, name, proto.OWRITE)
		defer h.Close()
		_, err := h.Write(context.Background(), []byte(m), 0)
		return err
	}
	if put("ctl", "stop") != nil || !strings.Contains(read(t, pid, "status"), " Stopped ") || put("ctl", "start\n") != nil {
		t.Error("stop, start")
	}
	if put("ctl", "fly") == nil {
		t.Error("bad ctl")
	}
	late := open(t, pid, "ctl", proto.OWRITE)
	if err := put("notepg", "interrupt"); err != nil {
		t.Error(err)
	}
	c.Wait()
	if s := c.ProcessState.Sys().(syscall.WaitStatus); s.Signal() != syscall.SIGINT {
		t.Error(s)
	}
	if _, err := late.Write(context.Background(), []byte("kill"), 0); err != errGone {
		t.Error(err)
	}
	late.Close()
	if fi, err := os.Stat("/proc/1"); err != nil || int(fi.Sys().(*syscall.Stat_t).Uid) == os.Getuid() {
		return // in a container it can be ours
	}
	if _, err := New().(srv9p.Dir).Walk("1"); err == nil {
		t.Error("process 1")
	}
}
