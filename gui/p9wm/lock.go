//go:build cgo

package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"plan9linux/9p/srv9p"
	"plan9linux/gui/p9wm/wm"
)

// The lock. The core (gui/p9wm/wm/core.c) covers the screen and keeps the keys;
// p9auth (gui/session/p9auth/) says if what was typed is the user's password. Nothing in
// the file tree unlocks. It is against who is at the keyboard, not against
// the user's own programs: those could as well kill p9wm.
//
// How it looks can be another program's: a panel of the layer "lock" shows only
// while it is locked, in place of the core's own words, and /wm/lockstate says
// what to draw (gui/panel/p9ui/lock.lua). It gets no key and never the
// password; if it dies the core's words are back.
//
// While it is locked, the file -lockfile exists. A p9wm that finds it starts
// locked, so a crash, or a reboot with an automatic login, opens nothing.

// authProg is -auth, else the p9auth beside p9wm, else the one in PATH.
func authProg() (string, error) {
	if *auth != "" {
		return *auth, nil
	}
	if e, err := os.Executable(); err == nil {
		p := filepath.Join(filepath.Dir(e), "p9auth")
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	return exec.LookPath("p9auth")
}

// canUnlock is an error if no password would unlock the screen. If there is
// no telling (users that aren't in /etc/shadow), it is nil.
func canUnlock() error {
	if _, err := authProg(); err != nil {
		return errors.New("can't lock: no p9auth to check the password with")
	}
	if *auth != "" {
		return nil // it has its own ways
	}
	if st, _ := os.ReadFile("/proc/self/status"); bytes.Contains(st, []byte("NoNewPrivs:\t1")) {
		return errors.New("can't lock: PAM couldn't check the password here (no_new_privs)")
	}
	u, err := user.Current()
	if err != nil {
		return err
	}
	c := exec.Command("passwd", "-S")
	c.Env = append(os.Environ(), "LC_ALL=C")
	out, _ := c.Output() // NAME P ...
	if f := strings.Fields(string(out)); len(f) > 1 && f[0] == u.Username && (f[1] == "L" || f[1] == "LK" || f[1] == "NP") {
		return fmt.Errorf("can't lock: %s has no password (as root: passwd %s)", u.Username, u.Username)
	}
	return nil
}

// lock is ctl's: the screen is locked when it returns nil.
func lock() error {
	if s, err := wm.Request("lock"); err != nil || s == "1" {
		return err
	}
	if err := canUnlock(); err != nil {
		return err
	}
	if *lockFile != "" {
		if err := os.WriteFile(*lockFile, nil, 0600); err != nil {
			log.Printf("lock: %v; a restart won't be locked", err)
		}
	}
	_, err := wm.Request("lock on")
	return err
}

// unlock checks what was typed, which the core gives as hex.
func unlock(typed string) {
	answer := "broken"
	defer func() {
		if answer == "off" && *lockFile != "" {
			if err := os.Remove(*lockFile); err != nil && !os.IsNotExist(err) {
				log.Printf("unlock: %v", err)
			}
		}
		wm.Request("lock " + answer)
	}()
	pw, err := hex.DecodeString(typed)
	if err != nil {
		return
	}
	prog, err := authProg()
	if err != nil {
		log.Printf("unlock: %v", err)
		return
	}
	c := exec.Command(prog)
	c.Stdin = bytes.NewReader(append(pw, '\n'))
	c.Stderr = os.Stderr
	c.WaitDelay = time.Second
	if err := c.Start(); err != nil {
		log.Printf("unlock: %v", err)
		return
	}
	t := time.AfterFunc(time.Minute, func() { c.Process.Kill() })
	defer t.Stop()
	err = c.Wait()
	clear(pw)
	var exit *exec.ExitError
	switch {
	case err == nil:
		answer = "off"
	case errors.As(err, &exit) && exit.ExitCode() == 1:
		answer = "wrong"
	default:
		log.Printf("unlock: %s: %v", prog, err)
	}
}

// ---- /wm/lockstate ----

var lockNow = struct {
	mu    sync.Mutex
	state string
	next  chan struct{} // closed when there is another
}{state: "open", next: make(chan struct{})}

func setLockState(s string) {
	lockNow.mu.Lock()
	defer lockNow.mu.Unlock()
	if s == lockNow.state {
		return
	}
	lockNow.state = s
	close(lockNow.next)
	lockNow.next = make(chan struct{})
}

// lockReader is an open lockstate. A read waits until the state isn't the one
// it had last; who is slow misses those in between.
type lockReader struct {
	mu   sync.Mutex
	last string
}

func (r *lockReader) IsStream() {}

func (r *lockReader) Read(ctx context.Context, p []byte, _ int64) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for {
		lockNow.mu.Lock()
		s, next := lockNow.state, lockNow.next
		lockNow.mu.Unlock()
		if s != r.last {
			if len(p) <= len(s) {
				return 0, errors.New("a read is a whole line")
			}
			r.last = s
			return copy(p, s+"\n"), nil
		}
		select {
		case <-next:
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
}

func (r *lockReader) Write(context.Context, []byte, int64) (int, error) { return 0, srv9p.ErrPerm }
func (r *lockReader) Close() error                                      { return nil }
