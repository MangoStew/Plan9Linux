package dp9ik

import (
	"bytes"
	"encoding/hex"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"plan9linux/9p/internal/ed448pak"
)

func must(k *Key, err error) *Key {
	if err != nil {
		panic(err)
	}
	return k
}

func run(t *testing.T, ck []*Key, sk *Key, user string, mangle func(net.Conn) net.Conn) (c, s *Session, ce, se error) {
	t.Helper()
	a, b := net.Pipe()
	for _, x := range []net.Conn{a, b} {
		x.SetDeadline(time.Now().Add(10 * time.Second))
	}
	var cc net.Conn = a
	if mangle != nil {
		cc = mangle(a)
	}
	done := make(chan bool)
	go func() { s, se = Server(b, sk); b.Close(); done <- true }()
	c, ce = Client(cc, ck, user)
	a.Close()
	<-done
	return
}

func TestNoServer(t *testing.T) {
	k := must(NewKey("home", "glenda", "open sesame"))
	k2 := must(NewKey("home", "glenda", "open sesame"))
	other := must(NewKey("work", "glenda", "x"))
	c, s, ce, se := run(t, []*Key{other, k}, k2, "glenda", nil)
	if ce != nil || se != nil {
		t.Fatal(ce, se)
	}
	if !bytes.Equal(c.Secret, s.Secret) || len(c.Secret) != 256 || s.User != "glenda" {
		t.Fatalf("%q %q", s.User, c.User)
	}
	if c2, _, _, _ := run(t, []*Key{k}, k2, "", nil); bytes.Equal(c.Secret, c2.Secret) {
		t.Fatal("the same secret twice")
	}
	for what, bad := range map[string]*Key{
		"password": must(NewKey("home", "glenda", "open sesamE")),
		"user":     must(NewKey("home", "bootes", "open sesame")),
		"domain":   must(NewKey("away", "glenda", "open sesame")),
	} {
		if _, _, ce, se := run(t, []*Key{bad}, k, "", nil); ce == nil || se == nil {
			t.Errorf("wrong %s: %v, %v", what, ce, se)
		}
	}
	if _, _, ce, _ := run(t, []*Key{k}, k2, "bootes", nil); ce == nil {
		t.Error("used another user's key")
	}
}

// flipper changes one byte of what the client reads.
type flipper struct {
	net.Conn
	at int
}

func (f *flipper) Read(p []byte) (int, error) {
	n, err := f.Conn.Read(p)
	if f.at >= 0 && f.at < n {
		p[f.at] ^= 1
	}
	f.at -= n
	return n, err
}

// Any change to the server's messages must fail or be of no account to the
// secret: they are its challenge, key, and authenticator.
func TestTamper(t *testing.T) {
	k := must(NewKey("home", "glenda", "pw"))
	hello := len("dp9ik@home") + 1
	for _, at := range []int{hello + 77, hello + treqLen, hello + treqLen + 55, hello + treqLen + pakLen, hello + treqLen + pakLen + authLen - 1} {
		c, s, ce, se := run(t, []*Key{k}, k, "", func(n net.Conn) net.Conn { return &flipper{n, at} })
		if ce == nil {
			t.Errorf("byte %d changed: client accepted (%v %v %v)", at, c != nil, s != nil, se)
		}
	}
}

// fakeAS answers one PAK and one ticket request, as authsrv(6) says.
func fakeAS(t *testing.T, users map[string]*Key, speaksFor func(h, u string) bool) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			b, _ := readN(c, treqLen+2*pakLen)
			tr := parseTreq(b)
			if tr.typ != authPAK {
				c.Close()
				continue
			}
			s, h := users[tr.authid], users[tr.hostid]
			xs, xh := ed448pak.New(s.hash, false), ed448pak.New(h.hash, false)
			ks, _ := xs.Finish(b[treqLen : treqLen+pakLen])
			kh, _ := xh.Finish(b[treqLen+pakLen:])
			c.Write(append(append([]byte{authOK}, xs.Y...), xh.Y...))
			b, _ = readN(c, treqLen)
			if tr = parseTreq(b); tr.typ != authTreq {
				c.Write(putName([]byte{authErr}, "bad type", 64))
				c.Close()
				continue
			}
			k := &ticket{chal: tr.chal, cuid: tr.hostid, suid: tr.uid, key: random(32)}
			if !speaksFor(tr.hostid, tr.uid) {
				k.suid = ""
			}
			c.Write(append(append([]byte{authOK}, seal("Tc", kh, k.marshal())...), seal("Ts", ks, k.marshal())...))
			c.Close()
		}
	}()
	return l.Addr().String()
}

