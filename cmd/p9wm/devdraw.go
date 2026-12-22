//go:build cgo

package main

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync"
)

// A client of the core's own devdraw socket (plan9port's drawfcall
// protocol). The window files (files.go) are made of it, so the core sees a
// program that uses the files as one more plan9port client.

const (
	mRerror   = 1
	mTrdmouse = 2
	mTmoveto  = 4
	mTcursor  = 6
	mTinit    = 14
	mTrddraw  = 20
	mTwrdraw  = 22
	mTctxt    = 30
	mTrdkbd4  = 32
)

var errHungup = errors.New("window deleted")

type devdraw struct {
	c    net.Conn
	wmu  sync.Mutex
	mu   sync.Mutex
	tags map[uint8]chan []byte // nil once the connection is gone
	free chan uint8
}

func dialDevdraw(path string) (*devdraw, error) {
	c, err := net.Dial("unix", path)
	if err != nil {
		return nil, err
	}
	d := &devdraw{c: c, tags: map[uint8]chan []byte{}, free: make(chan uint8, 200)}
	for i := 1; i <= cap(d.free); i++ {
		d.free <- uint8(i)
	}
	go d.reader()
	return d, nil
}

func (d *devdraw) reader() {
	hdr := make([]byte, 6)
	for {
		if _, err := io.ReadFull(d.c, hdr); err != nil {
			break
		}
		n := binary.BigEndian.Uint32(hdr)
		if n < 6 || n > 64<<20 {
			break
		}
		m := make([]byte, n)
		copy(m, hdr)
		if _, err := io.ReadFull(d.c, m[6:]); err != nil {
			break
		}
		d.mu.Lock()
		ch := d.tags[m[4]]
		delete(d.tags, m[4])
		d.mu.Unlock()
		if ch != nil {
			ch <- m
		}
	}
	d.c.Close()
	d.mu.Lock()
	for _, ch := range d.tags {
		close(ch)
	}
	d.tags = nil
	d.mu.Unlock()
}

// rpc sends a message of type t and returns the reply's body.
func (d *devdraw) rpc(t uint8, body ...[]byte) ([]byte, error) {
	tag := <-d.free
	defer func() { d.free <- tag }()
	ch := make(chan []byte, 1)
	d.mu.Lock()
	if d.tags == nil {
		d.mu.Unlock()
		return nil, errHungup
	}
	d.tags[tag] = ch
	d.mu.Unlock()
	n := 6
	for _, b := range body {
		n += len(b)
	}
	m := binary.BigEndian.AppendUint32(make([]byte, 0, n), uint32(n))
	m = append(m, tag, t)
	for _, b := range body {
		m = append(m, b...)
	}
	d.wmu.Lock()
	_, err := d.c.Write(m)
	d.wmu.Unlock()
	if err != nil {
		d.c.Close() // the reader closes ch
	}
	r, ok := <-ch
	if !ok {
		return nil, errHungup
	}
	if r[5] == mRerror {
		if len(r) < 10 {
			return nil, errors.New("devdraw error")
		}
		return nil, errors.New(string(r[10:]))
	}
	return r[6:], nil
}

func be32(v int) []byte { return binary.BigEndian.AppendUint32(nil, uint32(v)) }

func dstring(s string) []byte { return append(be32(len(s)), s...) }

// draw sends whole draw(3) messages; they run together.
func (d *devdraw) draw(msg ...[]byte) error {
	n := 0
	for _, m := range msg {
		n += len(m)
	}
	_, err := d.rpc(mTwrdraw, append([][]byte{be32(n)}, msg...)...)
	return err
}

func (d *devdraw) drawRead(n int) ([]byte, error) {
	b, err := d.rpc(mTrddraw, be32(n))
	if err != nil {
		return nil, err
	}
	if len(b) < 4 {
		return nil, errors.New("short devdraw reply")
	}
	return b[4:], nil
}
