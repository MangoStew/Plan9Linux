package main

// exportfs [-r] tree: serve a tree of this machine by 9P on the standard input
// and output. import runs it by ssh (9p/p9d/ssh.go). The tree is a directory, or
// one that p9d or p9wm posts: /net, /dev, /proc, /sd, /res, /srv/NAME, or
// what is below. It checks nobody: whoever runs it is this user already. To
// let a key do only this, in ~/.ssh/authorized_keys:
//
//	restrict,command="p9 exportfs -r /home/glenda/pub" ssh-ed25519 AAAA...

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"plan9linux/9p/client9p"
	"plan9linux/9p/dev/export"
	"plan9linux/9p/dev/remote"
	"plan9linux/9p/srv9p"
)

type stdio struct{}

func (stdio) Read(p []byte) (int, error)  { return os.Stdin.Read(p) }
func (stdio) Write(p []byte) (int, error) { return os.Stdout.Write(p) }
func (stdio) Close() error                { return errors.Join(os.Stdin.Close(), os.Stdout.Close()) }

// service is the socket that has tree, and what of tree is below its root;
// "" if tree is a directory's.
func service(tree string) (name, below string) {
	first, rest, _ := strings.Cut(strings.TrimPrefix(tree, "/"), "/")
	switch first {
	case "net", "dev", "proc", "sd", "res":
		return first, rest
	case "srv":
		name, below, _ = strings.Cut(rest, "/")
	}
	return name, below
}

// dialService connects to a socket of the user's session. A login by ssh
// often doesn't know where that is: then it is where p9run or p9d put it.
func dialService(name string) (net.Conn, error) {
	uid := strconv.Itoa(os.Getuid())
	dirs := []string{srvDir()}
	if os.Getenv("P9SRV") == "" {
		dirs = append(dirs, "/run/user/"+uid+"/p9/srv", "/tmp/xdg-"+uid+"/p9/srv")
	}
	for _, d := range dirs {
		var st syscall.Stat_t // in /tmp anyone can make one
		if d == "" || syscall.Stat(d, &st) != nil || int(st.Uid) != os.Getuid() {
			continue
		}
		if c, err := net.Dial("unix", filepath.Join(d, name)); err == nil {
			return c, nil
		}
	}
	return nil, fmt.Errorf("no service %s here (is p9d running?)", name)
}

func exportfsCmd(args []string) error {
	ro := len(args) > 0 && args[0] == "-r"
	if ro {
		args = args[1:]
	}
	if len(args) != 1 || !strings.HasPrefix(args[0], "/") {
		return errors.New("usage: exportfs [-r] tree")
	}
	tree := path.Clean(args[0])
	name, below := service(tree)
	if name == "p9d" {
		return errors.New("/srv/p9d isn't 9P")
	}
	if name == "" {
		dir, c, err := export.Dir(tree)
		if err != nil {
			return err
		}
		defer c.Close()
		serveStdio(ro, func(string, string) (srv9p.Node, error) { return dir, nil })
		return nil
	}
	c, err := dialService(name)
	if err != nil {
		return err
	}
	if below == "" && !ro { // its 9P is what is wanted, as it is
		done := make(chan bool, 2)
		go func() { io.Copy(c, os.Stdin); done <- true }()
		go func() { io.Copy(os.Stdout, c); done <- true }()
		<-done
		return nil
	}
	up, err := client9p.Dial(c)
	if err != nil {
		return err
	}
	defer up.Close()
	serveStdio(ro, func(uname, spec string) (srv9p.Node, error) {
		f, err := up.Attach(uname, spec)
		if err != nil {
			return nil, err
		}
		var n srv9p.Node = remote.New(f)
		for _, e := range strings.Split(below, "/") {
			if e == "" {
				continue
			}
			d, ok := n.(srv9p.Dir)
			if !ok {
				return nil, srv9p.ErrNotDir
			}
			if n, err = d.Walk(e); err != nil {
				return nil, err
			}
		}
		return n, nil
	})
	return nil
}

func serveStdio(ro bool, attach func(uname, spec string) (srv9p.Node, error)) {
	s := &srv9p.Server{Attach: func(uname, spec string) (srv9p.Node, error) {
		n, err := attach(uname, spec)
		if err == nil && ro {
			n = export.ReadOnly(n)
		}
		return n, err
	}}
	s.ServeConn(stdio{})
}
