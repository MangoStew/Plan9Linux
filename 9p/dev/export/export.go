// Package export serves a directory to other machines. Unlike 9p/dev/ufs it
// keeps to the directory: a symbolic link that leads out of it is an error
// (os.Root), and only plain files and directories can be opened.
//
// ReadOnly makes any tree read-only.
package export

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"sync"
	"syscall"
	"time"

	"plan9linux/9p/dev/ufs"
	"plan9linux/9p/proto"
	"plan9linux/9p/srv9p"
)

type node struct {
	root *os.Root
	mu   sync.Mutex
	path string // "." or "a/b"
}

// Dir returns the tree under dir; Close the root when done with it.
func Dir(dir string) (srv9p.Node, io.Closer, error) {
	r, err := os.OpenRoot(dir)
	if err != nil {
		return nil, nil, err
	}
	return &node{root: r, path: "."}, r, nil
}

func (n *node) at() string { n.mu.Lock(); defer n.mu.Unlock(); return n.path }

func (n *node) child(name string) (*node, error) {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\x00") {
		return nil, srv9p.ErrNotFound
	}
	return &node{root: n.root, path: path.Join(n.at(), name)}, nil
}

func (n *node) Stat() (proto.Dir, error) {
	p := n.at()
	fi, err := n.root.Stat(p)
	if err != nil {
		return proto.Dir{}, err
	}
	d := ufs.DirOf(fi)
	if d.Name = path.Base(p); p == "." {
		d.Name = "/"
	}
	return d, nil
}

func (n *node) Walk(name string) (srv9p.Node, error) {
	c, err := n.child(name)
	if err != nil {
		return nil, err
	}
	if _, err := n.root.Stat(c.path); err != nil {
		return nil, err
	}
	return c, nil
}

func (n *node) List() ([]srv9p.Node, error) {
	f, err := n.root.Open(n.at())
	if err != nil {
		return nil, err
	}
	defer f.Close()
	names, err := f.Readdirnames(-1)
	if err != nil {
		return nil, err
	}
	var l []srv9p.Node
	for _, name := range names {
		if c, err := n.child(name); err == nil {
			l = append(l, c)
		}
	}
	return l, nil
}

func flags(mode uint8) int {
	fl := []int{os.O_RDONLY, os.O_WRONLY, os.O_RDWR, os.O_RDONLY}[mode&3]
	if mode&proto.OTRUNC != 0 {
		fl |= os.O_TRUNC
	}
	return fl | syscall.O_NONBLOCK // a fifo must not hold us up
}

func (n *node) Open(_ context.Context, mode uint8) (srv9p.Handle, error) {
	p := n.at()
	// before opening: that alone can do things to a device
	if fi, err := n.root.Stat(p); err != nil {
		return nil, err
	} else if !fi.Mode().IsRegular() {
		return nil, srv9p.ErrPerm
	}
	f, err := n.root.OpenFile(p, flags(mode), 0)
	if err != nil {
		return nil, err
	}
	return handle{f}, nil
}

func (n *node) Create(name string, perm uint32, mode uint8) (srv9p.Node, srv9p.Handle, error) {
	c, err := n.child(name)
	if err != nil {
		return nil, nil, srv9p.ErrPerm
	}
	if perm&proto.DMDIR != 0 {
		return c, nil, n.root.Mkdir(c.path, fs.FileMode(perm&0777))
	}
	f, err := n.root.OpenFile(c.path, flags(mode)|os.O_CREATE|os.O_EXCL, fs.FileMode(perm&0777))
	if err != nil {
		return nil, nil, err
	}
	return c, handle{f}, nil
}

func (n *node) Remove() error {
	if p := n.at(); p != "." {
		return n.root.Remove(p)
	}
	return srv9p.ErrPerm
}

func (n *node) WStat(d proto.Dir) error {
	p := n.at()
	null := proto.NullDir()
	if d.Mode != null.Mode {
		if err := n.root.Chmod(p, fs.FileMode(d.Mode&0777)); err != nil {
			return err
		}
	}
	if d.Length != null.Length {
		f, err := n.root.OpenFile(p, os.O_WRONLY|syscall.O_NONBLOCK, 0)
		if err != nil {
			return err
		}
		err = f.Truncate(int64(d.Length))
		f.Close()
		if err != nil {
			return err
		}
	}
	if d.Mtime != null.Mtime {
		t := time.Unix(int64(d.Mtime), 0)
		if err := n.root.Chtimes(p, t, t); err != nil {
			return err
		}
	}
	if d.Name != "" && d.Name != path.Base(p) && p != "." {
		if d.Name == "." || d.Name == ".." || strings.ContainsAny(d.Name, "/\x00") {
			return errors.New("bad name in wstat")
		}
		np := path.Join(path.Dir(p), d.Name)
		if _, err := n.root.Lstat(np); err == nil {
			return srv9p.ErrExist
		}
		if err := n.root.Rename(p, np); err != nil {
			return err
		}
		n.mu.Lock()
		n.path = np
		n.mu.Unlock()
	}
	return nil
}

type handle struct{ f *os.File }

func (h handle) Read(_ context.Context, p []byte, off int64) (int, error) {
	n, err := h.f.ReadAt(p, off)
	if err == io.EOF {
		err = nil
	}
	return n, err
}
func (h handle) Write(_ context.Context, p []byte, off int64) (int, error) {
	return h.f.WriteAt(p, off)
}
func (h handle) Close() error { return h.f.Close() }

// ---- read-only ----

type ro struct{ n srv9p.Node }

func ReadOnly(n srv9p.Node) srv9p.Node { return ro{n} }

func (r ro) Stat() (proto.Dir, error) {
	d, err := r.n.Stat()
	d.Mode &^= 0222
	return d, err
}

func (r ro) Walk(name string) (srv9p.Node, error) {
	d, ok := r.n.(srv9p.Dir)
	if !ok {
		return nil, srv9p.ErrNotDir
	}
	c, err := d.Walk(name)
	if err != nil {
		return nil, err
	}
	return ro{c}, nil
}

func (r ro) List() ([]srv9p.Node, error) {
	d, ok := r.n.(srv9p.Dir)
	if !ok {
		return nil, srv9p.ErrNotDir
	}
	l, err := d.List()
	for i := range l {
		l[i] = ro{l[i]}
	}
	return l, err
}

func (r ro) Open(ctx context.Context, mode uint8) (srv9p.Handle, error) {
	o, ok := r.n.(srv9p.Opener)
	if !ok || mode&3 == proto.OWRITE || mode&3 == proto.ORDWR || mode&(proto.OTRUNC|proto.ORCLOSE) != 0 {
		return nil, srv9p.ErrPerm
	}
	return o.Open(ctx, mode)
}
