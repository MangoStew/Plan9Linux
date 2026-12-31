package wmsrv

import (
	"context"
	"testing"
)

// A slow reader ends with what is, and gets no line twice.
func TestEvents(t *testing.T) {
	var e Events
	h := e.Open("stopped")
	for range 3 {
		e.Send("playing")
		e.Send("paused")
	}
	e.Send("playing")
	b := make([]byte, 100)
	if n, err := h.(*eventHandle).Read(context.Background(), b, 0); string(b[:n]) != "stopped\npaused\nplaying\n" {
		t.Errorf("%q %v", b[:n], err)
	}
}
