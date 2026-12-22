package main

// What rcpu and rexport ask for. Both have us use the client's tree instead
// of serving ours: its connection carries 9P with the client as the server.
//
// rcpu's script mounts that tree on /mnt/term and runs a command (or a shell)
// with the files there as its input and output:
//
//	fd/10, fd/11, fd/12   the client's descriptors 0, 1, 2
//	dev/cons              its terminal
//	mnt/cpunote/data      interrupts, as text: "interrupt", "hangup"
//	env/rstatus           we write how the command ended
//	env/rfailed           there until we remove it
//
// Our own p9 rcpu has two more, for a real terminal over there:
//
//	dev/p9term            "TERM rows columns", then again at each change
//	dev/consctl           rawon
//
// The command runs as the user p9d runs as, so this is off unless exports
// has a cpu line.

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"plan9linux/client9p"
	"plan9linux/dev/remote"
	"plan9linux/internal/rcscript"
	"plan9linux/internal/tlspsk"
	"plan9linux/proto"
	"plan9linux/srv9p"
)

// may reports whether exports gives user the power, and logs it.
func (n *network) may(from, user, power, what string) bool {
	r, err := n.allowed(user, power)
	if err == nil && r.readonly {
		err = srv9p.ErrPerm
	}
	if err != nil {
		log.Printf("%s: %s: %s: %v", from, user, what, err)
		return false
	}
	log.Printf("%s: %s: %s", from, user, what)
	return true
}

// file is an open file of the client's, read and written in order.
type file struct {
	f   *client9p.Fid
	off int64
}

func (f *file) Read(p []byte) (int, error) {
	n, err := f.f.ReadAt(context.Background(), p, f.off)
	if err == nil && n == 0 {
		return 0, io.EOF
	}
	f.off += int64(n)
	return n, err
}

func (f *file) Write(p []byte) (int, error) {
	for done := 0; done < len(p); {
		n, err := f.f.WriteAt(context.Background(), p[done:], f.off)
		if err == nil && n <= 0 {
			err = io.ErrShortWrite
		}
		if err != nil {
			return done, err
		}
		done, f.off = done+n, f.off+int64(n)
	}
	return len(p), nil
}

func openAt(root *client9p.Fid, name string, mode uint8) (*file, error) {
	f, err := root.OpenPath(context.Background(), name, mode)
	if err != nil {
		return nil, err
	}
	return &file{f: f}, nil
}

func put(root *client9p.Fid, name, text string) error {
	f, err := openAt(root, name, proto.OWRITE|proto.OTRUNC)
	if err != nil {
		return err
	}
	defer f.f.Clunk()
	_, err = f.Write([]byte(text))
	return err
}

// postTree serves the tree of c as srv/name; undo ends that.
func (n *network) postTree(c *client9p.Conn, name string) (undo func(), err error) {
	p := filepath.Join(n.srv, name)
	l, err := srv9p.Listen("unix!" + p)
	if err != nil {
		return nil, err
	}
	os.Chmod(p, 0600)
	s := &srv9p.Server{Log: n.log, Attach: func(uname, aname string) (srv9p.Node, error) {
		root, err := c.Attach(uname, aname)
		if err != nil {
			return nil, err
		}
		return remote.New(root), nil
	}}
	go s.Serve(l)
	return func() { l.Close(); os.Remove(p) }, nil
}

// waitEnd returns when c is lost. It asks now and then: nobody else may.
func waitEnd(c *client9p.Conn) {
	for c.Err() == nil {
		time.Sleep(200 * time.Millisecond)
	}
}

// ---- rexport ----

