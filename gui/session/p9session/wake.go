package main

import (
	"errors"
	"log"
	"os"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

// Without a logind nobody says that the machine is about to sleep. Two other
// things are seen, and lock too: the lid closing, which p9wm tells
// (lidClosed), and that the machine did sleep (afterSleep). The second is
// late: what was on the screen may show for a moment.

// lidClosed locks, unless there are other monitors to go on with.
func (s *session) lidClosed() {
	l, err := s.wm.Read("outputs")
	if err == nil && strings.Count(strings.TrimSpace(l), "\n") > 0 {
		return
	}
	if err := s.wm.Ctl("lock"); err != nil {
		s.complain("the screen can't lock when the lid closes: " + err.Error())
	}
}

const (
	clockMonotonic = 1 // stands still while the machine sleeps
	clockBoottime  = 7 // goes on

	timerAbsolute    = 1 << 0
	timerCancelOnSet = 1 << 1
)

func clock(id uintptr) time.Duration {
	var t syscall.Timespec
	syscall.Syscall(syscall.SYS_CLOCK_GETTIME, id, uintptr(unsafe.Pointer(&t)), 0)
	return time.Duration(t.Nano())
}

// asleep is how long the machine has slept since it started.
func asleep() time.Duration { return clock(clockBoottime) - clock(clockMonotonic) }

// afterSleep calls lock each time the machine has slept. The kernel ends a
// wait for a far-off time of day when the clock is set, and on waking up.
func afterSleep(lock func()) {
	fd, _, e := syscall.Syscall(syscall.SYS_TIMERFD_CREATE, 0 /* CLOCK_REALTIME */, syscall.O_CLOEXEC|syscall.O_NONBLOCK, 0)
	if e != 0 {
		log.Printf("after sleep: timerfd: %v; will not lock then", e)
		return
	}
	f := os.NewFile(fd, "timer")
	defer f.Close()
	slept := asleep()
	b := make([]byte, 8)
	for {
		// interval, then the time: the year 2200
		t := [2]syscall.Timespec{1: {Sec: 7258118400}}
		// ECANCELED: the clock was set since the last call. It is armed even so.
		if _, _, e := syscall.Syscall6(syscall.SYS_TIMERFD_SETTIME, fd, timerAbsolute|timerCancelOnSet,
			uintptr(unsafe.Pointer(&t)), 0, 0, 0); e != 0 && e != syscall.ECANCELED {
			log.Printf("after sleep: timerfd: %v; will not lock then", e)
			return
		}
		// the two clocks are read one after the other: not quite equal
		if now := asleep(); now-slept > 100*time.Millisecond {
			slept = now
			lock()
		}
		if _, err := f.Read(b); err != nil && !errors.Is(err, syscall.ECANCELED) {
			log.Printf("after sleep: %v; will not lock then", err)
			return
		}
	}
}
