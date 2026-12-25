package main

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Before the machine sleeps, logind (systemd's or elogind) tells who asks,
// and waits a few seconds for those that hold a "delay" inhibitor: a file
// descriptor, which we close once the screen is locked. This is the little
// of D-Bus that it takes; without a logind nothing here happens.

const (
	login1   = "org.freedesktop.login1"
	loginObj = "/org/freedesktop/login1"
	manager  = "org.freedesktop.login1.Manager"
	busName  = "org.freedesktop.DBus"
	busObj   = "/org/freedesktop/DBus"
	maxMsg   = 1 << 24 // a tray icon in its sizes is a megabyte
)

// beforeSleep calls lock each time the machine is about to sleep.
func beforeSleep(lock func()) {
	addr := busSocket()
	if _, err := os.Stat(addr); err != nil {
		return
	}
	said := ""
	for {
		t := time.Now()
		if err := watchSleep(addr, lock); err != nil && err.Error() != said {
			said = err.Error()
			log.Printf("logind: %s; will not lock before sleep until it is there", said)
		}
		if time.Since(t) > time.Minute {
			said = ""
		}
		time.Sleep(10 * time.Second) // the bus was restarted, or there is no logind
	}
}

// busSocket is the system bus's.
func busSocket() string {
	for a := range strings.SplitSeq(os.Getenv("DBUS_SYSTEM_BUS_ADDRESS"), ";") {
		if a, ok := strings.CutPrefix(a, "unix:path="); ok {
			a, _, _ = strings.Cut(a, ",")
			return a
		}
	}
	return "/run/dbus/system_bus_socket"
}

// watchSleep does it until something fails.
func watchSleep(addr string, lock func()) error {
	b, err := dialBus(addr)
	if err != nil {
		return err
	}
	defer b.c.Close()
	rule := "type='signal',sender='" + login1 + "',path='" + loginObj + "',interface='" + manager + "',member='PrepareForSleep'"
	if _, err := b.call(busName, busObj, busName, "AddMatch", rule); err != nil {
		return err
	}
	delay := -1
	letGo := func() {
		if delay >= 0 {
			syscall.Close(delay)
		}
		delay = -1
	}
	defer letGo()
	inhibit := func() error {
		letGo()
		m, err := b.call(login1, loginObj, manager, "Inhibit", "sleep", "p9wm", "lock the screen", "delay")
		if err != nil {
			return err
		}
		if delay = m.fd; delay < 0 {
			return errors.New("Inhibit gave no file descriptor")
		}
		return nil
	}
	if err := inhibit(); err != nil {
		return err
	}
	for {
		m := b.early
		if b.early = nil; m == nil {
			if m, err = b.read(); err != nil {
				return err
			}
		}
		if !m.sleepSignal() {
			m.closeFD()
			continue
		}
		if binary.LittleEndian.Uint32(m.body) != 0 { // it will sleep
			lock()
			letGo()
		} else if err := inhibit(); err != nil { // it woke up
			return err
		}
	}
}

// bus is a connection to a D-Bus daemon.
type bus struct {
	c      *net.UnixConn
	in     []byte // read, not yet used
	fds    []int
	serial uint32
	early  *busMsg // a sleep signal that came while a call waited
}

const (
	msgCall   = 1
	msgReturn = 2
	msgError  = 3
	msgSignal = 4
)

type busMsg struct {
	kind, flags  byte
	serial, re   uint32
	iface, name  string
	path, sender string
	errName, sig string
	nfd          uint32
	body         []byte
	fd           int // the first that came with it, or -1
}

func (m *busMsg) closeFD() {
	if m.fd >= 0 {
		syscall.Close(m.fd)
	}
	m.fd = -1
}

func (m *busMsg) sleepSignal() bool {
	return m.kind == msgSignal && m.iface == manager && m.name == "PrepareForSleep" && m.sig == "b" && len(m.body) >= 4
}

func dialBus(path string) (*bus, error) {
	c, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	b := &bus{c: c}
	if err := b.hello(); err != nil {
		c.Close()
		return nil, err
	}
	return b, nil
}

func (b *bus) hello() error {
	b.c.SetDeadline(time.Now().Add(10 * time.Second))
	defer b.c.SetDeadline(time.Time{})
	uid := hex.EncodeToString([]byte(strconv.Itoa(os.Getuid())))
	for _, s := range []struct{ say, want string }{
		{"\x00AUTH EXTERNAL " + uid, "OK "},
		{"NEGOTIATE_UNIX_FD", "AGREE_UNIX_FD"},
	} {
		if _, err := io.WriteString(b.c, s.say+"\r\n"); err != nil {
			return err
		}
		l, err := b.line()
		if err != nil {
			return err
		}
		if !strings.HasPrefix(l, s.want) {
			return fmt.Errorf("D-Bus: %q", l)
		}
	}
	if _, err := io.WriteString(b.c, "BEGIN\r\n"); err != nil {
		return err
	}
	_, err := b.call(busName, busObj, busName, "Hello")
	return err
}

func (b *bus) line() (string, error) {
	for {
		if l, rest, ok := bytes.Cut(b.in, []byte("\r\n")); ok {
			b.in = bytes.Clone(rest)
			return string(l), nil
		}
		if len(b.in) > 1000 {
			return "", errors.New("D-Bus: a line without an end")
		}
		if err := b.fill(); err != nil {
			return "", err
		}
	}
}

func (b *bus) fill() error {
	p, oob := make([]byte, 4096), make([]byte, 256)
	n, on, _, _, err := b.c.ReadMsgUnix(p, oob) // it makes the fds close-on-exec
	if on > 0 {
		cs, _ := syscall.ParseSocketControlMessage(oob[:on])
		for _, c := range cs {
			f, _ := syscall.ParseUnixRights(&c)
			b.fds = append(b.fds, f...)
		}
	}
	if n > 0 { // -1 if we closed it meanwhile
		b.in = append(b.in, p[:n]...)
		return nil
	}
	if err == nil {
		err = io.EOF
	}
	return err
}

// call calls a method whose arguments are strings, and waits for the answer.
func (b *bus) call(dest, path, iface, method string, args ...string) (*busMsg, error) {
	b.c.SetDeadline(time.Now().Add(30 * time.Second))
	defer b.c.SetDeadline(time.Time{})
	var body []byte
	for _, a := range args {
		body = putString(body, a)
	}
	n, err := b.send(msgCall, body, map[byte]field{
		1: {'o', path}, 2: {'s', iface}, 3: {'s', method}, 6: {'s', dest},
		8: {'g', strings.Repeat("s", len(args))}})
	if err != nil {
		return nil, err
	}
	for {
		m, err := b.read()
		if err != nil {
			return nil, err
		}
		switch {
		case m.kind == msgReturn && m.re == n:
			return m, nil
		case m.kind == msgError && m.re == n:
			m.closeFD()
			return nil, fmt.Errorf("%s: %s", method, m.errName)
		case m.sleepSignal():
			b.early = m
		default:
			m.closeFD()
		}
	}
}

type field struct {
	sig byte // o, s, g or u
	v   any
}

// send sends a message, little-endian.
func (b *bus) send(kind byte, body []byte, fields map[byte]field) (uint32, error) {
	b.serial++
	le := binary.LittleEndian
	h := []byte{'l', kind, 0, 1}
	h = le.AppendUint32(h, uint32(len(body)))
	h = le.AppendUint32(h, b.serial)
	h = le.AppendUint32(h, 0) // the fields' length, below
	for code := byte(1); code < 10; code++ {
		f, ok := fields[code]
		if !ok || f.v == "" {
			continue
		}
		h = append(pad(h, 8), code, 1, f.sig, 0)
		switch v := f.v.(type) {
		case uint32:
			h = le.AppendUint32(pad(h, 4), v)
		case string:
			if f.sig == 'g' {
				h = append(append(append(h, byte(len(v))), v...), 0)
			} else {
				h = putString(h, v)
			}
		}
	}
	le.PutUint32(h[12:], uint32(len(h)-16))
	_, err := b.c.Write(append(pad(h, 8), body...))
	return b.serial, err
}

func pad(b []byte, n int) []byte {
	for len(b)%n != 0 {
		b = append(b, 0)
	}
	return b
}

func putString(b []byte, s string) []byte {
	b = binary.LittleEndian.AppendUint32(pad(b, 4), uint32(len(s)))
	return append(append(b, s...), 0)
}

var errBus = errors.New("D-Bus: bad message")

func (b *bus) read() (*busMsg, error) {
	le := binary.LittleEndian
	need := func(n int) error {
		for len(b.in) < n {
			if err := b.fill(); err != nil {
				return err
			}
		}
		return nil
	}
	if err := need(16); err != nil {
		return nil, err
	}
	// the daemon passes messages on in the sender's byte order, and this
	// machine's programs all have the same
	if b.in[0] != 'l' {
		return nil, errors.New("D-Bus: a big-endian message")
	}
	nb, nf := int64(le.Uint32(b.in[4:])), int64(le.Uint32(b.in[12:]))
	if nb > maxMsg || nf > maxMsg {
		return nil, errBus
	}
	start := int(16+nf+7) &^ 7
	if err := need(start + int(nb)); err != nil {
		return nil, err
	}
	m := &busMsg{kind: b.in[1], flags: b.in[2], serial: le.Uint32(b.in[8:]), fd: -1, body: bytes.Clone(b.in[start : start+int(nb)])}
	h := bytes.Clone(b.in[:16+nf])
	b.in = bytes.Clone(b.in[start+int(nb):])
	if err := m.fields(h); err != nil {
		return nil, err
	}
	n := min(int(m.nfd), len(b.fds))
	for i, fd := range b.fds[:n] {
		if i == 0 {
			m.fd = fd
		} else {
			syscall.Close(fd)
		}
	}
	b.fds = b.fds[n:]
	return m, nil
}

// fields reads the header fields in h, which begin at 16.
func (m *busMsg) fields(h []byte) error {
	le := binary.LittleEndian
	for i := 16; ; {
		if i = (i + 7) &^ 7; i >= len(h) {
			return nil
		}
		if i+4 > len(h) || h[i+1] != 1 {
			return errBus
		}
		code, sig := h[i], h[i+2]
		i += 4
		switch sig {
		case 'u':
			if i+4 > len(h) {
				return errBus
			}
			switch v := le.Uint32(h[i:]); code {
			case 5:
				m.re = v
			case 9:
				m.nfd = v
			}
			i += 4
		case 's', 'o', 'g':
			n := 0
			if sig == 'g' {
				if i >= len(h) {
					return errBus
				}
				n = int(h[i])
				i++
			} else {
				if i+4 > len(h) || le.Uint32(h[i:]) > maxMsg {
					return errBus
				}
				n = int(le.Uint32(h[i:]))
				i += 4
			}
			if i+n+1 > len(h) {
				return errBus
			}
			v := string(h[i : i+n])
			i += n + 1
			switch code {
			case 1:
				m.path = v
			case 2:
				m.iface = v
			case 3:
				m.name = v
			case 4:
				m.errName = v
			case 7:
				m.sender = v
			case 8:
				m.sig = v
			}
		default:
			return errBus
		}
	}
}
