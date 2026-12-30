// Package proto encodes and decodes 9P2000 messages, the dialect spoken by
// Plan 9 / 9front, plan9port and Linux v9fs (mount option version=9p2000).
// See intro(5) in the Plan 9 manual for the wire format.
package proto

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// Message types.
const (
	Tversion uint8 = 100 + iota
	Rversion
	Tauth
	Rauth
	Tattach
	Rattach
	Terror // illegal, never sent
	Rerror
	Tflush
	Rflush
	Twalk
	Rwalk
	Topen
	Ropen
	Tcreate
	Rcreate
	Tread
	Rread
	Twrite
	Rwrite
	Tclunk
	Rclunk
	Tremove
	Rremove
	Tstat
	Rstat
	Twstat
	Rwstat
)

const (
	Version = "9P2000"

	// VersionS is ours, between client9p and srv9p; others take it for
	// 9P2000, as version(5) has it of what follows a dot. Then a file whose
	// bytes come in order and once, a TCP connection's, is opened with
	// OrderedBit in its iounit. Reads of it are answered in the order they were
	// sent, and so are writes, so a client may have many on their way; a
	// flushed read has taken nothing; and a Twrite at UnreadOff gives back
	// bytes that were read, to be read again first.
	VersionS   = "9P2000.s"
	OrderedBit = 1 << 31
	UnreadOff  = 1 << 63

	NoTag    = uint16(0xFFFF)
	NoFid    = uint32(0xFFFFFFFF)
	MaxWElem = 16
	MinMsize = 256 // smallest msize taken: enough for short messages
	IOHdrSz  = 24  // size of Twrite/Rread header, subtracted from msize for iounit
)

// Open modes.
const (
	OREAD   = 0
	OWRITE  = 1
	ORDWR   = 2
	OEXEC   = 3
	OTRUNC  = 0x10
	ORCLOSE = 0x40
)

// Qid types and Dir.Mode bits.
const (
	QTDIR    = 0x80
	QTAPPEND = 0x40
	QTEXCL   = 0x20
	QTAUTH   = 0x08
	QTFILE   = 0x00

	DMDIR    = 0x80000000
	DMAPPEND = 0x40000000
	DMEXCL   = 0x20000000
	DMAUTH   = 0x08000000
)

type Qid struct {
	Type uint8
	Vers uint32
	Path uint64
}

func (q Qid) String() string { return fmt.Sprintf("(%x %d %x)", q.Path, q.Vers, q.Type) }

// Dir is a 9P2000 stat structure. In a Twstat, "don't touch" fields are ~0
// (numbers) or "" (strings); see stat(5).
type Dir struct {
	Type   uint16
	Dev    uint32
	Qid    Qid
	Mode   uint32
	Atime  uint32
	Mtime  uint32
	Length uint64
	Name   string
	Uid    string
	Gid    string
	Muid   string
}

// NullDir returns a Dir with every field set to "don't touch".
func NullDir() Dir {
	return Dir{Type: ^uint16(0), Dev: ^uint32(0),
		Qid:  Qid{^uint8(0), ^uint32(0), ^uint64(0)},
		Mode: ^uint32(0), Atime: ^uint32(0), Mtime: ^uint32(0), Length: ^uint64(0)}
}

// Fcall holds any 9P message; which fields matter depends on Type.
type Fcall struct {
	Type    uint8
	Tag     uint16
	Fid     uint32
	Msize   uint32   // Tversion, Rversion
	Version string   // Tversion, Rversion
	Oldtag  uint16   // Tflush
	Ename   string   // Rerror
	Qid     Qid      // Rattach, Ropen, Rcreate, Rauth(aqid)
	Iounit  uint32   // Ropen, Rcreate
	Afid    uint32   // Tauth, Tattach
	Uname   string   // Tauth, Tattach
	Aname   string   // Tauth, Tattach
	Perm    uint32   // Tcreate
	Name    string   // Tcreate
	Mode    uint8    // Topen, Tcreate
	Newfid  uint32   // Twalk
	Wname   []string // Twalk
	Wqid    []Qid    // Rwalk
	Offset  uint64   // Tread, Twrite
	Count   uint32   // Tread, Rwrite
	Data    []byte   // Twrite, Rread
	Stat    []byte   // Twstat, Rstat (an encoded Dir)
}

