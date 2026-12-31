package main

import (
	"errors"
	"fmt"
	"log"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// What happens when nobody touches anything: a little before the screen locks
// or goes off it is dimmed (light.go), then it locks, goes off, and the
// machine may sleep. A film (/wm/idle has its window) or "awake 1" stops the
// clock. p9wm counts; it says "touched" when that is over, and turns the
// screen on by itself.

const (
	defaultIdle = 10 * time.Minute
	defaultOff  = 11 * time.Minute
	lockedOff   = time.Minute // off this soon if it is locked
	dimBefore   = 30 * time.Second
	never       = 24 * time.Hour
)

func minutes(s string) (time.Duration, error) {
	m, err := strconv.ParseFloat(s, 64)
	if err != nil || !(m >= 0 && m <= 7*24*60) || m > 0 && m < 0.01 {
		return 0, errors.New("want minutes; 0 for never")
	}
	return time.Duration(math.Round(m * float64(time.Minute))), nil
}

// times are after how long each happens; 0: never.
type times struct {
	lock, off, suspend time.Duration
	battery            bool // suspend only without the mains
}

// set is a line of ctl's: idle, off or suspend, and minutes.
func (t *times) set(f []string) error {
	battery := len(f) == 3 && f[0] == "suspend" && f[2] == "battery"
	if len(f) != 2 && !battery {
		return errors.New("want idle, off or suspend, and minutes")
	}
	d, err := minutes(f[1])
	if err != nil {
		return err
	}
	switch f[0] {
	case "idle":
		t.lock = d
	case "off":
		t.off = d
	case "suspend":
		t.suspend, t.battery = d, battery
	}
	return nil
}

// ownIdle reads the user's settings: ~/.config/p9wm/session/idle, off and
// suspend.
func (s *session) ownIdle() {
	dir, err := os.UserConfigDir()
	if err != nil {
		return
	}
	for _, n := range []string{"idle", "off", "suspend"} {
		b, err := os.ReadFile(filepath.Join(dir, "p9wm", "session", n))
		if err != nil {
			continue
		}
		if err := s.after.set(append([]string{n}, strings.Fields(string(b))...)); err != nil {
			log.Printf("%s: %v; it stays as it was", n, err)
		}
	}
}

func (s *session) poke() { // with mu held
	select {
	case s.reidle <- struct{}{}:
	default:
	}
}

// The steps, in the order in which they are looked at.
const (
	dimmed = iota
	locks
	off
	sleeps
	nsteps
)

// due says when each step is, counted from the last input; 0: not at all.
func (t times) due(locked, awake, mains bool) (at [nsteps]time.Duration) {
	at[off] = t.off
	if locked {
		if t.off > 0 {
			at[off] = min(t.off, lockedOff)
		}
	} else {
		at[locks] = t.lock
	}
	at[sleeps] = t.suspend
	if t.battery && mains {
		at[sleeps] = 0
	}
	if awake {
		at[locks], at[sleeps] = 0, 0
		if !locked {
			at[off] = 0
		}
	}
	first := at[off]
	if l := at[locks]; l > 0 && (first == 0 || l < first) {
		first = l
	}
	if first > 0 && !locked {
		at[dimmed] = first - min(dimBefore, first/4)
	}
	return at
}

// watchIdle does the steps. We ask p9wm when one could be due, at the earliest.
func (s *session) watchIdle() {
	t := time.NewTimer(0)
	var done [nsteps]bool
	var last time.Duration
	failed := ""
	for {
		select {
		case <-s.reidle:
		case <-t.C:
		}
		s.mu.Lock()
		after, locked, awake, touched := s.after, s.locked, s.awake, s.touched
		s.touched = false
		s.mu.Unlock()
		var ms int64
		var watched int
		l, err := s.wm.Read("idle")
		if err == nil {
			_, err = fmt.Sscan(l, &ms, &watched)
		}
		if err != nil {
			log.Printf("idle: %v", err)
			t.Reset(time.Minute)
			continue
		}
		now := time.Duration(ms) * time.Millisecond
		if touched || now < last { // somebody is there
			done = [nsteps]bool{}
			s.light.restore()
		}
		last = now
		next, did := never, false
		for step, at := range after.due(locked, awake, onMains()) {
			if at == 0 || done[step] {
				continue
			}
			if at > now {
				next = min(next, at-now)
				continue
			}
			done[step], did = true, true
			switch step {
			case dimmed:
				s.light.dim()
			case locks:
				if err := s.wm.Ctl("lock"); err != nil && err.Error() != failed { // once: it is the same every time
					failed = err.Error()
					go s.complain("the screen can't lock when idle: " + failed)
				} else if err == nil {
					failed = ""
				}
			case off:
				if err := s.wm.Ctl("screen off"); err != nil {
					log.Printf("screen off: %v", err)
				}
				s.light.restore() // for when it is on again
			case sleeps:
				s.suspend()
			}
		}
		if did { // and it may have been touched meanwhile
			s.wm.Ctl("touch")
			next = min(next, time.Second)
			if ms, err := s.wm.Read("idle"); err == nil {
				var n int64
				fmt.Sscan(ms, &n)
				if time.Duration(n)*time.Millisecond < now {
					next = 0
				}
			}
		}
		t.Reset(next)
	}
}

// onMains: there is a supply, and it isn't the battery.
func onMains() bool {
	l, _ := filepath.Glob(filepath.Join(sysfs, "class/power_supply/*"))
	battery := false
	for _, d := range l {
		switch readLine(d + "/type") {
		case "Battery":
			battery = battery || readLine(d+"/scope") != "Device"
		default:
			if readLine(d+"/online") == "1" {
				return true
			}
		}
	}
	return !battery
}

func readLine(f string) string {
	b, _ := os.ReadFile(f)
	return strings.TrimSpace(string(b))
}

// suspend, by logind or, without it, as p9ui :power does. The screen locks
// first: with logind lockForSleep would see to it, but nobody else does.
// Only a p9wm that has the display does it: not one in a window, or for a test.
func (s *session) suspend() {
	cmd := os.Getenv("P9_SUSPEND")
	if cmd == "" {
		if !s.real {
			return
		}
		cmd = "if command -v loginctl >/dev/null; then loginctl suspend; else echo mem | sudo -n tee /sys/power/state >/dev/null; fi"
	}
	if err := s.wm.Ctl("lock"); err != nil {
		s.complain("the machine doesn't sleep, as the screen can't lock: " + err.Error())
		return
	}
	time.Sleep(200 * time.Millisecond)
	if out, err := exec.Command("sh", "-c", cmd).CombinedOutput(); err != nil {
		log.Printf("suspend: %v: %s", err, strings.TrimSpace(string(out)))
	}
}

// lockForSleep returns when the lock can be seen on the screen, so that it
// is the first thing there when the machine wakes up.
func (s *session) lockForSleep() {
	if err := s.wm.Ctl("lock"); err != nil {
		log.Printf("before sleep: %v", err)
		return
	}
	time.Sleep(200 * time.Millisecond) // some frames
}
