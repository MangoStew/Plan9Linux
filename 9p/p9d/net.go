package main

// Other machines: importing their trees and exporting ours, by the protocol
// of 9front's rimport (rcpu's port, 17019):
//
//	p9any/dp9ik, then TLS with the secret from it as pre-shared key
//	client: the length of an rc script, a newline, the script
//	server: runs it, its standard input and output the connection
//
// rimport's script starts exportfs on a tree, which then serves 9P; rcpu's
// and rexport's mount the client's (cpu.go). We send the same ones, and take
// only those (rcscript): no other machine's script is run.
//
// <conf>/keys: see dp9ik.ReadKeys. The first key is what the server runs as.
// <conf>/exports: what may be had by whom; what isn't there is refused.
//
//	# tree       access  users (* is any that authenticates)
//	/net         rw      glenda
//	/srv/wsyswin rw      glenda
//	~/pub        ro      *
//	/dev         rw      glenda     (sound, camera, screen: 9p/dev/media)
//	/proc        ro      glenda     (processes; rw: stop and kill them)
//	/sd          ro      glenda     (disks)
//	/res         ro      glenda     (how much of what is here, and how busy)
//	cpu          rw      glenda     (may run commands: rcpu)
//	post         rw      glenda     (may post services in /srv: rexport)
//
// The last six aren't part of "/": each needs its own line.
//
// A tree is /net (p9d's), /srv/NAME (a 9P service there) or a directory; a
// client may ask for what is below it, too. Both files are read anew for
// each connection.

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"plan9linux/9p/client9p"
	"plan9linux/9p/dev/export"
	"plan9linux/9p/dev/remote"
	"plan9linux/9p/internal/dp9ik"
	"plan9linux/9p/internal/rcscript"
	"plan9linux/9p/internal/tlspsk"
	"plan9linux/9p/srv9p"
)

const (
	rcpuPort  = "17019"
	setupTime = 20 * time.Second // to authenticate and send the script
	maxSetup  = 32               // connections doing so at a time
)

type network struct {
	conf    string // directory
	srv     string // directory
	devices map[string]srv9p.Node
	log     *log.Logger
	any     machines // any.go
}

// address takes host, host!port or tcp!host!port.
func address(s string) (string, error) {
	f := strings.Split(s, "!")
	if f[0] == "ssh" {
		return "", errors.New("ssh! is for import")
	}
	if len(f) == 3 && (f[0] == "tcp" || f[0] == "net") {
		f = f[1:]
	}
	if len(f) == 1 {
		f = append(f, rcpuPort)
	}
	if len(f) != 2 || f[1] == "" {
		return "", fmt.Errorf("bad address %q (want host, host!port or tcp!host!port)", s)
	}
	if f[0] == "*" {
		f[0] = ""
	}
	return net.JoinHostPort(f[0], f[1]), nil
}

// ---- import ----

// alive finds out about a dead network or machine in half a minute, also
// while nothing is asked: a reader may wait for hours.
var alive = net.KeepAliveConfig{Enable: true, Idle: 15 * time.Second, Interval: 5 * time.Second, Count: 3}

func keepAlive(c net.Conn) {
	const tcpUserTimeout = 18
	if t, ok := c.(*net.TCPConn); ok {
		t.SetKeepAliveConfig(alive)
		if r, err := t.SyscallConn(); err == nil {
			r.Control(func(fd uintptr) {
				syscall.SetsockoptInt(int(fd), syscall.IPPROTO_TCP, tcpUserTimeout, 30000)
			})
		}
	}
}

// dial returns a 9P connection to tree on host.
func (n *network) dial(host, user, tree string) (net.Conn, error) {
	if !strings.HasPrefix(tree, "/") || strings.ContainsAny(tree, "\n\x00") {
		return nil, fmt.Errorf("bad tree %q", tree)
	}
	return n.connect(host, user, rcscript.Import(tree))
}

// connect returns a connection to host once it has script.
func (n *network) connect(host, user, script string) (net.Conn, error) {
	addr, err := address(host)
	if err != nil {
		return nil, err
	}
	keys, err := dp9ik.ReadKeys(filepath.Join(n.conf, "keys"))
	if err != nil {
		return nil, err
	}
	c, err := net.DialTimeout("tcp", addr, setupTime)
	if err != nil {
		return nil, err
	}
	keepAlive(c)
	c.SetDeadline(time.Now().Add(setupTime))
	s, err := dp9ik.Client(c, keys, user)
	if err != nil {
		c.Close()
		return nil, fmt.Errorf("%s: %w", host, err)
	}
	t, err := tlspsk.Client(c, s.Secret)
	if err != nil {
		c.Close()
		return nil, fmt.Errorf("%s: %w", host, err)
	}
	if _, err := fmt.Fprintf(t, "%7d\n%s", len(script), script); err != nil {
		t.Close()
		return nil, err
	}
	c.SetDeadline(time.Time{})
	return t, nil
}

