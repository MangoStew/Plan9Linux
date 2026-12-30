// Package tlspsk is as much of TLS 1.2 as 9front's tlssrv and tlsclient use
// after p9any: one cipher suite, TLS_PSK_WITH_CHACHA20_POLY1305 (RFC 7905),
// with the session secret as the pre-shared key. No certificates, no
// resumption, no renegotiation, no other version.
//
// There is no forward secrecy in the suite; dp9ik gives it, as the secret
// comes from fresh Diffie-Hellman keys.
package tlspsk

import (
	"bytes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"

	"golang.org/x/crypto/chacha20poly1305"
)

const (
	version = 0x0303
	suite   = 0xCCAB
	noReneg = 0x00FF     // "suite": asks for the RFC 5746 extension
	pskID   = "p9secret" // as 9front

	recChange = 20
	recAlert  = 21
	recHand   = 22
	recData   = 23

	maxPlain = 1 << 14

	hClientHello = 1
	hServerHello = 2
	hServerKex   = 12
	hServerDone  = 14
	hClientKex   = 16
	hFinished    = 20

	maxHand = 1 << 16
)

type half struct {
	aead cipher.AEAD // nil before the cipher change
	iv   [12]byte
	seq  uint64
}

func (h *half) nonce() []byte {
	n := h.iv
	for i := range 8 {
		n[4+i] ^= byte(h.seq >> (56 - 8*i))
	}
	h.seq++
	return n[:]
}

func (h *half) ad(typ byte, n int) []byte {
	b := binary.BigEndian.AppendUint64(make([]byte, 0, 13), h.seq)
	return append(b, typ, version>>8, version&0xff, byte(n>>8), byte(n))
}

// Conn is the encrypted connection.
type Conn struct {
	net.Conn

	rmu   sync.Mutex
	in    half
	rec   []byte // record buffer
	data  []byte // decrypted, not yet read
	rerr  error
	ready bool // handshake done

	wmu    sync.Mutex
	out    half
	wbuf   []byte
	werr   error
	closed bool

	hand []byte // handshake bytes received
	sum  []byte // all handshake messages, for Finished
}

func (c *Conn) writeRecord(typ byte, p []byte) error {
	if c.werr != nil {
		return c.werr
	}
	b := append(c.wbuf[:0], typ, version>>8, version&0xff, 0, 0)
	if c.out.aead == nil {
		b = append(b, p...)
	} else {
		ad := c.out.ad(typ, len(p))
		b = c.out.aead.Seal(b, c.out.nonce(), p, ad)
	}
	binary.BigEndian.PutUint16(b[3:], uint16(len(b)-5))
	c.wbuf = b
	_, c.werr = c.Conn.Write(b)
	return c.werr
}

func (c *Conn) readRecord() (byte, []byte, error) {
	var h [5]byte
	if _, err := io.ReadFull(c.Conn, h[:]); err != nil {
		if err == io.EOF && c.ready {
			err = io.ErrUnexpectedEOF // cut off: no close_notify came
		}
		return 0, nil, err
	}
	n := int(binary.BigEndian.Uint16(h[3:]))
	if h[1] != 3 || n > maxPlain+chacha20poly1305.Overhead {
		return 0, nil, errors.New("tls: bad record")
	}
	if cap(c.rec) < n {
		c.rec = make([]byte, maxPlain+chacha20poly1305.Overhead)
	}
	b := c.rec[:n]
	if _, err := io.ReadFull(c.Conn, b); err != nil {
		return 0, nil, io.ErrUnexpectedEOF
	}
	if c.in.aead != nil {
		if n < chacha20poly1305.Overhead {
			return 0, nil, errors.New("tls: bad record")
		}
		ad := c.in.ad(h[0], n-chacha20poly1305.Overhead)
		var err error
		if b, err = c.in.aead.Open(b[:0], c.in.nonce(), b, ad); err != nil {
			return 0, nil, errors.New("tls: bad record MAC")
		}
	}
	if len(b) > maxPlain {
		return 0, nil, errors.New("tls: record too long")
	}
	if h[0] == recAlert {
		if len(b) == 2 && b[1] == 0 {
			return 0, nil, io.EOF
		}
		if len(b) == 2 {
			return 0, nil, fmt.Errorf("tls: the other side reports alert %d", b[1])
		}
		return 0, nil, errors.New("tls: bad alert")
	}
	return h[0], b, nil
}

func (c *Conn) Read(p []byte) (int, error) {
	c.rmu.Lock()
	defer c.rmu.Unlock()
	if len(p) == 0 {
		return 0, nil
	}
	for empty := 0; len(c.data) == 0; empty++ {
		if c.rerr != nil {
			return 0, c.rerr
		}
		typ, b, err := c.readRecord()
		if err == nil && typ != recData {
			err = errors.New("tls: unexpected record")
		}
		if err == nil && empty > 100 {
			err = errors.New("tls: too many empty records")
		}
		c.data, c.rerr = b, err
	}
	n := copy(p, c.data)
	c.data = c.data[n:]
	return n, nil
}

