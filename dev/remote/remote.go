// Package remote is a file tree served by another 9P server, reached
// through client9p: p9d uses it to re-serve a service (p9wm's wsys) that the
// kernel must not talk to directly. Every message is decoded and encoded
// again, so a kernel mount only ever parses our own output.
//
// Nodes hold a path, not a fid: srv9p has no "node released" call, so each
// operation walks from the attach root and clunks what it walked.
package remote

import (
	"context"
	"encoding/binary"
	"errors"

	"plan9linux/client9p"
	"plan9linux/proto"
	"plan9linux/srv9p"
)

type Node struct {
	root *client9p.Fid
	path string // "" for the root, else "/a/b"
}

// New returns the tree under an attached fid.
func New(root *client9p.Fid) *Node { return &Node{root: root} }

func (n *Node) child(name string) *Node { return &Node{root: n.root, path: n.path + "/" + name} }

// with walks to n, calls fn on the new fid and clunks it.
func (n *Node) with(fn func(*client9p.Fid) error) error {
	f, err := n.root.Walk(n.path)
	if err != nil {
		return err
	}
	defer f.Clunk()
	return fn(f)
}

func (n *Node) Stat() (d proto.Dir, err error) {
	err = n.with(func(f *client9p.Fid) error {
		d, err = f.Stat()
		return err
	})
	return d, err
}

func (n *Node) Walk(name string) (srv9p.Node, error) {
	c := n.child(name)
	if err := c.with(func(*client9p.Fid) error { return nil }); err != nil {
		return nil, err
	}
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
	err := n.with(func(f *client9p.Fid) error {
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
	f, err := n.root.OpenPath(ctx, n.path, mode)
	if err != nil {
		return nil, err
	}
	return handle{f}, nil
}

func (n *Node) Create(name string, perm uint32, mode uint8) (srv9p.Node, srv9p.Handle, error) {
	f, err := n.root.Walk(n.path)
	if err != nil {
		return nil, nil, err
	}
	if err := f.Create(name, perm, mode); err != nil {
		f.Clunk()
		return nil, nil, err
	}
	return n.child(name), handle{f}, nil
}

func (n *Node) Remove() error {
	f, err := n.root.Walk(n.path)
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
type handle struct{ f *client9p.Fid }

func (h handle) IsStream() {}

func (h handle) Read(ctx context.Context, p []byte, off int64) (int, error) {
	return h.f.ReadAt(ctx, p, off)
}

func (h handle) Write(ctx context.Context, p []byte, off int64) (int, error) {
	return h.f.WriteAt(ctx, p, off)
}

func (h handle) Close() error { return h.f.Clunk() }
