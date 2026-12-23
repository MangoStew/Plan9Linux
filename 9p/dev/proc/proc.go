// Package proc is Plan 9's proc(3) for this user's Linux processes: N/args,
// ctl, fd, note, noteid, notepg, status, text. It is meant for programs
// (and machines) that know Plan 9's files; a Linux /proc must stay where
// Linux programs look for it, so mount this elsewhere.
//
// A process group is a note group. A note becomes the signal closest to it,
// so what else its text says is lost.
package proc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"plan9linux/dev/ufs"
	"plan9linux/proto"
	"plan9linux/srv9p"
)

const (
	sysPidfdSignal = 424 // the same numbers on every architecture
	sysPidfdOpen   = 434
	hz             = 100 // USER_HZ
)

type root struct{ path uint64 }

func New() srv9p.Node { return &root{srv9p.NewPath()} }

func (r *root) Stat() (proto.Dir, error) {
	return proto.Dir{Qid: proto.Qid{Type: proto.QTDIR, Path: r.path}, Mode: proto.DMDIR | 0555, Name: "proc",
		Uid: srv9p.Owner, Gid: srv9p.Owner, Muid: srv9p.Owner}, nil
}

func ours(pid int) bool {
	fi, err := os.Stat(fmt.Sprintf("/proc/%d", pid))
	return err == nil && int(fi.Sys().(*syscall.Stat_t).Uid) == os.Getuid()
}

func (r *root) Walk(name string) (srv9p.Node, error) {
	pid, err := strconv.Atoi(name)
	if err != nil || pid <= 0 || strconv.Itoa(pid) != name || !ours(pid) {
		return nil, srv9p.ErrNotFound
	}
	return &dir{pid}, nil
}

func (r *root) List() ([]srv9p.Node, error) {
	ents, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	var l []srv9p.Node
	for _, e := range ents {
		if pid, err := strconv.Atoi(e.Name()); err == nil && ours(pid) {
			l = append(l, &dir{pid})
		}
	}
	return l, nil
}

// dir is a process's directory; qid paths are made of the pid.
type dir struct{ pid int }

type file struct {
	pid, n int
	files  // of the table
}

type files struct {
	name string
	perm uint32
	get  func(pid int) (string, error)
	put  func(p pidfd, m string) error
}

var table = []files{
	{"args", 0400, args, nil},
	{"ctl", 0200, nil, ctl},
	{"fd", 0400, fds, nil},
	{"note", 0200, nil, func(p pidfd, m string) error { return note(p, m, false) }},
	{"noteid", 0400, func(pid int) (string, error) {
		s, err := stat(pid)
		if err != nil {
			return "", err
		}
		return s.f[2], nil
	}, nil},
	{"notepg", 0200, nil, func(p pidfd, m string) error { return note(p, m, true) }},
	{"status", 0444, status, nil},
	{"text", 0400, nil, nil}, // see Open
}

const base = 0x70 << 56 // 'p', as in #p

func (d *dir) Stat() (proto.Dir, error) {
	if !ours(d.pid) {
		return proto.Dir{}, errGone
	}
	return proto.Dir{Qid: proto.Qid{Type: proto.QTDIR, Path: base | uint64(d.pid)<<8}, Mode: proto.DMDIR | 0555,
		Name: strconv.Itoa(d.pid), Uid: srv9p.Owner, Gid: srv9p.Owner, Muid: srv9p.Owner}, nil
}

func (d *dir) List() ([]srv9p.Node, error) {
	var l []srv9p.Node
	for i := range table {
		l = append(l, &file{d.pid, i + 1, table[i]})
	}
	return l, nil
}

func (d *dir) Walk(name string) (srv9p.Node, error) {
	for i := range table {
		if table[i].name == name {
			return &file{d.pid, i + 1, table[i]}, nil
		}
	}
	return nil, srv9p.ErrNotFound
}

func (f *file) Stat() (proto.Dir, error) {
	return proto.Dir{Qid: proto.Qid{Path: base | uint64(f.pid)<<8 | uint64(f.n)}, Mode: f.perm, Name: f.name,
		Uid: srv9p.Owner, Gid: srv9p.Owner, Muid: srv9p.Owner}, nil
}

func (f *file) WStat(proto.Dir) error { return nil }

func (f *file) Open(ctx context.Context, mode uint8) (srv9p.Handle, error) {
	if !ours(f.pid) {
		return nil, errGone
	}
	if f.name == "text" {
		n, err := ufs.New(fmt.Sprintf("/proc/%d/exe", f.pid))
		if err != nil {
			return nil, err
		}
		if mode&3 != proto.OREAD && mode&3 != proto.OEXEC {
			return nil, srv9p.ErrPerm
		}
		return n.Open(ctx, mode)
	}
	t := &srv9p.TextFile{Name: f.name, Perm: f.perm}
	if f.get != nil {
		t.Get = func() (string, error) { return f.get(f.pid) }
	}
	if f.put != nil {
		// the process at the time of the open is meant, whatever gets its
		// number later
		p, err := openPid(f.pid)
		if err != nil {
			return nil, err
		}
		t.Put = func(m string) error {
			if err := p.signal(0); err != nil {
				return errGone
			}
			return f.put(p, strings.TrimRight(m, "\n"))
		}
		h, err := t.Open(ctx, mode)
		if err != nil {
			syscall.Close(p.fd)
			return nil, err
		}
		return &held{h, p}, nil
	}
	return t.Open(ctx, mode)
}

type held struct {
	srv9p.Handle
	p pidfd
}

func (h *held) Close() error { syscall.Close(h.p.fd); return h.Handle.Close() }

var errGone = errors.New("process does not exist")

type pidfd struct{ fd, pid int }