func (n *network) post(t *tlspsk.Conn, from, user string, s *rcscript.Script) {
	defer t.Close()
	name, cmd := s.Var("sname"), s.Vars["cmd"]
	what := "rexport as " + strconv.Quote(name)
	if !n.may(from, user, "post", what) || len(cmd) > 0 && !n.may(from, user, "cpu", what+", then a command") {
		return
	}
	var err error
	switch {
	case s.Var("mtpt") != "":
		err = errors.New("no namespace to mount in: use -s, then mount /srv/NAME")
	case name == "" || name[0] == '.' || strings.ContainsAny(name, "/\x00!") || len(name) > 64:
		err = errors.New("bad name")
	default:
		if _, e := os.Lstat(filepath.Join(n.srv, name)); e == nil {
			err = errors.New("there is a service of that name")
		}
	}
	var c *client9p.Conn
	if err == nil {
		c, err = start9p(t)
	}
	var undo func()
	if err == nil {
		undo, err = n.postTree(c, name)
	}
	if err != nil {
		log.Printf("%s: %s: %s: %v", from, user, what, err)
		return
	}
	defer undo()
	if len(cmd) > 0 {
		c := n.inside(shellCmd(cmd), "", "")
		c.Env = append(c.Env, "service=import")
		if err := c.Start(); err != nil {
			log.Printf("%s: %v", what, err)
		} else {
			go c.Wait()
		}
	}
	waitEnd(c)
	log.Printf("%s: %s: %s: done", from, user, what)
}

// ---- rcpu ----

// shellCmd is what a login shell is given, as rcpu's script does with rc:
// one word is a command line, more are a command and its arguments.
func shellCmd(cmd []string) []string {
	sh := os.Getenv("SHELL")
	if sh == "" {
		sh = "/bin/sh"
	}
	switch len(cmd) {
	case 0:
		return []string{sh, "-l"}
	case 1:
		return []string{sh, "-lc", cmd[0]}
	}
	q := make([]string, len(cmd))
	for i, w := range cmd {
		q[i] = "'" + strings.ReplaceAll(w, "'", `'\''`) + "'"
	}
	return []string{sh, "-lc", strings.Join(q, " ")}
}

// inside makes a command that runs in a new namespace, with srv/name mounted
// on /mnt/term, in dir. Without p9mountd it runs all the same.
func (n *network) inside(argv []string, name, dir string) *exec.Cmd {
	p9 := "p9"
	if exe, err := os.Executable(); err == nil {
		if p := filepath.Join(filepath.Dir(exe), "p9"); syscall.Access(p, 1) == nil {
			p9 = p
		}
	}
	const script = `p9=$1 name=$2 dir=$3; shift 3
[ -z "$name" ] || "$p9" mount "/srv/$name" /mnt/term || echo "rcpu: nothing on /mnt/term" >&2
if [ -d /mnt/term/wm ] && [ -e /mnt/term/wm/winid ]; then "$p9" bind /mnt/term/wm /wm; fi
[ -z "$dir" ] || cd "$dir" 2>/dev/null || echo "can't change directory: $dir" >&2
unset p9 name dir
exec "$@"`
	args := append([]string{"rfork", "sh", "-c", script, "sh", p9, name, dir}, argv...)
	c := exec.Command(p9, args...)
	c.Dir = os.Getenv("HOME")
	for _, e := range os.Environ() {
		switch k, _, _ := strings.Cut(e, "="); k {
		case "TERM", "service", "winid", "wsysid", "WINDOWID", "COLORTERM", "P9NS": // our terminal's, not the client's
		default:
			c.Env = append(c.Env, e)
		}
	}
	c.Env = append(c.Env, "P9SRV="+n.srv)
	return c
}

var (
	cpuMu sync.Mutex
	cpuN  int
)

func (n *network) cpu(t *tlspsk.Conn, from, user string, s *rcscript.Script) {
	defer t.Close()
	what := "rcpu"
	if cmd := s.Vars["cmd"]; len(cmd) > 0 {
		what += fmt.Sprintf(" %q", cmd)
	}
	allowed := n.may(from, user, "cpu", what)
	c, err := start9p(t)
	if err != nil {
		log.Printf("%s: %s: %v", from, what, err)
		return
	}
	defer c.Close()
	root, err := c.Attach(user, "")
	if err != nil {
		log.Printf("%s: %s: %v", from, what, err)
		return
	}
	code, err := 1, errors.New("permission denied (no cpu line in exports)")
	if allowed {
		code, err = n.run(c, root, s)
	}
	if err != nil {
		log.Printf("%s: %s: %v", from, what, err)
		if f, e := openAt(root, "fd/12", proto.OWRITE); e == nil {
			fmt.Fprintf(f, "rcpu: %v\n", err)
			f.f.Clunk()
		}
	}
	status := ""
	if code != 0 {
		status = strconv.Itoa(code)
	}
	put(root, "env/rstatus", status)
	log.Printf("%s: %s: %s: done", from, user, what)
}

