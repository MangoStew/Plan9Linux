// Package srv9p is a small 9P2000 file server framework.
//
// A file tree is made of Nodes. Directories implement Dir; files implement
// Opener and return a Handle. Optional interfaces (Creator, Remover,
// WStater) add the corresponding operations. Every request runs in its own
// goroutine with a context that is cancelled by Tflush, so a Handle may
// block (e.g. a /net listen file) as long as it honours ctx.
package srv9p

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"math"
	"net"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"plan9linux/9p/proto"
)

type Node interface {
	Stat() (proto.Dir, error)
}

// Qider is a Node that may know its qid from having just been walked to or
// created, where a Stat would ask another machine. It tells it once: a qid
// gets old.
type Qider interface {
	FreshQid() (q proto.Qid, ok bool)
}

// QidOpener is an Opener that may know it isn't a directory, and whose handles
// say which qid they opened: that spares the Stat before, on another machine.
type QidOpener interface {
	Opener
	KnownFile() bool
}

// QidHandle is a QidOpener's.
type QidHandle interface{ OpenQid() proto.Qid }

type Dir interface {
	Node
	Walk(name string) (Node, error)
	List() ([]Node, error)
}

// Detacher is an attach root that wants to know when its attach is over: when
// the last fid from it is clunked (Plan 9 has many mounts on one connection:
// that is an unmount), or the connection ends. Its open files are closed by
// then. Each attach must have its own.
type Detacher interface{ Detach() }

type Opener interface {
	// Open may block (e.g. a listen file); ctx is cancelled by Tflush.
	Open(ctx context.Context, mode uint8) (Handle, error)
}

type Handle interface {
	Read(ctx context.Context, p []byte, off int64) (int, error)
	Write(ctx context.Context, p []byte, off int64) (int, error)
	Close() error
}

// Stream marks a Handle whose reads return whatever is available (sockets,
// query files) instead of filling the buffer.
//
// Linux v9fs turns one read() into repeated Treads until the buffer is full
// or a read returns 0 (net/9p p9_client_read), so a short read on a stream
// would block until more data arrives. For fids attached with aname
// KernelAname, the server answers that continuation Tread (offset = previous
// offset + n, count = previous count - n) with 0 bytes, which ends the
// kernel's loop and gives the program its short read, as on Plan 9 (an
// Endless file takes two of them: v9fs.go). Other
// clients (Plan 9, plan9port) never see this: for them a 0 would be EOF.
type Stream interface{ IsStream() }

// Ordered is a Stream that says whether its bytes come once and in order: then
// reads and writes run in the order they were asked for (see proto.VersionS).
// Unread puts back bytes that nobody got; they are read next.
type Ordered interface {
	Stream
	Ordered() bool
	Unread(p []byte)
}

// KernelAname is the attach name p9mountd uses for Linux kernel mounts.
const KernelAname = "v9fs"

type Creator interface {
	Create(name string, perm uint32, mode uint8) (Node, Handle, error)
}

type Remover interface{ Remove() error }

type WStater interface{ WStat(d proto.Dir) error }

// Error strings as used by Plan 9; Linux v9fs maps these to errnos.
var (
	ErrNotFound = errors.New("file does not exist")
	ErrPerm     = errors.New("permission denied")
	ErrExist    = errors.New("file already exists")
	ErrNotDir   = errors.New("not a directory")
	ErrIsDir    = errors.New("is a directory")
	ErrNotEmpty = errors.New("directory is not empty")
	ErrBadFid   = errors.New("unknown fid")
	ErrFidInUse = errors.New("fid already in use")
	ErrOpen     = errors.New("fid already open")
	ErrNotOpen  = errors.New("fid not open for I/O")
	ErrBadUse   = errors.New("bad use of fid")
	ErrNoAuth   = errors.New("authentication not required")
	ErrBadOff   = errors.New("bad offset in directory read")
	ErrOffset   = &Error{Plan9: "negative i/o offset", Errno: syscall.EINVAL}
	ErrNotImpl  = errors.New("operation not supported")
)

// Error is an error with a Plan 9 text and the errno Linux should see.
type Error struct {
	Plan9 string
	Errno syscall.Errno
}

func (e *Error) Error() string { return e.Plan9 }