func (c *Conn) Write(p []byte) (int, error) {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	n := 0
	for n < len(p) {
		m := min(len(p)-n, maxPlain)
		if err := c.writeRecord(recData, p[n:n+m]); err != nil {
			return n, err
		}
		n += m
	}
	return n, nil
}

func (c *Conn) alert(a byte) {
	c.writeRecord(recAlert, []byte{map[bool]byte{true: 1, false: 2}[a == 0], a})
}

// Close tells the other side, unless a Write is stuck, and closes.
func (c *Conn) Close() error {
	if c.wmu.TryLock() {
		if !c.closed {
			c.closed = true
			c.alert(0)
		}
		c.wmu.Unlock()
	}
	return c.Conn.Close()
}

// ---- handshake ----

func prf(secret []byte, label string, seed []byte, n int) []byte {
	seed = append([]byte(label), seed...)
	mac := func(b ...[]byte) []byte {
		h := hmac.New(sha256.New, secret)
		for _, x := range b {
			h.Write(x)
		}
		return h.Sum(nil)
	}
	var out []byte
	for a := mac(seed); len(out) < n; a = mac(a) {
		out = append(out, mac(a, seed)...)
	}
	return out[:n]
}

func (c *Conn) sendHand(typ byte, body []byte) error {
	m := append([]byte{typ, byte(len(body) >> 16), byte(len(body) >> 8), byte(len(body))}, body...)
	c.sum = append(c.sum, m...)
	return c.writeRecord(recHand, m)
}

func (c *Conn) readHand() (byte, []byte, error) {
	for {
		if len(c.hand) >= 4 {
			n := int(c.hand[1])<<16 | int(c.hand[2])<<8 | int(c.hand[3])
			if n > maxHand {
				return 0, nil, errors.New("tls: handshake message too long")
			}
			if len(c.hand) >= 4+n {
				m := c.hand[:4+n]
				c.hand = c.hand[4+n:]
				if m[0] != hFinished { // that one is checked first
					c.sum = append(c.sum, m...)
				}
				return m[0], m[4:], nil
			}
		}
		typ, b, err := c.readRecord()
		if err == io.EOF {
			err = io.ErrUnexpectedEOF
		}
		if err != nil {
			return 0, nil, err
		}
		if typ != recHand || len(b) == 0 {
			return 0, nil, errors.New("tls: unexpected record in handshake")
		}
		c.hand = append(c.hand, b...)
	}
}

func (c *Conn) expect(want byte) ([]byte, error) {
	typ, b, err := c.readHand()
	if err == nil && typ != want {
		err = fmt.Errorf("tls: handshake message %d, not %d", typ, want)
	}
	return b, err
}

// parser takes a message apart; ok turns false when it is too short.
type parser struct {
	b  []byte
	ok bool
}

func (p *parser) take(n int) []byte {
	if !p.ok || len(p.b) < n {
		p.ok = false
		return make([]byte, n)
	}
	r := p.b[:n]
	p.b = p.b[n:]
	return r
}
func (p *parser) u8() int      { return int(p.take(1)[0]) }
func (p *parser) u16() int     { return int(binary.BigEndian.Uint16(p.take(2))) }
func (p *parser) vec8() []byte { return p.take(p.u8()) }
func (p *parser) vec16() []byte {
	n := p.u16()
	if !p.ok || n > len(p.b) {
		p.ok = false
		return nil
	}
	return p.take(n)
}

var errMsg = errors.New("tls: bad handshake message")

type secrets struct {
	master         []byte
	client, server half
}

func derive(psk, crand, srand []byte) *secrets {
	n := len(psk)
	pm := make([]byte, 0, 4+2*n) // RFC 4279: as many zeros, then the key
	pm = append(pm, byte(n>>8), byte(n))
	pm = append(pm, make([]byte, n)...)
	pm = append(pm, byte(n>>8), byte(n))
	pm = append(pm, psk...)
	s := &secrets{master: prf(pm, "master secret", append(bytes.Clone(crand), srand...), 48)}
	k := prf(s.master, "key expansion", append(bytes.Clone(srand), crand...), 2*(32+12))
	s.client.aead, _ = chacha20poly1305.New(k[:32])
	s.server.aead, _ = chacha20poly1305.New(k[32:64])
	copy(s.client.iv[:], k[64:76])
	copy(s.server.iv[:], k[76:88])
	return s
}

func (c *Conn) finished(s *secrets, label string) []byte {
	h := sha256.Sum256(c.sum)
	return prf(s.master, label, h[:], 12)
}

func (c *Conn) sendFinished(s *secrets, label string, h half) error {
	if err := c.writeRecord(recChange, []byte{1}); err != nil {
		return err
	}
	c.out = h
	return c.sendHand(hFinished, c.finished(s, label))
}

