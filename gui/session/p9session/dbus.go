package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// More of D-Bus than sleep.go needs, for the tray: values of any type, calls
// at the same time, and calls that others make to us.

// A variant is a value with its signature. The others are, in Go: byte, bool,
// int16, uint16, int32, uint32, int64, uint64, float64, string (s, o, g) and
// []any: an array, a struct, or a dict's entry.
type variant struct {
	sig string
	v   any
}

// one splits off the first whole type of a signature.
func one(sig string) (first, rest string, err error) {
	if len(sig) > 255 {
		return "", "", errBus
	}
	i, open := 0, 0
	for ; i < len(sig); i++ {
		switch sig[i] {
		case 'a':
			continue
		case '(', '{':
			open++
			continue
		case ')', '}':
			open--
		}
		if open < 0 {
			break
		}
		if open == 0 {
			return sig[:i+1], sig[i+1:], nil
		}
	}
	return "", "", fmt.Errorf("D-Bus: bad signature %q", sig)
}

func alignOf(t byte) int {
	switch t {
	case 'y', 'g', 'v':
		return 1
	case 'n', 'q':
		return 2
	case 'x', 't', 'd', '(', '{':
		return 8
	}
	return 4
}

// put appends values to a body, as sig says.
func put(b []byte, sig string, vals ...any) ([]byte, error) {
	le := binary.LittleEndian
	for _, v := range vals {
		t, rest, err := one(sig)
		if err != nil {
			return nil, err
		}
		sig = rest
		b = pad(b, alignOf(t[0]))
		bad := fmt.Errorf("D-Bus: %T for %s", v, t)
		switch v := v.(type) {
		case byte:
			b = append(b, v)
		case bool:
			n := uint32(0)
			if v {
				n = 1
			}
			b = le.AppendUint32(b, n)
		case int32:
			b = le.AppendUint32(b, uint32(v))
		case uint32:
			b = le.AppendUint32(b, v)
		case string:
			switch t[0] {
			case 's', 'o':
				b = putString(b, v)
			case 'g':
				b = append(append(append(b, byte(len(v))), v...), 0)
			default:
				return nil, bad
			}
		case variant:
			b = append(append(append(b, byte(len(v.sig))), v.sig...), 0)
			if b, err = put(b, v.sig, v.v); err != nil {
				return nil, err
			}
		case []any:
			if t[0] != 'a' {
				in := t[1 : len(t)-1]
				if b, err = put(b, in, v...); err != nil {
					return nil, err
				}
				break
			}
			at := len(b)
			b = pad(le.AppendUint32(b, 0), alignOf(t[1]))
			start := len(b)
			for _, e := range v {
				if b, err = put(b, t[1:], e); err != nil {
					return nil, err
				}
			}
			le.PutUint32(b[at:], uint32(len(b)-start))
		default:
			return nil, bad
		}
	}
	return b, nil
}

type reader struct {
	b     []byte
	at    int
	depth int
	count int // so that no message makes much of little
}

func (r *reader) take(n, align int) ([]byte, error) {
	r.at = (r.at + align - 1) / align * align
	if n < 0 || r.at+n > len(r.b) {
		return nil, errBus
	}
	r.at += n
	return r.b[r.at-n : r.at], nil
}

// get reads the values that sig says are in b.
func (r *reader) get(sig string) (vals []any, err error) {
	le := binary.LittleEndian
	if r.depth++; r.depth > 64 {
		return nil, errBus
	}
	defer func() { r.depth-- }()
	for sig != "" {
		if r.count++; r.count > 1<<20 {
			return nil, errBus
		}
		t, rest, err := one(sig)
		if err != nil {
			return nil, err
		}
		sig = rest
		size := map[byte]int{'y': 1, 'n': 2, 'q': 2, 'x': 8, 't': 8, 'd': 8, 'g': 1, 'v': 0, '(': 0, '{': 0}
		n, ok := size[t[0]]
		if !ok {
			n = 4
		}
		p, err := r.take(n, alignOf(t[0]))
		if err != nil {
			return nil, err
		}
		var v any
		switch t[0] {
		case 'y':
			v = p[0]
		case 'b':
			v = le.Uint32(p) != 0
		case 'n':
			v = int16(le.Uint16(p))
		case 'q':
			v = le.Uint16(p)
		case 'i':
			v = int32(le.Uint32(p))
		case 'u', 'h':
			v = le.Uint32(p)
		case 'x':
			v = int64(le.Uint64(p))
		case 't':
			v = le.Uint64(p)
		case 'd':
			v = math.Float64frombits(le.Uint64(p))
		case 's', 'o', 'g':
			n := int(p[0])
			if t[0] != 'g' {
				if le.Uint32(p) > maxMsg {
					return nil, errBus
				}
				n = int(le.Uint32(p))
			}
			if p, err = r.take(n+1, 1); err != nil {
				return nil, err
			}
			v = string(p[:n])
		case 'v':
			s, err := r.get("g")
			if err != nil {
				return nil, err
			}
			in := s[0].(string)
			if first, more, err := one(in); err != nil || more != "" || first == "" {
				return nil, errBus
			}
			l, err := r.get(in)
			if err != nil {
				return nil, err
			}
			v = variant{in, l[0]}
		case '(', '{':
			if v, err = r.get(t[1 : len(t)-1]); err != nil {
				return nil, err
			}
		case 'a':
			n := le.Uint32(p)
			if n > maxMsg {
				return nil, errBus
			}
			if _, err := r.take(0, alignOf(t[1])); err != nil {
				return nil, err
			}
			end := r.at + int(n)
			if end > len(r.b) {
				return nil, errBus
			}
			if t[1] == 'y' { // a picture
				v = slices.Clone(r.b[r.at:end])
				r.at = end
				break
			}
			l := []any{}
			for r.at < end {
				was := r.at
				e, err := r.get(t[1:])
				if err != nil {
					return nil, err
				}
				if r.at == was {
					return nil, errBus
				}
				l = append(l, e[0])
			}
			if r.at != end {
				return nil, errBus
			}
			v = l
		default:
			return nil, errBus
		}
		vals = append(vals, v)
	}
	return vals, nil
}