var typeNames = map[uint8]string{
	Tversion: "Tversion", Rversion: "Rversion", Tauth: "Tauth", Rauth: "Rauth",
	Tattach: "Tattach", Rattach: "Rattach", Rerror: "Rerror", Tflush: "Tflush",
	Rflush: "Rflush", Twalk: "Twalk", Rwalk: "Rwalk", Topen: "Topen", Ropen: "Ropen",
	Tcreate: "Tcreate", Rcreate: "Rcreate", Tread: "Tread", Rread: "Rread",
	Twrite: "Twrite", Rwrite: "Rwrite", Tclunk: "Tclunk", Rclunk: "Rclunk",
	Tremove: "Tremove", Rremove: "Rremove", Tstat: "Tstat", Rstat: "Rstat",
	Twstat: "Twstat", Rwstat: "Rwstat",
}

func (f *Fcall) String() string {
	n := typeNames[f.Type]
	if n == "" {
		n = fmt.Sprintf("type%d", f.Type)
	}
	s := fmt.Sprintf("%s tag %d", n, f.Tag)
	switch f.Type {
	case Tversion, Rversion:
		s += fmt.Sprintf(" msize %d version %q", f.Msize, f.Version)
	case Tauth:
		s += fmt.Sprintf(" afid %d uname %q aname %q", f.Afid, f.Uname, f.Aname)
	case Tattach:
		s += fmt.Sprintf(" fid %d afid %d uname %q aname %q", f.Fid, f.Afid, f.Uname, f.Aname)
	case Rerror:
		s += fmt.Sprintf(" ename %q", f.Ename)
	case Tflush:
		s += fmt.Sprintf(" oldtag %d", f.Oldtag)
	case Twalk:
		s += fmt.Sprintf(" fid %d newfid %d %q", f.Fid, f.Newfid, f.Wname)
	case Rwalk:
		s += fmt.Sprintf(" %v", f.Wqid)
	case Topen:
		s += fmt.Sprintf(" fid %d mode %#x", f.Fid, f.Mode)
	case Tcreate:
		s += fmt.Sprintf(" fid %d name %q perm %#o mode %#x", f.Fid, f.Name, f.Perm, f.Mode)
	case Ropen, Rcreate, Rattach, Rauth:
		s += fmt.Sprintf(" qid %v iounit %d", f.Qid, f.Iounit)
	case Tread:
		s += fmt.Sprintf(" fid %d offset %d count %d", f.Fid, f.Offset, f.Count)
	case Rread:
		s += fmt.Sprintf(" count %d", len(f.Data))
	case Twrite:
		s += fmt.Sprintf(" fid %d offset %d count %d", f.Fid, f.Offset, len(f.Data))
	case Rwrite:
		s += fmt.Sprintf(" count %d", f.Count)
	case Tclunk, Tremove, Tstat, Twstat:
		s += fmt.Sprintf(" fid %d", f.Fid)
	}
	return s
}

// ---- encoding ----

type enc struct{ b []byte }

func (e *enc) u8(v uint8)   { e.b = append(e.b, v) }
func (e *enc) u16(v uint16) { e.b = binary.LittleEndian.AppendUint16(e.b, v) }
func (e *enc) u32(v uint32) { e.b = binary.LittleEndian.AppendUint32(e.b, v) }
func (e *enc) u64(v uint64) { e.b = binary.LittleEndian.AppendUint64(e.b, v) }
func (e *enc) str(s string) { e.u16(uint16(len(s))); e.b = append(e.b, s...) }
func (e *enc) qid(q Qid)    { e.u8(q.Type); e.u32(q.Vers); e.u64(q.Path) }

// MarshalDir encodes d as a stat entry (with its leading size field), the
// form used in directory reads and inside Rstat/Twstat.
func MarshalDir(d Dir) []byte {
	e := &enc{}
	e.u16(0) // patched below
	e.u16(d.Type)
	e.u32(d.Dev)
	e.qid(d.Qid)
	e.u32(d.Mode)
	e.u32(d.Atime)
	e.u32(d.Mtime)
	e.u64(d.Length)
	e.str(d.Name)
	e.str(d.Uid)
	e.str(d.Gid)
	e.str(d.Muid)
	binary.LittleEndian.PutUint16(e.b, uint16(len(e.b)-2))
	return e.b
}

