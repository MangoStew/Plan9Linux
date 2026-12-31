package main

// The way to the other machine, by ssh alone. That machine doesn't get our
// files, as with rcpu, but this tree only, which we serve on ssh's input and
// output:
//
//	wm      a window of ours, as a program here has it (/srv/wsyswin)
//	audio   our sound, unless -sound=false and -mic=false
//	desk    what was asked for, a request in JSON
//
// "p9desk -there" is the other end. Which command that is may be fixed by the
// key that logs in (experiments/p9invite does so): all it is told is in desk.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"plan9linux/9p/dev/export"
	"plan9linux/9p/proto"
	"plan9linux/9p/srv9p"
)

type request struct {
	Sound, Mic bool
	JPEG       *int // nil: an older p9desk
	XKB, Args  []string
}

// sshArgs is ssh's command line; host is [user@]host[!port].
func sshArgs(host, prog string) ([]string, error) {
	h, port, _ := strings.Cut(host, "!")
	if h == "" || h[0] == '-' || strings.ContainsAny(h, " \t\n/") {
		return nil, fmt.Errorf("bad host %q (want [user@]host[!port])", host)
	}
	args := []string{"-T", "-a", "-x", "-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=2",
		"-o", "ClearAllForwardings=yes", "-o", "ControlMaster=no"}
	if port != "" {
		if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
			return nil, fmt.Errorf("bad port %q", port)
		}
		args = append(args, "-p", port)
	}
	if prog == "" {
		prog = find
	}
	return append(args, "--", h, prog+" -there"), nil
}

// find is p9desk there, when -p doesn't say: a command by ssh often has a
// shorter PATH than a login. Any shell can run it.
const find = `sh -c 'for p in p9desk /usr/local/bin/p9desk "/var/guix/profiles/per-user/$(id -un)/p9/bin/p9desk"; do ` +
	`command -v "$p" >/dev/null 2>&1 && exec "$p" "$@"; done; echo "no p9desk on this machine: -p /its/path" >&2; exit 127' p9desk`

// ---- here ----

// dir is a directory of what we give.
type dir struct {
	name string
	path uint64
	kids []srv9p.Node
}

func (d *dir) Stat() (proto.Dir, error) {
	return proto.Dir{Qid: proto.Qid{Type: proto.QTDIR, Path: d.path}, Mode: proto.DMDIR | 0555, Name: d.name,
		Uid: srv9p.Owner, Gid: srv9p.Owner, Muid: srv9p.Owner}, nil
}
func (d *dir) List() ([]srv9p.Node, error) { return d.kids, nil }
func (d *dir) Walk(name string) (srv9p.Node, error) {
	for _, k := range d.kids {
		if s, err := k.Stat(); err == nil && s.Name == name {
			return k, nil
		}
	}
	return nil, srv9p.ErrNotFound
}

// named is a node under another name: the root of a mount has none of its own.
type named struct {
	srv9p.Node
	name string
}

func (n named) Stat() (proto.Dir, error) {
	d, err := n.Node.Stat()
	d.Name = n.name
	return d, err
}
func (n named) Walk(name string) (srv9p.Node, error) {
	if d, ok := n.Node.(srv9p.Dir); ok {
		return d.Walk(name)
	}
	return nil, srv9p.ErrNotDir
}
func (n named) List() ([]srv9p.Node, error) {
	if d, ok := n.Node.(srv9p.Dir); ok {
		return d.List()
	}
	return nil, srv9p.ErrNotDir
}

// audio is our sound: written to play, read to record, if it may be.
type audio struct {
	srv9p.Node
	play, record bool
}

func (a audio) Open(ctx context.Context, mode uint8) (srv9p.Handle, error) {
	m := mode & 3
	if !a.record && m != proto.OWRITE || !a.play && (m == proto.OWRITE || m == proto.ORDWR) {
		return nil, srv9p.ErrPerm
	}
	o, ok := a.Node.(srv9p.Opener)
	if !ok {
		return nil, srv9p.ErrPerm
	}
	return o.Open(ctx, mode)
}
func (audio) WStat(proto.Dir) error { return nil } // truncation

// text is a file with a fixed content.
type text struct {
	name string
	path uint64
	b    []byte
}

