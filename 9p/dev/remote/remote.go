// Package remote is a file tree served by another 9P server, reached
// through client9p: p9d uses it to re-serve a service (p9wm's wsys) that the
// kernel must not talk to directly. Every message is decoded and encoded
// again, so a kernel mount only ever parses our own output.
//
// Nodes hold a path, not a fid: srv9p has no "node released" call, so each
// operation walks from the attach root and clunks what it walked. So they
// outlive the connection: a Link makes another when it is lost.
//
// The other server may be far away, so what counts is how often we wait for
// it: the fids of those walks are clunked without waiting, and a walk's qid
// is used instead of a stat.
package remote

import (
	"context"
	"encoding/binary"
	"errors"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"plan9linux/9p/client9p"
	"plan9linux/9p/proto"
	"plan9linux/9p/srv9p"
)

// Link is a connection that is made again when it is lost (Dial nil: it
// isn't).
type Link struct {
	Dial func() (*client9p.Conn, error)

	mu     sync.Mutex
	conn   *client9p.Conn
	closed bool
	tried  time.Time // the last Dial that failed
	err    error
}

const redialEvery = 2 * time.Second

func NewLink(c *client9p.Conn, dial func() (*client9p.Conn, error)) *Link {
	return &Link{conn: c, Dial: dial}
}

func (l *Link) get() (*client9p.Conn, error) {
	l.mu.Lock() // the others wait for the new connection, too
	defer l.mu.Unlock()
	lost := l.conn.Err()
	if lost == nil || l.Dial == nil || l.closed {
		return l.conn, nil
	}
	if time.Since(l.tried) < redialEvery {
		return nil, l.err
	}
	l.conn.Close()
	c, err := l.Dial()
	if err != nil {
		l.tried, l.err = time.Now(), &srv9p.Error{Plan9: "connection lost: " + err.Error(), Errno: syscall.EHOSTUNREACH}
		return nil, l.err
	}
	l.conn = c
	return c, nil
}

func (l *Link) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.closed = true
	return l.conn.Close()
}

// Attach attaches, and again on each new connection.
func (l *Link) Attach(uname, aname string) (*Node, error) {
	t := &tree{link: l, uname: uname, aname: aname}
	if _, err := t.fid(); err != nil {
		return nil, err
	}
	return &Node{tree: t}, nil
}

type tree struct {
	link         *Link // nil: root is all there is
	uname, aname string
	mu           sync.Mutex
	root         *client9p.Fid
	conn         *client9p.Conn // root's
	readers      map[streamKey]*reader
	writers      map[*writer]string // the directory of its file
	keeps        map[*Node]bool     // who may have a kept fid
}