// Marshal encodes f as a complete message including the size prefix.
func Marshal(f *Fcall) ([]byte, error) { return MarshalTo(nil, f) }

// MarshalTo is Marshal into b's memory, if it is large enough.
func MarshalTo(b []byte, f *Fcall) ([]byte, error) {
	if n := 64 + len(f.Data); cap(b) < n {
		b = make([]byte, 0, n)
	}
	e := &enc{b: append(b[:0], 0, 0, 0, 0)}
	e.u8(f.Type)
	e.u16(f.Tag)
	switch f.Type {
	case Tversion, Rversion:
		e.u32(f.Msize)
		e.str(f.Version)
	case Tauth:
		e.u32(f.Afid)
		e.str(f.Uname)
		e.str(f.Aname)
	case Rauth, Rattach:
		e.qid(f.Qid)
	case Tattach:
		e.u32(f.Fid)
		e.u32(f.Afid)
		e.str(f.Uname)
		e.str(f.Aname)
	case Rerror:
		e.str(f.Ename)
	case Tflush:
		e.u16(f.Oldtag)
	case Twalk:
		if len(f.Wname) > MaxWElem {
			return nil, errors.New("too many walk elements")
		}
		e.u32(f.Fid)
		e.u32(f.Newfid)
		e.u16(uint16(len(f.Wname)))
		for _, w := range f.Wname {
			e.str(w)
		}
	case Rwalk:
		e.u16(uint16(len(f.Wqid)))
		for _, q := range f.Wqid {
			e.qid(q)
		}
	case Topen:
		e.u32(f.Fid)
		e.u8(f.Mode)
	case Ropen, Rcreate:
		e.qid(f.Qid)
		e.u32(f.Iounit)
	case Tcreate:
		e.u32(f.Fid)
		e.str(f.Name)
		e.u32(f.Perm)
		e.u8(f.Mode)
	case Tread:
		e.u32(f.Fid)
		e.u64(f.Offset)
		e.u32(f.Count)
	case Rread:
		e.u32(uint32(len(f.Data)))
		e.b = append(e.b, f.Data...)
	case Twrite:
		e.u32(f.Fid)
		e.u64(f.Offset)
		e.u32(uint32(len(f.Data)))
		e.b = append(e.b, f.Data...)
	case Rwrite:
		e.u32(f.Count)
	case Tclunk, Tremove, Tstat:
		e.u32(f.Fid)
	case Rstat:
		e.u16(uint16(len(f.Stat)))
		e.b = append(e.b, f.Stat...)
	case Twstat:
		e.u32(f.Fid)
		e.u16(uint16(len(f.Stat)))
		e.b = append(e.b, f.Stat...)
	case Rflush, Rclunk, Rremove, Rwstat:
	default:
		return nil, fmt.Errorf("marshal: bad type %d", f.Type)
	}
	binary.LittleEndian.PutUint32(e.b, uint32(len(e.b)))
	return e.b, nil
}

// ---- decoding ----

var errShort = errors.New("9P message too short")

type dec struct {
	b   []byte
	err error
}

func (d *dec) take(n int) []byte {
	if d.err != nil {
		return nil
	}
	if len(d.b) < n {
		d.err = errShort
		return nil
	}
	v := d.b[:n]
	d.b = d.b[n:]
	return v
}
func (d *dec) u8() uint8 {
	if v := d.take(1); v != nil {
		return v[0]
	}
	return 0
}
func (d *dec) u16() uint16 {
	if v := d.take(2); v != nil {
		return binary.LittleEndian.Uint16(v)
	}
	return 0
}
func (d *dec) u32() uint32 {
	if v := d.take(4); v != nil {
		return binary.LittleEndian.Uint32(v)
	}
	return 0
}
func (d *dec) u64() uint64 {
	if v := d.take(8); v != nil {
		return binary.LittleEndian.Uint64(v)
	}
	return 0
}
func (d *dec) str() string { return string(d.take(int(d.u16()))) }
func (d *dec) qid() Qid    { return Qid{d.u8(), d.u32(), d.u64()} }

