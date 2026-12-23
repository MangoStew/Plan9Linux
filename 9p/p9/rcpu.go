package main

// rcpu and rexport, 9front's: another machine gets our tree and uses it. p9d
// makes the connection, with its keys; p9 itself serves the tree on it, since
// the namespace and the terminal are p9's.

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"plan9linux/9p/dev/export"
	"plan9linux/9p/dev/ufs"
	"plan9linux/9p/internal/rcscript"
	"plan9linux/9p/proto"
	"plan9linux/9p/srv9p"
)

// connect has p9d send script to host, and returns the connection.
func connect(host, user, script string) (net.Conn, error) {
	_, out, err := ctl(map[string]any{"op": "connect", "host": host, "user": user, "script": script}, nil)
	if err != nil {
		return nil, err
	}
	if len(out) != 1 {
		return nil, errors.New("p9d sent no connection")
	}
	f := os.NewFile(uintptr(out[0]), "connection")
	defer f.Close()
	return net.FileConn(f)
}

func rexportCmd(args []string) error {
	usage := errors.New("usage: rexport [-abcC] [-u user] [-s name] [-m mountpoint] tree host [cmd ...]")
	var user, name, mtpt string
	var mopt []string
	for ; len(args) > 0 && len(args[0]) > 1 && args[0][0] == '-'; args = args[1:] {
		p := map[string]*string{"-u": &user, "-s": &name, "-m": &mtpt}[args[0]]
		if p == nil {
			if strings.Trim(args[0][1:], "abcC") != "" {
				return usage
			}
			mopt = append(mopt, args[0])
			continue
		}
		if len(args) < 2 {
			return usage
		}
		*p, args = args[1], args[1:]
	}
	if len(args) < 2 {
		return usage
	}
	if args[1] == "any" { // rcpu's
		return errors.New("which host? any is for rcpu")
	}
	if name == "" && mtpt == "" {
		return errors.New("want -s name (there: mount /srv/name) or -m mountpoint")
	}
	if name != "" {
		name = filepath.Base(name)
	}
	tree, err := absClean(args[0])
	if err != nil {
		return err
	}
	root, closer, err := export.Dir(tree)
	if err != nil {
		return err
	}
	defer closer.Close()
	c, err := connect(args[1], user, rcscript.Export(name, mtpt, mopt, args[2:]))
	if err != nil {
		return err
	}
	began := time.Now()
	s := &srv9p.Server{Attach: func(_, _ string) (srv9p.Node, error) { return root, nil }}
	s.ServeConn(c)
	if time.Since(began) < 2*time.Second {
		return errors.New("the other side ended it; its log says why")
	}
	return errors.New("connection lost")
}

// ---- rcpu ----

func rcpuCmd(args []string) error {
	usage := errors.New("usage: rcpu [-n] [-u user] [-h host|any] [-c cmd ...]")
	host, user := os.Getenv("cpu"), ""
	files := true
	var cmd []string
loop:
	for len(args) > 0 {
		switch a := args[0]; {
		case a == "-n":
			files, args = false, args[1:]
		case a == "-c" && len(args) > 1:
			cmd = args[1:]
			break loop
		case a == "-h" && len(args) > 1:
			host, args = args[1], args[2:]
		case a == "-u" && len(args) > 1:
			user, args = args[1], args[2:]
		default:
			return usage
		}
	}
	if host == "" {
		return errors.New("which host? -h host, or $cpu")
	}
	dir, err := os.Getwd()
	if err != nil {
		dir = "/"
	}
	t := &terminal{notes: make(chan string, 16), sizes: make(chan string, 1),
		env: map[string]string{"rstatus": "", "rfailed": "lost connection"}}
	root, err := t.root(files)
	if err != nil {
		return err
	}
	c, err := connect(host, user, rcscript.CPU(dir, cmd))
	if err != nil {
		return err
	}
	sig := make(chan os.Signal, 8)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGHUP, syscall.SIGTERM, syscall.SIGWINCH)
	go func() {
		for s := range sig {
			switch s {
			case syscall.SIGINT:
				t.note("interrupt")
			case syscall.SIGWINCH:
				select {
				case t.sizes <- t.size():
				default: // the reader asks for the newest anyway
				}
			default:
				t.note("hangup")
				time.AfterFunc(2*time.Second, func() { c.Close() })
			}
		}
	}()
	s := &srv9p.Server{Attach: func(_, _ string) (srv9p.Node, error) { return root, nil }}
	s.ServeConn(c)
	t.raw(false)
	t.mu.Lock()
	_, failed := t.env["rfailed"]
	status, set := t.env["rstatus"], t.done
	t.mu.Unlock()
	switch code, err := strconv.Atoi(status); {
	case failed && !set || !set:
		return errors.New("lost connection")
	case status == "":
		return nil
	case err == nil && code > 0 && code < 256:
		os.Exit(code)
	}
	fmt.Fprintln(os.Stderr, status) // a Plan 9 one
	os.Exit(1)
	return nil
}