// run runs the script's command and returns its exit code.
func (n *network) run(c *client9p.Conn, root *client9p.Fid, s *rcscript.Script) (int, error) {
	if f, err := root.Walk("env/rfailed"); err == nil {
		f.Remove()
	}
	cpuMu.Lock()
	cpuN++
	name := fmt.Sprintf("cpu.%d.%d", os.Getpid(), cpuN)
	cpuMu.Unlock()
	undo, err := n.postTree(c, name)
	if err != nil {
		return 1, err
	}
	defer undo()

	stdin, err := openAt(root, "fd/10", proto.OREAD)
	if err != nil {
		return 1, fmt.Errorf("no input: %v", err)
	}
	stdout, err := openAt(root, "fd/11", proto.OWRITE)
	if err != nil {
		return 1, fmt.Errorf("no output: %v", err)
	}
	stderr, err := openAt(root, "fd/12", proto.OWRITE)
	if err != nil {
		stderr = stdout
	}

	cmd := n.inside(shellCmd(s.Vars["cmd"]), name, s.Var("dir"))
	cmd.Env = append(cmd.Env, "service=cpu")
	term, size, _ := termOf(root)
	if term == nil && len(s.Vars["cmd"]) > 0 {
		cmd.Env = append(cmd.Env, "TERM=dumb")
		return n.runPipes(c, root, cmd, stdin, stdout, stderr)
	}

	pty, tty, err := openPty()
	if err != nil {
		return 1, err
	}
	defer pty.Close()
	if term != nil {
		ctl, err := openAt(root, "dev/consctl", proto.OWRITE)
		if err == nil {
			ctl.Write([]byte("rawon"))
			defer ctl.f.Clunk()
		}
		setSize(pty, size)
		cmd.Env = append(cmd.Env, "TERM="+size.term)
		go func() {
			b := make([]byte, 128)
			for {
				k, err := term.f.ReadAt(context.Background(), b, 0)
				if err != nil || k == 0 {
					return
				}
				if z, err := parseSize(string(b[:k])); err == nil {
					setSize(pty, z)
				}
			}
		}()
	} else { // the client's window edits lines and shows them
		plainTty(tty)
		cmd.Env = append(cmd.Env, "TERM=dumb")
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = tty, tty, tty
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	err = cmd.Start()
	tty.Close()
	if err != nil {
		return 1, err
	}
	go func() {
		b := make([]byte, 8192)
		for {
			k, err := stdin.Read(b)
			if k > 0 {
				if _, err := pty.Write(b[:k]); err != nil {
					return
				}
			}
			if err != nil {
				if term == nil && c.Err() == nil {
					pty.Write([]byte{4}) // ^D
				}
				return
			}
		}
	}()
	over := make(chan bool)
	go notes(root, func(note string) {
		if note == "interrupt" {
			pty.Write([]byte{3})
		} else {
			syscall.Kill(cmd.Process.Pid, syscall.SIGHUP)
		}
	})
	go hangup(c, over, func() { pty.Close(); syscall.Kill(-cmd.Process.Pid, syscall.SIGHUP) })
	out := make(chan bool)
	go func() { io.Copy(stdout, pty); close(out) }()
	code := exitCode(cmd.Wait())
	select { // what is left; a background job may keep the tty open
	case <-out:
	case <-time.After(500 * time.Millisecond):
	}
	close(over)
	return code, nil
}

func (n *network) runPipes(c *client9p.Conn, root *client9p.Fid, cmd *exec.Cmd, stdin, stdout, stderr *file) (int, error) {
	in, err := cmd.StdinPipe()
	if err != nil {
		return 1, err
	}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	cmd.WaitDelay = 500 * time.Millisecond
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return 1, err
	}
	go func() { io.Copy(in, stdin); in.Close() }()
	pid := cmd.Process.Pid
	go notes(root, func(note string) {
		sig := syscall.SIGHUP
		if note == "interrupt" {
			sig = syscall.SIGINT
		}
		syscall.Kill(-pid, sig)
	})
	over := make(chan bool)
	go hangup(c, over, func() { syscall.Kill(-pid, syscall.SIGHUP) })
	code := exitCode(cmd.Wait())
	close(over)
	return code, nil
}

