package main

// Namespace operations: bind, mount, unmount, ns, newns.
//
// Plain binds are Linux bind mounts. Unions (bind -a/-b, mount -a/-b) are
// served by p9d from directory fds this process opens in its own
// namespace, and mounted by p9mountd over the target. Every change builds
// a new union (copy-on-write), so a namespace copied by rfork never sees
// its child's changes. Our mounts are labelled in mountinfo:
// "p9!/srv/net" for a 9P mount, "p9union!N" for union N.

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"plan9linux/9p/internal/fdmsg"
	"plan9linux/9p/internal/mountapi"
)

const (
	labelMount = "p9!"
	labelUnion = "p9union!"
	srvMember  = "mount!" // member path prefix: member came from mount -a

	oPath = 0x200000 // O_PATH (not in package syscall)
)

func mountdSock() string { return envOr("P9MOUNTD", "/run/p9mountd.sock") }

func ctlSock() string {
	if s := os.Getenv("P9CTL"); s != "" {
		return s
	}
	if _, err := os.Stat("/srv/p9d"); err != nil && srvDir() != "" { // not in a namespace
		return filepath.Join(srvDir(), "p9d")
	}
	return "/srv/p9d"
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func absClean(p string) (string, error) {
	a, err := filepath.Abs(p)
	return filepath.Clean(a), err
}

type flags struct{ a, b, c bool }

// parseFlags reads Plan 9 style clustered options (-a, -bc, -C...).
func parseFlags(args []string) (flags, []string, error) {
	var f flags
	for len(args) > 0 && strings.HasPrefix(args[0], "-") && len(args[0]) > 1 {
		for _, ch := range args[0][1:] {
			switch ch {
			case 'a':
				f.a = true
			case 'b':
				f.b = true
			case 'c':
				f.c = true
			case 'C': // cache: meaningless here
			default:
				return f, nil, fmt.Errorf("unknown option -%c", ch)
			}
		}
		args = args[1:]
	}
	if f.a && f.b {
		return f, nil, errors.New("-a and -b are exclusive")
	}
	return f, args, nil
}

// ---- talking to the daemons ----

func dialFd(path string) (int, error) {
	c, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return -1, err
	}
	defer c.Close()
	f, err := c.File()
	if err != nil {
		return -1, err
	}
	defer f.Close()
	return fdmsg.Dup(int(f.Fd()))
}

// kernelMount has p9mountd turn a 9P connection into a detached mount.
func kernelMount(fd9p int, label, spec string) (int, error) {
	c, err := fdmsg.Dial(mountdSock())
	if err != nil {
		return -1, fmt.Errorf("p9mountd: %w", err)
	}
	defer c.Close()
	if err := fdmsg.Send(c, map[string]string{"label": label, "spec": spec}, fd9p); err != nil {
		return -1, err
	}
	var rep fdmsg.Reply
	fds, err := fdmsg.Recv(c, &rep)
	if err != nil {
		return -1, fmt.Errorf("p9mountd: %w", err)
	}
	if rep.Err != "" || len(fds) != 1 {
		fdmsg.Close(fds)
		return -1, fmt.Errorf("p9mountd: %s", rep.Err)
	}
	return fds[0], nil
}

