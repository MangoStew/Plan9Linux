package remote

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"plan9linux/9p/client9p"
	"plan9linux/9p/dev/ufs"
	"plan9linux/9p/proto"
	"plan9linux/9p/srv9p"
)

// blocker's reads block until flushed; it reports the flush.
type blocker struct{ flushed chan bool }

func (b *blocker) Stat() (proto.Dir, error) {
	return proto.Dir{Qid: proto.Qid{Path: 99}, Mode: 0444, Name: "block"}, nil
}
func (b *blocker) Open(context.Context, uint8) (srv9p.Handle, error) { return b, nil }
func (b *blocker) Read(ctx context.Context, _ []byte, _ int64) (int, error) {
	<-ctx.Done()
	b.flushed <- true
	return 0, ctx.Err()
}
func (b *blocker) Write(context.Context, []byte, int64) (int, error) { return 0, srv9p.ErrPerm }
func (b *blocker) Close() error                                      { return nil }

func serve(t *testing.T, attach func(u, a string) (srv9p.Node, error)) *client9p.Conn {
	t.Helper()
	a, b := net.Pipe()
	go (&srv9p.Server{Attach: attach}).ServeConn(a)
	c, err := client9p.Dial(b)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func TestRelay(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	val := "old"
	blk := &blocker{make(chan bool, 1)}
	big := strings.Repeat("0123456789", 20000) // more than one message
	var wrote int
	tree := srv9p.NewDir("/", 0555,
		&srv9p.TextFile{Name: "val", Perm: 0666,
			Get: func() (string, error) { return val, nil },
			Put: func(m string) error { val = m; return nil }},
		&srv9p.TextFile{Name: "big", Perm: 0666,
			Get: func() (string, error) { return big, nil },
			Put: func(m string) error { wrote += len(m); return nil }},
		srv9p.NewDir("sub", 0555, &srv9p.TextFile{Name: "ro", Perm: 0444,
			Get: func() (string, error) { return "ro", nil }}),
		blk)
	up := serve(t, func(_, a string) (srv9p.Node, error) {
		if a != "7" {
			return nil, srv9p.ErrNotFound
		}
		return tree, nil
	})
	down := serve(t, func(u, a string) (srv9p.Node, error) {
		f, err := up.Attach(u, a)
		if err != nil {
			return nil, err
		}
		return New(f), nil
	})

	if _, err := down.Attach("me", "8"); err == nil || err.Error() != srv9p.ErrNotFound.Error() {
		t.Fatalf("attach error not passed on: %v", err)
	}
	root, err := down.Attach("me", "7")
	if err != nil {
		t.Fatal(err)
	}
	read := func(p string) string {
		t.Helper()
		f, err := root.OpenPath(ctx, p, proto.OREAD)
		if err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		defer f.Clunk()
		b, err := f.ReadAll(ctx)
		if err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		return string(b)
	}
	if s := read("sub/ro"); s != "ro" {
		t.Fatalf("sub/ro = %q", s)
	}
	if s := read("big"); s != big {
		t.Fatalf("big: %d bytes, want %d", len(s), len(big))
	}
	if d := read(""); !strings.Contains(d, "val") || !strings.Contains(d, "sub") {
		t.Fatalf("listing %q", d)
	}

	f, err := root.Walk("val")
	if err != nil {
		t.Fatal(err)
	}
	nd := proto.NullDir()
	nd.Length = 0 // what v9fs sends for `echo > val`
	if err := f.Wstat(nd); err != nil {
		t.Fatalf("truncate: %v", err)
	}
	if err := f.Open(ctx, proto.OWRITE); err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt(ctx, []byte("new"), 0); err != nil {
		t.Fatal(err)
	}
	if s := read("val"); s != "new" {
		t.Fatalf("val = %q", s)
	}

	// a write larger than the message size is cut, not fatal
	w, err := root.OpenPath(ctx, "big", proto.OWRITE)
	if err != nil {
		t.Fatal(err)
	}
	n, err := w.WriteAt(ctx, []byte(big), 0)
	if err != nil || n == 0 || n != wrote {
		t.Fatalf("big write: n=%d wrote=%d err=%v", n, wrote, err)
	}

	if _, err := root.Walk("nope"); err == nil || err.Error() != srv9p.ErrNotFound.Error() {
		t.Fatalf("missing file: %v", err)
	}
	if _, err := root.OpenPath(ctx, "sub/ro", proto.OWRITE); err == nil {
		t.Fatal("opened a read-only file for writing")
	}
	v, _ := root.Walk("val")
	if err := v.Remove(); err == nil {
		t.Fatal("removed a synthetic file")
	}

	// a flush reaches the server behind
	b, err := root.OpenPath(ctx, "block", proto.OREAD)
	if err != nil {
		t.Fatal(err)
	}
	short, stop := context.WithTimeout(ctx, 50*time.Millisecond)
	defer stop()
	if _, err := b.ReadAt(short, make([]byte, 10), 0); err == nil {
		t.Fatal("blocking read returned")
	}
	select {
	case <-blk.flushed:
	case <-ctx.Done():
		t.Fatal("flush did not reach the server")
	}
}

// counter counts the requests that pass, by their type.
type counter struct {
	net.Conn
	n map[uint8]int
}

func (c *counter) Write(p []byte) (int, error) {
	if len(p) > 4 {
		c.n[p[4]]++
	}
	return c.Conn.Write(p)
}

// Another machine is asked once for a walk, and its qids are passed on.
func TestFewRequests(t *testing.T) {
	d := t.TempDir()
	files, _ := ufs.New(d)
	a, b := net.Pipe()
	go (&srv9p.Server{Attach: func(_, _ string) (srv9p.Node, error) { return files, nil }}).ServeConn(a)
	cn := &counter{b, map[uint8]int{}}
	up, err := client9p.Dial(cn)
	if err != nil {
		t.Fatal(err)
	}
	defer up.Close()
	down := serve(t, func(u, a string) (srv9p.Node, error) {
		f, err := up.Attach(u, a)
		if err != nil {
			return nil, err
		}
		return New(f), nil
	})
	root, err := down.Attach("u", "")
	if err != nil {
		t.Fatal(err)
	}
	f, err := root.Walk("")
	if err != nil {
		t.Fatal(err)
	}
	clear(cn.n)
	if err := f.Create("x", 0600, proto.OWRITE); err != nil {
		t.Fatal(err)
	}
	if cn.n[proto.Tstat] != 0 || cn.n[proto.Twalk] > 1 || cn.n[proto.Tcreate] != 1 {
		t.Errorf("create: %v", cn.n)
	}
	clear(cn.n)
	g, err := root.Walk("x")
	if err != nil {
		t.Fatal(err)
	}
	if cn.n[proto.Tstat] != 0 || cn.n[proto.Twalk] != 1 {
		t.Errorf("walk: %v", cn.n)
	}
	if st, err := g.Stat(); err != nil || g.Qid != st.Qid || f.Qid.Path != st.Qid.Path {
		t.Errorf("qids: walk %v, create %v, stat %v %v", g.Qid, f.Qid, st.Qid, err)
	}
	// the qid of a walk isn't kept: the file may change
	if _, err := f.WriteAt(context.Background(), []byte("more"), 0); err != nil {
		t.Fatal(err)
	}
	clear(cn.n)
	if err := g.Open(context.Background(), proto.OREAD); err != nil {
		t.Fatal(err)
	}
	if cn.n[proto.Topen] != 1 || cn.n[proto.Tstat]+cn.n[proto.Twalk] != 0 {
		t.Errorf("open: %v", cn.n)
	}
	if st, err := files.Walk("x"); err != nil {
		t.Error(err)
	} else if d, _ := st.Stat(); g.Qid != d.Qid {
		t.Errorf("open's qid %v, the file's %v", g.Qid, d.Qid)
	}
}

// attached is a root that counts the attaches that are over.
type attached struct {
	*srv9p.StaticDir
	over chan bool
}

func (a *attached) Detach() { a.over <- true }

// The far server is told when an attach is over, not only when we hang up.
func TestDetach(t *testing.T) {
	over := make(chan bool, 1)
	up := serve(t, func(_, _ string) (srv9p.Node, error) {
		return &attached{srv9p.NewDir("/", 0555), over}, nil
	})
	down := serve(t, func(u, a string) (srv9p.Node, error) {
		f, err := up.Attach(u, a)
		if err != nil {
			return nil, err
		}
		return New(f), nil
	})
	root, err := down.Attach("me", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := root.Stat(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-over:
		t.Fatal("over too early")
	default:
	}
	root.Clunk()
	select {
	case <-over:
	case <-time.After(5 * time.Second):
		t.Fatal("the attach is still there")
	}
}

// A lost connection says so by itself, and is closed on our side too.
func TestDone(t *testing.T) {
	a, b := net.Pipe()
	go (&srv9p.Server{Attach: func(_, _ string) (srv9p.Node, error) { return nil, srv9p.ErrPerm }}).ServeConn(a)
	c, err := client9p.Dial(b)
	if err != nil {
		t.Fatal(err)
	}
	a.Close()
	select {
	case <-c.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("not told")
	}
	if _, err := b.Write([]byte{0}); err == nil || c.Err() == nil {
		t.Fatal("still open")
	}
}
