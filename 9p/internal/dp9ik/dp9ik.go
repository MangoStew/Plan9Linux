// Package dp9ik is 9front's authentication: p9any choosing dp9ik, both
// sides, with an authentication server or without (authsrv(6)). Written from
// that page and from drawterm's cpu.c and libauthsrv (MIT licence).
//
// Without an authentication server the client makes the tickets itself, as
// drawterm does: this works when it is the user the server runs as, with
// the same password. Both prove they know it; neither can be used to guess
// it, except by trying one password per connection.
package dp9ik

import (
	"bytes"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/chacha20poly1305"
	"plan9linux/9p/internal/ed448pak"
)

const (
	nameLen  = 28
	domLen   = 48
	chalLen  = 8
	nonceLen = 32
	pakLen   = ed448pak.YLen

	treqLen   = 1 + 3*nameLen + domLen + chalLen
	ticketLen = 12 + chalLen + 2*nameLen + nonceLen + 16
	authLen   = 12 + chalLen + nonceLen + 16

	authTreq  = 1
	authOK    = 4
	authErr   = 5
	authOKvar = 9
	authPAK   = 19
)

// Session is what an authentication gives.
type Session struct {
	User   string // who the client is, to the server
	Secret []byte // the same 256 bytes on both sides
}

// ---- messages ----

type treq struct {
	typ         byte
	authid, dom string
	chal        [chalLen]byte
	hostid, uid string
}

func putName(b []byte, s string, n int) []byte {
	f := make([]byte, n)
	copy(f[:n-1], s)
	return append(b, f...)
}

func getName(b []byte) string {
	if i := bytes.IndexByte(b, 0); i >= 0 {
		return string(b[:i])
	}
	return string(b[:len(b)-1])
}

func (t *treq) marshal() []byte {
	b := append(make([]byte, 0, treqLen), t.typ)
	b = putName(b, t.authid, nameLen)
	b = putName(b, t.dom, domLen)
	b = append(b, t.chal[:]...)
	b = putName(b, t.hostid, nameLen)
	return putName(b, t.uid, nameLen)
}

func parseTreq(b []byte) *treq {
	t := &treq{typ: b[0], authid: getName(b[1:29]), dom: getName(b[29:77]),
		hostid: getName(b[85:113]), uid: getName(b[113:141])}
	copy(t.chal[:], b[77:85])
	return t
}

// Tickets and authenticators are sealed: an 8-byte name and a counter, which
// are the nonce, then the text and its tag.
var counter atomic.Uint32

func seal(sig string, key, text []byte) []byte {
	a, err := chacha20poly1305.New(key)
	if err != nil {
		panic(err)
	}
	b := binary.LittleEndian.AppendUint32([]byte("form1 "+sig), counter.Add(1))
	return a.Seal(b, b[:12:12], text, nil)
}

func open(sig string, key, b []byte) ([]byte, error) {
	a, err := chacha20poly1305.New(key)
	if err != nil {
		panic(err)
	}
	if len(b) < 12 || string(b[:8]) != "form1 "+sig {
		return nil, errors.New("not the ticket expected")
	}
	return a.Open(nil, b[:12], b[12:], nil)
}

type ticket struct {
	chal       [chalLen]byte
	cuid, suid string
	key        []byte
}

func (t *ticket) marshal() []byte {
	b := putName(bytes.Clone(t.chal[:]), t.cuid, nameLen)
	b = putName(b, t.suid, nameLen)
	return append(b, t.key...)
}

func openTicket(sig string, key, b []byte) (*ticket, error) {
	p, err := open(sig, key, b)
	if err != nil {
		return nil, err
	}
	t := &ticket{cuid: getName(p[8:36]), suid: getName(p[36:64]), key: p[64:96]}
	copy(t.chal[:], p)
	return t, nil
}

func random(n int) []byte {
	b := make([]byte, n)
	rand.Read(b)
	return b
}