func openPid(pid int) (pidfd, error) {
	fd, _, e := syscall.Syscall(sysPidfdOpen, uintptr(pid), 0, 0)
	if e != 0 {
		return pidfd{}, errGone
	}
	return pidfd{int(fd), pid}, nil // close-on-exec already
}

func (p pidfd) signal(s syscall.Signal) error {
	if _, _, e := syscall.Syscall6(sysPidfdSignal, uintptr(p.fd), uintptr(s), 0, 0, 0, 0); e != 0 {
		return e
	}
	return nil
}

func ctl(p pidfd, m string) error {
	s := map[string]syscall.Signal{"kill": syscall.SIGKILL, "stop": syscall.SIGSTOP, "start": syscall.SIGCONT}[m]
	if s == 0 {
		return errors.New("bad process control request")
	}
	if err := p.signal(s); err != nil || m != "stop" {
		return err
	}
	for range 200 { // as on Plan 9, done when it is
		if st, err := stat(p.pid); err != nil || strings.Contains("TtZX", st.f[0]) {
			return err
		}
		time.Sleep(5 * time.Millisecond)
	}
	return errors.New("still running")
}

func note(p pidfd, m string, group bool) error {
	s := syscall.SIGTERM
	switch {
	case m == "":
		return errors.New("bad note")
	case strings.HasPrefix(m, "interrupt"):
		s = syscall.SIGINT
	case strings.HasPrefix(m, "hangup"):
		s = syscall.SIGHUP
	case strings.HasPrefix(m, "alarm"):
		s = syscall.SIGALRM
	case strings.HasPrefix(m, "sys: write on closed pipe"):
		s = syscall.SIGPIPE
	}
	if !group {
		return p.signal(s)
	}
	pg, err := syscall.Getpgid(p.pid)
	if err != nil {
		return errGone
	}
	if pg == syscall.Getpgrp() { // p9d would go with it
		return errors.New("p9d's own note group")
	}
	return syscall.Kill(-pg, s)
}

func args(pid int) (string, error) {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if err != nil {
		return "", errGone
	}
	if len(b) == 0 { // a kernel thread or zombie, or in the middle of exec
		return "", nil
	}
	var q []string
	for _, a := range strings.Split(strings.TrimRight(string(b), "\x00"), "\x00") {
		if a == "" || strings.ContainsAny(a, " \t\n'") {
			a = "'" + strings.ReplaceAll(a, "'", "''") + "'"
		}
		q = append(q, a)
	}
	return strings.Join(q, " "), nil
}

type pstat struct {
	name string
	f    []string // from the state on, field 3 of proc(5)
}

func stat(pid int) (pstat, error) {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	s := string(b)
	i, j := strings.IndexByte(s, '('), strings.LastIndexByte(s, ')')
	if err != nil || i < 0 || j < i {
		return pstat{}, errGone
	}
	f := strings.Fields(s[j+1:])
	if len(f) < 22 {
		return pstat{}, errGone
	}
	return pstat{s[i+1 : j], f}, nil
}

var states = map[string]string{"R": "Running", "S": "Wakeme", "D": "Wakeme", "T": "Stopped", "t": "Stopped",
	"Z": "Moribund", "X": "Dead", "I": "Wakeme"}

// status is proc(3)'s twelve fields.
func status(pid int) (string, error) {
	s, err := stat(pid)
	if err != nil {
		return "", err
	}
	num := func(i int) int64 { n, _ := strconv.ParseInt(s.f[i-3], 10, 64); return n } // proc(5)'s numbers
	ms := func(i int) int64 { return num(i) * 1000 / hz }
	var up float64
	if b, err := os.ReadFile("/proc/uptime"); err == nil {
		fmt.Sscan(string(b), &up)
	}
	real := int64(up*1000) - ms(22)
	state := states[s.f[0]]
	if state == "" {
		state = "Unknown"
	}
	name := strings.Map(func(r rune) rune {
		if r <= ' ' {
			return '_' // the fields are told apart by spaces
		}
		return r
	}, s.name)
	if name == "" {
		name = "_"
	}
	mem := num(24) * int64(os.Getpagesize()) / 1024
	pri := 10 - num(19)/2 // 0..20, 10 is normal
	return fmt.Sprintf("%-27.27s %-27.27s %-11.11s %11d %11d %11d %11d %11d %11d %11d %11d %11d ",
		name, srv9p.Owner, state, ms(14), ms(15), max(0, real), ms(16), ms(17), 0, mem, pri, pri), nil
}

// fds: the current directory, then one line for each open file.
func fds(pid int) (string, error) {
	p := fmt.Sprintf("/proc/%d/", pid)
	cwd, err := os.Readlink(p + "cwd")
	if err != nil {
		return "", errGone
	}
	ents, err := os.ReadDir(p + "fd")
	if err != nil {
		return "", errGone
	}
	var b strings.Builder
	b.WriteString(cwd + "\n")
	for _, e := range ents {
		name, err := os.Readlink(filepath.Join(p, "fd", e.Name()))
		if err != nil {
			continue
		}
		var off, fl int64
		info, _ := os.ReadFile(p + "fdinfo/" + e.Name())
		for line := range strings.Lines(string(info)) {
			fmt.Sscanf(line, "pos: %d", &off)
			fmt.Sscanf(line, "flags: %o", &fl)
		}
		var ino, dev uint64
		var st syscall.Stat_t
		if syscall.Stat(filepath.Join(p, "fd", e.Name()), &st) == nil {
			ino, dev = st.Ino, uint64(st.Dev)
		}
		fmt.Fprintf(&b, "%3s %-2s %c %4d (%016x %d %02x) %5d %8d %s\n", e.Name(),
			[]string{"r", "w", "rw", "r"}[fl&3], 'M', dev, ino, 0, 0, 0, off, name)
	}
	return b.String(), nil
}
