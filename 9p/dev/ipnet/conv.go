package ipnet

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"plan9linux/9p/srv9p"
)

// Proto is one protocol directory (tcp, udp) and its conversations.
type Proto struct {
	n     *Net
	idx   int
	name  string
	mu    sync.Mutex
	convs []*conv
}

func (p *Proto) all() []*conv {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]*conv(nil), p.convs...)
}

func (p *Proto) get(id int) *conv {
	p.mu.Lock()
	defer p.mu.Unlock()
	if id >= 0 && id < len(p.convs) {
		return p.convs[id]
	}
	return nil
}

// clone returns an unused conversation with one reference held.
func (p *Proto) clone() *conv {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, c := range p.convs {
		c.mu.Lock()
		if c.ref == 0 {
			c.ref = 1
			c.mu.Unlock()
			return c
		}
		c.mu.Unlock()
	}
	c := &conv{p: p, id: len(p.convs), ref: 1, state: "Closed"}
	p.convs = append(p.convs, c)
	return c
}

// Plan 9 udp header for "headers" mode (Udphdrsize = 52).
const udpHdrSize = 16 + 16 + 16 + 2 + 2

type conv struct {
	p  *Proto
	id int

	mu      sync.Mutex
	ref     int
	state   string // Plan 9 state names: Closed, Established, Listen (tcp); Open (udp)
	errstr  string
	tc      net.Conn      // tcp: connected stream
	ln      net.Listener  // tcp: announced
	calls   chan net.Conn // tcp: incoming calls for listen
	done    chan struct{} // closed on hangup; ends the accept loop
	uc      *net.UDPConn  // udp
	udpConn bool          // udp: connected (vs announced)
	headers bool          // udp: headers mode
	lastRem *net.UDPAddr  // udp announced without headers: reply address
	laddr   net.Addr
	raddr   net.Addr

	back []byte // tcp: read, but given back: to be read first

	rturn, wturn turn // who reads and who writes the socket
}

func (c *conv) incref() { c.mu.Lock(); c.ref++; c.mu.Unlock() }

func (c *conv) decref() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ref--; c.ref == 0 {
		c.hangupLocked()
		c.errstr, c.headers, c.lastRem = "", false, nil
	}
}

func (c *conv) hangupLocked() {
	if c.tc != nil {
		c.tc.Close()
	}
	if c.ln != nil {
		c.ln.Close()
	}
	if c.uc != nil {
		c.uc.Close()
	}
	if c.done != nil {
		close(c.done)
	}
	c.tc, c.ln, c.uc, c.calls, c.done = nil, nil, nil, nil, nil
	c.laddr, c.raddr, c.udpConn, c.back = nil, nil, false, nil
	c.state = "Closed"
}

func (c *conv) seterr(err error) error {
	c.mu.Lock()
	c.errstr = err.Error()
	c.mu.Unlock()
	return err
}

// Plan 9 texts (9front devip) with the errno a Linux program should see.
var (
	errBadCtl    = &srv9p.Error{Plan9: "unknown control request", Errno: syscall.EINVAL}
	errInUse     = &srv9p.Error{Plan9: "address in use", Errno: syscall.EADDRINUSE}
	errNotConn   = &srv9p.Error{Plan9: "not connected", Errno: syscall.ENOTCONN}
	errNotAnnc   = &srv9p.Error{Plan9: "not announced", Errno: syscall.EINVAL}
	errHungup    = &srv9p.Error{Plan9: "i/o on hungup channel", Errno: syscall.EPIPE}
	errBadAddr   = &srv9p.Error{Plan9: "bad address", Errno: syscall.EINVAL}
	errTooSmall  = &srv9p.Error{Plan9: "read count too small for datagram header", Errno: syscall.EINVAL}
	errNoHdrDest = &srv9p.Error{Plan9: "no destination: write a datagram header or connect", Errno: syscall.EDESTADDRREQ}
)

// parseAddr turns a Plan 9 address ("1.2.3.4!80", "*!80", "80") into a Go
// host:port. With allowAny, "*" or an empty host means any address.
func parseAddr(s string, allowAny bool) (string, error) {
	f := strings.Split(s, "!")
	var host, port string
	switch len(f) {
	case 1:
		host, port = "*", f[0]
	default: // 9front allows a trailing "!r" (restricted port) etc; ignore
		host, port = f[0], f[1]
	}
	if _, err := strconv.ParseUint(port, 10, 16); err != nil {
		return "", errBadAddr
	}
	if host == "*" {
		if !allowAny {
			return "", errBadAddr
		}
		host = ""
	} else if net.ParseIP(host) == nil {
		return "", errBadAddr // as in Plan 9: the kernel takes numbers, cs does names
	}
	return net.JoinHostPort(host, port), nil
}