// 9front spellings for socket errnos (devip's Econrefused etc.).
var plan9Errno = map[syscall.Errno]string{
	syscall.ECONNREFUSED: "connection refused",
	syscall.ETIMEDOUT:    "connection timed out",
	syscall.ENETUNREACH:  "network unreachable",
	syscall.EHOSTUNREACH: "no route to host",
	syscall.EADDRINUSE:   "address in use",
	syscall.ECONNRESET:   "i/o on hungup channel",
	syscall.EPIPE:        "i/o on hungup channel",
	syscall.EINTR:        "interrupted",
}

// errString renders err for the client. Linux v9fs maps error strings to
// errnos by table: it knows Plan 9's file errors and the capitalised
// strerror texts, but not 9front's network errors (they become errno 526,
// ESERVERFAULT; see doc/RESULTS.org). So kernel connections get the
// strerror text and everyone else the Plan 9 text.
func errString(err error, kernel bool) string {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		err = syscall.EINTR // a flushed request: the client was interrupted
	}
	var e *Error
	var en syscall.Errno
	switch {
	case errors.As(err, &e):
		if kernel && e.Errno != 0 {
			return strerror(e.Errno)
		}
		return e.Plan9
	case errors.Is(err, fs.ErrNotExist):
		return ErrNotFound.Error()
	case errors.Is(err, fs.ErrPermission):
		return ErrPerm.Error()
	case errors.Is(err, fs.ErrExist):
		return ErrExist.Error()
	case errors.Is(err, syscall.ENOTDIR):
		return ErrNotDir.Error()
	case errors.Is(err, syscall.EISDIR):
		return ErrIsDir.Error()
	case errors.Is(err, syscall.ENOTEMPTY):
		return ErrNotEmpty.Error()
	case errors.As(err, &en):
		if kernel {
			return strerror(en)
		}
		if s, ok := plan9Errno[en]; ok {
			return s
		}
		return en.Error()
	}
	var pe *fs.PathError
	if errors.As(err, &pe) { // don't leak host paths
		return pe.Err.Error()
	}
	return err.Error()
}

// strerror gives the glibc text ("Connection refused"); Go's is lowercase.
func strerror(en syscall.Errno) string {
	s := en.Error()
	if s != "" && s[0] >= 'a' && s[0] <= 'z' {
		s = string(s[0]-'a'+'A') + s[1:]
	}
	return s
}

type Server struct {
	// Attach returns the root of the tree for a Tattach.
	Attach func(uname, aname string) (Node, error)
	Msize  uint32      // maximum message size; default 128 KiB + header
	Log    *log.Logger // if non-nil, every message is logged
}

// AcceptAgain says whether to go on accepting after err: always, unless the
// listener is closed. Running out of fds passes; it waits a second for that.
func AcceptAgain(err error) bool {
	if errors.Is(err, net.ErrClosed) {
		return false
	}
	log.Printf("accept: %v", err)
	time.Sleep(time.Second)
	return true
}

func (s *Server) Serve(l net.Listener) error {
	for {
		c, err := l.Accept()
		if err != nil {
			if !AcceptAgain(err) {
				return err
			}
			continue
		}
		go s.ServeConn(c)
	}
}

func (s *Server) ServeConn(rw io.ReadWriteCloser) {
	msize := s.Msize
	if msize == 0 {
		msize = 128*1024 + proto.IOHdrSz
	}
	c := &conn{srv: s, rw: rw, msize: msize, fids: map[uint32]*fid{}, reqs: map[uint16]*req{}}
	c.loop()
}

type conn struct {
	srv    *Server
	rw     io.ReadWriteCloser
	msize  uint32
	wmu    sync.Mutex // serialises writes; held across flush checks
	out    []byte     // the message being written; under wmu
	mu     sync.Mutex // guards fids, reqs
	fids   map[uint32]*fid
	reqs   map[uint16]*req
	roots  []Detacher
	dead   bool
	sawV   bool
	verS   bool            // the client speaks proto.VersionS
	kernel atomic.Bool     // a Linux kernel mount attached (aname KernelAname)
	told   map[uint64]told // by qid path (v9fs.go)
}