// viaP9d returns a connection p9mountd accepts for the service at fd (which
// it closes): fd itself if p9d serves it, else p9d's relay of it.
func viaP9d(fd int) (int, error) {
	peer, err := syscall.GetsockoptUcred(fd, syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	if err != nil {
		return fd, nil // p9mountd will say what is wrong
	}
	c, err := fdmsg.Dial(ctlSock())
	if err != nil {
		return fd, nil
	}
	p9d, err := fdmsg.PeerCred(c)
	c.Close()
	if err != nil || p9d.Pid == peer.Pid {
		return fd, nil
	}
	_, out, err := ctl(map[string]any{"op": "serve"}, []int{fd})
	syscall.Close(fd)
	if err != nil {
		return -1, err
	}
	if len(out) != 1 {
		fdmsg.Close(out)
		return -1, errors.New("p9d sent no connection")
	}
	return out[0], nil
}

type member struct {
	Path   string  `json:"path"`
	Create bool    `json:"create,omitempty"`
	Fd     *int    `json:"fd,omitempty"`
	From   *[2]int `json:"from,omitempty"`
}

type ctlReply struct {
	Err     string   `json:"err,omitempty"`
	ID      int      `json:"id,omitempty"`
	Members []member `json:"members,omitempty"`
}

func ctl(req any, fds []int) (ctlReply, []int, error) {
	var rep ctlReply
	c, err := fdmsg.Dial(ctlSock())
	if err != nil {
		return rep, nil, fmt.Errorf("p9d: %w (is p9d running and /srv bound?)", err)
	}
	defer c.Close()
	if err := fdmsg.Send(c, req, fds...); err != nil {
		return rep, nil, err
	}
	out, err := fdmsg.Recv(c, &rep)
	if err != nil {
		return rep, nil, err
	}
	if rep.Err != "" {
		fdmsg.Close(out)
		return rep, nil, fmt.Errorf("p9d: %s", rep.Err)
	}
	return rep, out, nil
}

func describe(id int) ([]member, error) {
	rep, _, err := ctl(map[string]any{"op": "describe", "id": id}, nil)
	return rep.Members, err
}

// unionAt returns the id of the p9 union visible at mount point mp.
func unionAt(mp string) (int, bool) {
	top := topMount(mp)
	if top == nil || top.FSType != "9p" || !strings.HasPrefix(top.Source, labelUnion) {
		return 0, false
	}
	id, err := strconv.Atoi(strings.TrimPrefix(top.Source, labelUnion))
	return id, err == nil
}

// baseMembers describes what is at old now: the members of its union
// (referenced, not reopened: they may be covered), or old itself.
func baseMembers(old string) (ms []member, fds []int, union bool, err error) {
	if id, ok := unionAt(old); ok {
		cur, err := describe(id)
		if err != nil {
			return nil, nil, false, err
		}
		for i, m := range cur {
			ms = append(ms, member{Path: m.Path, Create: m.Create, From: &[2]int{id, i}})
		}
		return ms, nil, true, nil
	}
	fd, err := syscall.Open(old, oPath|syscall.O_DIRECTORY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, false, fmt.Errorf("%s: %w", old, err)
	}
	zero := 0
	return []member{{Path: old, Fd: &zero}}, []int{fd}, false, nil
}

// installUnion builds a union from members and mounts it on old,
// replacing the union currently there if replace is set.
func installUnion(old string, ms []member, fds []int, replace bool) error {
	rep, out, err := ctl(map[string]any{"op": "union", "name": filepath.Base(old), "members": ms}, fds)
	if err != nil {
		return err
	}
	if len(out) != 1 {
		fdmsg.Close(out)
		return errors.New("p9d sent no union connection")
	}
	mfd, err := kernelMount(out[0], labelUnion+strconv.Itoa(rep.ID), "")
	syscall.Close(out[0])
	if err != nil {
		return err
	}
	defer syscall.Close(mfd)
	if replace { // the new union holds its own references to the members
		if err := syscall.Unmount(old, syscall.MNT_DETACH); err != nil {
			return fmt.Errorf("unmount old union: %w", err)
		}
	}
	return mountapi.MoveMount(mfd, old)
}

// addMember puts m before or after the current contents of old.
func addMember(old string, m member, mfd int, f flags) error {
	base, fds, wasUnion, err := baseMembers(old)
	if err != nil {
		return err
	}
	defer fdmsg.Close(fds)
	idx := len(fds)
	m.Fd = &idx
	fds = append(fds, mfd)
	var ms []member
	if f.b {
		ms = append([]member{m}, base...)
	} else {
		ms = append(base, m)
	}
	return installUnion(old, ms, fds, wasUnion)
}

// ---- commands ----

func bindCmd(args []string) error {
	f, args, err := parseFlags(args)
	if err != nil || len(args) != 2 {
		return fmt.Errorf("usage: bind [-abcC] new old%s", errSuffix(err))
	}
	newp, err1 := absClean(args[0])
	old, err2 := absClean(args[1])
	if err := errors.Join(err1, err2); err != nil {
		return err
	}
	if !f.a && !f.b {
		if err := syscall.Mount(newp, old, "", syscall.MS_BIND|syscall.MS_REC, ""); err != nil {
			return fmt.Errorf("bind %s %s: %w", newp, old, err)
		}
		logBind(newp, old)
		return nil
	}
	nfd, err := syscall.Open(newp, oPath|syscall.O_DIRECTORY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("%s: %w", newp, err)
	}
	defer syscall.Close(nfd)
	return addMember(old, member{Path: newp, Create: f.c}, nfd, f)
}

func mountCmd(args []string) error {
	f, args, err := parseFlags(args)
	if err != nil || len(args) < 2 || len(args) > 3 {
		return fmt.Errorf("usage: mount [-abcC] srvfile old [spec]%s", errSuffix(err))
	}
	srv, err1 := absClean(args[0])
	old, err2 := absClean(args[1])
	if err := errors.Join(err1, err2); err != nil {
		return err
	}
	spec := ""
	if len(args) == 3 {
		spec = args[2]
	}
	fd, err := dialFd(srv)
	if err != nil {
		return fmt.Errorf("%s: %w", srv, err)
	}
	if fd, err = viaP9d(fd); err != nil {
		return fmt.Errorf("%s: %w", srv, err)
	}
	mfd, err := kernelMount(fd, labelMount+srv, spec)
	syscall.Close(fd)
	if err != nil {
		return err
	}
	defer syscall.Close(mfd)
	if !f.a && !f.b {
		return mountapi.MoveMount(mfd, old)
	}
	return addMember(old, member{Path: srvMember + srv, Create: f.c}, mfd, f)
}

func unmountCmd(args []string) error {
	if len(args) < 1 || len(args) > 2 {
		return errors.New("usage: unmount [new | host!tree] old")
	}
	old, err := absClean(args[len(args)-1])
	if err != nil {
		return err
	}
	if len(args) == 1 {
		if err := syscall.Unmount(old, syscall.MNT_DETACH); err != nil {
			return fmt.Errorf("unmount %s: %w", old, err)
		}
		unlogBind("", old)
		return nil
	}
	newp, err := absClean(args[0])
	if err != nil {
		return err
	}
	id, ok := unionAt(old)
	if !ok { // a plain bind of new on old?
		if loggedBinds()[old] == newp {
			if err := syscall.Unmount(old, syscall.MNT_DETACH); err != nil {
				return err
			}
			unlogBind(newp, old)
			return nil
		}
		if m := topMount(old); m != nil && m.FSType == "9p" && m.Source == labelImport+args[0] {
			return syscall.Unmount(old, syscall.MNT_DETACH)
		}
		return fmt.Errorf("unmount: %s is not bound on %s", newp, old)
	}
	cur, err := describe(id)
	if err != nil {
		return err
	}
	var keep []member
	found := false
	for i, m := range cur {
		if m.Path == newp || m.Path == srvMember+newp || m.Path == importMember+args[0] {
			found = true
			continue
		}
		keep = append(keep, member{Path: m.Path, Create: m.Create, From: &[2]int{id, i}})
	}
	if !found {
		return fmt.Errorf("unmount: %s is not in the union on %s", newp, old)
	}
	if len(keep) == 0 {
		return syscall.Unmount(old, syscall.MNT_DETACH)
	}
	return installUnion(old, keep, nil, true)
}

func errSuffix(err error) string {
	if err != nil {
		return " (" + err.Error() + ")"
	}
	return ""
}

// ---- the bind log (plain binds are indistinguishable in mountinfo) ----

func logBind(newp, old string) {
	f, err := os.OpenFile(nsLog, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		return // not inside an rfork namespace
	}
	defer f.Close()
	fmt.Fprintf(f, "%s\t%s\n", newp, old)
}

// loggedBinds maps mount point -> latest new bound there.
func loggedBinds() map[string]string {
	m := map[string]string{}
	f, err := os.Open(nsLog)
	if err != nil {
		return m
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if n, o, ok := strings.Cut(sc.Text(), "\t"); ok {
			m[o] = n
		}
	}
	return m
}

func unlogBind(newp, old string) {
	b, err := os.ReadFile(nsLog)
	if err != nil {
		return
	}
	var keep []string
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		n, o, ok := strings.Cut(l, "\t")
		if !ok || (o == old && (newp == "" || n == newp)) {
			continue
		}
		keep = append(keep, l)
	}
	out := strings.Join(keep, "\n")
	if out != "" {
		out += "\n"
	}
	os.WriteFile(nsLog, []byte(out), 0600)
}