// terminal is what the other machine finds in our tree besides the files.
type terminal struct {
	notes, sizes chan string
	mu           sync.Mutex
	env          map[string]string
	done         bool // rstatus was written
	saved        *syscall.Termios

	input sync.Once
	data  chan []byte
	rest  []byte
}

func (t *terminal) note(s string) {
	select {
	case t.notes <- s:
	default:
	}
}

func isTty(fd uintptr, st *syscall.Termios) bool {
	_, _, e := syscall.Syscall(syscall.SYS_IOCTL, fd, syscall.TCGETS, uintptr(unsafe.Pointer(st)))
	return e == 0
}

func (t *terminal) raw(on bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	var st syscall.Termios
	switch {
	case on && t.saved == nil && isTty(0, &st):
		old := st
		t.saved = &old
		st.Iflag &^= syscall.IGNBRK | syscall.BRKINT | syscall.PARMRK | syscall.ISTRIP | syscall.INLCR | syscall.IGNCR | syscall.ICRNL | syscall.IXON
		st.Oflag &^= syscall.OPOST
		st.Lflag &^= syscall.ECHO | syscall.ECHONL | syscall.ICANON | syscall.ISIG | syscall.IEXTEN
		st.Cc[syscall.VMIN], st.Cc[syscall.VTIME] = 1, 0
	case !on && t.saved != nil:
		st, t.saved = *t.saved, nil
	default:
		return
	}
	syscall.Syscall(syscall.SYS_IOCTL, 0, syscall.TCSETS, uintptr(unsafe.Pointer(&st)))
}

// size is "TERM rows columns".
func (t *terminal) size() string {
	var z [4]uint16
	syscall.Syscall(syscall.SYS_IOCTL, 0, syscall.TIOCGWINSZ, uintptr(unsafe.Pointer(&z)))
	term := os.Getenv("TERM")
	if term == "" || strings.ContainsAny(term, " \n") {
		term = "dumb"
	}
	return fmt.Sprintf("%s %d %d\n", term, z[0], z[1])
}

// read takes from our standard input. What was read for a request that was
// flushed waits for the next.
func (t *terminal) read(ctx context.Context, p []byte) (int, error) {
	t.input.Do(func() {
		t.data = make(chan []byte)
		go func() {
			for {
				b := make([]byte, 8192)
				n, err := os.Stdin.Read(b)
				if n > 0 {
					t.data <- b[:n]
				}
				if err != nil {
					close(t.data)
					return
				}
			}
		}()
	})
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.rest) == 0 {
		t.mu.Unlock()
		var b []byte
		var err error
		select {
		case b = <-t.data:
		case <-ctx.Done():
			err = ctx.Err()
		}
		t.mu.Lock()
		if err != nil {
			return 0, err
		}
		t.rest = append(t.rest, b...)
	}
	n := copy(p, t.rest)
	t.rest = t.rest[n:]
	return n, nil
}

