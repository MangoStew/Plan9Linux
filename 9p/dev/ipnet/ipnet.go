// Package ipnet serves a Plan 9 style network device (#I, see ip(3)) backed
// by Linux sockets:
//
//	/net/cs                    connection server: "tcp!host!http" -> "/net/tcp/clone 1.2.3.4!80"
//	/net/dns                   "host ip" -> "host ip\t1.2.3.4"
//	/net/{tcp,udp}/clone       open: allocates conversation N; read gives "N"
//	/net/{tcp,udp}/N/ctl       connect, announce, hangup, keepalive, headers ...
//	/net/{tcp,udp}/N/data      the byte stream (tcp) or datagrams (udp)
//	/net/{tcp,udp}/N/listen    open blocks until a call arrives on an announced
//	                           conversation; the fd is the new conversation's ctl
//	/net/{tcp,udp}/N/{local,remote,status,err}
//
// A conversation lives while any of its ctl/data/listen files is open, then
// it is hung up and becomes reusable, as in Plan 9.
package ipnet

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"sync"

	"plan9linux/9p/proto"
	"plan9linux/9p/srv9p"
)

// File kinds; also the low byte of qid paths.
const (
	kRoot = iota + 1
	kCs
	kDns
	kProto
	kClone
	kConv
	kCtl
	kData
	kErr
	kListen
	kLocal
	kRemote
	kStatus
)

var convFiles = []struct {
	name string
	kind int
	perm uint32
}{
	{"ctl", kCtl, 0660}, {"data", kData, 0660}, {"err", kErr, 0440},
	{"listen", kListen, 0660}, {"local", kLocal, 0444},
	{"remote", kRemote, 0444}, {"status", kStatus, 0444},
}

type Net struct {
	mount  string // where clients mount us; cs answers use it ("/net")
	protos []*Proto
	res    *net.Resolver
}

// New returns the device. mount is the path cs puts in its answers.
func New(mount string) *Net {
	n := &Net{mount: mount, res: net.DefaultResolver}
	n.protos = []*Proto{{n: n, idx: 0, name: "tcp"}, {n: n, idx: 1, name: "udp"}}
	return n
}

func (n *Net) Root() srv9p.Node { return &node{n: n, kind: kRoot} }

func (n *Net) proto(name string) *Proto {
	for _, p := range n.protos {
		if p.name == name {
			return p
		}
	}
	return nil
}

// node is any file in the tree, identified by kind (+ proto, + conversation).
type node struct {
	n    *Net
	kind int
	p    *Proto
	c    *conv
}

func (x *node) qidPath() uint64 {
	var pi, ci uint64
	if x.p != nil {
		pi = uint64(x.p.idx + 1)
	}
	if x.c != nil {
		ci = uint64(x.c.id + 1)
	}
	return 0x49<<56 | pi<<48 | ci<<16 | uint64(x.kind) // 0x49 = 'I', as in #I
}

func (x *node) Stat() (proto.Dir, error) {
	var name string
	perm := uint32(0444)
	switch x.kind {
	case kRoot:
		name, perm = "net", proto.DMDIR|0555
	case kCs:
		name, perm = "cs", 0666
	case kDns:
		name, perm = "dns", 0666
	case kProto:
		name, perm = x.p.name, proto.DMDIR|0555
	case kClone:
		name, perm = "clone", 0666
	case kConv:
		name, perm = strconv.Itoa(x.c.id), proto.DMDIR|0555
	default:
		for _, f := range convFiles {
			if f.kind == x.kind {
				name, perm = f.name, f.perm
			}
		}
	}
	qt := uint8(0)
	if perm&proto.DMDIR != 0 {
		qt = proto.QTDIR
	}
	o := srv9p.Owner
	return proto.Dir{Qid: proto.Qid{Type: qt, Path: x.qidPath()}, Mode: perm,
		Name: name, Uid: o, Gid: o, Muid: o}, nil
}

func (x *node) child(kind int) *node { return &node{n: x.n, kind: kind, p: x.p, c: x.c} }

func (x *node) List() ([]srv9p.Node, error) {
	var out []srv9p.Node
	switch x.kind {
	case kRoot:
		out = append(out, x.child(kCs), x.child(kDns))
		for _, p := range x.n.protos {
			out = append(out, &node{n: x.n, kind: kProto, p: p})
		}
	case kProto:
		out = append(out, x.child(kClone))
		for _, c := range x.p.all() {
			out = append(out, &node{n: x.n, kind: kConv, p: x.p, c: c})
		}
	case kConv:
		for _, f := range convFiles {
			out = append(out, x.child(f.kind))
		}
	default:
		return nil, srv9p.ErrNotDir
	}
	return out, nil
}

