package main

// p9d's control socket (<srv>/p9d, i.e. /srv/p9d inside a namespace).
//
// Union directories: the bind/mount tools open the member directories in
// their own namespace and pass the fds here; p9d serves the union through
// /proc/self/fd/N (an fd keeps the namespace view it was opened in, so p9d
// can read directories it could never reach by path). The 9P connection
// for the union is one end of a socketpair; the tool gets the other end and
// has p9mountd mount it. When the kernel unmounts the union, the connection
// closes and the member fds are released.
//
// Requests (fdmsg JSON + fds):
//   {"op":"union","name":"bin","members":[{"path":"/bin","fd":0},
//        {"path":"/old","from":[3,1],"create":true}]}
//     -> {"id":N} + the 9P socket fd. "fd" indexes the passed fds; "from"
//     reuses member 1 of existing union 3 (so a union can be re-derived
//     without re-opening covered directories).
//   {"op":"serve"} + a socket connected to another 9P server
//     -> a 9P socket fd serving the same tree (9p/dev/remote). p9mountd only
//     mounts what p9d serves; this is how other services (p9wm's wsys) get
//     mounted. Attach names are passed on.
//   {"op":"import","host":...,"user":...,"tree":...}
//     -> a 9P socket fd serving that machine's tree (net.go); if the
//     connection is lost another is made, unless "spec" is true: an attach
//     name can mean something that happens, as wsys's new does. Host
//     ssh!... goes by ssh (ssh.go), with "prog" for p9 there, and "agent"
//   {"op":"connect","host":...,"user":...,"script":...}
//     -> the connection itself, on which p9 serves 9P (rcpu, rexport);
//     host "any" is the least busy one of <conf>/cpus (any.go)
//   {"op":"describe","id":N} -> {"members":[{"path":...,"create":...}]}

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"plan9linux/9p/client9p"
	"plan9linux/9p/dev/remote"
	"plan9linux/9p/dev/ufs"
	"plan9linux/9p/dev/union"
	"plan9linux/9p/internal/fdmsg"
	"plan9linux/9p/srv9p"
)

type memberReq struct {
	Path   string  `json:"path"`
	Create bool    `json:"create,omitempty"`
	Fd     *int    `json:"fd,omitempty"`
	From   *[2]int `json:"from,omitempty"`
}

type ctlReq struct {
	Op      string      `json:"op"`
	ID      int         `json:"id,omitempty"`
	Name    string      `json:"name,omitempty"`
	Members []memberReq `json:"members,omitempty"`

	Host, User, Tree string // import
	Script           string // connect
	Spec             bool   // import
	Prog, Agent      string // import, from ssh!host: p9 there, SSH_AUTH_SOCK here
}

type memberDesc struct {
	Path   string `json:"path"`
	Create bool   `json:"create,omitempty"`
}

type ctlReply struct {
	Err     string       `json:"err,omitempty"`
	ID      int          `json:"id,omitempty"`
	Members []memberDesc `json:"members,omitempty"`
}

type member struct {
	memberDesc
	f *os.File
}

type unions struct {
	mu   sync.Mutex
	next int
	m    map[int][]member
	net  *network
	log  *log.Logger
}

func serveCtl(path string, n *network, lg *log.Logger) error {
	os.Remove(path)
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return err
	}
	os.Chmod(path, 0600)
	u := &unions{m: map[int][]member{}, net: n, log: lg}
	for {
		c, err := l.AcceptUnix()
		if err != nil {
			if !srv9p.AcceptAgain(err) {
				return err
			}
			continue
		}
		go u.serve(c)
	}
}

func (u *unions) serve(c *net.UnixConn) {
	defer c.Close()
	if cred, err := fdmsg.PeerCred(c); err != nil || int(cred.Uid) != os.Getuid() {
		fdmsg.Send(c, ctlReply{Err: "permission denied"})
		return
	}
	for {
		var req ctlReq
		fds, err := fdmsg.Recv(c, &req)
		if err != nil {
			return
		}
		rep, out := u.handle(&req, fds)
		fdmsg.Close(fds)
		fdmsg.Send(c, rep, out...)
		fdmsg.Close(out)
	}
}