func (m *busMsg) values() ([]any, error) { return (&reader{b: m.body}).get(m.sig) }

// dict is an a{sv}, without the variants.
func dict(v any) map[string]any {
	d := map[string]any{}
	l, _ := v.([]any)
	for _, e := range l {
		kv, _ := e.([]any)
		if len(kv) != 2 {
			continue
		}
		k, _ := kv[0].(string)
		if x, ok := kv[1].(variant); ok {
			d[k] = x.v
		}
	}
	return d
}

// sessionBus is where the session's bus listens, or "".
func sessionBus() string {
	for a := range strings.SplitSeq(os.Getenv("DBUS_SESSION_BUS_ADDRESS"), ";") {
		a, _, _ = strings.Cut(a, ",")
		if p, ok := strings.CutPrefix(a, "unix:path="); ok {
			return p
		}
		if p, ok := strings.CutPrefix(a, "unix:abstract="); ok {
			return "@" + p
		}
	}
	if d := os.Getenv("XDG_RUNTIME_DIR"); d != "" {
		if p := filepath.Join(d, "bus"); exists(p) {
			return p
		}
	}
	return ""
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// conn is a bus that many use at once. told gets each signal, and each call,
// whose answer it is to send; one after another, and it mustn't wait for a
// call of its own.
type conn struct {
	b    *bus
	told func(*busMsg)

	mu   sync.Mutex // b's writing
	wait map[uint32]chan *busMsg
	gone bool
}

func dialConn(addr string, told func(*busMsg)) (*conn, error) {
	b, err := dialBus(addr)
	if err != nil {
		return nil, err
	}
	return &conn{b: b, told: told, wait: map[uint32]chan *busMsg{}}, nil
}

// run reads until the bus is gone.
func (c *conn) run() error {
	for {
		m, err := c.b.read()
		if err != nil {
			c.mu.Lock()
			c.gone = true
			for _, w := range c.wait {
				close(w)
			}
			c.wait = nil
			c.mu.Unlock()
			c.b.c.Close()
			return err
		}
		m.closeFD()
		switch m.kind {
		case msgReturn, msgError:
			c.mu.Lock()
			w := c.wait[m.re]
			delete(c.wait, m.re)
			c.mu.Unlock()
			if w != nil {
				w <- m
			}
		default:
			c.told(m)
		}
	}
}

func (c *conn) call(dest, path, iface, method, sig string, args ...any) ([]any, error) {
	body, err := put(nil, sig, args...)
	if err != nil {
		return nil, err
	}
	w := make(chan *busMsg, 1)
	c.mu.Lock()
	if c.gone {
		c.mu.Unlock()
		return nil, errors.New("the bus is gone")
	}
	n, err := c.send(msgCall, body, map[byte]field{1: {'o', path}, 2: {'s', iface}, 3: {'s', method}, 6: {'s', dest}, 8: {'g', sig}})
	if err == nil {
		c.wait[n] = w
	}
	c.mu.Unlock()
	if err != nil {
		return nil, err
	}
	select {
	case m, ok := <-w:
		if !ok {
			return nil, errors.New("the bus is gone")
		}
		if m.kind == msgError {
			return nil, fmt.Errorf("%s: %s", method, m.errName)
		}
		return m.values()
	case <-time.After(5 * time.Second): // a program that hangs
		c.mu.Lock()
		delete(c.wait, n)
		c.mu.Unlock()
		return nil, fmt.Errorf("%s: no answer", method)
	}
}

// send, with mu held.
func (c *conn) send(kind byte, body []byte, f map[byte]field) (uint32, error) {
	c.b.c.SetWriteDeadline(time.Now().Add(5 * time.Second))
	return c.b.send(kind, body, f)
}

func (c *conn) signal(path, iface, name, sig string, args ...any) {
	if body, err := put(nil, sig, args...); err == nil {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.send(msgSignal, body, map[byte]field{1: {'o', path}, 2: {'s', iface}, 3: {'s', name}, 8: {'g', sig}})
	}
}

// answer is what call m gets.
func (c *conn) answer(m *busMsg, sig string, args ...any) {
	if m.flags&1 != 0 { // it wants none
		return
	}
	if body, err := put(nil, sig, args...); err == nil {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.send(msgReturn, body, map[byte]field{5: {'u', m.serial}, 6: {'s', m.sender}, 8: {'g', sig}})
	}
}

func (c *conn) refuse(m *busMsg, name string) {
	if m.flags&1 == 0 {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.send(msgError, nil, map[byte]field{4: {'s', "org.freedesktop.DBus.Error." + name}, 5: {'u', m.serial}, 6: {'s', m.sender}})
	}
}
