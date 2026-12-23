package srv9p

import (
	"context"
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"plan9linux/9p/proto"
)

var qidPath atomic.Uint64

// NewPath returns a fresh qid path for a synthetic file.
func NewPath() uint64 { return qidPath.Add(1) }

// Owner is the user name reported for synthetic files.
var Owner = func() string {
	if u := os.Getenv("USER"); u != "" {
		return u
	}
	return "none"
}()

var start = uint32(time.Now().Unix())

func synthDir(name string, path uint64, mode uint32) proto.Dir {
	qt := uint8(0)
	if mode&proto.DMDIR != 0 {
		qt = proto.QTDIR
	}
	return proto.Dir{Qid: proto.Qid{Type: qt, Path: path}, Mode: mode, Name: name,
		Atime: start, Mtime: start, Uid: Owner, Gid: Owner, Muid: Owner}
}

// StaticDir is a directory with a fixed list of children.
type StaticDir struct {
	name string
	path uint64
	mode uint32
	mu   sync.RWMutex
	kids []Node
}

func NewDir(name string, perm uint32, kids ...Node) *StaticDir {
	return &StaticDir{name: name, path: NewPath(), mode: proto.DMDIR | perm, kids: kids}
}

func (d *StaticDir) Add(n Node) { d.mu.Lock(); d.kids = append(d.kids, n); d.mu.Unlock() }

func (d *StaticDir) Stat() (proto.Dir, error) { return synthDir(d.name, d.path, d.mode), nil }

func (d *StaticDir) Walk(name string) (Node, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	for _, k := range d.kids {
		if st, err := k.Stat(); err == nil && st.Name == name {
			return k, nil
		}
	}
	return nil, ErrNotFound
}

func (d *StaticDir) List() ([]Node, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return append([]Node(nil), d.kids...), nil
}

// TextFile is a synthetic file. Get is called once per open, so a reader
// sees a consistent snapshot (as with Plan 9 status files); each write is
// passed to Put as one message (as with Plan 9 ctl files).
type TextFile struct {
	Name string
	Perm uint32
	Get  func() (string, error)
	Put  func(msg string) error
	path uint64
	once sync.Once
}

func (f *TextFile) Stat() (proto.Dir, error) {
	f.once.Do(func() { f.path = NewPath() })
	return synthDir(f.Name, f.path, f.Perm), nil
}

// WStat accepts only what Plan 9 devices accept: a no-op, or truncation to
// length 0 (Linux v9fs sends that after open(O_TRUNC), e.g. for `echo > f`).
func (f *TextFile) WStat(d proto.Dir) error {
	nd := proto.NullDir()
	if d.Length == 0 && f.Put != nil {
		d.Length = nd.Length
	}
	d.Atime, d.Mtime = nd.Atime, nd.Mtime // harmless; ignore
	if d != nd {
		return ErrPerm
	}
	return nil
}

func (f *TextFile) Open(_ context.Context, mode uint8) (Handle, error) {
	m := mode & 3
	if (m == proto.OREAD || m == proto.ORDWR) && f.Get == nil ||
		(m == proto.OWRITE || m == proto.ORDWR) && f.Put == nil {
		return nil, ErrPerm
	}
	h := &textHandle{f: f}
	if f.Get != nil && m != proto.OWRITE {
		s, err := f.Get()
		if err != nil {
			return nil, err
		}
		h.snap = []byte(s)
	}
	return h, nil
}

type textHandle struct {
	f    *TextFile
	snap []byte
}

func (h *textHandle) Read(_ context.Context, p []byte, off int64) (int, error) {
	if off >= int64(len(h.snap)) {
		return 0, nil
	}
	return copy(p, h.snap[off:]), nil
}

func (h *textHandle) Write(_ context.Context, p []byte, _ int64) (int, error) {
	if err := h.f.Put(string(p)); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (h *textHandle) Close() error { return nil }

// OpenFile is a synthetic file with a handle of its own for each open.
type OpenFile struct {
	Name string
	Perm uint32
	New  func(ctx context.Context, mode uint8) (Handle, error)
	Len  func() uint64 // may be nil
	path uint64
	once sync.Once
}

func (f *OpenFile) Stat() (proto.Dir, error) {
	f.once.Do(func() { f.path = NewPath() })
	d := synthDir(f.Name, f.path, f.Perm)
	if f.Len != nil {
		d.Length = f.Len()
	}
	return d, nil
}

func (f *OpenFile) Open(ctx context.Context, mode uint8) (Handle, error) {
	m := mode & 3
	if m != proto.OWRITE && f.Perm&0444 == 0 || (m == proto.OWRITE || m == proto.ORDWR) && f.Perm&0222 == 0 {
		return nil, ErrPerm
	}
	return f.New(ctx, mode)
}

// WStat: truncation and times mean nothing here, and are let pass.
func (f *OpenFile) WStat(d proto.Dir) error {
	nd := proto.NullDir()
	d.Atime, d.Mtime = nd.Atime, nd.Mtime
	if d.Length == 0 && f.Perm&0222 != 0 {
		d.Length = nd.Length
	}
	if d != nd {
		return ErrPerm
	}
	return nil
}

// Interruptible does call, a blocking one on a socket or pipe, so that it
// returns when ctx is cancelled (Tflush): its deadline (set) is moved into
// the past, then taken away again for the next call. A next call may have
// begun by then, and is ended too: that one is done again.
func Interruptible(ctx context.Context, set func(time.Time) error, call func() error) error {
	for {
		ran := make(chan bool)
		cancel := context.AfterFunc(ctx, func() {
			set(time.Unix(1, 0))
			close(ran)
		})
		err := call()
		if !cancel() { // it has begun: let it end first
			<-ran
			set(time.Time{})
		}
		if !errors.Is(err, os.ErrDeadlineExceeded) || ctx.Err() != nil {
			return err
		}
		time.Sleep(time.Millisecond)
	}
}
