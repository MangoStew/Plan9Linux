package main

import (
	"testing"
	"time"
)

// A machine that doesn't sleep: nothing locks. (That one that does is locked
// takes a real sleep.)
func TestAfterSleepAwake(t *testing.T) {
	locked, ended := make(chan bool, 1), make(chan bool)
	go func() { afterSleep(func() { locked <- true }); close(ended) }()
	select {
	case <-locked:
		t.Error("locked without a sleep")
	case <-ended:
		t.Error("gave up waiting")
	case <-time.After(300 * time.Millisecond):
	}
	if a, b := asleep(), asleep(); a < -time.Second || b-a > 100*time.Millisecond {
		t.Errorf("asleep: %v, %v", a, b)
	}
}