type fid struct {
	root   Detacher // of its attach, or nil; immutable
	mu     sync.Mutex
	path   []Node // path[0] is the attach root; the fid names path[len-1]
	open   bool
	gone   bool // clunked: an open that was on its way is refused
	omode  uint8
	h      Handle
	dirOff uint64   // next expected offset in a directory read
	dirEnt [][]byte // pending encoded entries

	kernel bool   // attached by a Linux kernel mount (see Stream); immutable
	ord    *order // set by open, before its answer; nil: not an Ordered

	// last read on a Stream handle, to recognise v9fs continuation reads
	lastOff          uint64
	lastCount, lastN uint32
	again            bool   // the same Tread comes once more (v9fs.go)
	qpath            uint64 // set by open, for a kernel mount
}

// order is the queues of an Ordered: each request waits for the one before.
// Only conn.loop uses the channels here.
type order struct {
	h           Ordered
	read, write chan struct{} // closed when the last one so far is answered
}

// queue gives a request on an Ordered its place: it is to wait for before (or
// nil), and to close done.
func (c *conn) queue(f *proto.Fcall) (o *order, before, done chan struct{}) {
	if f.Type != proto.Tread && f.Type != proto.Twrite {
		return
	}
	c.mu.Lock()
	if fd := c.fids[f.Fid]; fd != nil {
		o = fd.ord
	}
	c.mu.Unlock()
	if o == nil {
		return
	}
	last := &o.write
	if f.Type == proto.Tread || c.unread(f) {
		last = &o.read
	}
	before, done = *last, make(chan struct{})
	*last = done
	return
}

func (c *conn) unread(f *proto.Fcall) bool {
	return c.verS && f.Type == proto.Twrite && f.Offset == proto.UnreadOff
}

func (f *fid) node() Node { return f.path[len(f.path)-1] }

type req struct {
	mu      sync.Mutex
	flushed bool
	cancel  context.CancelFunc
}

func (c *conn) logf(format string, a ...any) {
	if c.srv.Log != nil {
		c.srv.Log.Printf(format, a...)
	}
}

func (c *conn) loop() {
	defer c.shutdown()
	for {
		f, err := proto.ReadMsg(c.rw, c.msize)
		if err != nil {
			if err != io.EOF {
				c.logf("read: %v", err)
			}
			return
		}
		c.logf("<- %v", f)
		switch f.Type {
		case proto.Tversion:
			c.version(f)
			continue
		case proto.Tflush:
			c.flush(f)
			continue
		}
		if !c.sawV {
			c.send(&proto.Fcall{Type: proto.Rerror, Tag: f.Tag, Ename: "Tversion not seen"})
			continue
		}
		ctx, cancel := context.WithCancel(context.Background())
		r := &req{cancel: cancel}
		c.mu.Lock()
		if _, dup := c.reqs[f.Tag]; dup {
			c.mu.Unlock()
			cancel()
			c.send(&proto.Fcall{Type: proto.Rerror, Tag: f.Tag, Ename: "duplicate tag"})
			continue
		}
		c.reqs[f.Tag] = r
		c.mu.Unlock()
		o, before, done := c.queue(f)
		go func() {
			if before != nil {
				<-before
			}
			var rf *proto.Fcall
			if o != nil && c.unread(f) {
				o.h.Unread(f.Data)
				rf = &proto.Fcall{Type: proto.Rwrite, Count: uint32(len(f.Data))}
			} else {
				rf = c.handle(ctx, f)
			}
			rf.Tag = f.Tag
			if !c.respond(f.Tag, r, rf) && o != nil && rf.Type == proto.Rread && len(rf.Data) > 0 {
				o.h.Unread(rf.Data)
			}
			if done != nil {
				close(done)
			}
			cancel()
		}()
	}
}

func (c *conn) send(f *proto.Fcall) {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	c.write(f)
}

func (c *conn) write(f *proto.Fcall) {
	b, err := proto.MarshalTo(c.out, f)
	if err != nil {
		c.logf("marshal: %v", err)
		return
	}
	c.out = b
	c.logf("-> %v", f)
	if _, err := c.rw.Write(b); err != nil {
		c.logf("write: %v", err)
		c.rw.Close()
	}
}

