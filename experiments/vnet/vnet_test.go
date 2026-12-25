package main

import (
	"bytes"
	"net"
	"os"
	"testing"
)

func TestDNSAnswer(t *testing.T) {
	q := func(typ byte) []byte {
		return append([]byte("\x12\x34\x01\x00\x00\x01\x00\x00\x00\x00\x00\x01\x03www\x03foo\x00\x00"), typ, 0, 1, 0, 0, 41)
	}
	look := func(n string) ([]net.IP, error) {
		if n != "www.foo" {
			t.Errorf("asked for %q", n)
		}
		return []net.IP{net.IPv4(1, 2, 3, 4), net.IPv4(5, 6, 7, 8)}, nil
	}
	a := dnsAnswer(q(1), look)
	if a[2] != 0x81 || a[3] != 0x80 || a[7] != 2 || a[11] != 0 || !bytes.HasSuffix(a, []byte{0, 4, 5, 6, 7, 8}) {
		t.Errorf("% x", a)
	}
	if a := dnsAnswer(q(28), look); a[3] != 0x80 || a[7] != 0 { // AAAA: none, but the name is there
		t.Errorf("% x", a)
	}
	if a := dnsAnswer(q(1), func(string) ([]net.IP, error) { return nil, os.ErrNotExist }); a[3] != 0x83 {
		t.Errorf("% x", a)
	}
	full := q(1)
	for i := range len(full) - 3 {
		if a := dnsAnswer(full[:i], look); a != nil && i < 25 {
			t.Errorf("%d bytes: % x", i, a)
		}
	}
	dnsAnswer([]byte("\x12\x34\x01\x00\x00\x01\x00\x00\x00\x00\x00\x00\xc0\x0c\x00\x01\x00\x01"), look) // a loop
}
