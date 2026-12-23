//go:build cgo

package main

import (
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

// X programs: xwayland-satellite, a Wayland client of p9wl's, runs Xwayland
// and gives each X window a Wayland one. We hold the X display's sockets and
// start it when a program first connects, as systemd does with services; a
// session without X programs has no X server.

const xsat = "xwayland-satellite"

var (
	xMu      sync.Mutex
	xDisplay string // ":1"
	xProc    *exec.Cmd
	xFiles   []string // to remove when we end
	xReady   = make(chan struct{})
)

// xwaylandDisplay is the X display for our programs, "" without one.
func xwaylandDisplay() string {
	if !*wl {
		return ""
	}
	<-xReady
	xMu.Lock()
	defer xMu.Unlock()
	return xDisplay
}

// lockX takes X display n as X servers do: a lock file with our pid.
func lockX(n int) error {
	name := fmt.Sprintf("/tmp/.X%d-lock", n)
	for range 2 {
		f, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0444)
		if err == nil {
			_, err = fmt.Fprintf(f, "%10d\n", os.Getpid())
			f.Close()
			xFiles = append(xFiles, name)
			return err
		}
		b, rerr := os.ReadFile(name)
		pid, perr := strconv.Atoi(strings.TrimSpace(string(b)))
		if rerr != nil || perr != nil || pid <= 0 || syscall.Kill(pid, 0) != syscall.ESRCH {
			return err
		}
		if err := os.Remove(name); err != nil { // its server is dead
			return err
		}
	}
	return errors.New("in use")
}

// listenX makes a display's sockets: the file, and Linux's abstract name.
func listenX() (n int, l []*net.UnixListener, err error) {
	const dir = "/tmp/.X11-unix"
	if err := os.Mkdir(dir, 0777|os.ModeSticky); err == nil {
		os.Chmod(dir, 0777|os.ModeSticky)
	}
	for n = range 33 {
		path := fmt.Sprintf("%s/X%d", dir, n)
		if err = lockX(n); err != nil {
			continue
		}
		// after the lock, as connecting to another p9wm's starts its server
		if c, e := net.Dial("unix", path); e == nil { // a server without a lock
			c.Close()
			err = errors.New("in use")
			os.Remove(fmt.Sprintf("/tmp/.X%d-lock", n))
			xFiles = nil
			continue
		}
		var a, b *net.UnixListener
		if a, err = net.ListenUnix("unix", &net.UnixAddr{Name: "@" + path}); err == nil {
			os.Remove(path) // the lock is ours, so nobody's
			if b, err = net.ListenUnix("unix", &net.UnixAddr{Name: path}); err == nil {
				b.SetUnlinkOnClose(false)
				xFiles = append(xFiles, path)
				return n, []*net.UnixListener{b, a}, nil
			}
			a.Close()
		}
		os.Remove(fmt.Sprintf("/tmp/.X%d-lock", n))
		xFiles = nil
	}
	return 0, nil, fmt.Errorf("no free X display: %w", err)
}

// waitConn waits until a program connects to one of fs, and leaves it there.
func waitConn(fs []*os.File) {
	type pollfd struct {
		fd      int32
		ev, rev int16
	}
	p := make([]pollfd, len(fs))
	for i, f := range fs {
		p[i] = pollfd{fd: int32(f.Fd()), ev: 1}
	}
	for {
		n, _, e := syscall.Syscall6(syscall.SYS_PPOLL, uintptr(unsafe.Pointer(&p[0])), uintptr(len(p)), 0, 0, 0, 0)
		if e == 0 && n > 0 {
			return
		}
		if e != 0 && e != syscall.EINTR {
			time.Sleep(time.Second)
		}
	}
}

func runXwayland() {
	ready := sync.OnceFunc(func() { close(xReady) })
	defer ready()
	prog, err := exec.LookPath(xsat)
	if err == nil {
		_, err = exec.LookPath("Xwayland")
	}
	if err != nil {
		log.Printf("no X programs: %v", err)
		return
	}
	xMu.Lock()
	n, ls, err := listenX()
	if err != nil {
		stopXLocked()
		xMu.Unlock()
		log.Print(err)
		return
	}
	xDisplay = fmt.Sprintf(":%d", n)
	xMu.Unlock()
	log.Printf("X display :%d", n)
	ready()
	var fs []*os.File
	args := []string{xDisplay}
	for i, l := range ls {
		f, err := l.File()
		l.Close()
		if err != nil {
			log.Print(err)
			return
		}
		fs = append(fs, f)
		args = append(args, "-listenfd", strconv.Itoa(3+i))
	}
	for quick := 0; quick < 3; {
		waitConn(fs)
		d := waylandDisplay()
		if d == "" { // p9wl is starting again, perhaps
			time.Sleep(time.Second)
			continue
		}
		began := time.Now()
		c := exec.Command(prog, args...)
		c.ExtraFiles = fs
		c.Env = append(withoutEnv("DISPLAY", "WAYLAND_DISPLAY", "WAYLAND_SOCKET"), "WAYLAND_DISPLAY="+d)
		c.Stdout, c.Stderr = xlog{}, xlog{}
		c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: 0}
		xMu.Lock()
		if err = c.Start(); err == nil {
			xProc = c
		}
		xMu.Unlock()
		if err == nil {
			err = c.Wait()
		}
		xMu.Lock()
		xProc = nil
		xMu.Unlock()
		log.Printf("%s: %v", xsat, err)
		if time.Since(began) < 5*time.Second {
			quick++
		} else {
			quick = 0
		}
	}
	log.Print(xsat + " keeps exiting; no more X programs")
	xMu.Lock()
	xDisplay = ""
	stopXLocked()
	xMu.Unlock()
	for _, f := range fs {
		f.Close()
	}
}

// xlog passes on what goes wrong; xwayland-satellite says a lot more.
type xlog struct{}

func (xlog) Write(p []byte) (int, error) {
	for line := range strings.Lines(string(p)) {
		if strings.Contains(line, "ERROR") || strings.Contains(line, "panicked") || strings.Contains(line, "Fatal") {
			log.Printf("%s: %s", xsat, strings.TrimSpace(line))
		}
	}
	return len(p), nil
}

func stopX() {
	xMu.Lock()
	defer xMu.Unlock()
	stopXLocked()
}

func stopXLocked() {
	if xProc != nil {
		syscall.Kill(-xProc.Process.Pid, syscall.SIGTERM)
	}
	for _, f := range xFiles {
		os.Remove(f)
	}
	xFiles = nil
}

func withoutEnv(names ...string) (env []string) {
next:
	for _, e := range os.Environ() {
		for _, n := range names {
			if strings.HasPrefix(e, n+"=") {
				continue next
			}
		}
		env = append(env, e)
	}
	return env
}

// keepNamespace: plan9port's default namespace directory depends on DISPLAY,
// which ours changes; name the directory instead.
func keepNamespace(env []string) []string {
	if os.Getenv("NAMESPACE") != "" {
		return env
	}
	return append(env, "NAMESPACE="+filepath.Clean(namespace()))
}