func readN(r io.Reader, n int) ([]byte, error) {
	b := make([]byte, n)
	_, err := io.ReadFull(r, b)
	if err == io.EOF {
		err = io.ErrUnexpectedEOF
	}
	return b, err
}

// readString reads up to a zero byte, and not beyond it.
func readString(r io.Reader) (string, error) {
	var s []byte
	for len(s) < 1024 {
		b, err := readN(r, 1)
		if err != nil {
			return "", err
		}
		if b[0] == 0 {
			return string(s), nil
		}
		s = append(s, b[0])
	}
	return "", errors.New("string too long")
}

func session(t *ticket, crand, srand []byte) *Session {
	s, err := hkdf.Key(sha256.New, t.key, append(bytes.Clone(crand), srand...), "Plan 9 session secret", 256)
	if err != nil {
		panic(err)
	}
	return &Session{User: t.suid, Secret: s}
}

var errPeer = errors.New("authentication failed: the passwords differ, or the server isn't what it says")

// ---- server ----

// Server authenticates the client on rw; k is the key the server runs with.
func Server(rw io.ReadWriter, k *Key) (*Session, error) {
	if _, err := io.WriteString(rw, "dp9ik@"+k.Dom+"\x00"); err != nil {
		return nil, err
	}
	choice, err := readString(rw)
	if err != nil {
		return nil, err
	}
	if choice != "dp9ik "+k.Dom {
		return nil, fmt.Errorf("client chose %q", choice)
	}
	cchal, err := readN(rw, chalLen)
	if err != nil {
		return nil, err
	}
	tr := &treq{typ: authPAK, authid: k.User, dom: k.Dom}
	copy(tr.chal[:], random(chalLen))
	x := ed448pak.New(k.hash, true)
	if _, err := rw.Write(append(tr.marshal(), x.Y...)); err != nil {
		return nil, err
	}
	b, err := readN(rw, pakLen+ticketLen+authLen)
	if err != nil {
		return nil, err
	}
	key, err := x.Finish(b[:pakLen])
	if err != nil {
		return nil, err
	}
	b = b[pakLen:]
	t, err := openTicket("Ts", key, b[:ticketLen])
	if err != nil {
		return nil, errors.New("authentication failed: bad ticket")
	}
	a, err := open("Ac", t.key, b[ticketLen:])
	if err != nil || subtle.ConstantTimeCompare(a[:chalLen], tr.chal[:]) != 1 ||
		subtle.ConstantTimeCompare(t.chal[:], tr.chal[:]) != 1 {
		return nil, errors.New("authentication failed: bad authenticator")
	}
	if t.suid == "" { // the authentication server's "may not speak for"
		return nil, fmt.Errorf("authentication failed: %q may not be the user asked for", t.cuid)
	}
	srand := random(nonceLen)
	if _, err := rw.Write(seal("As", t.key, append(cchal, srand...))); err != nil {
		return nil, err
	}
	return session(t, a[chalLen:], srand), nil
}

// ---- client ----