func (u *unions) handle(req *ctlReq, fds []int) (ctlReply, []int) {
	switch req.Op {
	case "describe":
		u.mu.Lock()
		ms, ok := u.m[req.ID]
		u.mu.Unlock()
		if !ok {
			return ctlReply{Err: fmt.Sprintf("no union %d", req.ID)}, nil
		}
		rep := ctlReply{ID: req.ID}
		for _, m := range ms {
			rep.Members = append(rep.Members, m.memberDesc)
		}
		return rep, nil
	case "union":
		id, fd, err := u.create(req, fds)
		if err != nil {
			return ctlReply{Err: err.Error()}, nil
		}
		return ctlReply{ID: id}, []int{fd}
	case "serve":
		if len(fds) != 1 {
			return ctlReply{Err: "serve needs one fd"}, nil
		}
		fd, err := relay(fds[0], u.log)
		if err != nil {
			return ctlReply{Err: err.Error()}, nil
		}
		return ctlReply{}, []int{fd}
	}
	if req.Op == "import" {
		r := *req
		dial := func() (net.Conn, error) {
			if strings.HasPrefix(r.Host, sshPrefix) {
				return dialSSH(r.Host, r.User, r.Prog, r.Tree, r.Agent)
			}
			return u.net.dial(r.Host, r.User, r.Tree)
		}
		conn, err := dial()
		if err != nil {
			return ctlReply{Err: err.Error()}, nil
		}
		var again func() (net.Conn, error)
		if !req.Spec {
			again = func() (net.Conn, error) {
				c, err := dial()
				log.Printf("import %s!%s: connecting again: %v", r.Host, r.Tree, cmp.Or(err, errOK))
				return c, err
			}
		}
		fd, err := relayConn(conn, again, u.log)
		if err != nil {
			return ctlReply{Err: err.Error()}, nil
		}
		return ctlReply{}, []int{fd}
	}
	if req.Op == "connect" {
		var conn net.Conn
		var err error
		done := func() {}
		if req.Host == "any" {
			conn, done, err = u.net.connectAny(req.User, req.Script)
		} else {
			conn, err = u.net.connect(req.Host, req.User, req.Script)
		}
		if err != nil {
			return ctlReply{Err: err.Error()}, nil
		}
		ours, peer, err := socketpair("connect")
		if err != nil {
			conn.Close()
			done()
			return ctlReply{Err: err.Error()}, nil
		}
		go func() {
			join(ours, conn)
			done()
		}()
		return ctlReply{}, []int{peer}
	}
	return ctlReply{Err: "unknown op " + strconv.Quote(req.Op)}, nil
}

var errOK = errors.New("done")

// join passes bytes between a and b until either ends.
func join(a, b net.Conn) {
	done := make(chan bool, 2)
	pass := func(to, from net.Conn) {
		io.Copy(to, from)
		done <- true
	}
	go pass(a, b)
	go pass(b, a)
	<-done
	a.Close()
	b.Close()
}

// relay serves the tree of the 9P server at the other end of fd, until
// the socket it returns is closed.
func relay(fd int, lg *log.Logger) (int, error) {
	upc, err := connOf(fd)
	if err != nil {
		return -1, err
	}
	return relayConn(upc, nil, lg)
}

func connOf(fd int) (net.Conn, error) {
	nfd, err := fdmsg.Dup(fd)
	if err != nil {
		return nil, err
	}
	uf := os.NewFile(uintptr(nfd), "upstream")
	defer uf.Close()
	return net.FileConn(uf)
}

// start9p starts a 9P client on c.
func start9p(c net.Conn) (*client9p.Conn, error) {
	wait := 5 * time.Second // for the Tversion
	s, _ := c.(*sshConn)
	if s != nil {
		wait = sshTime
	}
	c.SetDeadline(time.Now().Add(wait))
	up, err := client9p.Dial(c)
	if err != nil && s != nil {
		err = s.why(err)
		c.Close()
		return nil, err
	}
	if err != nil {
		c.Close()
		return nil, fmt.Errorf("9P service: %v", err)
	}
	c.SetDeadline(time.Time{})
	return up, nil
}