// notes calls fn with each note the client sends.
func notes(root *client9p.Fid, fn func(string)) {
	f, err := openAt(root, "mnt/cpunote/data", proto.OREAD)
	if err != nil {
		return
	}
	b := make([]byte, 128)
	for {
		k, err := f.f.ReadAt(context.Background(), b, 0)
		if err != nil || k == 0 {
			return
		}
		fn(string(b[:k]))
	}
}

// hangup calls fn if the client is lost before over is closed.
func hangup(c *client9p.Conn, over chan bool, fn func()) {
	for {
		select {
		case <-over:
			return
		case <-time.After(200 * time.Millisecond):
			if c.Err() != nil {
				fn()
				return
			}
		}
	}
}

func exitCode(err error) int {
	var e *exec.ExitError
	switch {
	case err == nil, errors.Is(err, exec.ErrWaitDelay):
		return 0
	case !errors.As(err, &e):
		return 1
	}
	if ws := e.Sys().(syscall.WaitStatus); ws.Signaled() {
		return 128 + int(ws.Signal())
	}
	return e.ExitCode()
}

// ---- terminals ----

type termSize struct {
	term       string
	rows, cols uint16
}

func parseSize(s string) (z termSize, err error) {
	_, err = fmt.Sscan(s, &z.term, &z.rows, &z.cols)
	for _, r := range z.term {
		if r <= ' ' || r > '~' || r == '/' {
			return z, errors.New("bad terminal name")
		}
	}
	return z, err
}

func termOf(root *client9p.Fid) (*file, termSize, error) {
	f, err := openAt(root, "dev/p9term", proto.OREAD)
	if err != nil {
		return nil, termSize{}, err
	}
	b := make([]byte, 128)
	k, err := f.f.ReadAt(context.Background(), b, 0)
	if err != nil {
		return nil, termSize{}, err
	}
	z, err := parseSize(string(b[:k]))
	if err != nil {
		return nil, z, err
	}
	return f, z, nil
}

func ioctl(f *os.File, req uintptr, p unsafe.Pointer) error {
	c, err := f.SyscallConn()
	if err != nil {
		return err
	}
	var e syscall.Errno
	if err := c.Control(func(fd uintptr) {
		_, _, e = syscall.Syscall(syscall.SYS_IOCTL, fd, req, uintptr(p))
	}); err != nil {
		return err
	}
	if e != 0 {
		return e
	}
	return nil
}

func openPty() (pty, tty *os.File, err error) {
	pty, err = os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, err
	}
	var n, unlock int32
	if err = ioctl(pty, syscall.TIOCSPTLCK, unsafe.Pointer(&unlock)); err == nil {
		err = ioctl(pty, syscall.TIOCGPTN, unsafe.Pointer(&n))
	}
	if err == nil {
		tty, err = os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|syscall.O_NOCTTY, 0)
	}
	if err != nil {
		pty.Close()
		return nil, nil, err
	}
	return pty, tty, nil
}

func setSize(pty *os.File, z termSize) {
	var b [8]byte
	binary.NativeEndian.PutUint16(b[0:], z.rows)
	binary.NativeEndian.PutUint16(b[2:], z.cols)
	ioctl(pty, syscall.TIOCSWINSZ, unsafe.Pointer(&b))
}

// plainTty: no echo, no carriage returns.
func plainTty(tty *os.File) {
	var t syscall.Termios
	if ioctl(tty, syscall.TCGETS, unsafe.Pointer(&t)) != nil {
		return
	}
	t.Lflag &^= syscall.ECHO | syscall.ECHOE | syscall.ECHOK | syscall.ECHONL
	t.Oflag &^= syscall.ONLCR
	ioctl(tty, syscall.TCSETS, unsafe.Pointer(&t))
}
