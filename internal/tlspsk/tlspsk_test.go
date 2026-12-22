package tlspsk

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

// The TLS 1.2 PRF test vector for SHA-256 that implementations share
// (mailing list of the TLS working group, 2009).
func TestPRF(t *testing.T) {
	un := func(s string) []byte { b, _ := hex.DecodeString(s); return b }
	got := prf(un("9bbe436ba940f017b17652849a71db35"), "test label", un("a0ba9f936cda311827a6f796ffd5198c"), 100)
	want := un("e3f229ba727be17b8d122620557cd453c2aab21d07c3d495329b52d4e61edb5a6b301791e90d35c9c9a46b4e14baf9af0fa022f7077def17abfd3797c0564bab4fbc91666e9def9b97fce34f796789baa48082d122ee42c5a72e5a5110fff70187347b66")
	if !bytes.Equal(got, want) {
		t.Fatalf("%x", got)
	}
}

// tcp is a real socket pair: net.Pipe would deadlock on simultaneous alerts.
func tcp(t testing.TB) (net.Conn, net.Conn) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	a, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	b, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []net.Conn{a, b} {
		c.SetDeadline(time.Now().Add(20 * time.Second))
		t.Cleanup(func() { c.Close() })
	}
	return a, b
}

func pair(t testing.TB, k1, k2 []byte) (c, s *Conn, cerr, serr error, raw [2]net.Conn) {
	a, b := tcp(t)
	done := make(chan bool)
	go func() { s, serr = Server(b, k2); done <- true }()
	c, cerr = Client(a, k1)
	<-done
	return c, s, cerr, serr, [2]net.Conn{a, b}
}

func key() []byte { b := make([]byte, 256); rand.Read(b); return b }

func TestConn(t *testing.T) {
	k := key()
	c, s, e1, e2, _ := pair(t, k, k)
	if e1 != nil || e2 != nil {
		t.Fatal(e1, e2)
	}
	big := make([]byte, 300000)
	rand.Read(big)
	for _, d := range [][2]*Conn{{c, s}, {s, c}} {
		go d[0].Write(big)
		got := make([]byte, len(big))
		if _, err := io.ReadFull(d[1], got); err != nil || !bytes.Equal(got, big) {
			t.Fatal("transfer", err)
		}
	}
	c.Write([]byte("bye"))
	c.Close()
	if b, err := io.ReadAll(s); err != nil || string(b) != "bye" {
		t.Fatalf("%q %v", b, err)
	}
}

func TestWrongKey(t *testing.T) {
	_, _, e1, e2, _ := pair(t, key(), key())
	if e1 == nil || e2 == nil {
		t.Fatal("different secrets accepted:", e1, e2)
	}
}

// Changed, repeated and cut-off traffic.
func TestTamper(t *testing.T) {
	for _, how := range []string{"flip", "replay", "cut", "plain"} {
		k := key()
		c, s, _, _, raw := pair(t, k, k)
		a, b := tcp(t) // record what the client writes
		c.Conn = a
		c.Write([]byte("hello"))
		rec := make([]byte, 5+5+16)
		io.ReadFull(b, rec)
		send, wantN := rec, 0
		switch how {
		case "flip":
			send[7] ^= 1
		case "replay":
			send, wantN = append(bytes.Clone(rec), rec...), 5
		case "cut":
			wantN = 5
		case "plain":
			send = []byte{recData, 3, 3, 0, 5, 'h', 'e', 'l', 'l', 'o'}
		}
		raw[0].Write(send)
		raw[0].Close()
		got, err := io.ReadAll(s)
		if err == nil || len(got) != wantN {
			t.Errorf("%s: read %q, %v", how, got, err)
		}
	}
}

func TestGarbage(t *testing.T) {
	for _, in := range []string{"", "GET / HTTP/1.0\r\n\r\n", "\x16\x03\x01\x00\x05\x01\xff\xff\xff\x00",
		"\x16\x03\x03\x00\x04\x01\x00\x00\x00", "\x16\x03\x03\x00\x00", strings.Repeat("\x16\x03\x03\x40\x00"+strings.Repeat("a", 16384), 9)} {
		a, b := tcp(t)
		go func() { a.Write([]byte(in)); a.(*net.TCPConn).CloseWrite(); io.Copy(io.Discard, a) }()
		if _, err := Server(b, key()); err == nil {
			t.Fatalf("%.20q accepted", in)
		}
		b.Close()
	}
}

func BenchmarkWrite(b *testing.B) {
	k := key()
	c, s, _, _, raw := pair(b, k, k)
	raw[0].SetDeadline(time.Time{})
	raw[1].SetDeadline(time.Time{})
	go io.Copy(io.Discard, s)
	buf := make([]byte, 65536)
	b.SetBytes(int64(len(buf)))
	for b.Loop() {
		c.Write(buf)
	}
}