// Client authenticates to the server on rw as user ("": any there is a key
// for) with one of keys.
func Client(rw io.ReadWriter, keys []*Key, user string) (*Session, error) {
	offer, err := readString(rw)
	if err != nil {
		return nil, err
	}
	offer, v2 := strings.CutPrefix(offer, "v.2 ")
	var k *Key
	for _, o := range strings.Fields(offer) {
		proto, dom, _ := strings.Cut(o, "@")
		for _, c := range keys {
			if k == nil && proto == "dp9ik" && c.Dom == dom && (user == "" || user == c.User) {
				k = c
			}
		}
	}
	if k == nil {
		return nil, fmt.Errorf("no key for what the server offers (%q)", offer)
	}
	if _, err := io.WriteString(rw, "dp9ik "+k.Dom+"\x00"); err != nil {
		return nil, err
	}
	if v2 {
		if s, err := readString(rw); err != nil || s != "OK" {
			return nil, fmt.Errorf("server refused: %q %v", s, err)
		}
	}
	cchal := random(chalLen)
	if _, err := rw.Write(cchal); err != nil {
		return nil, err
	}
	b, err := readN(rw, treqLen+pakLen)
	if err != nil {
		return nil, err
	}
	tr, ya := parseTreq(b), b[treqLen:]
	tr.hostid, tr.uid = k.User, k.User
	var t *ticket
	var yb, ts []byte
	if k.Auth != "" {
		t, yb, ts, err = askServer(k, tr, ya)
	} else {
		t, yb, ts, err = makeTicket(k, tr, ya)
	}
	if err != nil {
		return nil, err
	}
	crand := random(nonceLen)
	m := append(append(bytes.Clone(yb), ts...), seal("Ac", t.key, append(bytes.Clone(tr.chal[:]), crand...))...)
	if _, err := rw.Write(m); err != nil {
		return nil, err
	}
	if b, err = readN(rw, authLen); err != nil {
		return nil, errPeer
	}
	a, err := open("As", t.key, b)
	if err != nil || subtle.ConstantTimeCompare(a[:chalLen], cchal) != 1 {
		return nil, errPeer
	}
	return session(t, crand, a[chalLen:]), nil
}

// makeTicket plays the authentication server, which takes the server's key:
// ours, if it runs as us.
func makeTicket(k *Key, tr *treq, ya []byte) (*ticket, []byte, []byte, error) {
	if tr.authid != k.User {
		return nil, nil, nil, fmt.Errorf("the server runs as %s, not %s: that takes an authentication server (auth= in the key)", tr.authid, k.User)
	}
	x := ed448pak.New(k.hash, false)
	key, err := x.Finish(ya)
	if err != nil {
		return nil, nil, nil, err
	}
	t := &ticket{chal: tr.chal, cuid: k.User, suid: k.User, key: random(nonceLen)}
	return t, x.Y, seal("Ts", key, t.marshal()), nil
}

func readOK(r io.Reader, n int) ([]byte, error) {
	b, err := readN(r, 1)
	if err != nil {
		return nil, err
	}
	switch b[0] {
	case authOK:
		return readN(r, n)
	case authErr:
		if b, err = readN(r, 64); err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("authentication server: %s", getName(b))
	}
	return nil, errors.New("authentication server: protocol botch")
}

func askServer(k *Key, tr *treq, ya []byte) (*ticket, []byte, []byte, error) {
	addr := k.Auth
	if _, _, err := net.SplitHostPort(addr); err != nil {
		addr = net.JoinHostPort(addr, "567") // ticket
	}
	c, err := net.DialTimeout("tcp", addr, 10*time.Second)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("authentication server: %w", err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(15 * time.Second))
	return askTickets(c, k, tr, ya)
}

func askTickets(c io.ReadWriter, k *Key, tr *treq, ya []byte) (*ticket, []byte, []byte, error) {
	fail := func(err error) (*ticket, []byte, []byte, error) { return nil, nil, nil, err }
	x := ed448pak.New(k.hash, true)
	q := *tr
	q.typ = authPAK
	if _, err := c.Write(append(append(q.marshal(), ya...), x.Y...)); err != nil {
		return fail(err)
	}
	ys, err := readOK(c, 2*pakLen)
	if err != nil {
		return fail(err)
	}
	key, err := x.Finish(ys[pakLen:])
	if err != nil {
		return fail(err)
	}
	q.typ = authTreq
	if _, err := c.Write(q.marshal()); err != nil {
		return fail(err)
	}
	b, err := readOK(c, 2*ticketLen)
	if err != nil {
		return fail(err)
	}
	t, err := openTicket("Tc", key, b[:ticketLen])
	if err != nil || t.chal != tr.chal {
		return fail(errors.New("authentication server: wrong password"))
	}
	return t, ys[:pakLen], b[ticketLen:], nil
}
