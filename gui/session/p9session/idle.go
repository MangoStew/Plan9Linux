package main

import (
	"errors"
	"fmt"
	"io/fs"
	"log"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const defaultIdle = 10 * time.Minute

func minutes(s string) (time.Duration, error) {
	m, err := strconv.ParseFloat(s, 64)
	if err != nil || !(m >= 0 && m <= 7*24*60) || m > 0 && m < 0.01 {
		return 0, errors.New("want minutes; 0 for never")
	}
	return time.Duration(math.Round(m * float64(time.Minute))), nil
}

// ownIdle reads the user's setting.
func (s *session) ownIdle() error {
	dir, err := os.UserConfigDir()
	if err != nil {
		return nil
	}
	b, err := os.ReadFile(filepath.Join(dir, "p9wm", "session", "idle"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	d, err := minutes(strings.TrimSpace(string(b)))
	if err == nil {
		s.idle = d
	}
	return err
}

func (s *session) poke() { // with mu held
	select {
	case s.reidle <- struct{}{}:
	default:
	}
}

// watchIdle locks when nothing was touched for s.idle. p9wm counts; we ask
// when it could be time, at the earliest.
func (s *session) watchIdle() {
	const never = 24 * time.Hour
	t := time.NewTimer(0)
	failed := ""
	for {
		select {
		case <-s.reidle:
		case <-t.C:
		}
		s.mu.Lock()
		after, locked := s.idle, s.locked
		s.mu.Unlock()
		if after == 0 || locked {
			t.Reset(never) // reidle comes first
			continue
		}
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
		if left := after - time.Duration(ms)*time.Millisecond; left > 0 {
			t.Reset(left)
			continue
		}
		if err := s.wm.Ctl("lock"); err != nil {
			if err.Error() != failed { // once: it is the same every time
				failed = err.Error()
				go s.complain("the screen can't lock when idle: " + failed)
			}
			t.Reset(after)
			continue
		}
		failed = ""
		t.Reset(never)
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
