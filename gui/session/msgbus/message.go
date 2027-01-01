package msgbus

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"sync/atomic"
	"syscall"

	"github.com/godbus/dbus/v5"
)

const (
	maxMessage = 128 << 20
	maxHeader  = 64 << 20
	maxFDs     = 253 // the kernel's, in one sendmsg
)

// The fields of a header.
const (
	fPath = 1 + iota
	fInterface
	fMember
	fError
	fReplySerial
	fDestination
	fSender
	fSignature
	fFDs
)

// message is one as it goes through: we change who sent it, and never look at
// its body, but for the rules that ask for its arguments.
type message struct {
	big         bool
	typ         dbus.Type
	flags       byte
	serial      uint32
	field       [fFDs + 1]string // those that are strings
	replySerial uint32
	nfds        uint32
	body        []byte
	fds         *files

	wire []byte // encoded
	args []any  // once they are asked for
	read bool
}

// files are those that come with a message, until all who get it have them.
type files struct {
	fd   []int
	refs atomic.Int32
}

func (f *files) hold() {
	if f != nil {
		f.refs.Add(1)
	}
}

func (f *files) drop() {
	if f != nil && f.refs.Add(-1) == 0 {
		for _, fd := range f.fd {
			syscall.Close(fd)
		}
	}
}

func (m *message) order() binary.ByteOrder {
	if m.big {
		return binary.BigEndian
	}
	return binary.LittleEndian
}

var errMessage = errors.New("a bad message")

func up(n, to int) int { return (n + to - 1) &^ (to - 1) }

// readMessage reads one, all but its files.
func readMessage(r io.Reader) (*message, error) {
	var h [16]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return nil, err
	}
	m := &message{big: h[0] == 'B', typ: dbus.Type(h[1]), flags: h[2]}
	o := m.order()
	m.serial = o.Uint32(h[8:])
	body, fields := o.Uint32(h[4:]), o.Uint32(h[12:])
	if h[0] != 'l' && h[0] != 'B' || h[3] != 1 || m.serial == 0 || fields > maxHeader || body > maxMessage || fields+body > maxMessage {
		return nil, errMessage
	}
	// by and by: what it says to have may never come
	var all bytes.Buffer
	pad := up(int(fields), 8)
	if _, err := io.CopyN(&all, r, int64(pad)+int64(body)); err != nil {
		return nil, err
	}
	m.body = all.Bytes()[pad:]
	if err := m.fields(all.Bytes()[:fields]); err != nil {
		return nil, err
	}
	if m.nfds > maxFDs {
		return nil, errMessage
	}
	return m, nil
}

// fields reads a(yv), where each v is a string or a number.
func (m *message) fields(b []byte) error {
	o := m.order()
	for at := 0; at < len(b); {
		if at = up(at, 8); at+4 > len(b) || b[at+1] != 1 || b[at+3] != 0 {
			return errMessage // none has a signature that is longer
		}
		code, sig := b[at], b[at+2]
		at += 4
		num := func() (int, bool) {
			at = up(at, 4)
			if at+4 > len(b) {
				return 0, false
			}
			n := o.Uint32(b[at:])
			at += 4
			return int(n), n <= math.MaxInt32 || sig == 'u'
		}
		n, ok := 0, true
		switch sig {
		case 's', 'o', 'u':
			n, ok = num()
		case 'g':
			if ok = at < len(b); ok {
				n = int(b[at])
				at++
			}
		default:
			return errMessage
		}
		if !ok {
			return errMessage
		}
		if sig == 'u' {
			switch code {
			case fReplySerial:
				m.replySerial = uint32(n)
			case fFDs:
				m.nfds = uint32(n)
			}
			continue
		}
		if at+n+1 > len(b) || b[at+n] != 0 {
			return errMessage
		}
		if want := map[byte]byte{fPath: 'o', fSignature: 'g'}[code]; want != 0 && want != sig || want == 0 && code <= fFDs && sig != 's' {
			return errMessage
		}
		if code <= fFDs {
			m.field[code] = string(b[at : at+n])
		}
		at += n + 1
	}
	return nil
}

// bytes is the message, as it is sent to all who get it.
func (m *message) bytes() []byte {
	if m.wire != nil {
		return m.wire
	}
	var o binary.AppendByteOrder = binary.LittleEndian
	b := []byte{'l', byte(m.typ), m.flags, 1}
	if m.big {
		o, b[0] = binary.BigEndian, 'B'
	}
	pad := func(to int) {
		for len(b)%to != 0 {
			b = append(b, 0)
		}
	}
	b = o.AppendUint32(b, uint32(len(m.body)))
	b = o.AppendUint32(b, m.serial)
	b = o.AppendUint32(b, 0) // later
	for code, s := range m.field {
		if s == "" {
			continue
		}
		sig := byte('s')
		if code == fPath {
			sig = 'o'
		} else if code == fSignature {
			sig = 'g'
		}
		pad(8)
		b = append(b, byte(code), 1, sig, 0)
		if sig == 'g' {
			b = append(b, byte(len(s)))
		} else {
			b = o.AppendUint32(b, uint32(len(s)))
		}
		b = append(append(b, s...), 0)
	}
	for code, n := range map[byte]uint32{fReplySerial: m.replySerial, fFDs: m.nfds} {
		if n != 0 {
			pad(8)
			b = o.AppendUint32(append(b, code, 1, 'u', 0), n)
		}
	}
	m.order().PutUint32(b[12:], uint32(len(b)-16))
	pad(8)
	m.wire = append(b, m.body...)
	return m.wire
}

// arguments is the body, decoded; nil if that can't be.
func (m *message) arguments() (args []any) {
	if m.read {
		return m.args
	}
	m.read = true
	if m.field[fSignature] == "" {
		return nil
	}
	defer func() {
		if recover() != nil {
			args = nil
		}
		m.args = args
	}()
	// only numbers where files are: nobody asks for those
	d, err := dbus.DecodeMessageWithFDs(bytes.NewReader(m.bytes()), make([]int, m.nfds))
	if err != nil {
		return nil
	}
	return d.Body
}

// setBody encodes args, by godbus.
func (m *message) setBody(args ...any) {
	if len(args) == 0 {
		return
	}
	d := &dbus.Message{Type: dbus.TypeMethodReply, Body: args, Headers: map[dbus.HeaderField]dbus.Variant{
		dbus.FieldReplySerial: dbus.MakeVariant(uint32(1)), dbus.FieldSignature: dbus.MakeVariant(dbus.SignatureOf(args...))}}
	var b bytes.Buffer
	if err := d.EncodeTo(&b, binary.LittleEndian); err != nil {
		return
	}
	w := b.Bytes()
	at := 16 + up(int(binary.LittleEndian.Uint32(w[12:])), 8)
	m.body, m.field[fSignature] = w[at:], dbus.SignatureOf(args...).String()
}
