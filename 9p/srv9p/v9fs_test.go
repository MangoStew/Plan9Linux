package srv9p

import (
	"testing"

	"plan9linux/9p/proto"
)

func TestKernelAtLeast(t *testing.T) {
	for r, want := range map[string]bool{"7.3.8": true, "7.3.8-1-ewe": true, "7.3.7": true, "7.3.6-gnu": false, "7.3": false,
		"7.4.0-rc1": true, "7.4-rc1": true, "8.0": true, "6.18.60": false, "": false, "x": false} {
		if got := kernelAtLeast(r, 7, 3, 7); got != want {
			t.Errorf("%q: %v", r, got)
		}
	}
}

func TestTopUp(t *testing.T) {
	const unit = 1000
	for _, c := range []struct {
		n0, got, off, n uint32 // read n0 at 0, got; then read n at off
		first           bool
	}{
		{100, 10, 10, 90, true}, {100, 10, 10, 100, false}, {100, 100, 100, 100, false}, {100, 10, 20, 90, false},
		{unit, 10, 10, unit - 10, true}, {unit, 10, 10, unit, true}, {unit, 10, 10, unit - 5, true}, {unit, 10, 10, 50, false},
	} {
		fd := &fid{lastCount: c.n0, lastN: c.got}
		if first, second := fd.topUp(&proto.Fcall{Offset: uint64(c.off), Count: c.n}, unit); first != c.first || second {
			t.Errorf("%+v: %v %v", c, first, second)
		}
	}
	// the second one is told once, and only for the same request
	fd := &fid{lastOff: 10, lastCount: 90, again: true}
	f := &proto.Fcall{Offset: 10, Count: 90}
	if _, s := fd.topUp(f, unit); !s {
		t.Error("not known")
	}
	if a, b := fd.topUp(f, unit); a || b {
		t.Error("told twice: a program would see the end of the file")
	}
	fd.again = true
	if _, s := fd.topUp(&proto.Fcall{Offset: 10, Count: 100}, unit); s || fd.again {
		t.Error("another read taken for it")
	}
}

type endless struct{ Node }

func (endless) Endless() bool { return true }

func TestTold(t *testing.T) {
	defer func(v bool) { v9fsAgain = v }(v9fsAgain)
	v9fsAgain = true
	k, plain := &fid{kernel: true}, &fid{}
	length := func(c *conn, fd *fid, n Node, l uint64) uint64 {
		d := proto.Dir{Qid: proto.Qid{Path: 7}, Length: l}
		c.tell(fd, n, &d)
		return d.Length
	}
	c := &conn{}
	if l := length(c, plain, endless{}, 0); l != 0 {
		t.Error("another client is told", l)
	}
	if l := length(&conn{verS: true}, plain, endless{}, 0); l != StreamLen {
		t.Error("our client is told", l)
	}
	if l := length(c, k, nil, 5); l != 5 || c.asksAgain(7, 0) {
		t.Error("another file", l)
	}
	if l := length(c, k, nil, StreamLen); l != StreamLen { // served on from an import
		t.Error("the kernel is told", l)
	}
	if c.asksAgain(7, 0) {
		t.Error("sure too early")
	}
	c.opened(7)
	if !c.asksAgain(7, 0) || c.asksAgain(7, StreamLen) || c.asksAgain(8, 0) {
		t.Error("asksAgain")
	}
	c.cut(7)
	c.opened(7)
	if c.asksAgain(7, 0) {
		t.Error("after a cut")
	}
	v9fsAgain = false
	if l := length(c, k, endless{}, 0); l != 0 || c.asksAgain(7, 0) {
		t.Error("an old kernel is told", l)
	}
}
