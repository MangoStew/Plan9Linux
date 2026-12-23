package remote

import (
	"context"
	"errors"
	"net"
	"os"
	"testing"

	"plan9linux/9p/client9p"
	"plan9linux/9p/dev/ufs"
	"plan9linux/9p/proto"
	"plan9linux/9p/srv9p"
)

func TestLink(t *testing.T) {
	d := t.TempDir()
	os.WriteFile(d+"/f", []byte("hello, world"), 0644)
	dev := &srv9p.TextFile{Name: "dev", Perm: 0666, Get: func() (string, error) { return "device", nil }}
	devs := srv9p.NewDir("/", 0555, dev)
	files, _ := ufs.New(d)
	s := &srv9p.Server{Attach: func(_, a string) (srv9p.Node, error) {
		if a == "dev" {
			return devs, nil
		}
		return files, nil
	}}
	var last net.Conn
	down, dials := false, 0
	dial := func() (*client9p.Conn, error) {
		if down {
			return nil, errors.New("down")
		}
		a, b := net.Pipe()
		last, dials = b, dials+1
		go s.ServeConn(b)
		return client9p.Dial(a)
	}
	c, err := dial()
	if err != nil {
		t.Fatal(err)
	}
	l := NewLink(c, dial)
	cut := func() {
		last.Close()
		for l.conn.Err() == nil {
		}
	}
	root, err := l.Attach("u", "")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	n, err := root.Walk("f")
	if err != nil {
		t.Fatal(err)
	}
	h, err := n.(srv9p.Opener).Open(ctx, proto.ORDWR)
	if err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 5)
	h.Read(ctx, b, 0)
	cut()
	if k, err := h.Read(ctx, b, 7); string(b[:k]) != "world" || err != nil {
		t.Errorf("%q %v", b[:k], err)
	}
	cut()
	if _, err := h.Write(ctx, []byte("J"), 0); err != nil {
		t.Error(err)
	}
	if b, _ := os.ReadFile(d + "/f"); string(b) != "Jello, world" {
		t.Errorf("%q", b)
	}
	cut()
	if l, err := root.List(); len(l) != 1 || err != nil {
		t.Error(l, err)
	}
	// h when something else has made the new connection
	cut()
	if _, err := root.Stat(); err != nil {
		t.Error(err)
	}
	if k, err := h.Read(ctx, b, 0); string(b[:k]) != "Jello" || err != nil {
		t.Errorf("%q %v", b[:k], err)
	}
	// an open device isn't opened again, but can be anew
	droot, err := l.Attach("u", "dev")
	if err != nil {
		t.Fatal(err)
	}
	dn, _ := droot.Walk("dev")
	dh, err := dn.(srv9p.Opener).Open(ctx, proto.OREAD)
	if err != nil {
		t.Fatal(err)
	}
	cut()
	if _, err := dh.Read(ctx, b, 0); err == nil {
		t.Error("device read went on")
	}
	if dh, err = dn.(srv9p.Opener).Open(ctx, proto.OREAD); err != nil {
		t.Error(err)
	}
	// down for a while
	down = true
	cut()
	if _, err := n.Stat(); err == nil {
		t.Error("stat without a connection")
	}
	down = false
	l.tried = l.tried.Add(-redialEvery)
	if _, err := n.Stat(); err != nil {
		t.Error(err)
	}
	h.Close()
	before := dials
	l.Close()
	if _, err := n.Stat(); err == nil || dials != before {
		t.Error("used after Close")
	}
}