func (t *terminal) root(files bool) (srv9p.Node, error) {
	in := func(ctx context.Context, p []byte) (int, error) { return t.read(ctx, p) }
	out := func(f *os.File) func([]byte) (int, error) { return f.Write }
	msg := func(c chan string) func(context.Context, []byte) (int, error) {
		return func(ctx context.Context, p []byte) (int, error) {
			select {
			case s := <-c:
				return copy(p, s), nil
			case <-ctx.Done():
				return 0, ctx.Err()
			}
		}
	}
	var st syscall.Termios
	tty := isTty(0, &st)
	dev := []srv9p.Node{&flow{name: "cons", perm: 0600, read: in, write: out(os.Stderr)}}
	if tty {
		dev = append(dev,
			&flow{name: "consctl", perm: 0200, write: func(p []byte) (int, error) {
				t.raw(strings.TrimSpace(string(p)) == "rawon")
				return len(p), nil
			}},
			&flow{name: "p9term", perm: 0400, open: func() func(context.Context, []byte) (int, error) {
				first, changes := true, msg(t.sizes)
				return func(ctx context.Context, p []byte) (int, error) {
					if first {
						first = false
						return copy(p, t.size()), nil
					}
					if _, err := changes(ctx, p); err != nil {
						return 0, err
					}
					return copy(p, t.size()), nil
				}
			}})
	}
	kids := map[string][]srv9p.Node{
		"dev": dev,
		"fd": {&flow{name: "10", perm: 0400, read: in}, &flow{name: "11", perm: 0200, write: out(os.Stdout)},
			&flow{name: "12", perm: 0200, write: out(os.Stderr)}},
		"mnt": {srv9p.NewDir("cpunote", 0555, &flow{name: "data", perm: 0400, read: msg(t.notes)})},
	}
	var top []srv9p.Node
	for name, k := range kids {
		var base srv9p.Node
		if fi, err := os.Stat("/" + name); files && err == nil && fi.IsDir() {
			base, _ = ufs.New("/" + name)
		}
		top = append(top, over(name, base, k))
	}
	top = append(top, &envDir{t: t, path: srv9p.NewPath()})
	if !files {
		return srv9p.NewDir("/", 0555, top...), nil
	}
	base, err := ufs.New("/")
	if err != nil {
		return nil, err
	}
	return over("/", base, top), nil
}

// flow is a file that is read and written in order, whatever the offsets.
type flow struct {
	name  string
	perm  uint32
	read  func(context.Context, []byte) (int, error)
	open  func() func(context.Context, []byte) (int, error) // a read for each open
	write func([]byte) (int, error)
	path  uint64
	once  sync.Once
}

func (f *flow) Stat() (proto.Dir, error) {
	f.once.Do(func() { f.path = srv9p.NewPath() })
	return proto.Dir{Qid: proto.Qid{Path: f.path}, Mode: f.perm, Name: f.name,
		Uid: srv9p.Owner, Gid: srv9p.Owner, Muid: srv9p.Owner}, nil
}

func (f *flow) WStat(proto.Dir) error { return nil } // truncation, times: nothing to do

func (f *flow) Open(_ context.Context, mode uint8) (srv9p.Handle, error) {
	m := mode & 3
	if m != proto.OWRITE && f.read == nil && f.open == nil || (m == proto.OWRITE || m == proto.ORDWR) && f.write == nil {
		return nil, srv9p.ErrPerm
	}
	h := &flowHandle{f, f.read}
	if f.open != nil {
		h.read = f.open()
	}
	return h, nil
}

type flowHandle struct {
	f    *flow
	read func(context.Context, []byte) (int, error)
}

func (*flowHandle) IsStream() {}
func (h *flowHandle) Read(ctx context.Context, p []byte, _ int64) (int, error) {
	return h.read(ctx, p)
}
func (h *flowHandle) Write(_ context.Context, p []byte, _ int64) (int, error) { return h.f.write(p) }
func (*flowHandle) Close() error                                              { return nil }

// overlay is a directory with some files of ours in front.
type overlay struct {
	*srv9p.StaticDir           // ours
	base             *ufs.Node // the rest; nil: nothing
}

func over(name string, base srv9p.Node, kids []srv9p.Node) srv9p.Node {
	d := srv9p.NewDir(name, 0555, kids...)
	b, ok := base.(*ufs.Node)
	if !ok || b == nil {
		return d
	}
	return &overlay{d, b}
}

func (o *overlay) Walk(name string) (srv9p.Node, error) {
	if n, err := o.StaticDir.Walk(name); err == nil {
		return n, nil
	}
	return o.base.Walk(name)
}