func (c *conv) ctl(ctx context.Context, msg string) error {
	f := strings.Fields(msg)
	if len(f) == 0 {
		return errBadCtl
	}
	var err error
	switch c.p.name + " " + f[0] {
	case "tcp connect", "udp connect":
		if len(f) < 2 {
			return errBadAddr
		}
		err = c.connect(ctx, f[1], f[2:])
	case "tcp announce", "udp announce":
		if len(f) < 2 {
			return errBadAddr
		}
		err = c.announce(f[1])
	case "tcp hangup", "udp hangup", "tcp reject":
		c.mu.Lock()
		c.hangupLocked()
		c.mu.Unlock()
	case "udp headers":
		c.mu.Lock()
		c.headers = true
		c.mu.Unlock()
	case "tcp keepalive":
		c.mu.Lock()
		tc, _ := c.tc.(*net.TCPConn)
		c.mu.Unlock()
		if tc == nil {
			return errNotConn
		}
		err = tc.SetKeepAlive(true)
		if err == nil && len(f) > 1 {
			if ms, e := strconv.Atoi(f[1]); e == nil && ms > 0 {
				err = tc.SetKeepAlivePeriod(time.Duration(ms) * time.Millisecond)
			}
		}
	case "tcp accept", "tcp bind", "udp bind", "tcp ttl", "udp ttl", "tcp tos", "udp tos",
		"tcp ignoreadvice", "udp ignoreadvice":
		// accepted for compatibility; nothing to do on Linux sockets
	default:
		return errBadCtl
	}
	if err != nil {
		return c.seterr(err)
	}
	return nil
}

func (c *conv) connect(ctx context.Context, addr string, rest []string) error {
	dst, err := parseAddr(addr, false)
	if err != nil {
		return err
	}
	d := net.Dialer{}
	if len(rest) > 0 { // optional local port (or addr!port)
		lp, err := parseAddr(rest[0], true)
		if err != nil {
			return err
		}
		if c.p.name == "tcp" {
			d.LocalAddr, err = net.ResolveTCPAddr("tcp", lp)
		} else {
			d.LocalAddr, err = net.ResolveUDPAddr("udp", lp)
		}
		if err != nil {
			return err
		}
	}
	c.mu.Lock()
	busy := c.state != "Closed"
	if !busy {
		c.state = "Syn_sent"
	}
	c.mu.Unlock()
	if busy {
		return errInUse
	}
	conn, err := d.DialContext(ctx, c.p.name, dst)
	c.mu.Lock()
	defer c.mu.Unlock()
	if err != nil {
		c.state = "Closed"
		return cleanErr(err)
	}
	if c.state != "Syn_sent" { // hung up while dialing
		conn.Close()
		return errHungup
	}
	if c.p.name == "tcp" {
		c.tc, c.state = conn, "Established"
	} else {
		c.uc, c.udpConn, c.state = conn.(*net.UDPConn), true, "Open"
	}
	c.laddr, c.raddr = conn.LocalAddr(), conn.RemoteAddr()
	return nil
}

func (c *conv) announce(addr string) error {
	la, err := parseAddr(addr, true)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.state != "Closed" {
		return errInUse
	}
	if c.p.name == "udp" {
		ua, err := net.ResolveUDPAddr("udp", la)
		if err != nil {
			return err
		}
		uc, err := net.ListenUDP("udp", ua)
		if err != nil {
			return cleanErr(err)
		}
		c.uc, c.state, c.laddr = uc, "Open", uc.LocalAddr()
		return nil
	}
	ln, err := net.Listen("tcp", la)
	if err != nil {
		return cleanErr(err)
	}
	c.ln, c.state, c.laddr = ln, "Listen", ln.Addr()
	c.calls, c.done = make(chan net.Conn), make(chan struct{})
	go acceptLoop(ln, c.calls, c.done)
	return nil
}

func acceptLoop(ln net.Listener, calls chan<- net.Conn, done <-chan struct{}) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			if !srv9p.AcceptAgain(err) {
				return
			}
			continue
		}
		select {
		case calls <- conn:
		case <-done:
			conn.Close()
			return
		}
	}
}

