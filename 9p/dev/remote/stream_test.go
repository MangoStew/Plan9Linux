package remote

import (
	"bytes"
	"context"
	"io"
	"math/rand"
	"net"
	"strings"
	"testing"
	"time"

	"plan9linux/9p/client9p"
	"plan9linux/9p/dev/ipnet"
	"plan9linux/9p/proto"
	"plan9linux/9p/srv9p"
)

// late is a connection whose bytes arrive some time later.
type late struct {
	net.Conn
	q chan sent
}
type sent struct {
	b  []byte
	at time.Time
}

func newLate(c net.Conn, d time.Duration) *late {
	l := &late{c, make(chan sent, 10000)}
	go func() {
		for s := range l.q {
			time.Sleep(time.Until(s.at.Add(d)))
			c.Write(s.b)
		}
	}()
	return l
}
func (l *late) Write(p []byte) (int, error) {
	l.q <- sent{bytes.Clone(p), time.Now()}
	return len(p), nil
}

// farNet is a /net that is some ms away, and a call from it to a listener.
func farNet(t *testing.T, d time.Duration) (root *Node, call net.Conn, dir string) {
	t.Helper()
	a, b := net.Pipe()
	dev := ipnet.New("/net").Root()
	go (&srv9p.Server{Attach: func(_, _ string) (srv9p.Node, error) { return dev, nil }}).ServeConn(newLate(a, d))
	up, err := client9p.Dial(newLate(b, d))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { up.Close() })
	f, err := up.Attach("u", "")
	if err != nil {
		t.Fatal(err)
	}
	root = New(f)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	ctl := open(t, root, "tcp/clone", proto.ORDWR)
	t.Cleanup(func() { ctl.Close() })
	num := make([]byte, 20)
	n, err := ctl.Read(ctx, num, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ctl.Write(ctx, []byte("connect "+strings.Replace(l.Addr().String(), ":", "!", 1)), 0); err != nil {
		t.Fatal(err)
	}
	if call, err = l.Accept(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { call.Close() })
	return root, call, "tcp/" + string(num[:n])
}

var ctx = context.Background()

func open(t *testing.T, root *Node, name string, mode uint8) srv9p.Handle {
	t.Helper()
	var n srv9p.Node = root
	var err error
	for _, e := range strings.Split(name, "/") {
		if n, err = n.(srv9p.Dir).Walk(e); err != nil {
			t.Fatal(name, err)
		}
	}
	h, err := n.(srv9p.Opener).Open(ctx, mode)
	if err != nil {
		t.Fatal(name, err)
	}
	return h
}

func noise(n int) []byte {
	b := make([]byte, n)
	rand.New(rand.NewSource(int64(n))).Read(b)
	return b
}

// All of it comes, once and in order, however it is read: in sizes that
// change, by handles that are closed in between, by two at a time, by reads
// that are given up.
func TestStreamRead(t *testing.T) {
	root, call, dir := farNet(t, time.Millisecond)
	want := noise(9 << 20)
	go func() {
		for i := 0; i < len(want); {
			n := min(rand.Intn(300000)+1, len(want)-i)
			call.Write(want[i : i+n])
			i += n
		}
		call.Close()
	}()
	var got []byte
	h := open(t, root, dir+"/data", proto.OREAD)
	var h2 srv9p.Handle
	most := 0
	for i := 0; ; i++ {
		if i%23 == 22 {
			h.Close()
			h = open(t, root, dir+"/data", proto.OREAD)
		}
		if i%31 == 5 && h2 == nil {
			h2 = open(t, root, dir+"/data", proto.ORDWR)
		} else if i%31 == 15 && h2 != nil {
			h2.Close()
			h2 = nil
		}
		from := h
		if h2 != nil && i%2 == 0 {
			from = h2
		}
		c, stop := ctx, func() {}
		if i%7 == 3 {
			c, stop = context.WithTimeout(ctx, time.Duration(rand.Intn(2000))*time.Microsecond)
		}
		b := make([]byte, []int{128 << 10, 128 << 10, 128 << 10, 1, 49, 5000, 100000}[rand.Intn(7)])
		n, err := from.Read(c, b, 0)
		most = max(most, len(from.(*handle).r.next))
		stop()
		if err != nil && c.Err() != nil {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			break
		}
		got = append(got, b[:n]...)
	}
	if !bytes.Equal(got, want) {
		i := 0
		for i < min(len(got), len(want)) && got[i] == want[i] {
			i++
		}
		t.Errorf("got %d bytes of %d, differ at %d", len(got), len(want), i)
	}
	if most < 3 {
		t.Errorf("at most %d reads ahead", most)
	}
}

// Writes arrive in order, before a hangup that comes after them, and before
// the connection goes when all is closed.
func TestStreamWrite(t *testing.T) {
	for _, hangup := range []bool{true, false} {
		root, call, dir := farNet(t, time.Millisecond)
		want := noise(5<<20 + 17)
		got := make(chan []byte)
		go func() { b, _ := io.ReadAll(call); got <- b }()
		h := open(t, root, dir+"/data", proto.ORDWR)
		ctl := open(t, root, dir+"/ctl", proto.OWRITE)
		most := 0
		for i := 0; i < len(want); {
			n := min([]int{128 << 10, 128 << 10, 128 << 10, 70000, 100}[rand.Intn(5)], len(want)-i)
			n, err := h.Write(ctx, want[i:i+n], 0)
			if err != nil {
				t.Fatal(err)
			}
			most = max(most, len(h.(*handle).w.next))
			i += n
		}
		if hangup {
			ctl.Write(ctx, []byte("hangup"), 0)
		} else {
			h.Close()
			ctl.Write(ctx, []byte("hangup"), 0)
		}
		if b := <-got; !bytes.Equal(b, want) {
			t.Errorf("hangup %v: got %d bytes of %d", hangup, len(b), len(want))
		}
		if most < 2 {
			t.Errorf("at most %d writes ahead", most)
		}
	}
}

// A write to a connection that is gone fails, if later.
func TestStreamWriteError(t *testing.T) {
	root, call, dir := farNet(t, time.Millisecond)
	call.(*net.TCPConn).SetLinger(0)
	call.Close()
	h := open(t, root, dir+"/data", proto.ORDWR)
	b := make([]byte, 128<<10)
	for i := 0; i < 20; i++ {
		if _, err := h.Write(ctx, b, 0); err != nil {
			return
		}
	}
	t.Error("no error")
}

// The point of it: at 10 ms there and back one block at a time gives 12 MB/s.
func TestStreamSpeed(t *testing.T) {
	root, call, dir := farNet(t, 5*time.Millisecond)
	const size = 32 << 20
	go func() { call.Write(make([]byte, size)); io.Copy(io.Discard, call) }()
	h := open(t, root, dir+"/data", proto.ORDWR)
	b := make([]byte, 128<<10)
	t0 := time.Now()
	for n := 0; n < size; {
		k, err := h.Read(ctx, b, 0)
		if err != nil || k == 0 {
			t.Fatal(k, err)
		}
		n += k
	}
	r := time.Since(t0)
	t0 = time.Now()
	for n := 0; n < size; {
		k, err := h.Write(ctx, b, 0)
		if err != nil {
			t.Fatal(err)
		}
		n += k
	}
	w := time.Since(t0)
	t.Logf("read %.0f MB/s, write %.0f MB/s", size/1e6/r.Seconds(), size/1e6/w.Seconds())
	if one := size / (128 << 10) * 10 * time.Millisecond; r > one/2 || w > one/2 {
		t.Errorf("read %v, written %v; one at a time is %v", r, w, one)
	}
}
