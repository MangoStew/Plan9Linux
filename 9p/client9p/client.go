// Package client9p is a minimal 9P2000 client: concurrent requests, Tflush
// on context cancellation.
package client9p

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"

	"plan9linux/9p/proto"
)

type Conn struct {
	rw    io.ReadWriteCloser
	msize uint32
	wmu   sync.Mutex
	mu    sync.Mutex
	tags  map[uint16]chan *proto.Fcall
	busy  map[uint16]bool // tags being flushed: not reusable until Rflush
	next  uint16
	fids  uint32
	err   error
	verS  bool          // the server speaks proto.VersionS
	done  chan struct{} // closed when err is there to stay
}

// Error is an Rerror from the server.
type Error string

func (e Error) Error() string { return string(e) }

func Dial(rw io.ReadWriteCloser) (*Conn, error) {
	c := &Conn{rw: rw, msize: 128*1024 + proto.IOHdrSz, tags: map[uint16]chan *proto.Fcall{}, busy: map[uint16]bool{},
		done: make(chan struct{})}
	var r *proto.Fcall
	for _, v := range []string{proto.VersionS, proto.Version} {
		b, _ := proto.Marshal(&proto.Fcall{Type: proto.Tversion, Tag: proto.NoTag, Msize: c.msize, Version: v})
		if _, err := rw.Write(b); err != nil {
			return nil, err
		}
		var err error
		if r, err = proto.ReadMsg(rw, c.msize); err != nil {
			return nil, err
		}
		if r.Type == proto.Rversion && (r.Version == v || r.Version == proto.Version) {
			break
		}
		if v == proto.Version {
			return nil, fmt.Errorf("version: %v", r)
		}
	}
	c.verS = r.Version == proto.VersionS
	if r.Msize < proto.MinMsize || r.Msize > c.msize {
		return nil, fmt.Errorf("version: bad msize %d", r.Msize)
	}
	c.msize = r.Msize
	go c.reader()
	return c, nil
}

func (c *Conn) Close() error { return c.rw.Close() }

// Lost reports whether f's connection is of no more use.
func (f *Fid) Lost() bool { return f.c.Err() != nil }

// Done is closed when the connection is of no more use.
func (c *Conn) Done() <-chan struct{} { return c.done }

// Err is why the connection is of no more use, nil while it is.
func (c *Conn) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

func (c *Conn) reader() {
	defer close(c.done)
	defer c.rw.Close() // the owner may not look again for long
	for {
		r, err := proto.ReadMsg(c.rw, c.msize)
		c.mu.Lock()
		if err != nil {
			c.err = err
			for t, ch := range c.tags {
				close(ch)
				delete(c.tags, t)
			}
			c.mu.Unlock()
			return
		}
		ch := c.tags[r.Tag]
		delete(c.tags, r.Tag)
		if ch != nil {
			ch <- r // has room; before the unlock, for Flush
		}
		c.mu.Unlock()
	}
}

func (c *Conn) send(f *proto.Fcall) (chan *proto.Fcall, error) {
	ch := make(chan *proto.Fcall, 1)
	c.mu.Lock()
	if err := c.err; err != nil {
		c.mu.Unlock()
		return nil, err
	}
	if len(c.tags)+len(c.busy) >= int(proto.NoTag) { // none is free to be found
		c.mu.Unlock()
		return nil, errors.New("too many requests at once")
	}
	for {
		c.next++
		if c.next == proto.NoTag {
			c.next = 0
		}
		if _, used := c.tags[c.next]; !used && !c.busy[c.next] {
			break
		}
	}
	f.Tag = c.next
	c.tags[f.Tag] = ch
	c.mu.Unlock()
	b, err := proto.Marshal(f)
	if err != nil {
		c.mu.Lock()
		delete(c.tags, f.Tag)
		c.mu.Unlock()
		return nil, err
	}
	c.wmu.Lock()
	_, err = c.rw.Write(b)
	c.wmu.Unlock()
	if err != nil { // half a message may be out: it can't go on
		c.mu.Lock()
		if c.err == nil {
			c.err = err
		}
		delete(c.tags, f.Tag)
		c.mu.Unlock()
		c.rw.Close()
	}
	return ch, err
}