// UnmarshalDir decodes one stat entry (including its size field).
func UnmarshalDir(b []byte) (Dir, error) {
	d := &dec{b: b}
	n := int(d.u16())
	if d.err == nil && n != len(d.b) {
		return Dir{}, fmt.Errorf("stat size %d, have %d bytes", n, len(d.b))
	}
	dir := Dir{Type: d.u16(), Dev: d.u32(), Qid: d.qid(), Mode: d.u32(),
		Atime: d.u32(), Mtime: d.u32(), Length: d.u64(),
		Name: d.str(), Uid: d.str(), Gid: d.str(), Muid: d.str()}
	return dir, d.err
}

// Unmarshal decodes a complete message (including the size prefix).
func Unmarshal(b []byte) (*Fcall, error) {
	d := &dec{b: b}
	size := d.u32()
	if d.err == nil && int(size) != len(b) {
		return nil, fmt.Errorf("size field %d, message %d bytes", size, len(b))
	}
	f := &Fcall{Type: d.u8(), Tag: d.u16()}
	switch f.Type {
	case Tversion, Rversion:
		f.Msize, f.Version = d.u32(), d.str()
	case Tauth:
		f.Afid, f.Uname, f.Aname = d.u32(), d.str(), d.str()
	case Rauth, Rattach:
		f.Qid = d.qid()
	case Tattach:
		f.Fid, f.Afid, f.Uname, f.Aname = d.u32(), d.u32(), d.str(), d.str()
	case Rerror:
		f.Ename = d.str()
	case Tflush:
		f.Oldtag = d.u16()
	case Twalk:
		f.Fid, f.Newfid = d.u32(), d.u32()
		n := int(d.u16())
		if n > MaxWElem {
			return nil, errors.New("too many walk elements")
		}
		for i := 0; i < n && d.err == nil; i++ {
			f.Wname = append(f.Wname, d.str())
		}
	case Rwalk:
		n := int(d.u16())
		if n > MaxWElem {
			return nil, errors.New("too many walk qids")
		}
		for i := 0; i < n && d.err == nil; i++ {
			f.Wqid = append(f.Wqid, d.qid())
		}
	case Topen:
		f.Fid, f.Mode = d.u32(), d.u8()
	case Ropen, Rcreate:
		f.Qid, f.Iounit = d.qid(), d.u32()
	case Tcreate:
		f.Fid, f.Name, f.Perm, f.Mode = d.u32(), d.str(), d.u32(), d.u8()
	case Tread:
		f.Fid, f.Offset, f.Count = d.u32(), d.u64(), d.u32()
	case Rread:
		f.Data = d.take(int(d.u32()))
	case Twrite:
		f.Fid, f.Offset = d.u32(), d.u64()
		f.Data = d.take(int(d.u32()))
	case Rwrite:
		f.Count = d.u32()
	case Tclunk, Tremove, Tstat:
		f.Fid = d.u32()
	case Rstat:
		f.Stat = d.take(int(d.u16()))
	case Twstat:
		f.Fid = d.u32()
		f.Stat = d.take(int(d.u16()))
	case Rflush, Rclunk, Rremove, Rwstat:
	default:
		return nil, fmt.Errorf("unmarshal: bad type %d", f.Type)
	}
	if d.err != nil {
		return nil, d.err
	}
	if len(d.b) != 0 {
		return nil, fmt.Errorf("%d trailing bytes in %s", len(d.b), typeNames[f.Type])
	}
	return f, nil
}

// ReadMsg reads one message, refusing anything larger than msize.
func ReadMsg(r io.Reader, msize uint32) (*Fcall, error) {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	n := binary.LittleEndian.Uint32(hdr[:])
	if n < 7 || n > msize {
		return nil, fmt.Errorf("bad message size %d (msize %d)", n, msize)
	}
	b := make([]byte, n)
	copy(b, hdr[:])
	if _, err := io.ReadFull(r, b[4:]); err != nil {
		return nil, err
	}
	return Unmarshal(b)
}
