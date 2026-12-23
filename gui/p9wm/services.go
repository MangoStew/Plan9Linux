//go:build cgo

package main

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"

	"plan9linux/9p/client9p"
	"plan9linux/9p/proto"
	"plan9linux/9p/srv9p"

	"plan9linux/9p/dev/remote"
)

// Services: the parts of a desktop that aren't windows (settings, and
// whatever else comes) are programs of their own, whose files are here all
// the same. One that serves 9P on the socket <srv>/wm/NAME has its tree
// shown as NAME, a directory, in ours. If it dies, its name goes and nothing
// else; another that takes the socket takes its place. Names of ours can't
// be taken.
//
// It is attached to with the name "" for the full tree (wsys), and "view"
// for what any program may have (wsyswin). It must refuse the names it
// doesn't know: then it isn't in wsyswin at all.

const (
	viewSpec    = "view"
	serviceTime = 2 * time.Second // to answer an attach; then, before we ask again
)

var serviceName = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

// services lists <dir>'s, as attached to with spec.
type services struct {
	dir, spec string
	mu        sync.Mutex
	m         map[string]*service
}

// The two are set by main before anything is served.
var allServices, viewServices *services

func initServices(dir string) {
	allServices = &services{dir: dir, m: map[string]*service{}}
	viewServices = &services{dir: dir, spec: viewSpec, m: map[string]*service{}}
}

func (s *services) get(name string) (*service, error) {
	if !serviceName.MatchString(name) {
		return nil, srv9p.ErrNotFound
	}
	s.mu.Lock()
	v := s.m[name]
	if v == nil {
		if _, err := os.Stat(filepath.Join(s.dir, name)); err != nil {
			s.mu.Unlock()
			return nil, srv9p.ErrNotFound
		}
		v = &service{name: name, sock: filepath.Join(s.dir, name), spec: s.spec, path: srv9p.NewPath()}
		s.m[name] = v
	}
	s.mu.Unlock()
	if _, err := v.root(); err != nil {
		return nil, srv9p.ErrNotFound
	}
	return v, nil
}

func (s *services) list() []srv9p.Node {
	files, _ := os.ReadDir(s.dir)
	found := make([]srv9p.Node, len(files))
	var wg sync.WaitGroup // one that hangs costs serviceTime, not each
	for i, f := range files {
		wg.Go(func() {
			if v, err := s.get(f.Name()); err == nil {
				found[i] = v
			}
		})
	}
	wg.Wait()
	var l []srv9p.Node
	for _, n := range found {
		if n != nil {
			l = append(l, n)
		}
	}
	return l
}

// service is the directory NAME. It outlives the connection.
type service struct {
	name, sock, spec string
	path             uint64

	mu    sync.Mutex
	conn  *client9p.Conn
	at    os.FileInfo // the socket conn was made on
	node  *remote.Node
	tried time.Time // the last failure
	err   error
}

func (v *service) root() (*remote.Node, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	at, err := os.Stat(v.sock)
	if v.conn != nil {
		if err == nil && os.SameFile(at, v.at) && v.conn.Err() == nil {
			return v.node, nil
		}
		v.conn.Close()
		v.conn = nil
	}
	if err != nil {
		return nil, err
	}
	if v.err != nil && os.SameFile(at, v.at) && time.Since(v.tried) < serviceTime {
		return nil, v.err
	}
	v.at = at
	if v.conn, v.node, v.err = attachService(v.sock, v.spec); v.err != nil {
		v.tried = time.Now()
	}
	return v.node, v.err
}

func attachService(sock, spec string) (*client9p.Conn, *remote.Node, error) {
	nc, err := net.DialTimeout("unix", sock, serviceTime)
	if err != nil {
		return nil, nil, err
	}
	nc.SetDeadline(time.Now().Add(serviceTime))
	c, err := client9p.Dial(nc)
	if err != nil {
		nc.Close()
		return nil, nil, err
	}
	fid, err := c.Attach(srv9p.Owner, spec)
	if err != nil {
		c.Close()
		return nil, nil, err
	}
	nc.SetDeadline(time.Time{})
	return c, remote.New(fid), nil
}

func (v *service) Stat() (proto.Dir, error) { return dirStat(v.name, v.path) }

func (v *service) Walk(name string) (srv9p.Node, error) {
	r, err := v.root()
	if err != nil {
		return nil, err
	}
	n, err := r.Walk(name)
	return v.ours(n), err
}

func (v *service) List() ([]srv9p.Node, error) {
	r, err := v.root()
	if err != nil {
		return nil, err
	}
	l, err := r.List()
	for i := range l {
		l[i] = v.ours(l[i])
	}
	return l, err
}

// remoteNode is what 9p/dev/remote's nodes can do.
type remoteNode interface {
	srv9p.Dir
	srv9p.Opener
	srv9p.Creator
	srv9p.Remover
	srv9p.WStater
	srv9p.Qider
}

// serviceNode is a file below a service's directory. The service numbers its
// files as it likes, so the numbers are moved out of the way of ours.
type serviceNode struct {
	remoteNode
	v *service
}

func (v *service) ours(n srv9p.Node) srv9p.Node {
	if r, ok := n.(remoteNode); ok {
		return serviceNode{r, v}
	}
	return n
}

func (v *service) qid(q proto.Qid) proto.Qid {
	q.Path ^= 1<<63 | v.path<<40
	return q
}

func (n serviceNode) Stat() (proto.Dir, error) {
	d, err := n.remoteNode.Stat()
	d.Qid = n.v.qid(d.Qid)
	return d, err
}

func (n serviceNode) FreshQid() (proto.Qid, bool) {
	q, ok := n.remoteNode.FreshQid()
	return n.v.qid(q), ok
}

func (n serviceNode) Walk(name string) (srv9p.Node, error) {
	r, err := n.remoteNode.Walk(name)
	return n.v.ours(r), err
}

func (n serviceNode) List() ([]srv9p.Node, error) {
	l, err := n.remoteNode.List()
	for i := range l {
		l[i] = n.v.ours(l[i])
	}
	return l, err
}

func (n serviceNode) Open(ctx context.Context, mode uint8) (srv9p.Handle, error) {
	return n.remoteNode.Open(ctx, mode)
}

func (n serviceNode) Create(name string, perm uint32, mode uint8) (srv9p.Node, srv9p.Handle, error) {
	r, h, err := n.remoteNode.Create(name, perm, mode)
	return n.v.ours(r), h, err
}

// rootDir is a root of ours: its own files, then the services.
type rootDir struct {
	*srv9p.StaticDir
	more *services
}

func newRoot(more *services, kids ...srv9p.Node) *rootDir {
	return &rootDir{srv9p.NewDir("/", 0555, kids...), more}
}

func (d *rootDir) Walk(name string) (srv9p.Node, error) {
	if n, err := d.StaticDir.Walk(name); err == nil {
		return n, nil
	}
	v, err := d.more.get(name)
	if err != nil {
		return nil, err
	}
	return v, nil
}

func (d *rootDir) List() ([]srv9p.Node, error) {
	l, err := d.StaticDir.List()
	own := len(l)
	for _, n := range d.more.list() {
		taken := false
		for _, k := range l[:own] {
			if st, err := k.Stat(); err == nil && st.Name == n.(*service).name {
				taken = true
			}
		}
		if !taken {
			l = append(l, n)
		}
	}
	return l, err
}
