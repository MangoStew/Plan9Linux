package msgbus

import (
	"bufio"
	"encoding/hex"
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
)

const (
	maxQueued = 128 << 20 // bytes that wait for a program that doesn't read
	maxLine   = 16 << 10  // while it says who it is
	loginTime = 30 * time.Second
)

// conn is a program.
type conn struct {
	b        *Bus
	c        *net.UnixConn
	in       *bufio.Reader
	uid, pid uint32
	takesFDs bool
	fds      []int // that came, and whose message didn't yet

	// with b.mu held
	name    string // ":1.5"; "" before its Hello
	rules   []rule
	owes    map[call]bool // answers
	monitor bool
	gone    bool

	mu     sync.Mutex
	wake   *sync.Cond
	out    []*message
	queued int
	closed bool
}

// call is one that waits for an answer.
type call struct {
	from   *conn
	serial uint32
}

// Read also takes the files that come.
func (c *conn) Read(p []byte) (int, error) {
	oob := make([]byte, syscall.CmsgSpace(4*maxFDs))
	n, on, flags, _, err := c.c.ReadMsgUnix(p, oob)
	if on > 0 {
		l, e := syscall.ParseSocketControlMessage(oob[:on])
		for i := range l {
			if fds, e := syscall.ParseUnixRights(&l[i]); e == nil {
				c.fds = append(c.fds, fds...)
			}
		}
		if err = errors.Join(err, e); flags&syscall.MSG_CTRUNC != 0 || len(c.fds) > 4*maxFDs {
			err = errors.New("too many files")
		}
	}
	if n == 0 && err == nil {
		err = io.EOF
	}
	return max(n, 0), err
}

// login: who is it? Only the user of the bus.
func (c *conn) login() error {
	raw, err := c.c.SyscallConn()
	if err != nil {
		return err
	}
	var who *syscall.Ucred
	if e := raw.Control(func(fd uintptr) { who, err = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED) }); e != nil || err != nil {
		return errors.Join(e, err)
	}
	c.uid, c.pid = who.Uid, uint32(who.Pid)
	c.c.SetDeadline(time.Now().Add(loginTime))
	defer c.c.SetDeadline(time.Time{})
	if z, err := c.in.ReadByte(); err != nil || z != 0 {
		return errors.New("no login")
	}
	say := func(s string) { io.WriteString(c.c, s+"\r\n") }
	in := false
	check := func(id string) {
		b, err := hex.DecodeString(id)
		if in = err == nil && c.uid == uint32(os.Getuid()) && (len(b) == 0 || string(b) == strconv.Itoa(int(c.uid))); in {
			say("OK " + c.b.id)
		} else {
			say("REJECTED EXTERNAL")
		}
	}
	for range 30 {
		l, err := c.in.ReadSlice('\n')
		if err != nil || len(l) > maxLine {
			return errors.New("no login")
		}
		f := strings.Fields(string(l))
		switch {
		case len(f) == 3 && f[0] == "AUTH" && f[1] == "EXTERNAL":
			check(f[2])
		case len(f) == 2 && f[0] == "AUTH" && f[1] == "EXTERNAL":
			say("DATA")
		case len(f) > 0 && f[0] == "DATA":
			check(strings.Join(f[1:], ""))
		case len(f) > 0 && (f[0] == "AUTH" || f[0] == "CANCEL" || f[0] == "ERROR"):
			in = false
			say("REJECTED EXTERNAL")
		case len(f) == 1 && f[0] == "NEGOTIATE_UNIX_FD" && in:
			c.takesFDs = true
			say("AGREE_UNIX_FD")
		case len(f) == 1 && f[0] == "BEGIN":
			if !in {
				return errors.New("no login")
			}
			return nil
		default:
			say("ERROR")
		}
	}
	return errors.New("no login")
}

// serve is a program, until it goes.
func (c *conn) serve() {
	defer c.close()
	defer func() { // a mistake of ours mustn't end the bus
		if r := recover(); r != nil {
			c.b.log(fmt.Sprintf("%s: %v", c.name, r))
		}
	}()
	if c.login() != nil {
		return
	}
	go c.write()
	for {
		m, err := readMessage(c.in)
		if err != nil {
			return
		}
		if n := int(m.nfds); n > 0 {
			if n > len(c.fds) {
				return
			}
			m.fds = &files{fd: append([]int(nil), c.fds[:n]...)}
			c.fds = c.fds[n:]
		}
		m.fds.hold()
		ok := c.b.take(c, m)
		m.fds.drop()
		if !ok {
			return
		}
	}
}

// close ends it.
func (c *conn) close() {
	c.b.leave(c)
	c.mu.Lock()
	c.closed = true
	for _, m := range c.out {
		m.fds.drop()
	}
	c.out = nil
	c.mu.Unlock()
	c.wake.Signal()
	c.c.Close()
	for _, fd := range c.fds { // only its reader gets here
		syscall.Close(fd)
	}
}

// send puts m in the queue. It never waits: that would stop all the others.
func (c *conn) send(m *message) {
	w := m.bytes()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	if c.queued += len(w); c.queued > maxQueued {
		c.closed = true
		c.c.Close() // its reader ends it
		return
	}
	m.fds.hold()
	c.out = append(c.out, m)
	c.wake.Signal()
}

// write sends what is in the queue.
func (c *conn) write() {
	var b []byte
	for {
		c.mu.Lock()
		for len(c.out) == 0 && !c.closed {
			c.wake.Wait()
		}
		l := c.out
		c.out = nil
		if c.closed {
			c.mu.Unlock()
			for _, m := range l {
				m.fds.drop()
			}
			return
		}
		c.mu.Unlock()
		sent := 0
		var err error
		for i, m := range l {
			w := m.bytes()
			sent += len(w)
			if m.fds == nil {
				b = append(b, w...)
			}
			if err == nil && len(b) > 0 && (m.fds != nil || i == len(l)-1 || len(b) > 64<<10) { // small ones together
				_, err = c.c.Write(b)
				b = b[:0]
			}
			if m.fds != nil {
				if err == nil {
					var n int
					n, _, err = c.c.WriteMsgUnix(w, syscall.UnixRights(m.fds.fd...), nil)
					if err == nil && n < len(w) {
						_, err = c.c.Write(w[n:])
					}
				}
				m.fds.drop()
			}
		}
		if cap(b) > 1<<20 {
			b = nil
		}
		c.mu.Lock()
		c.queued -= sent
		c.mu.Unlock()
		if err != nil {
			c.c.Close()
		}
	}
}
