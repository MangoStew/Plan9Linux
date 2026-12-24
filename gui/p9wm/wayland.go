//go:build cgo

package main

import (
	"bufio"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

// The Wayland bridge: p9wl, run beside p9wm, connects to the socket the
// core listens on (gui/p9wm/wm/ext.c) and prints the display clients should use.

var (
	wlMu      sync.Mutex
	wlDisplay string
	wlReady   = make(chan struct{}) // closed at the first display, or on giving up
	wlOnce    sync.Once
)

// waylandDisplay is p9wl's display, "" without one. It waits for p9wl to
// start, a few seconds at most.
func waylandDisplay() string {
	if !*wl {
		return ""
	}
	select {
	case <-wlReady:
	case <-time.After(5 * time.Second):
	}
	wlMu.Lock()
	defer wlMu.Unlock()
	return wlDisplay
}

func p9wlPath() string {
	if exe, err := os.Executable(); err == nil {
		p := filepath.Join(filepath.Dir(exe), "p9wl")
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return "p9wl"
}

// runWayland keeps p9wl running; its clients die with it.
func runWayland(sock string) {
	defer wlOnce.Do(func() { close(wlReady) })
	for i := 0; i < 100; i++ { // the core makes the socket as it starts
		if _, err := os.Stat(sock); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	for quick := 0; quick < 3; {
		began := time.Now()
		c := exec.Command(p9wlPath(), sock)
		c.Stderr = os.Stderr
		c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		out, err := c.StdoutPipe()
		if err == nil {
			err = c.Start()
		}
		if err != nil {
			log.Printf("no Wayland: %v", err)
			return
		}
		r := bufio.NewReader(out)
		if name, _ := r.ReadString('\n'); name != "" {
			wlMu.Lock()
			wlDisplay = strings.TrimSpace(name)
			log.Printf("Wayland display %s", wlDisplay)
			wlMu.Unlock()
			wlOnce.Do(func() { close(wlReady) })
		}
		io.Copy(io.Discard, r)
		err = c.Wait()
		wlMu.Lock()
		wlDisplay = ""
		wlMu.Unlock()
		log.Printf("p9wl exited: %v", err)
		if time.Since(began) < 5*time.Second {
			quick++
		} else {
			quick = 0
		}
		time.Sleep(500 * time.Millisecond)
	}
	log.Print("p9wl keeps exiting; no more Wayland")
}

// spawn runs a command that has no window from us: a Wayland client.
func spawn(cmd string) error {
	c := exec.Command("sh", "-c", "exec "+cmd)
	if *ns {
		c = exec.Command("p9", "rfork", "sh", "-c", mountView+cmd)
	}
	// a Plan 9 program that it starts, as a terminal may, gets a new window
	c.Env = append(childEnv(), "wsysid="+*drawname+"/new")
	if *ns {
		c.Env = append(c.Env, "wmpass="+newPass(0))
	}
	c.Stdout, c.Stderr = os.Stderr, os.Stderr
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := c.Start(); err != nil {
		return err
	}
	go func() {
		if err := c.Wait(); err != nil {
			log.Printf("%s: %v", cmd, err)
		}
	}()
	return nil
}

// childEnv is the environment of the programs p9wm starts.
func childEnv() []string {
	env := []string{}
	for _, e := range os.Environ() {
		k, _, _ := strings.Cut(e, "=")
		switch k {
		case "wsysid", "DEVDRAW", "winid", "P9WM_WL":
			continue
		case "WAYLAND_DISPLAY", "WAYLAND_SOCKET", "DISPLAY":
			if *wl { // never the desktop's, when nested
				continue
			}
		}
		env = append(env, e)
	}
	if *wl {
		env = keepNamespace(env)
	}
	if d := xwaylandDisplay(); d != "" {
		env = append(env, "DISPLAY="+d)
	}
	if d := waylandDisplay(); d != "" {
		env = append(env, "WAYLAND_DISPLAY="+d, "XDG_SESSION_TYPE=wayland")
	}
	return env
}