// relayConn is relay for a connection, which it takes over. again (or nil)
// makes another when it is lost.
func relayConn(upc net.Conn, again func() (net.Conn, error), lg *log.Logger) (int, error) {
	first, err := start9p(upc)
	if err != nil {
		return -1, err
	}
	up := remote.NewLink(first, nil)
	if again != nil {
		up.Dial = func() (*client9p.Conn, error) {
			c, err := again()
			if err != nil {
				return nil, err
			}
			return start9p(c)
		}
	}
	conn, peer, err := socketpair("relay")
	if err != nil {
		up.Close()
		return -1, err
	}
	s := &srv9p.Server{Log: lg, Attach: func(uname, aname string) (srv9p.Node, error) {
		return up.Attach(uname, aname)
	}}
	go func() {
		s.ServeConn(conn) // returns when the mount goes away
		up.Close()
	}()
	return peer, nil
}

// socketpair returns our end as a net.Conn and the other as an fd.
func socketpair(name string) (net.Conn, int, error) {
	pair, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, -1, err
	}
	// Close through the *os.File: closing the raw fd instead would leave the
	// File's finalizer to close that number again later, by then possibly
	// reused by a member directory (found by test/step2-ns.sh).
	pf := os.NewFile(uintptr(pair[0]), name)
	conn, err := net.FileConn(pf) // dups the fd
	pf.Close()
	if err != nil {
		syscall.Close(pair[1])
		return nil, -1, err
	}
	return conn, pair[1], nil
}

func (u *unions) create(req *ctlReq, fds []int) (int, int, error) {
	if len(req.Members) == 0 {
		return 0, -1, errors.New("union needs members")
	}
	var ms []member
	fail := func(err error) (int, int, error) {
		for _, m := range ms {
			m.f.Close()
		}
		return 0, -1, err
	}
	for _, mr := range req.Members {
		var fd int
		var err error
		switch {
		case mr.Fd != nil && *mr.Fd >= 0 && *mr.Fd < len(fds):
			fd, err = fdmsg.Dup(fds[*mr.Fd])
		case mr.From != nil:
			u.mu.Lock()
			src, ok := u.m[mr.From[0]]
			u.mu.Unlock()
			if !ok || mr.From[1] < 0 || mr.From[1] >= len(src) {
				return fail(fmt.Errorf("no member %d of union %d", mr.From[1], mr.From[0]))
			}
			fd, err = fdmsg.Dup(int(src[mr.From[1]].f.Fd()))
		default:
			return fail(errors.New("member needs fd or from"))
		}
		if err != nil {
			return fail(err)
		}
		ms = append(ms, member{memberDesc{mr.Path, mr.Create}, os.NewFile(uintptr(fd), mr.Path)})
	}

	var members []union.Member
	for _, m := range ms {
		d, err := ufs.New(fmt.Sprintf("/proc/self/fd/%d", m.f.Fd()))
		if err != nil {
			return fail(fmt.Errorf("%s: %v", m.Path, err))
		}
		members = append(members, union.Member{Dir: d, Create: m.Create})
	}
	name := req.Name
	if name == "" {
		name = "union"
	}
	root := union.New(name, members...)

	conn, peer, err := socketpair("union")
	if err != nil {
		return fail(err)
	}

	u.mu.Lock()
	u.next++
	id := u.next
	u.m[id] = ms
	u.mu.Unlock()

	s := &srv9p.Server{Attach: func(_, _ string) (srv9p.Node, error) { return root, nil }, Log: u.log}
	go func() {
		s.ServeConn(conn) // returns when the mount goes away
		u.mu.Lock()
		delete(u.m, id)
		u.mu.Unlock()
		for _, m := range ms {
			m.f.Close()
		}
		log.Printf("union %d released", id)
	}()
	log.Printf("union %d: %d members", id, len(ms))
	return id, peer, nil
}