func TestAuthServer(t *testing.T) {
	users := map[string]*Key{"bootes": must(NewKey("d", "bootes", "host pw")), "glenda": must(NewKey("d", "glenda", "bunny"))}
	allowed := true
	addr := fakeAS(t, users, func(h, u string) bool { return allowed })
	g := must(NewKey("d", "glenda", "bunny"))
	g.Auth = addr
	c, s, ce, se := run(t, []*Key{g}, users["bootes"], "", nil)
	if ce != nil || se != nil || s.User != "glenda" || !bytes.Equal(c.Secret, s.Secret) {
		t.Fatal(ce, se)
	}
	allowed = false
	if _, _, _, se := run(t, []*Key{g}, users["bootes"], "", nil); se == nil {
		t.Error("a user it may not speak for")
	}
	allowed = true
	bad := must(NewKey("d", "glenda", "rabbit"))
	bad.Auth = addr
	if _, _, ce, _ := run(t, []*Key{bad}, users["bootes"], "", nil); ce == nil || !strings.Contains(ce.Error(), "wrong password") {
		t.Error(ce)
	}
}

func TestGarbageClient(t *testing.T) {
	k := must(NewKey("d", "glenda", "bunny"))
	for _, in := range []string{"", "x", "dp9ik e\x00", strings.Repeat("a", 5000), "dp9ik d\x00" + strings.Repeat("\x00", 500), "dp9ik d\x00" + strings.Repeat("\xff", 500)} {
		a, b := net.Pipe()
		go func() { go io.Copy(io.Discard, a); io.WriteString(a, in); a.Close() }()
		b.SetDeadline(time.Now().Add(5 * time.Second))
		if s, err := Server(b, k); err == nil {
			t.Errorf("%.20q: accepted as %s", in, s.User)
		}
		b.Close()
	}
}

func TestKeys(t *testing.T) {
	f := filepath.Join(t.TempDir(), "keys")
	os.WriteFile(f, []byte("# mine\n\nkey proto=p9sk1 dom=x user=y !password=z\n"+
		"key proto=dp9ik dom=home user=glenda !password='it''s a secret' auth=box\n"+
		"key proto=dp9ik dom=h2 user=g !hex=000102030405060708090a0b0c0d0e0f\n"), 0644)
	if _, err := ReadKeys(f); err == nil {
		t.Fatal("readable by others: accepted")
	}
	os.Chmod(f, 0600)
	ks, err := ReadKeys(f)
	if err != nil || len(ks) != 2 || ks[0].Auth != "box" || ks[1].Dom != "h2" {
		t.Fatal(ks, err)
	}
	ks[0].Auth = ""
	if _, _, ce, se := run(t, ks, must(NewKey("home", "glenda", "it's a secret")), "", nil); ce != nil || se != nil {
		t.Fatal(ce, se)
	}
	for _, l := range []string{"kex", "key proto=dp9ik dom=a user=b", "key proto=dp9ik dom=a user=b !password='x", "key proto=dp9ik user=b !password=x", "key proto=dp9ik dom=a user=b !hex=00"} {
		os.WriteFile(f, []byte(l+"\n"), 0600)
		if _, err := ReadKeys(f); err == nil {
			t.Errorf("%q accepted", l)
		}
	}
}

func TestLayout(t *testing.T) { // authsrv.h's TICKREQLEN and offsets
	tr := &treq{typ: 1, authid: "a", dom: "d", hostid: "h", uid: "u"}
	b := tr.marshal()
	if len(b) != 141 || b[1] != 'a' || b[29] != 'd' || b[85] != 'h' || b[113] != 'u' || *parseTreq(b) != *tr {
		t.Fatal(hex.EncodeToString(b))
	}
}