func (c *Conn) readFinished(s *secrets, label string, h half) error {
	typ, b, err := c.readRecord()
	if err != nil {
		return err
	}
	if typ != recChange || !bytes.Equal(b, []byte{1}) || len(c.hand) != 0 {
		return errors.New("tls: expected a cipher change")
	}
	c.in = h
	want := c.finished(s, label)
	got, err := c.expect(hFinished)
	if err != nil {
		return err
	}
	if !hmac.Equal(got, want) {
		return errors.New("tls: bad Finished: the two sides' secrets differ")
	}
	if len(c.hand) != 0 {
		return errMsg
	}
	c.sum = append(append(c.sum, hFinished, 0, 0, byte(len(got))), got...)
	return nil
}

func start(nc net.Conn, psk []byte, hs func(*Conn) error) (*Conn, error) {
	if len(psk) < 16 {
		return nil, errors.New("tls: no secret")
	}
	c := &Conn{Conn: nc}
	if err := hs(c); err != nil {
		c.alert(40) // handshake_failure
		return nil, err
	}
	c.ready = true
	c.sum = nil
	return c, nil
}

// Client does the client's half of the handshake on nc.
func Client(nc net.Conn, psk []byte) (*Conn, error) {
	return start(nc, psk, func(c *Conn) error {
		crand := make([]byte, 32)
		rand.Read(crand)
		m := append([]byte{version >> 8, version & 0xff}, crand...)
		m = append(m, 0, 0, 2, suite>>8, suite&0xff, 1, 0) // no session, one suite, no compression
		if err := c.sendHand(hClientHello, m); err != nil {
			return err
		}
		b, err := c.expect(hServerHello)
		if err != nil {
			return err
		}
		p := &parser{b, true}
		v := p.u16()
		srand := bytes.Clone(p.take(32))
		p.vec8() // session id
		cs, comp := p.u16(), p.u8()
		if !p.ok {
			return errMsg
		}
		if v != version || cs != suite || comp != 0 {
			return errors.New("tls: the server chose something we don't speak")
		}
		typ, _, err := c.readHand()
		if err == nil && typ == hServerKex { // a PSK hint: nothing to do with it
			typ, _, err = c.readHand()
		}
		if err != nil {
			return err
		}
		if typ != hServerDone {
			return fmt.Errorf("tls: handshake message %d, not %d", typ, hServerDone)
		}
		if err := c.sendHand(hClientKex, append([]byte{0, byte(len(pskID))}, pskID...)); err != nil {
			return err
		}
		s := derive(psk, crand, srand)
		if err := c.sendFinished(s, "client finished", s.client); err != nil {
			return err
		}
		return c.readFinished(s, "server finished", s.server)
	})
}

// Server does the server's half.
func Server(nc net.Conn, psk []byte) (*Conn, error) {
	return start(nc, psk, func(c *Conn) error {
		b, err := c.expect(hClientHello)
		if err != nil {
			return err
		}
		p := &parser{b, true}
		v := p.u16()
		crand := bytes.Clone(p.take(32))
		p.vec8()
		suites, comps := p.vec16(), p.vec8()
		if !p.ok || len(suites)%2 != 0 {
			return errMsg
		}
		// extensions, if any: only RFC 5746's means something here
		reneg := false
		for e := (&parser{p.vec16(), true}); len(e.b) > 0 && e.ok; {
			reneg = e.u16() == 0xff01 || reneg
			e.vec16()
		}
		if v < version {
			return errors.New("tls: the client is older than TLS 1.2")
		}
		found := false
		for i := 0; i < len(suites); i += 2 {
			switch int(suites[i])<<8 | int(suites[i+1]) {
			case suite:
				found = true
			case noReneg:
				reneg = true
			}
		}
		if !found || bytes.IndexByte(comps, 0) < 0 {
			return errors.New("tls: no cipher suite in common")
		}
		srand := make([]byte, 32)
		rand.Read(srand)
		m := append([]byte{version >> 8, version & 0xff}, srand...)
		m = append(m, 0, suite>>8, suite&0xff, 0)
		if reneg { // "I know"; there is no renegotiation here at all
			m = append(m, 0, 5, 0xff, 1, 0, 1, 0)
		}
		if err := c.sendHand(hServerHello, m); err != nil {
			return err
		}
		if err := c.sendHand(hServerDone, nil); err != nil {
			return err
		}
		if b, err = c.expect(hClientKex); err != nil {
			return err
		}
		p = &parser{b, true}
		if id := p.vec16(); !p.ok || string(id) != pskID {
			return errors.New("tls: unknown key name")
		}
		s := derive(psk, crand, srand)
		if err := c.readFinished(s, "client finished", s.client); err != nil {
			return err
		}
		return c.sendFinished(s, "server finished", s.server)
	})
}