func (o *overlay) List() ([]srv9p.Node, error) {
	l, _ := o.StaticDir.List()
	have := map[string]bool{}
	for _, n := range l {
		if d, err := n.Stat(); err == nil {
			have[d.Name] = true
		}
	}
	rest, err := o.base.List()
	for _, n := range rest {
		if d, err := n.Stat(); err == nil && !have[d.Name] {
			l = append(l, n)
		}
	}
	return l, err
}

func (o *overlay) Create(name string, perm uint32, mode uint8) (srv9p.Node, srv9p.Handle, error) {
	return o.base.Create(name, perm, mode)
}

// envDir is /env with rcpu's two variables, and what the other side adds.
type envDir struct {
	t    *terminal
	path uint64
}

func (d *envDir) Stat() (proto.Dir, error) {
	return proto.Dir{Qid: proto.Qid{Type: proto.QTDIR, Path: d.path}, Mode: proto.DMDIR | 0700, Name: "env",
		Uid: srv9p.Owner, Gid: srv9p.Owner, Muid: srv9p.Owner}, nil
}

func (d *envDir) Walk(name string) (srv9p.Node, error) {
	d.t.mu.Lock()
	defer d.t.mu.Unlock()
	if _, ok := d.t.env[name]; !ok {
		return nil, srv9p.ErrNotFound
	}
	return &envVar{d.t, name, srv9p.NewPath()}, nil
}

func (d *envDir) List() ([]srv9p.Node, error) {
	d.t.mu.Lock()
	defer d.t.mu.Unlock()
	var l []srv9p.Node
	for k := range d.t.env {
		l = append(l, &envVar{d.t, k, srv9p.NewPath()})
	}
	return l, nil
}

func (d *envDir) Create(name string, perm uint32, _ uint8) (srv9p.Node, srv9p.Handle, error) {
	d.t.mu.Lock()
	defer d.t.mu.Unlock()
	if perm&proto.DMDIR != 0 || len(d.t.env) > 1000 {
		return nil, nil, srv9p.ErrPerm
	}
	d.t.env[name] = ""
	v := &envVar{d.t, name, srv9p.NewPath()}
	return v, &envHandle{v}, nil
}

type envVar struct {
	t    *terminal
	name string
	path uint64
}

func (v *envVar) Stat() (proto.Dir, error) {
	v.t.mu.Lock()
	defer v.t.mu.Unlock()
	return proto.Dir{Qid: proto.Qid{Path: v.path}, Mode: 0600, Name: v.name, Length: uint64(len(v.t.env[v.name])),
		Uid: srv9p.Owner, Gid: srv9p.Owner, Muid: srv9p.Owner}, nil
}

func (v *envVar) WStat(proto.Dir) error { return nil }

func (v *envVar) Remove() error {
	v.t.mu.Lock()
	defer v.t.mu.Unlock()
	delete(v.t.env, v.name)
	return nil
}

func (v *envVar) Open(_ context.Context, mode uint8) (srv9p.Handle, error) {
	v.t.mu.Lock()
	defer v.t.mu.Unlock()
	if mode&proto.OTRUNC != 0 {
		v.t.env[v.name] = ""
	}
	if v.name == "rstatus" && mode&3 == proto.OWRITE {
		v.t.done = true
	}
	return &envHandle{v}, nil
}

type envHandle struct{ v *envVar }

func (h *envHandle) Read(_ context.Context, p []byte, off int64) (int, error) {
	h.v.t.mu.Lock()
	defer h.v.t.mu.Unlock()
	s := h.v.t.env[h.v.name]
	if off >= int64(len(s)) {
		return 0, nil
	}
	return copy(p, s[off:]), nil
}

func (h *envHandle) Write(_ context.Context, p []byte, off int64) (int, error) {
	h.v.t.mu.Lock()
	defer h.v.t.mu.Unlock()
	s := h.v.t.env[h.v.name]
	if off > int64(len(s)) || off+int64(len(p)) > 1<<20 {
		return 0, srv9p.ErrPerm
	}
	h.v.t.env[h.v.name] = s[:off] + string(p)
	return len(p), nil
}

func (h *envHandle) Close() error { return nil }