// rpc sends f and waits for its reply; if ctx ends first it flushes f.
func (c *Conn) rpc(ctx context.Context, f *proto.Fcall) (*proto.Fcall, error) {
	ch, err := c.send(f)
	if err != nil {
		return nil, err
	}
	select {
	case r, ok := <-ch:
		if !ok {
			return nil, c.Err()
		}
		if r.Type == proto.Rerror {
			return nil, Error(r.Ename)
		}
		if r.Type != f.Type+1 {
			return nil, fmt.Errorf("got %v for %v", r, f)
		}
		return r, nil
	case <-ctx.Done():
		c.mu.Lock()
		c.busy[f.Tag] = true
		c.mu.Unlock()
		fch, err := c.send(&proto.Fcall{Type: proto.Tflush, Oldtag: f.Tag})
		if err == nil {
			<-fch
		}
		c.mu.Lock()
		delete(c.tags, f.Tag)
		delete(c.busy, f.Tag)
		c.mu.Unlock()
		return nil, ctx.Err()
	}
}

type Fid struct {
	c      *Conn
	num    uint32
	Qid    proto.Qid
	Iounit uint32

	Ordered bool // once open: see proto.VersionS
}

// Conn is f's connection.
func (f *Fid) Conn() *Conn { return f.c }

// MaxIO is the most that one read or write moves.
func (f *Fid) MaxIO() int { return int(f.c.msize - proto.IOHdrSz) }

// Call is a request that is on its way, for having many of them.
type Call struct {
	c  *Conn
	f  *proto.Fcall
	ch chan *proto.Fcall
	N  int // bytes asked for, or written
}

// StartRead sends a read of n bytes.
func (f *Fid) StartRead(n int, off int64) (*Call, error) {
	n = min(n, f.MaxIO())
	t := &proto.Fcall{Type: proto.Tread, Fid: f.num, Offset: uint64(off), Count: uint32(n)}
	ch, err := f.c.send(t)
	return &Call{f.c, t, ch, n}, err
}

// StartWrite sends the first Call.N bytes of p.
func (f *Fid) StartWrite(p []byte, off uint64) (*Call, error) {
	p = p[:min(len(p), f.MaxIO())]
	t := &proto.Fcall{Type: proto.Twrite, Fid: f.num, Offset: off, Data: p}
	ch, err := f.c.send(t)
	t.Data = nil // it is the caller's again
	return &Call{f.c, t, ch, len(p)}, err
}

func (k *Call) result(r *proto.Fcall, ok bool) (*proto.Fcall, error) {
	switch {
	case !ok:
		return nil, k.c.Err()
	case r.Type == proto.Rerror:
		return nil, Error(r.Ename)
	case r.Type != k.f.Type+1:
		return nil, fmt.Errorf("got %v for %v", r, k.f)
	}
	return r, nil
}