func (t *text) Stat() (proto.Dir, error) {
	return proto.Dir{Qid: proto.Qid{Path: t.path}, Mode: 0444, Name: t.name, Length: uint64(len(t.b)),
		Uid: srv9p.Owner, Gid: srv9p.Owner, Muid: srv9p.Owner}, nil
}
func (t *text) Open(_ context.Context, mode uint8) (srv9p.Handle, error) {
	if mode&3 != proto.OREAD {
		return nil, srv9p.ErrPerm
	}
	return textHandle{bytes.NewReader(t.b)}, nil
}

type textHandle struct{ r *bytes.Reader }

func (h textHandle) Read(_ context.Context, p []byte, off int64) (int, error) {
	return h.r.ReadAt(p, off)
}
func (textHandle) Write(context.Context, []byte, int64) (int, error) { return 0, srv9p.ErrPerm }
func (textHandle) Close() error                                      { return nil }

// tree is what the other machine gets: the window at wm and, of the sound
// at dev ("" for none), one file.
func tree(wm, dev string, r request) (srv9p.Node, error) {
	w, _, err := export.Dir(wm)
	if err != nil {
		return nil, err
	}
	b, err := json.Marshal(r)
	if err != nil {
		return nil, err
	}
	root := &dir{name: "/", path: srv9p.NewPath(), kids: []srv9p.Node{named{w, "wm"}, &text{"desk", srv9p.NewPath(), b}}}
	if dev != "" {
		d, _, err := export.Dir(dev)
		if err != nil {
			return nil, err
		}
		a, err := d.(srv9p.Dir).Walk("audio")
		if err != nil {
			return nil, err
		}
		root.kids = append(root.kids, audio{a, r.Sound, r.Mic})
	}
	return root, nil
}

type pipes struct {
	io.Reader
	io.WriteCloser
}

// overSSH is the ssh to host, and what serves it our tree once it has begun.
// It has our terminal, to ask for a password or about an unknown host.
func overSSH(host, dev string, r request) (*exec.Cmd, func(), error) {
	args, err := sshArgs(host, *path)
	if err != nil {
		return nil, nil, err
	}
	root, err := tree("/wm", dev, r)
	if err != nil {
		return nil, nil, err
	}
	c := exec.Command("ssh", args...)
	c.Stderr = os.Stderr
	in, err := c.StdinPipe()
	if err != nil {
		return nil, nil, err
	}
	out, err := c.StdoutPipe()
	if err != nil {
		return nil, nil, err
	}
	s := &srv9p.Server{Attach: func(_, _ string) (srv9p.Node, error) { return root, nil }}
	return c, func() { s.ServeConn(pipes{out, in}) }, nil
}

// ---- there ----

const inside = "P9DESK_INSIDE"

// enterThere is far in a new namespace: a login by ssh has none.
func enterThere() error {
	if os.Getenv(inside) != "" {
		os.Unsetenv(inside)
		return far()
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	p, err := exec.LookPath(beside("p9"))
	if err != nil {
		return err
	}
	return syscall.Exec(p, []string{"p9", "rfork", exe, "-there"}, append(os.Environ(), inside+"=1"))
}

// takeStdio mounts the tree that is served on our standard input and output,
// and returns what its desk file says. lost is called when the connection ends.
func takeStdio(srv string, lost func()) (r request, err error) {
	sock := filepath.Join(srv, "term")
	l, err := net.Listen("unix", sock)
	if err != nil {
		return r, err
	}
	go func() {
		c, err := l.Accept() // from p9 mount, once
		l.Close()
		if err != nil {
			return
		}
		go func() {
			io.Copy(os.Stdout, c)
			os.Stdout.Close()
		}()
		io.Copy(c, os.Stdin)
		c.Close()
		lost()
	}()
	if err := p9("mount", "/srv/term", "/mnt/term"); err != nil {
		l.Close()
		return r, fmt.Errorf("the window isn't to be had (does p9mountd run on this machine, and is this user in the group p9?): %w", err)
	}
	b, err := os.ReadFile("/mnt/term/desk")
	if err != nil {
		return r, err
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return r, fmt.Errorf("desk: %w", err)
	}
	return r, p9("bind", "/mnt/term/wm", "/wm")
}
