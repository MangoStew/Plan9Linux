package main

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"path/filepath"
	"testing"
	"time"
)

// fake is a wmsock.c that answers with what answer says, out of order if it likes.
func fake(t *testing.T, serve func(net.Conn)) string {
	p := filepath.Join(t.TempDir(), "s")
	l, err := net.Listen("unix", p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		if c, err := l.Accept(); err == nil {
			serve(c)
			c.Close()
		}
	}()
	return p
}

func get(c net.Conn) (uint32, string) {
	var h [8]byte
	if _, err := io.ReadFull(c, h[:]); err != nil {
		return 0, ""
	}
	b := make([]byte, binary.LittleEndian.Uint32(h[:]))
	io.ReadFull(c, b)
	return binary.LittleEndian.Uint32(h[4:]), string(b)
}

func put(c net.Conn, tag uint32, s string) {
	b := binary.LittleEndian.AppendUint32(nil, uint32(len(s)))
	c.Write(append(binary.LittleEndian.AppendUint32(b, tag), s...))
}

func TestAsk(t *testing.T) {
	d, err := dial(fake(t, func(c net.Conn) {
		t1, r1 := get(c)
		t2, r2 := get(c)
		put(c, 0, "new 1")
		put(c, t2, "="+r2) // the later one first
		put(c, t1, "="+r1)
		tag, _ := get(c)
		put(c, tag, "=!not an error")
		tag, _ = get(c)
		put(c, tag, "!no such window")
		get(c) // and never answers
	}), events.add)
	if err != nil {
		t.Fatal(err)
	}
	res := make(chan bool, 2)
	for _, r := range []string{"one", "two"} {
		go func() { s, err := d.ask(r); res <- err == nil && s == r }()
	}
	if !<-res || !<-res {
		t.Error("answers went to the wrong asker")
	}
	if s, err := d.ask("snarf"); s != "!not an error" || err != nil {
		t.Errorf("snarf: %q, %v", s, err)
	}
	if _, err := d.ask("wread 9"); err == nil || err.Error() != "no such window" {
		t.Errorf("error: %v", err)
	}
	if _, err := d.ask("last"); err != errGone {
		t.Errorf("after the end: %v", err)
	}
	select {
	case <-d.gone:
	case <-time.After(5 * time.Second):
		t.Error("the end isn't told")
	}
	if _, err := d.ask("more"); err != errGone {
		t.Errorf("long after it: %v", err)
	}
}

func TestEvents(t *testing.T) {
	l := lines{open: map[*eventHandle]bool{}}
	h := &eventHandle{wake: make(chan struct{}, 1)}
	l.open[h] = true
	for range maxQueue + 10 { // nobody reads: add doesn't wait
		l.add("focus 1")
	}
	l.add("close 1")
	if len(h.lines) != maxQueue || h.lines[maxQueue-1] != "close 1\n" {
		t.Errorf("%d lines", len(h.lines))
	}
	h.lines = []string{"label 1 abc\n", "focus 1\n"}
	b := make([]byte, 5)
	got := ""
	for range 5 {
		n, err := h.Read(context.Background(), b, 0)
		if err != nil {
			t.Fatal(err)
		}
		got += string(b[:n])
	}
	if got != "label 1 abc\nfocus 1\n"[:len(got)] || len(got) < 17 {
		t.Errorf("in pieces: %q", got)
	}
	ctx, cancel := context.WithCancel(context.Background())
	h.lines = nil
	cancel()
	select {
	case <-h.wake:
	default:
	}
	if _, err := h.Read(ctx, b, 0); err == nil {
		t.Error("a read given up goes on")
	}
}