// ---- export ----

func (n *network) listen(addr string) (net.Listener, error) {
	a, err := address(addr)
	if err != nil {
		return nil, err
	}
	keys, err := dp9ik.ReadKeys(filepath.Join(n.conf, "keys"))
	if err != nil {
		return nil, err
	}
	if len(keys) == 0 {
		return nil, fmt.Errorf("%s/keys: no dp9ik key to run as", n.conf)
	}
	return net.Listen("tcp", a)
}

func (n *network) serve(l net.Listener) error {
	slots := make(chan bool, maxSetup)
	for {
		c, err := l.Accept()
		if err != nil {
			if !srv9p.AcceptAgain(err) {
				return err
			}
			continue
		}
		select {
		case slots <- true:
		default: // full: the ones there time out soon
			c.Close()
			continue
		}
		go func() {
			from := c.RemoteAddr()
			c.SetDeadline(time.Now().Add(setupTime))
			keepAlive(c)
			t, user, script, err := n.accept(c)
			if err != nil {
				log.Printf("%s: %v", from, err)
				time.Sleep(time.Second) // one guess a second for each slot
				c.Close()
				<-slots
				return
			}
			<-slots
			c.SetDeadline(time.Time{})
			switch script.Kind {
			case rcscript.KImport:
				n.export(t, from.String(), user, path.Clean(script.Var("tree")))
			case rcscript.KCPU:
				n.cpu(t, from.String(), user, script)
			case rcscript.KExport:
				n.post(t, from.String(), user, script)
			}
		}()
	}
}

// accept authenticates the client and reads what it wants.
func (n *network) accept(c net.Conn) (t *tlspsk.Conn, user string, s9 *rcscript.Script, err error) {
	keys, err := dp9ik.ReadKeys(filepath.Join(n.conf, "keys"))
	if err != nil {
		return nil, "", nil, err
	}
	if len(keys) == 0 {
		return nil, "", nil, errors.New("no key")
	}
	s, err := dp9ik.Server(c, keys[0])
	if err != nil {
		return nil, "", nil, err
	}
	if t, err = tlspsk.Server(c, s.Secret); err != nil {
		return nil, "", nil, err
	}
	script, err := readScript(t)
	if err == nil {
		s9, err = rcscript.Read(script)
	}
	if err == nil && s9.Kind == rcscript.KImport {
		_, err = exportTree(script)
	}
	if err != nil {
		t.Close()
		return nil, "", nil, fmt.Errorf("%s: %w", s.User, err)
	}
	return t, s.User, s9, nil
}

func readScript(r io.Reader) (string, error) {
	var line []byte
	for b := make([]byte, 1); ; line = append(line, b[0]) { // not beyond it
		if _, err := io.ReadFull(r, b); err != nil {
			return "", err
		}
		if b[0] == '\n' {
			break
		}
		if len(line) > 20 {
			return "", errors.New("no script")
		}
	}
	size, err := strconv.Atoi(strings.TrimSpace(string(line)))
	if err != nil || size < 0 || size > 1<<16 {
		return "", errors.New("bad script length")
	}
	b := make([]byte, size)
	_, err = io.ReadFull(r, b)
	return string(b), err
}

// exportTree is the tree that rimport's script exports.
func exportTree(script string) (string, error) {
	s, err := rcscript.Read(script)
	if err != nil {
		return "", err
	}
	tree := s.Var("tree")
	if s.Kind != rcscript.KImport || !strings.HasPrefix(tree, "/") {
		return "", errors.New("asks for something other than a tree")
	}
	return path.Clean(tree), nil
}

type rule struct {
	tree     string
	readonly bool
}

// Powers are not trees but things that only a line of their own allows.
var powers = map[string]bool{"cpu": true, "post": true}

// apart: a line for something above tree doesn't include it.
func apart(tree string) string {
	for _, d := range []string{"/dev", "/proc", "/sd", "/res"} {
		if tree == d || strings.HasPrefix(tree, d+"/") {
			return d
		}
	}
	return ""
}