// ns prints the namespace as commands that would rebuild it (Plan 9 ns(1)
// style), in mount order. Shown: 9P mounts, unions, and plain binds made
// with bind; the copies of host directories that rfork makes are not.
func nsCmd(args []string) error {
	ms, err := mounts()
	if err != nil {
		return err
	}
	binds := loggedBinds()
	q := func(s string) string {
		if strings.ContainsAny(s, " \t'") {
			return "'" + strings.ReplaceAll(s, "'", "''") + "'"
		}
		return s
	}
	for _, m := range ms {
		switch {
		case m.FSType == "9p" && strings.HasPrefix(m.Source, labelMount):
			fmt.Printf("mount %s %s\n", q(strings.TrimPrefix(m.Source, labelMount)), q(m.Point))
		case m.FSType == "9p" && strings.HasPrefix(m.Source, labelImport):
			h, t := hostTree(strings.TrimPrefix(m.Source, labelImport))
			fmt.Printf("import %s %s %s\n", q(h), q(t), q(m.Point))
		case m.FSType == "9p" && strings.HasPrefix(m.Source, labelUnion):
			id, _ := strconv.Atoi(strings.TrimPrefix(m.Source, labelUnion))
			mem, err := describe(id)
			if err != nil {
				fmt.Printf("# union %s: %v\n", q(m.Point), err)
				continue
			}
			for i, mb := range mem {
				opt := "-a"
				if i == 0 {
					opt = ""
				}
				if mb.Create {
					opt = strings.TrimSpace(opt + " -c")
					if i > 0 {
						opt = "-ac"
					}
				}
				cmd, src := "bind", mb.Path
				if s, ok := strings.CutPrefix(mb.Path, srvMember); ok {
					cmd, src = "mount", s
				}
				if s, ok := strings.CutPrefix(mb.Path, importMember); ok {
					h, t := hostTree(s)
					fmt.Println(strings.Join(strings.Fields("import "+opt+" "+q(h)+" "+q(t)+" "+q(m.Point)), " "))
					continue
				}
				if i == 0 && cmd == "bind" && src == m.Point {
					continue // the directory's own contents
				}
				fmt.Println(strings.Join(strings.Fields(cmd+" "+opt+" "+q(src)+" "+q(m.Point)), " "))
			}
		default:
			if n, ok := binds[m.Point]; ok {
				fmt.Printf("bind %s %s\n", q(n), q(m.Point))
			}
		}
	}
	return nil
}