// respond sends the reply unless the request was flushed. Holding wmu while
// checking guarantees an Rflush can never overtake the reply it flushes.
func (c *conn) respond(tag uint16, r *req, f *proto.Fcall) (sent bool) {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	r.mu.Lock()
	flushed := r.flushed
	r.mu.Unlock()
	c.mu.Lock()
	if c.reqs[tag] == r {
		delete(c.reqs, tag)
	}
	c.mu.Unlock()
	if !flushed {
		c.write(f)
		if f.Type == proto.Rread {
			putBuf(f.Data)
		}
	}
	return !flushed
}

func (c *conn) flush(f *proto.Fcall) {
	c.mu.Lock()
	r := c.reqs[f.Oldtag]
	if r != nil {
		delete(c.reqs, f.Oldtag)
	}
	c.mu.Unlock()
	if r != nil {
		r.mu.Lock()
		r.flushed = true
		r.mu.Unlock()
		r.cancel()
	}
	c.send(&proto.Fcall{Type: proto.Rflush, Tag: f.Tag})
}

func (c *conn) version(f *proto.Fcall) {
	c.abortAll()
	if f.Msize < proto.MinMsize { // iounit would wrap around
		c.sawV = false
		c.send(&proto.Fcall{Type: proto.Rerror, Tag: f.Tag, Ename: "msize too small"})
		return
	}
	msize := min(f.Msize, c.msize)
	v := "unknown"
	if len(f.Version) >= 6 && f.Version[:6] == "9P2000" {
		v = proto.Version // downgrade .u/.L to plain 9P2000
		c.sawV = true
	}
	if c.verS = f.Version == proto.VersionS; c.verS {
		v = proto.VersionS
	}
	c.msize = msize
	c.send(&proto.Fcall{Type: proto.Rversion, Tag: f.Tag, Msize: msize, Version: v})
}

func (c *conn) abortAll() {
	c.mu.Lock()
	reqs, fids := c.reqs, c.fids
	c.reqs, c.fids = map[uint16]*req{}, map[uint32]*fid{}
	c.mu.Unlock()
	for _, r := range reqs {
		r.mu.Lock()
		r.flushed = true
		r.mu.Unlock()
		r.cancel()
	}
	for _, f := range fids {
		f.mu.Lock()
		if f.h != nil {
			f.h.Close()
			f.h = nil
		}
		f.gone = true
		f.mu.Unlock()
	}
}

func (c *conn) shutdown() {
	c.abortAll()
	c.rw.Close()
	c.mu.Lock()
	roots := c.roots
	c.roots, c.dead = nil, true
	c.mu.Unlock()
	for _, r := range roots {
		r.Detach()
	}
}

func (c *conn) getFid(n uint32) (*fid, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if f, ok := c.fids[n]; ok {
		return f, nil
	}
	return nil, ErrBadFid
}

func (c *conn) handle(ctx context.Context, f *proto.Fcall) *proto.Fcall {
	var r *proto.Fcall
	var err error
	switch f.Type {
	case proto.Tauth:
		err = ErrNoAuth
	case proto.Tattach:
		r, err = c.attach(f)
	case proto.Twalk:
		r, err = c.walk(f)
	case proto.Topen:
		r, err = c.open(ctx, f)
	case proto.Tcreate:
		r, err = c.create(f)
	case proto.Tread:
		r, err = c.read(ctx, f)
	case proto.Twrite:
		r, err = c.writeReq(ctx, f)
	case proto.Tclunk:
		r, err = c.clunk(f, false)
	case proto.Tremove:
		r, err = c.clunk(f, true)
	case proto.Tstat:
		r, err = c.stat(f)
	case proto.Twstat:
		r, err = c.wstat(f)
	default:
		err = fmt.Errorf("bad message type %d", f.Type)
	}
	if err != nil {
		return &proto.Fcall{Type: proto.Rerror, Ename: errString(err, c.kernel.Load())}
	}
	return r
}

func qidOf(n Node) (proto.Qid, error) {
	if k, ok := n.(Qider); ok {
		if q, ok := k.FreshQid(); ok {
			return q, nil
		}
	}
	d, err := n.Stat()
	return d.Qid, err
}