// Wait waits for the answer, once. If ctx ends first, the request goes on: Wait again, or Flush.
func (k *Call) Wait(ctx context.Context) (*proto.Fcall, error) {
	select {
	case r, ok := <-k.ch:
		return k.result(r, ok)
	default:
	}
	select {
	case r, ok := <-k.ch:
		return k.result(r, ok)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Flush takes the request back; the answer, if it came before that, else nil.
func (k *Call) Flush() *proto.Fcall {
	k.c.mu.Lock()
	out := k.c.tags[k.f.Tag] == k.ch // else it is answered, and the tag may be another's
	if out {
		k.c.busy[k.f.Tag] = true // not to be used again before the Rflush
	}
	k.c.mu.Unlock()
	if out {
		fch, err := k.c.send(&proto.Fcall{Type: proto.Tflush, Oldtag: k.f.Tag})
		if err == nil {
			<-fch
		}
		k.c.mu.Lock()
		delete(k.c.tags, k.f.Tag)
		delete(k.c.busy, k.f.Tag)
		k.c.mu.Unlock()
	}
	select {
	case r, ok := <-k.ch:
		if r, err := k.result(r, ok); err == nil {
			return r
		}
	default:
	}
	return nil
}

func (c *Conn) newFid() uint32 {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.fids++
	return c.fids
}

func (c *Conn) Attach(uname, aname string) (*Fid, error) {
	f := &Fid{c: c, num: c.newFid()}
	r, err := c.rpc(context.Background(), &proto.Fcall{Type: proto.Tattach, Fid: f.num, Afid: proto.NoFid, Uname: uname, Aname: aname})
	if err != nil {
		return nil, err
	}
	f.Qid = r.Qid
	return f, nil
}

// Walk walks to a slash-separated path relative to f, returning a new fid.
func (f *Fid) Walk(path string) (*Fid, error) {
	var names []string
	for _, n := range strings.Split(path, "/") {
		if n != "" && n != "." {
			names = append(names, n)
		}
	}
	if len(names) > proto.MaxWElem {
		return nil, errors.New("path too long")
	}
	nf := &Fid{c: f.c, num: f.c.newFid(), Qid: f.Qid}
	r, err := f.c.rpc(context.Background(), &proto.Fcall{Type: proto.Twalk, Fid: f.num, Newfid: nf.num, Wname: names})
	if err != nil {
		return nil, err
	}
	if len(r.Wqid) != len(names) {
		return nil, Error("file does not exist")
	}
	if len(r.Wqid) > 0 {
		nf.Qid = r.Wqid[len(r.Wqid)-1]
	}
	return nf, nil
}

func (f *Fid) Open(ctx context.Context, mode uint8) error {
	r, err := f.c.rpc(ctx, &proto.Fcall{Type: proto.Topen, Fid: f.num, Mode: mode})
	if err != nil {
		return err
	}
	f.Qid, f.Iounit = r.Qid, r.Iounit
	if f.c.verS {
		f.Ordered = r.Iounit&proto.OrderedBit != 0
		f.Iounit &^= proto.OrderedBit
	}
	return nil
}

func (f *Fid) Create(name string, perm uint32, mode uint8) error {
	r, err := f.c.rpc(context.Background(), &proto.Fcall{Type: proto.Tcreate, Fid: f.num, Name: name, Perm: perm, Mode: mode})
	if err != nil {
		return err
	}
	f.Qid, f.Iounit = r.Qid, r.Iounit
	return nil
}

func (f *Fid) ReadAt(ctx context.Context, p []byte, off int64) (int, error) {
	n := min(uint32(len(p)), f.c.msize-proto.IOHdrSz)
	r, err := f.c.rpc(ctx, &proto.Fcall{Type: proto.Tread, Fid: f.num, Offset: uint64(off), Count: n})
	if err != nil {
		return 0, err
	}
	return copy(p, r.Data), nil
}

// WriteAt sends one Twrite: at most a message's worth of p (see the count).
func (f *Fid) WriteAt(ctx context.Context, p []byte, off int64) (int, error) {
	p = p[:min(uint32(len(p)), f.c.msize-proto.IOHdrSz)]
	r, err := f.c.rpc(ctx, &proto.Fcall{Type: proto.Twrite, Fid: f.num, Offset: uint64(off), Data: p})
	if err != nil {
		return 0, err
	}
	return int(r.Count), nil
}

// ReadAll reads from offset 0 until a zero-length read.
func (f *Fid) ReadAll(ctx context.Context) ([]byte, error) {
	var out []byte
	buf := make([]byte, 8192)
	for {
		n, err := f.ReadAt(ctx, buf, int64(len(out)))
		if err != nil {
			return out, err
		}
		if n == 0 {
			return out, nil
		}
		out = append(out, buf[:n]...)
	}
}

func (f *Fid) Stat() (proto.Dir, error) {
	r, err := f.c.rpc(context.Background(), &proto.Fcall{Type: proto.Tstat, Fid: f.num})
	if err != nil {
		return proto.Dir{}, err
	}
	return proto.UnmarshalDir(r.Stat)
}

func (f *Fid) Wstat(d proto.Dir) error {
	_, err := f.c.rpc(context.Background(), &proto.Fcall{Type: proto.Twstat, Fid: f.num, Stat: proto.MarshalDir(d)})
	return err
}

// Remove removes the file and clunks the fid, even on failure.
func (f *Fid) Remove() error {
	_, err := f.c.rpc(context.Background(), &proto.Fcall{Type: proto.Tremove, Fid: f.num})
	return err
}

func (f *Fid) Clunk() error {
	_, err := f.c.rpc(context.Background(), &proto.Fcall{Type: proto.Tclunk, Fid: f.num})
	return err
}

// Forget is a Clunk that doesn't wait for the answer: for a fid with nothing
// open that matters. Fid numbers aren't used again, so nothing can mix them up.
func (f *Fid) Forget() { f.c.send(&proto.Fcall{Type: proto.Tclunk, Fid: f.num}) }

// OpenPath walks from f to path and opens it.
func (f *Fid) OpenPath(ctx context.Context, path string, mode uint8) (*Fid, error) {
	nf, err := f.Walk(path)
	if err != nil {
		return nil, err
	}
	if err := nf.Open(ctx, mode); err != nil {
		nf.Clunk()
		return nil, err
	}
	return nf, nil
}