func (t *tree) fid() (*client9p.Fid, error) {
	if t.link == nil {
		return t.root, nil
	}
	c, err := t.link.get()
	if err != nil {
		return nil, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.conn != c {
		root, err := c.Attach(t.uname, t.aname)
		if err != nil {
			return nil, err
		}
		t.root, t.conn = root, c
	}
	return t.root, nil
}

// Detach (srv9p.Detacher) gives up the attach, of which n was the root. The
// other server may do something then: p9wm deletes a window made by it.
func (n *Node) Detach() {
	n.tree.mu.Lock()
	root, keeps := n.tree.root, n.tree.keeps
	n.tree.keeps = nil
	n.tree.mu.Unlock()
	for k := range keeps { // it isn't over while there are fids
		if f := k.takeKept(); f != nil {
			f.Forget()
		}
	}
	if root != nil {
		root.Forget()
	}
}

// again: what was tried with f failed because its connection was lost, and
// there can be another (or is, by now).
func (t *tree) again(f *client9p.Fid) bool {
	if t.link == nil || t.link.Dial == nil || !f.Lost() {
		return false
	}
	t.link.mu.Lock()
	defer t.link.mu.Unlock()
	return !t.link.closed
}

type Node struct {
	tree *tree
	path string                    // "" for the root, else "/a/b"
	qid  atomic.Pointer[proto.Qid] // from the walk that found it, until asked for
	kept atomic.Pointer[kept]
	file atomic.Bool // it wasn't a directory when last seen
}

// KnownFile: see srv9p.QidOpener. If it is a directory by now, the open says so.
func (n *Node) KnownFile() bool { return n.file.Load() }

func (h *handle) OpenQid() proto.Qid { return h.fid().Qid }

// FreshQid: see srv9p.Qider.
func (n *Node) FreshQid() (proto.Qid, bool) {
	if q := n.qid.Swap(nil); q != nil {
		return *q, true
	}
	return proto.Qid{}, false
}

// New returns the tree under an attached fid, which is its own from then on.
func New(root *client9p.Fid) *Node { return &Node{tree: &tree{root: root}} }

func (n *Node) child(name string) *Node { return &Node{tree: n.tree, path: n.path + "/" + name} }

// walk is a new fid for n.
func (n *Node) walk() (*client9p.Fid, error) {
	if f := n.takeKept(); f != nil {
		return f, nil
	}
	for try := 0; ; try++ {
		root, err := n.tree.fid()
		if err != nil {
			return nil, err
		}
		f, err := root.Walk(n.path)
		if err == nil || try > 0 || !n.tree.again(root) {
			return f, err
		}
	}
}

// with walks to n, calls fn on the new fid and clunks it.
func (n *Node) with(fn func(*client9p.Fid) error) error {
	_, err := n.try(fn)
	return err
}

func (n *Node) try(fn func(*client9p.Fid) error) (*client9p.Fid, error) {
	f, err := n.walk()
	if err != nil {
		return nil, err
	}
	defer f.Forget()
	return f, fn(f)
}

// look is with for an fn that changes nothing: it may be called twice.
func (n *Node) look(fn func(*client9p.Fid) error) error {
	f, err := n.try(fn)
	if err != nil && f != nil && n.tree.again(f) {
		return n.with(fn)
	}
	return err
}

func (n *Node) Stat() (d proto.Dir, err error) {
	for try := 0; ; try++ {
		f, err := n.walk()
		if err != nil {
			return d, err
		}
		if d, err = f.Stat(); err == nil {
			n.file.Store(d.Qid.Type&proto.QTDIR == 0)
			n.keep(f)
			return d, nil
		}
		f.Forget()
		if try > 0 || !n.tree.again(f) {
			return d, err
		}
	}
}

func (n *Node) Walk(name string) (srv9p.Node, error) {
	c := n.child(name)
	f, err := c.walk()
	if err != nil {
		return nil, err
	}
	c.qid.Store(&f.Qid)
	c.file.Store(f.Qid.Type&proto.QTDIR == 0)
	c.keep(f)
	return c, nil
}

// entry is a listed file: its stat came with the directory read.
type entry struct {
	*Node
	d proto.Dir
}

func (e entry) Stat() (proto.Dir, error) { return e.d, nil }

func (n *Node) List() ([]srv9p.Node, error) {
	var out []srv9p.Node
	err := n.look(func(f *client9p.Fid) error {
		out = nil
		if err := f.Open(context.Background(), proto.OREAD); err != nil {
			return err
		}
		raw, err := f.ReadAll(context.Background())
		if err != nil {
			return err
		}
		for len(raw) > 0 {
			if len(raw) < 2 || int(binary.LittleEndian.Uint16(raw))+2 > len(raw) {
				return errors.New("bad directory entry")
			}
			sz := int(binary.LittleEndian.Uint16(raw)) + 2
			d, err := proto.UnmarshalDir(raw[:sz])
			if err != nil {
				return err
			}
			out = append(out, entry{n.child(d.Name), d})
			raw = raw[sz:]
		}
		return nil
	})
	return out, err
}

func (n *Node) Open(ctx context.Context, mode uint8) (srv9p.Handle, error) {
	f, err := n.walk()
	if err != nil {
		return nil, err
	}
	if err := f.Open(ctx, mode); err != nil {
		f.Clunk()
		return nil, err
	}
	h := &handle{n: n, f: f, mode: mode, ordered: f.Ordered}
	if f.Ordered {
		h.stream()
	}
	return h, nil
}

func (n *Node) Create(name string, perm uint32, mode uint8) (srv9p.Node, srv9p.Handle, error) {
	f, err := n.walk()
	if err != nil {
		return nil, nil, err
	}
	if err := f.Create(name, perm, mode); err != nil {
		f.Clunk()
		return nil, nil, err
	}
	c := n.child(name)
	q := f.Qid
	c.qid.Store(&q)
	return c, &handle{n: c, f: f, mode: mode}, nil
}

func (n *Node) Remove() error {
	f, err := n.walk()
	if err != nil {
		return err
	}
	return f.Remove() // clunks, even on failure
}

func (n *Node) WStat(d proto.Dir) error {
	return n.with(func(f *client9p.Fid) error { return f.Wstat(d) })
}

// handle is an open remote file. We can't know whether its reads are a
// stream's (short when no more is ready), so all are marked: for other files
// that only spares the kernel the last read, which would return 0 anyway.
type handle struct {
	n    *Node
	mode uint8
	mu   sync.Mutex
	f    *client9p.Fid

	ordered bool    // an ordered file (stream.go), and then:
	r       *reader // nil: not open for reading
	w       *writer // nil: nor for writing
	key     streamKey
}

func (h *handle) IsStream() {}

func (h *handle) fid() *client9p.Fid { h.mu.Lock(); defer h.mu.Unlock(); return h.f }

// reopen opens the file again on a new connection, if it is a file. Device
// files aren't: /net/tcp/3/data may be another's connection by now. A file
// system gives its files versions, as open(5) has it; devices have version
// 0. Append-only files aren't either: a write may have been done already.
func (h *handle) reopen(ctx context.Context, old *client9p.Fid) bool {
	if old.Qid.Vers == 0 || old.Qid.Type&^proto.QTDIR != 0 || !h.n.tree.again(old) {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.f != old { // another request did it
		return true
	}
	f, err := h.n.walk()
	if err != nil {
		return false
	}
	if f.Qid.Path != old.Qid.Path || f.Qid.Type != old.Qid.Type || f.Qid.Vers == 0 ||
		f.Open(ctx, h.mode&^(proto.OTRUNC|proto.ORCLOSE)) != nil {
		f.Clunk()
		return false
	}
	h.f = f
	return true
}

func (h *handle) Read(ctx context.Context, p []byte, off int64) (int, error) {
	if h.r != nil {
		return h.r.read(ctx, p)
	}
	f := h.fid()
	n, err := f.ReadAt(ctx, p, off)
	if err != nil && ctx.Err() == nil && h.reopen(ctx, f) {
		return h.fid().ReadAt(ctx, p, off)
	}
	return n, err
}

func (h *handle) Write(ctx context.Context, p []byte, off int64) (int, error) {
	if err := h.n.tree.settle(ctx, h.n.path, h.w); err != nil {
		return 0, err
	}
	if h.w != nil {
		return h.w.write(ctx, h.f, p)
	}
	f := h.fid()
	n, err := f.WriteAt(ctx, p, off)
	if err != nil && ctx.Err() == nil && h.reopen(ctx, f) {
		return h.fid().WriteAt(ctx, p, off) // the same bytes at the same place
	}
	return n, err
}

func (h *handle) Close() error {
	if h.ordered {
		return h.closeStream()
	}
	return h.fid().Clunk()
}