func (c *conn) attach(f *proto.Fcall) (*proto.Fcall, error) {
	if f.Afid != proto.NoFid {
		return nil, ErrNoAuth
	}
	// "v9fs" or "v9fs!spec" marks a Linux kernel mount; Attach gets the spec.
	spec, kernel := f.Aname, false
	if spec == KernelAname {
		spec, kernel = "", true
	} else if s, ok := strings.CutPrefix(spec, KernelAname+"!"); ok {
		spec, kernel = s, true
	}
	root, err := c.srv.Attach(f.Uname, spec)
	if err != nil {
		return nil, err
	}
	det, _ := root.(Detacher)
	q, err := qidOf(root)
	c.mu.Lock()
	if err == nil && c.dead {
		err = ErrBadFid
	}
	if _, ok := c.fids[f.Fid]; ok && err == nil {
		err = ErrFidInUse
	}
	if err != nil {
		c.mu.Unlock()
		if det != nil {
			det.Detach()
		}
		return nil, err
	}
	defer c.mu.Unlock()
	if det != nil {
		c.roots = append(c.roots, det)
	}
	if kernel {
		c.kernel.Store(true)
	}
	fd := &fid{path: []Node{root}, kernel: kernel}
	if !kernel { // Linux has a connection for each mount
		fd.root = det
	}
	c.fids[f.Fid] = fd
	return &proto.Fcall{Type: proto.Rattach, Qid: q}, nil
}