func (x *node) Walk(name string) (srv9p.Node, error) {
	switch x.kind {
	case kProto:
		if id, err := strconv.Atoi(name); err == nil && strconv.Itoa(id) == name {
			if c := x.p.get(id); c != nil {
				return &node{n: x.n, kind: kConv, p: x.p, c: c}, nil
			}
			return nil, srv9p.ErrNotFound
		}
	}
	kids, err := x.List()
	if err != nil {
		return nil, err
	}
	for _, k := range kids {
		if d, _ := k.Stat(); d.Name == name {
			return k, nil
		}
	}
	return nil, srv9p.ErrNotFound
}

// Endless: see srv9p.
func (x *node) Endless() bool { return x.kind == kData }

func (x *node) Open(ctx context.Context, mode uint8) (srv9p.Handle, error) {
	switch x.kind {
	case kCs:
		return &queryHandle{q: x.n.cs}, nil
	case kDns:
		return &queryHandle{q: x.n.dns}, nil
	case kClone:
		return &ctlHandle{c: x.p.clone()}, nil
	case kCtl:
		x.c.incref()
		return &ctlHandle{c: x.c}, nil
	case kData:
		x.c.incref()
		return &dataHandle{c: x.c}, nil
	case kListen:
		x.c.incref()
		defer x.c.decref()
		nc, err := x.c.listen(ctx)
		if err != nil {
			return nil, err
		}
		return &ctlHandle{c: nc}, nil
	case kErr, kLocal, kRemote, kStatus:
		if mode&3 != proto.OREAD {
			return nil, srv9p.ErrPerm
		}
		return snapshot(x.c.info(x.kind)), nil
	}
	return nil, srv9p.ErrIsDir
}

// WStat: accept the truncate-to-zero Linux sends for open(O_TRUNC).
func (x *node) WStat(d proto.Dir) error {
	nd := proto.NullDir()
	d.Length, d.Atime, d.Mtime = nd.Length, nd.Atime, nd.Mtime
	if d != nd {
		return srv9p.ErrPerm
	}
	return nil
}

// ---- handles ----

type snapshot string

func (s snapshot) Read(_ context.Context, p []byte, off int64) (int, error) {
	if off >= int64(len(s)) {
		return 0, nil
	}
	return copy(p, s[off:]), nil
}
func (s snapshot) Write(context.Context, []byte, int64) (int, error) { return 0, srv9p.ErrPerm }
func (s snapshot) Close() error                                      { return nil }

// ctlHandle: reading gives the conversation number, writes are commands.
type ctlHandle struct{ c *conv }

func (h *ctlHandle) Read(ctx context.Context, p []byte, off int64) (int, error) {
	return snapshot(strconv.Itoa(h.c.id)).Read(ctx, p, off)
}

func (h *ctlHandle) Write(ctx context.Context, p []byte, _ int64) (int, error) {
	if err := h.c.ctl(ctx, string(p)); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (h *ctlHandle) Close() error { h.c.decref(); return nil }

type dataHandle struct{ c *conv }

func (h *dataHandle) Read(ctx context.Context, p []byte, _ int64) (int, error) {
	return h.c.read(ctx, p)
}
func (h *dataHandle) Write(ctx context.Context, p []byte, _ int64) (int, error) {
	return h.c.write(ctx, p)
}
func (h *dataHandle) Close() error { h.c.decref(); return nil }

// queryHandle implements the cs/dns protocol: write a query, then each read
// returns one answer line (offsets are ignored, so no seek is needed).
type queryHandle struct {
	q       func(ctx context.Context, query string) ([]string, error)
	mu      sync.Mutex
	answers []string
}

func (h *queryHandle) Write(ctx context.Context, p []byte, _ int64) (int, error) {
	ans, err := h.q(ctx, string(p))
	if err != nil {
		return 0, err
	}
	h.mu.Lock()
	h.answers = ans
	h.mu.Unlock()
	return len(p), nil
}

func (h *queryHandle) Read(_ context.Context, p []byte, _ int64) (int, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.answers) == 0 {
		return 0, nil
	}
	a := h.answers[0]
	if len(a) > len(p) {
		return 0, fmt.Errorf("read count too small for answer")
	}
	h.answers = h.answers[1:]
	return copy(p, a), nil
}

func (h *queryHandle) Close() error { return nil }

// Data and query files are streams: a read returns what is available.
func (*dataHandle) IsStream() {}

// A datagram is not to be read before it is asked for: it is cut to the count.
func (h *dataHandle) Ordered() bool   { return h.c.p.name == "tcp" }
func (h *dataHandle) Unread(p []byte) { h.c.unread(p) }

func (*queryHandle) IsStream() {}