// allowed finds the rule that lets user have tree: the longest that does.
func (n *network) allowed(user, tree string) (rule, error) {
	f, err := os.Open(filepath.Join(n.conf, "exports"))
	if err != nil {
		return rule{}, err
	}
	defer f.Close()
	var best rule
	sc := bufio.NewScanner(f)
	for ln := 1; sc.Scan(); ln++ {
		w, err := dp9ik.Fields(sc.Text())
		if err == nil && (len(w) == 0 || strings.HasPrefix(w[0], "#")) {
			continue
		}
		if err != nil || len(w) < 3 || w[1] != "ro" && w[1] != "rw" {
			return rule{}, fmt.Errorf("exports:%d: want: tree ro|rw user...", ln) // refuse all
		}
		t := w[0]
		if t == "~" || strings.HasPrefix(t, "~/") {
			t = os.Getenv("HOME") + t[1:]
		}
		if powers[t] || powers[tree] {
			if t != tree {
				continue
			}
		} else if !strings.HasPrefix(t, "/") {
			return rule{}, fmt.Errorf("exports:%d: %s: not from /", ln, t)
		}
		t = path.Clean(t)
		if d := apart(tree); d != "" && t != d && !strings.HasPrefix(t, d+"/") {
			continue
		}
		if t != tree && t != "/" && !strings.HasPrefix(tree, t+"/") || len(t) <= len(best.tree) {
			continue
		}
		for _, u := range w[2:] {
			if u == user || u == "*" {
				best = rule{t, w[1] == "ro"}
			}
		}
	}
	if err := sc.Err(); err != nil {
		return rule{}, err
	}
	if best.tree == "" {
		return rule{}, srv9p.ErrPerm
	}
	return best, nil
}

// export serves tree to user on t. Refusals are answers to the attach, as
// exportfs gives them, so the user over there sees why.
func (n *network) export(t *tlspsk.Conn, from, user, tree string) {
	var mu sync.Mutex // guards the next three: attaches may come together
	var closers []io.Closer
	var service *client9p.Conn // made once, and so is dir
	var dir srv9p.Node
	r, err := n.allowed(user, tree)
	if err != nil {
		log.Printf("%s: %s: %s: %v", from, user, tree, err)
		if err != srv9p.ErrPerm {
			err = errors.New("exports file is bad") // details are for the log
		}
	} else {
		log.Printf("%s: %s: %s", from, user, tree)
	}
	s := &srv9p.Server{Log: n.log, Attach: func(_, spec string) (srv9p.Node, error) {
		if err != nil {
			return nil, err
		}
		mu.Lock()
		defer mu.Unlock()
		var root srv9p.Node
		base := r.tree
		first, name, _ := strings.Cut(strings.TrimPrefix(tree, "/"), "/")
		name, _, _ = strings.Cut(name, "/")
		switch {
		case n.devices[first] != nil:
			root, base = n.devices[first], "/"+first
		case first == "srv" && name != "":
			// p9d's own control socket is there too: not 9P, and not for
			// others; and so are the trees of rcpu's clients
			if name == "p9d" || strings.HasPrefix(name, "cpu.") {
				return nil, srv9p.ErrPerm
			}
			if service == nil {
				c, err := net.Dial("unix", filepath.Join(n.srv, name))
				if err != nil {
					return nil, srv9p.ErrNotFound
				}
				c.SetDeadline(time.Now().Add(5 * time.Second))
				if service, err = client9p.Dial(c); err != nil {
					c.Close()
					return nil, err
				}
				c.SetDeadline(time.Time{})
				closers = append(closers, service)
			}
			f, err := service.Attach(user, spec)
			if err != nil {
				return nil, err
			}
			root, base = remote.New(f), "/srv/"+name
		default:
			if dir == nil {
				d, c, err := export.Dir(base)
				if err != nil {
					return nil, err
				}
				dir, closers = d, append(closers, c)
			}
			root = dir
		}
		undo := func() {}
		if d, ok := root.(srv9p.Detacher); ok {
			undo = d.Detach
		}
		if r.readonly {
			root = export.ReadOnly(root)
		}
		for _, e := range strings.Split(strings.TrimPrefix(tree, base), "/") {
			if e == "" {
				continue
			}
			d, ok := root.(srv9p.Dir)
			if !ok {
				undo()
				return nil, srv9p.ErrNotDir
			}
			var err error
			if root, err = d.Walk(e); err != nil {
				undo()
				return nil, err
			}
		}
		return root, nil
	}}
	s.ServeConn(t)
	for _, c := range closers {
		c.Close()
	}
	log.Printf("%s: %s: %s: done", from, user, tree)
}
