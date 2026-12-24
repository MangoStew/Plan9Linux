package main

// Imports over ssh: the host is ssh!host or ssh!host!port, where host may be
// user@host. The system's ssh logs in, by the user's keys and known_hosts, and
// runs "p9 exportfs tree" there, which serves 9P on its standard input and
// output. No port of ours is open there and none of our cryptography is used;
// who may log in is sshd's to say, and so is what they get: the exports file
// is for net.go's listener only.
//
// ssh has no terminal here (an import that was lost is made again when
// nobody is looking), so it can't ask anything: a key or an agent it is, and
// a host that is already known.

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	sshPrefix = "ssh!"
	sshTime   = 25 * time.Second // to log in, start p9 there and get its first answer
)

// sshArgs is ssh's command line to have prog (default p9) export tree.
func sshArgs(host, user, prog, tree string) ([]string, error) {
	h, port, _ := strings.Cut(strings.TrimPrefix(host, sshPrefix), "!")
	if h == "" || h[0] == '-' || strings.ContainsAny(h, " \t\n\x00/") {
		return nil, fmt.Errorf("bad address %q (want ssh!host or ssh!host!port)", host)
	}
	if !strings.HasPrefix(tree, "/") || strings.ContainsAny(tree, "\n\x00") {
		return nil, fmt.Errorf("bad tree %q", tree)
	}
	args := []string{"-T", "-a", "-x", "-o", "BatchMode=yes", "-o", "ConnectTimeout=10",
		"-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=2",
		"-o", "ClearAllForwardings=yes", "-o", "ControlMaster=no"}
	if port != "" {
		if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
			return nil, fmt.Errorf("bad port %q", port)
		}
		args = append(args, "-p", port)
	}
	if user != "" {
		args = append(args, "-l", user)
	}
	if prog == "" {
		prog = "p9"
	}
	return append(args, "--", h, prog+" exportfs '"+strings.ReplaceAll(tree, "'", `'\''`)+"'"), nil
}

// sshConn is the standard input and output of an ssh.
type sshConn struct {
	net.Conn
	host   string
	cmd    *exec.Cmd
	errs   tail
	exited chan bool
	once   sync.Once
}

// tail keeps the end of what is written to it.
type tail struct {
	mu sync.Mutex
	b  []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if n := len(t.b) - 4096; n > 0 {
		t.b = append(t.b[:0], t.b[n:]...)
	}
	return len(p), nil
}

// last is the last line that says something.
func (t *tail) last() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	l := bytes.Split(bytes.TrimSpace(t.b), []byte("\n"))
	return strings.TrimSpace(string(l[len(l)-1]))
}

// dialSSH starts ssh; whether it gets there shows when 9P starts on it.
// agent is the caller's SSH_AUTH_SOCK: p9d may be older than the agent.
func dialSSH(host, user, prog, tree, agent string) (net.Conn, error) {
	args, err := sshArgs(host, user, prog, tree)
	if err != nil {
		return nil, err
	}
	conn, peer, err := socketpair("ssh")
	if err != nil {
		return nil, err
	}
	pf := os.NewFile(uintptr(peer), "ssh")
	defer pf.Close()
	s := &sshConn{Conn: conn, host: args[len(args)-2], exited: make(chan bool)}
	s.cmd = exec.Command("ssh", args...)
	s.cmd.Stdin, s.cmd.Stdout, s.cmd.Stderr = pf, pf, &s.errs
	s.cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} // no terminal, and not its signals
	s.cmd.WaitDelay = 2 * time.Second
	if agent != "" {
		s.cmd.Env = append(os.Environ(), "SSH_AUTH_SOCK="+agent)
	}
	if err := s.cmd.Start(); err != nil {
		conn.Close()
		return nil, err
	}
	go func() {
		s.cmd.Wait()
		close(s.exited)
	}()
	return s, nil
}

// Close ends ssh too: by itself, as its input ends, or else by force.
func (s *sshConn) Close() error {
	err := s.Conn.Close()
	s.once.Do(func() {
		go func() {
			select {
			case <-s.exited:
			case <-time.After(3 * time.Second):
				s.cmd.Process.Kill()
			}
		}()
	})
	return err
}

// why is what ssh, or p9 over there, had to say about err.
func (s *sshConn) why(err error) error {
	select {
	case <-s.exited:
	case <-time.After(time.Second):
	}
	if m := s.errs.last(); m != "" {
		return fmt.Errorf("ssh %s: %s", s.host, m)
	}
	if errors.Is(err, os.ErrDeadlineExceeded) {
		return fmt.Errorf("ssh %s: no answer", s.host)
	}
	return fmt.Errorf("ssh %s: %v (does its shell print something at login?)", s.host, err)
}
