// Package sd is Linux's disks in the form of Plan 9's sd(3): a directory
// for each, with ctl ("geometry sectors size", then "part name start end")
// and a file for each partition; data is the whole disk. sdctl lists them.
//
// p9d has no rights of its own: the files open if this user may open the
// disk's /dev file, as with the group disk. A disk with something mounted
// can't be opened for writing.
package sd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"

	"plan9linux/9p/proto"
	"plan9linux/9p/srv9p"
)

const sys = "/sys/block"

type part struct {
	name, dev  string
	start, end uint64 // in 512-byte sectors, whatever the disk's are
}

func number(name string) uint64 {
	b, _ := os.ReadFile(name)
	n, _ := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64)
	return n
}

func disks() []string {
	ents, _ := os.ReadDir(sys)
	var l []string
	for _, e := range ents {
		if number(filepath.Join(sys, e.Name(), "size")) != 0 {
			l = append(l, e.Name())
		}
	}
	return l
}

func parts(disk string) []part {
	l := []part{{"data", disk, 0, number(filepath.Join(sys, disk, "size"))}}
	ents, _ := os.ReadDir(filepath.Join(sys, disk))
	for _, e := range ents {
		d := filepath.Join(sys, disk, e.Name())
		if _, err := os.Stat(filepath.Join(d, "partition")); err != nil {
			continue
		}
		s := number(filepath.Join(d, "start"))
		l = append(l, part{e.Name(), e.Name(), s, s + number(filepath.Join(d, "size"))})
	}
	sort.SliceStable(l[1:], func(i, j int) bool { return l[1+i].start < l[1+j].start })
	return l
}

func ctl(disk string) (string, error) {
	p := parts(disk)
	if p[0].end == 0 {
		return "", srv9p.ErrNotFound
	}
	model, _ := os.ReadFile(filepath.Join(sys, disk, "device/model"))
	var b strings.Builder
	fmt.Fprintf(&b, "inquiry %s\ngeometry %d 512\n", strings.TrimSpace(string(model)), p[0].end)
	for _, x := range p {
		fmt.Fprintf(&b, "part %s %d %d\n", x.name, x.start, x.end)
	}
	return b.String(), nil
}

type root struct {
	path uint64
	ctl  srv9p.Node
}

func New() srv9p.Node {
	return &root{srv9p.NewPath(), &srv9p.TextFile{Name: "sdctl", Perm: 0444, Get: func() (string, error) {
		var b strings.Builder
		for _, d := range disks() {
			fmt.Fprintf(&b, "%s %d 512\n", d, number(filepath.Join(sys, d, "size")))
		}
		return b.String(), nil
	}}}
}

func (r *root) Stat() (proto.Dir, error) {
	return proto.Dir{Qid: proto.Qid{Type: proto.QTDIR, Path: r.path}, Mode: proto.DMDIR | 0555, Name: "sd",
		Uid: srv9p.Owner, Gid: srv9p.Owner, Muid: srv9p.Owner}, nil
}

func disk(name string) srv9p.Node {
	l := []srv9p.Node{&srv9p.TextFile{Name: "ctl", Perm: 0444, Get: func() (string, error) { return ctl(name) }}}
	for _, p := range parts(name) {
		l = append(l, &srv9p.OpenFile{Name: p.name, Perm: 0600,
			Len: func() uint64 { return (p.end - p.start) * 512 },
			New: func(_ context.Context, mode uint8) (srv9p.Handle, error) { return open(p.dev, mode) }})
	}
	return srv9p.NewDir(name, 0555, l...)
}

func (r *root) Walk(name string) (srv9p.Node, error) {
	if name == "sdctl" {
		return r.ctl, nil
	}
	for _, d := range disks() {
		if d == name {
			return disk(name), nil
		}
	}
	return nil, srv9p.ErrNotFound
}

func (r *root) List() ([]srv9p.Node, error) {
	l := []srv9p.Node{r.ctl}
	for _, d := range disks() {
		l = append(l, disk(d))
	}
	return l, nil
}

func open(dev string, mode uint8) (srv9p.Handle, error) {
	fl := syscall.O_NONBLOCK
	switch mode & 3 {
	case proto.OWRITE:
		fl |= os.O_WRONLY | os.O_EXCL // of a disk: not one that is in use
	case proto.ORDWR:
		fl |= os.O_RDWR | os.O_EXCL
	}
	f, err := os.OpenFile("/dev/"+strings.ReplaceAll(dev, "!", "/"), fl, 0)
	if err != nil {
		return nil, err
	}
	if fi, err := f.Stat(); err != nil || fi.Mode()&(os.ModeDevice|os.ModeCharDevice) != os.ModeDevice {
		f.Close()
		return nil, errors.New("not a disk")
	}
	return &handle{f, mode&3 == proto.OWRITE || mode&3 == proto.ORDWR}, nil
}

type handle struct {
	f     *os.File
	wrote bool
}

func (h *handle) Read(_ context.Context, p []byte, off int64) (int, error) {
	n, err := h.f.ReadAt(p, off)
	if err == io.EOF {
		err = nil
	}
	return n, err
}

func (h *handle) Write(_ context.Context, p []byte, off int64) (int, error) {
	return h.f.WriteAt(p, off)
}

func (h *handle) Close() error {
	var err error
	if h.wrote {
		err = h.f.Sync()
	}
	return errors.Join(err, h.f.Close())
}
