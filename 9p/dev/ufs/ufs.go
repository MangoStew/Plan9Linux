// Package ufs serves a host directory tree (like Plan 9's u9fs).
// Symlinks are followed: 9P2000 has no symlink type.
package ufs

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"plan9linux/9p/proto"
	"plan9linux/9p/srv9p"
)

type Node struct {
	mu   sync.Mutex
	path string
}

func New(path string) (*Node, error) {
	p, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	fi, err := os.Stat(p)
	if err != nil {
		return nil, err
	}
	if !fi.IsDir() {
		return nil, srv9p.ErrNotDir
	}
	return &Node{path: p}, nil
}

// At is the file at path, of any kind.
func At(path string) *Node { return &Node{path: path} }

func (n *Node) Path() string { n.mu.Lock(); defer n.mu.Unlock(); return n.path }

var names sync.Map // "u123"/"g123" -> name

func idName(kind string, id uint32) string {
	key := kind + strconv.Itoa(int(id))
	if v, ok := names.Load(key); ok {
		return v.(string)
	}
	s := strconv.Itoa(int(id))
	if kind == "u" {
		if u, err := user.LookupId(s); err == nil {
			s = u.Username
		}
	} else if g, err := user.LookupGroupId(s); err == nil {
		s = g.Name
	}
	names.Store(key, s)
	return s
}

func (n *Node) Stat() (proto.Dir, error) {
	p := n.Path()
	fi, err := os.Stat(p)
	if err != nil {
		return proto.Dir{}, err
	}
	d := DirOf(fi)
	d.Name = filepath.Base(p)
	return d, nil
}

// DirOf is fi as 9P has it.
func DirOf(fi os.FileInfo) proto.Dir {
	st := fi.Sys().(*syscall.Stat_t)
	d := proto.Dir{
		Qid:    proto.Qid{Path: st.Ino ^ st.Dev<<48, Vers: uint32(fi.ModTime().UnixNano() ^ fi.Size())},
		Mode:   uint32(fi.Mode().Perm()),
		Atime:  uint32(st.Atim.Sec),
		Mtime:  uint32(fi.ModTime().Unix()),
		Length: uint64(fi.Size()),
		Name:   fi.Name(),
		Uid:    idName("u", st.Uid),
		Gid:    idName("g", st.Gid),
	}
	d.Muid = d.Uid
	if fi.IsDir() {
		d.Qid.Type = proto.QTDIR
		d.Mode |= proto.DMDIR
		d.Length = 0
	}
	return d
}

func validName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsRune(name, '/')
}

func (n *Node) child(name string) (*Node, error) {
	if !validName(name) {
		return nil, srv9p.ErrNotFound
	}
	return &Node{path: filepath.Join(n.Path(), name)}, nil
}

func (n *Node) Walk(name string) (srv9p.Node, error) {
	c, err := n.child(name)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(c.path); err != nil {
		return nil, err
	}
	return c, nil
}

func (n *Node) List() ([]srv9p.Node, error) {
	ents, err := os.ReadDir(n.Path())
	if err != nil {
		return nil, err
	}
	kids := make([]srv9p.Node, 0, len(ents))
	for _, e := range ents {
		kids = append(kids, &Node{path: filepath.Join(n.Path(), e.Name())})
	}
	return kids, nil
}

func osFlags(mode uint8) int {
	var fl int
	switch mode & 3 {
	case proto.OREAD, proto.OEXEC:
		fl = os.O_RDONLY
	case proto.OWRITE:
		fl = os.O_WRONLY
	case proto.ORDWR:
		fl = os.O_RDWR
	}
	if mode&proto.OTRUNC != 0 {
		fl |= os.O_TRUNC
	}
	return fl
}

func (n *Node) Open(_ context.Context, mode uint8) (srv9p.Handle, error) {
	f, err := os.OpenFile(n.Path(), osFlags(mode), 0)
	if err != nil {
		return nil, err
	}
	return handle{f}, nil
}

func (n *Node) Create(name string, perm uint32, mode uint8) (srv9p.Node, srv9p.Handle, error) {
	c, err := n.child(name)
	if err != nil {
		return nil, nil, srv9p.ErrPerm
	}
	if perm&proto.DMDIR != 0 {
		if err := os.Mkdir(c.path, fs.FileMode(perm&0777)); err != nil {
			return nil, nil, err
		}
		return c, nil, nil // nil handle: server reads it as a directory
	}
	f, err := os.OpenFile(c.path, osFlags(mode)|os.O_CREATE|os.O_EXCL, fs.FileMode(perm&0777))
	if err != nil {
		return nil, nil, err
	}
	return c, handle{f}, nil
}

func (n *Node) Remove() error { return os.Remove(n.Path()) }

func (n *Node) WStat(d proto.Dir) error {
	p := n.Path()
	if d.Mode != ^uint32(0) {
		if err := os.Chmod(p, fs.FileMode(d.Mode&0777)); err != nil {
			return err
		}
	}
	if d.Length != ^uint64(0) {
		if err := os.Truncate(p, int64(d.Length)); err != nil {
			return err
		}
	}
	if d.Mtime != ^uint32(0) {
		t := time.Unix(int64(d.Mtime), 0)
		if err := os.Chtimes(p, t, t); err != nil {
			return err
		}
	}
	if d.Name != "" && d.Name != filepath.Base(p) {
		if !validName(d.Name) {
			return errors.New("bad name in wstat")
		}
		np := filepath.Join(filepath.Dir(p), d.Name)
		if _, err := os.Lstat(np); err == nil {
			return srv9p.ErrExist
		}
		if err := os.Rename(p, np); err != nil {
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
	return ReadOnce(h.f, p, off)
}

// ReadOnce is one read: the file may be a mounted device (rcpu, p9desk), where
// ReadAt would wait until p is full.
func ReadOnce(f *os.File, p []byte, off int64) (int, error) {
	c, err := f.SyscallConn()
	if err != nil {
		return 0, err
	}
	var n int
	if e := c.Control(func(fd uintptr) {
		for {
			if n, err = syscall.Pread(int(fd), p, off); err != syscall.EINTR {
				return
			}
		}
	}); e != nil {
		return 0, e
	}
	return max(n, 0), err
}

func (h handle) Write(_ context.Context, p []byte, off int64) (int, error) {
	return h.f.WriteAt(p, off)
}

func (h handle) Close() error { return h.f.Close() }
