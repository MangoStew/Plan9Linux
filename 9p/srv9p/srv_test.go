package srv9p

import (
	"context"
	"os"
	"syscall"
	"testing"
)

func TestErrString(t *testing.T) {
	hung := &Error{Plan9: "i/o on hungup channel", Errno: syscall.EPIPE}
	for _, c := range []struct {
		err           error
		plan9, kernel string
	}{
		{syscall.ECONNREFUSED, "connection refused", "Connection refused"},
		{syscall.EPIPE, "i/o on hungup channel", "Broken pipe"},
		{hung, "i/o on hungup channel", "Broken pipe"},
		{context.Canceled, "interrupted", "Interrupted system call"},
		{os.ErrNotExist, "file does not exist", "file does not exist"},
		{&os.PathError{Op: "open", Path: "/secret/host/path", Err: syscall.EBUSY}, "device or resource busy", "Device or resource busy"},
	} {
		if got := errString(c.err, false); got != c.plan9 {
			t.Errorf("%v plan9: %q, want %q", c.err, got, c.plan9)
		}
		if got := errString(c.err, true); got != c.kernel {
			t.Errorf("%v kernel: %q, want %q", c.err, got, c.kernel)
		}
	}
}