func (c *conn) walk(f *proto.Fcall) (*proto.Fcall, error) {
	fd, err := c.getFid(f.Fid)
	if err != nil {
		return nil, err
	}
	fd.mu.Lock()
	if fd.open {
		fd.mu.Unlock()
		return nil, ErrOpen
	}
	path := append([]Node(nil), fd.path...)
	fd.mu.Unlock()

	var qids []proto.Qid
	for i, name := range f.Wname {
		var next Node
		if name == ".." {
			if len(path) > 1 {
				path = path[:len(path)-1]
			}
			next = path[len(path)-1]
		} else {
			d, ok := path[len(path)-1].(Dir)
			if !ok {
				err = ErrNotDir
			} else {
				next, err = d.Walk(name)
			}
			if err == nil {
				path = append(path, next)
			}
		}
		var q proto.Qid
		if err == nil {
			q, err = qidOf(next)
		}
		if err != nil {
			if i == 0 {
				return nil, err
			}
			return &proto.Fcall{Type: proto.Rwalk, Wqid: qids}, nil // partial walk
		}
		qids = append(qids, q)
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if f.Newfid == f.Fid {
		fd.mu.Lock()
		fd.path = path
		fd.mu.Unlock()
	} else {
		if _, ok := c.fids[f.Newfid]; ok {
			return nil, ErrFidInUse
		}
		c.fids[f.Newfid] = &fid{path: path, kernel: fd.kernel, root: fd.root}
	}
	return &proto.Fcall{Type: proto.Rwalk, Wqid: qids}, nil
}

func (c *conn) iounit() uint32 { return c.msize - proto.IOHdrSz }

func (c *conn) open(ctx context.Context, f *proto.Fcall) (*proto.Fcall, error) {
	fd, err := c.getFid(f.Fid)
	if err != nil {
		return nil, err
	}
	fd.mu.Lock()
	defer fd.mu.Unlock()
	if fd.gone {
		return nil, ErrBadFid
	}
	if fd.open {
		return nil, ErrOpen
	}
	n := fd.node()
	var q proto.Qid
	k, known := n.(QidOpener)
	if known = known && k.KnownFile(); !known {
		if q, err = qidOf(n); err != nil {
			return nil, err
		}
	}
	if q.Type&proto.QTDIR != 0 {
		if f.Mode&3 != proto.OREAD && f.Mode&3 != proto.OEXEC || f.Mode&proto.OTRUNC != 0 {
			return nil, ErrIsDir
		}
	} else {
		o, ok := n.(Opener)
		if !ok {
			return nil, ErrPerm
		}
		if fd.h, err = o.Open(ctx, f.Mode); err != nil {
			return nil, err
		}
		if known {
			q = fd.h.(QidHandle).OpenQid()
		}
	}
	fd.open, fd.omode = true, f.Mode
	if fd.kernel {
		fd.qpath = q.Path
		c.opened(q.Path)
	}
	unit := c.iounit()
	if h, ok := fd.h.(Ordered); ok && h.Ordered() {
		c.mu.Lock()
		fd.ord = &order{h: h}
		c.mu.Unlock()
		if c.verS {
			unit |= proto.OrderedBit
		}
	}
	return &proto.Fcall{Type: proto.Ropen, Qid: q, Iounit: unit}, nil
}

func (c *conn) create(f *proto.Fcall) (*proto.Fcall, error) {
	fd, err := c.getFid(f.Fid)
	if err != nil {
		return nil, err
	}
	fd.mu.Lock()
	defer fd.mu.Unlock()
	if fd.gone {
		return nil, ErrBadFid
	}
	if fd.open {
		return nil, ErrOpen
	}
	if f.Name == "." || f.Name == ".." || f.Name == "" {
		return nil, ErrExist
	}
	cr, ok := fd.node().(Creator)
	if !ok {
		return nil, ErrPerm
	}
	n, h, err := cr.Create(f.Name, f.Perm, f.Mode)
	if err != nil {
		return nil, err
	}
	q, err := qidOf(n)
	if err != nil {
		if h != nil {
			h.Close()
		}
		return nil, err
	}
	fd.path = append(fd.path, n)
	fd.open, fd.omode, fd.h = true, f.Mode, h
	return &proto.Fcall{Type: proto.Rcreate, Qid: q, Iounit: c.iounit()}, nil
}

func (c *conn) read(ctx context.Context, f *proto.Fcall) (*proto.Fcall, error) {
	fd, err := c.getFid(f.Fid)
	if err != nil {
		return nil, err
	}
	count := min(f.Count, c.iounit())
	fd.mu.Lock()
	if !fd.open || fd.omode&3 == proto.OWRITE {
		fd.mu.Unlock()
		return nil, ErrNotOpen
	}
	if fd.h == nil { // directory
		defer fd.mu.Unlock()
		return c.readDir(fd, f.Offset, count)
	}
	h := fd.h
	if f.Offset > math.MaxInt64 {
		fd.mu.Unlock()
		return nil, ErrOffset
	}
	_, stream := h.(Stream)
	stream = stream && fd.kernel
	if stream {
		first, second := fd.topUp(f, c.iounit())
		fd.lastOff, fd.lastCount, fd.lastN = f.Offset, f.Count, 0
		again := c.asksAgain(fd.qpath, f.Offset)
		fd.again = first && again
		if first || second && again { // v9fs topping up a short read: end it here
			fd.mu.Unlock()
			return &proto.Fcall{Type: proto.Rread}, nil
		}
	}
	fd.mu.Unlock() // don't hold the fid across a possibly blocking read

	buf := getBuf(int(count))
	n, err := h.Read(ctx, buf, int64(f.Offset))
	if err != nil && err != io.EOF && n == 0 {
		return nil, err
	}
	if stream {
		fd.mu.Lock()
		if fd.lastOff == f.Offset && fd.lastCount == f.Count {
			fd.lastN = uint32(n)
		}
		fd.mu.Unlock()
	}
	return &proto.Fcall{Type: proto.Rread, Data: buf[:n]}, nil
}

// Programs ask for as much as a message holds and mostly get a line, so the
// memory for large reads is used again once the answer is out. Not that of a
// flushed read: an Ordered may have its bytes back.
const bufSize = 128 * 1024

var bufs = sync.Pool{New: func() any { return new([bufSize]byte) }}

func getBuf(n int) []byte {
	if n < 4096 || n > bufSize {
		return make([]byte, n)
	}
	return bufs.Get().(*[bufSize]byte)[:n]
}

func putBuf(b []byte) {
	if cap(b) == bufSize {
		bufs.Put((*[bufSize]byte)(b[:bufSize]))
	}
}

func (c *conn) readDir(fd *fid, off uint64, count uint32) (*proto.Fcall, error) {
	if off == 0 {
		d, ok := fd.node().(Dir)
		if !ok {
			return nil, ErrNotDir
		}
		kids, err := d.List()
		if err != nil {
			return nil, err
		}
		fd.dirEnt = fd.dirEnt[:0]
		for _, k := range kids {
			st, err := k.Stat()
			if err != nil {
				continue // vanished between List and Stat
			}
			fd.dirEnt = append(fd.dirEnt, proto.MarshalDir(st))
		}
		fd.dirOff = 0
	} else if off != fd.dirOff {
		return nil, ErrBadOff
	}
	var data []byte
	for len(fd.dirEnt) > 0 && len(data)+len(fd.dirEnt[0]) <= int(count) {
		data = append(data, fd.dirEnt[0]...)
		fd.dirEnt = fd.dirEnt[1:]
	}
	if len(data) == 0 && len(fd.dirEnt) > 0 {
		return nil, errors.New("read count too small for directory entry")
	}
	fd.dirOff += uint64(len(data))
	return &proto.Fcall{Type: proto.Rread, Data: data}, nil
}

func (c *conn) writeReq(ctx context.Context, f *proto.Fcall) (*proto.Fcall, error) {
	fd, err := c.getFid(f.Fid)
	if err != nil {
		return nil, err
	}
	fd.mu.Lock()
	h, open, mode := fd.h, fd.open, fd.omode&3
	fd.mu.Unlock()
	if !open || h == nil || (mode != proto.OWRITE && mode != proto.ORDWR) {
		return nil, ErrNotOpen
	}
	if f.Offset > math.MaxInt64 {
		return nil, ErrOffset
	}
	n, err := h.Write(ctx, f.Data, int64(f.Offset))
	if err != nil && n == 0 {
		return nil, err
	}
	return &proto.Fcall{Type: proto.Rwrite, Count: uint32(n)}, nil
}

// clunk implements Tclunk and Tremove (which always clunks, even on failure).
func (c *conn) clunk(f *proto.Fcall, remove bool) (*proto.Fcall, error) {
	c.mu.Lock()
	fd, ok := c.fids[f.Fid]
	delete(c.fids, f.Fid)
	c.mu.Unlock()
	if !ok {
		return nil, ErrBadFid
	}
	defer c.detach(fd.root) // after the unlock
	fd.mu.Lock()
	defer fd.mu.Unlock()
	fd.gone = true
	if fd.h != nil {
		fd.h.Close()
		fd.h = nil
	}
	if remove || (fd.open && fd.omode&proto.ORCLOSE != 0) {
		err := ErrPerm
		if rm, ok := fd.node().(Remover); ok {
			err = rm.Remove()
		}
		if remove && err != nil {
			return nil, err
		}
	}
	if remove {
		return &proto.Fcall{Type: proto.Rremove}, nil
	}
	return &proto.Fcall{Type: proto.Rclunk}, nil
}

// detach ends r's attach if none of its fids is left.
func (c *conn) detach(r Detacher) {
	if r == nil {
		return
	}
	c.mu.Lock()
	for _, f := range c.fids {
		if f.root == r {
			c.mu.Unlock()
			return
		}
	}
	i := slices.Index(c.roots, r)
	if i >= 0 {
		c.roots = slices.Delete(c.roots, i, i+1)
	}
	c.mu.Unlock()
	if i >= 0 {
		r.Detach()
	}
}

func (c *conn) stat(f *proto.Fcall) (*proto.Fcall, error) {
	fd, err := c.getFid(f.Fid)
	if err != nil {
		return nil, err
	}
	fd.mu.Lock()
	n := fd.node()
	fd.mu.Unlock()
	d, err := n.Stat()
	if err != nil {
		return nil, err
	}
	c.tell(fd, n, &d)
	return &proto.Fcall{Type: proto.Rstat, Stat: proto.MarshalDir(d)}, nil
}

func (c *conn) wstat(f *proto.Fcall) (*proto.Fcall, error) {
	fd, err := c.getFid(f.Fid)
	if err != nil {
		return nil, err
	}
	d, err := proto.UnmarshalDir(f.Stat)
	if err != nil {
		return nil, err
	}
	fd.mu.Lock()
	n := fd.node()
	fd.mu.Unlock()
	ws, ok := n.(WStater)
	if !ok {
		return nil, ErrPerm
	}
	if err := ws.WStat(d); err != nil {
		return nil, err
	}
	if fd.kernel && d.Length != ^uint64(0) {
		if q, err := qidOf(n); err == nil {
			c.cut(q.Path)
		}
	}
	return &proto.Fcall{Type: proto.Rwstat}, nil
}