// listen waits for an incoming call and returns it as a new conversation
// holding one reference (the caller's open listen file becomes its ctl).
func (c *conv) listen(ctx context.Context) (*conv, error) {
	c.mu.Lock()
	calls, done := c.calls, c.done
	c.mu.Unlock()
	if calls == nil {
		return nil, errNotAnnc
	}
	select {
	case conn := <-calls:
		nc := c.p.clone()
		nc.mu.Lock()
		nc.tc, nc.state = conn, "Established"
		nc.laddr, nc.raddr = conn.LocalAddr(), conn.RemoteAddr()
		nc.mu.Unlock()
		return nc, nil
	case <-done:
		return nil, errHungup
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// A turn lets one call at a time use a socket's deadline. A cancelled call
// is answered before it has ended (Rflush doesn't wait): without this, the
// next one would get its deadline, or lose its own to its cleaning up.
type turn struct {
	once sync.Once
	busy chan struct{}
}

func (t *turn) take(ctx context.Context) error {
	t.once.Do(func() { t.busy = make(chan struct{}, 1) })
	select {
	case t.busy <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (t *turn) done() { <-t.busy }

func (c *conv) read(ctx context.Context, p []byte) (int, error) {
	if err := c.rturn.take(ctx); err != nil {
		return 0, err
	}
	defer c.rturn.done()
	c.mu.Lock()
	tc, uc, udpConn, headers := c.tc, c.uc, c.udpConn, c.headers
	if len(c.back) > 0 {
		n := copy(p, c.back)
		c.back = c.back[n:]
		c.mu.Unlock()
		return n, nil
	}
	c.mu.Unlock()
	switch {
	case tc != nil:
		var n int
		err := srv9p.Interruptible(ctx, tc.SetReadDeadline, func() (err error) {
			n, err = tc.Read(p)
			return err
		})
		return c.ioResult(ctx, n, err)
	case uc != nil && (udpConn || !headers):
		var n int
		var from *net.UDPAddr
		err := srv9p.Interruptible(ctx, uc.SetReadDeadline, func() (err error) {
			n, from, err = uc.ReadFromUDP(p)
			return err
		})
		if err == nil && !udpConn {
			c.mu.Lock()
			c.lastRem = from
			c.mu.Unlock()
		}
		return c.ioResult(ctx, n, err)
	case uc != nil: // announced, headers mode
		if len(p) < udpHdrSize {
			return 0, errTooSmall
		}
		var n int
		var from *net.UDPAddr
		err := srv9p.Interruptible(ctx, uc.SetReadDeadline, func() (err error) {
			n, from, err = uc.ReadFromUDP(p[udpHdrSize:])
			return err
		})
		if err != nil {
			return c.ioResult(ctx, 0, err)
		}
		la := uc.LocalAddr().(*net.UDPAddr)
		copy(p[0:16], from.IP.To16())
		copy(p[16:32], la.IP.To16()) // laddr; Linux doesn't tell us the dst of a wildcard socket
		copy(p[32:48], la.IP.To16()) // ifcaddr
		binary.BigEndian.PutUint16(p[48:], uint16(from.Port))
		binary.BigEndian.PutUint16(p[50:], uint16(la.Port))
		return udpHdrSize + n, nil
	}
	return 0, errNotConn
}

func (c *conv) unread(p []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.tc != nil {
		c.back = append(append([]byte(nil), p...), c.back...)
	}
}

func (c *conv) write(ctx context.Context, p []byte) (int, error) {
	if err := c.wturn.take(ctx); err != nil {
		return 0, err
	}
	defer c.wturn.done()
	c.mu.Lock()
	tc, uc, udpConn, headers, last := c.tc, c.uc, c.udpConn, c.headers, c.lastRem
	c.mu.Unlock()
	switch {
	case tc != nil:
		var n int
		err := srv9p.Interruptible(ctx, tc.SetWriteDeadline, func() (err error) {
			n, err = tc.Write(p)
			return err
		})
		return c.ioResult(ctx, n, err)
	case uc != nil && udpConn:
		n, err := uc.Write(p)
		return c.ioResult(ctx, n, err)
	case uc != nil && headers:
		if len(p) < udpHdrSize {
			return 0, errNoHdrDest
		}
		to := &net.UDPAddr{IP: net.IP(append([]byte(nil), p[0:16]...)), Port: int(binary.BigEndian.Uint16(p[48:]))}
		n, err := uc.WriteToUDP(p[udpHdrSize:], to)
		if err == nil {
			n += udpHdrSize
		}
		return c.ioResult(ctx, n, err)
	case uc != nil && last != nil:
		n, err := uc.WriteToUDP(p, last)
		return c.ioResult(ctx, n, err)
	case uc != nil:
		return 0, errNoHdrDest
	}
	return 0, errNotConn
}

// ioResult maps socket results to Plan 9 behaviour: EOF is a zero-length
// read, a cancelled call reports the cancellation.
func (c *conv) ioResult(ctx context.Context, n int, err error) (int, error) {
	if err == nil || n > 0 {
		return n, nil
	}
	if err == io.EOF {
		return 0, nil
	}
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	if errors.Is(err, net.ErrClosed) {
		return 0, errHungup
	}
	return 0, c.seterr(cleanErr(err))
}

// cleanErr strips Go's "dial tcp 1.2.3.4:80:" prefixes, keeping the errno
// text, which is closer to what Plan 9 programs print.
func cleanErr(err error) error {
	var se *os.SyscallError
	if errors.As(err, &se) {
		return se.Err
	}
	var oe *net.OpError
	if errors.As(err, &oe) && oe.Err != nil {
		return oe.Err
	}
	return err
}

func fmtAddr(a net.Addr) string {
	var ip net.IP
	port := 0
	switch a := a.(type) {
	case *net.TCPAddr:
		ip, port = a.IP, a.Port
	case *net.UDPAddr:
		ip, port = a.IP, a.Port
	}
	if ip == nil || ip.IsUnspecified() {
		return fmt.Sprintf("::!%d\n", port)
	}
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	return fmt.Sprintf("%s!%d\n", ip, port)
}

func (c *conv) info(kind int) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch kind {
	case kErr:
		return c.errstr
	case kLocal:
		return fmtAddr(c.laddr)
	case kRemote:
		return fmtAddr(c.raddr)
	case kStatus:
		// The state name is what programs parse (e.g. netstat); 9front prints
		// more tcp counters after it, which Linux doesn't expose per socket.
		return c.state + " qin 0 qout 0\n"
	}
	return ""
}
