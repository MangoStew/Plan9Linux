package main

// view cmd ...: run cmd with a window's files on /wm; p9wm -ns starts its
// programs so. $wmpass is the attach name for /srv/wsyswin.
//
// With p9view installed setuid root (9p/p9view/p9view.c), cmd is in a mount
// namespace of its own and otherwise as after a login: sudo works. It can't
// bind or mount there, as setuid programs would then see what it likes; p9
// rfork makes a namespace where it can.
//
// Without it, cmd runs under rfork, where setuid programs don't work.
// $P9VIEW is the helper to use, or "none".
//
// p9view gets no environment but $wmpass: it is setuid, and the C library
// would drop some of it (LD_LIBRARY_PATH, TMPDIR) for good. It comes back
// from a file that has no name.

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"unsafe"
)

const sysMemfdCreate = 319 // x86_64

func viewCmd(args []string) error {
	if len(args) > 2 && args[0] == "-env" {
		return viewStage2(args[1], args[2:])
	}
	if len(args) == 0 {
		return errors.New("usage: view cmd [arg ...]")
	}
	if h := viewHelper(); h != "" {
		err := runHelper(h, args) // returns only if it fails
		fmt.Fprintf(os.Stderr, "view: %v; using rfork: no sudo there\n", err)
	}
	return viewRfork(args)
}

// viewHelper finds a p9view that is setuid root; "": none.
func viewHelper() string {
	exe, _ := os.Executable()
	try := []string{filepath.Join(filepath.Dir(exe), "p9view"), "/run/privileged/bin/p9view",
		"/usr/local/bin/p9view", "/usr/bin/p9view"}
	if h := os.Getenv("P9VIEW"); h != "" {
		try = []string{h}
	}
	if mountdSock() != "/run/p9mountd.sock" {
		return "" // p9view asks no other
	}
	if _, err := os.Stat(nsLog); err == nil {
		return "" // under rfork
	}
	for _, p := range try {
		var st syscall.Stat_t
		if syscall.Stat(p, &st) == nil && st.Uid == 0 && st.Mode&syscall.S_ISUID != 0 && st.Mode&syscall.S_IFMT == syscall.S_IFREG {
			return p
		}
	}
	return ""
}

func runHelper(helper string, args []string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	fd, err := dialFd(filepath.Join(srvDir(), "wsyswin"))
	if err != nil {
		return err
	}
	if fd, err = viaP9d(fd); err != nil {
		return err
	}
	defer syscall.Close(fd)
	env, err := envFile(os.Environ())
	if err != nil {
		return err
	}
	defer syscall.Close(env)
	for _, f := range []int{fd, env} { // these two are for it
		if _, _, e := syscall.Syscall(syscall.SYS_FCNTL, uintptr(f), syscall.F_SETFD, 0); e != 0 {
			return e
		}
	}
	argv := append([]string{"p9view", strconv.Itoa(fd), exe, "view", "-env", strconv.Itoa(env)}, args...)
	return fmt.Errorf("%s: %w", helper, syscall.Exec(helper, argv, []string{"wmpass=" + os.Getenv("wmpass")}))
}

func envFile(env []string) (int, error) {
	name, _ := syscall.BytePtrFromString("env")
	r, _, e := syscall.Syscall(sysMemfdCreate, uintptr(unsafe.Pointer(name)), 1, 0) // close on exec
	if e != 0 {
		return -1, fmt.Errorf("memfd_create: %w", e)
	}
	fd := int(r)
	b := []byte(strings.Join(env, "\x00"))
	for n := 0; n < len(b); {
		k, err := syscall.Pwrite(fd, b[n:], int64(n))
		if err != nil {
			syscall.Close(fd)
			return -1, err
		}
		n += k
	}
	return fd, nil
}

// viewStage2 is what p9view runs, as the user again.
func viewStage2(fd string, args []string) error {
	n, err := strconv.Atoi(fd)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(n), "env")
	b, err := io.ReadAll(f)
	f.Close()
	if err != nil {
		return err
	}
	how := os.Getenv("P9VIEW")
	os.Clearenv()
	for _, e := range bytes.Split(b, []byte{0}) {
		if k, v, ok := strings.Cut(string(e), "="); ok {
			os.Setenv(k, v)
		}
	}
	if how != "ok" {
		fmt.Fprintf(os.Stderr, "view: p9view: %s; using rfork: no sudo there\n", how)
		return viewRfork(args)
	}
	os.Unsetenv("wmpass")
	path, err := exec.LookPath(args[0])
	if err != nil {
		return err
	}
	return syscall.Exec(path, args, os.Environ())
}

// viewRfork: a failed mount is reported, and cmd runs without /wm.
func viewRfork(args []string) error {
	return rforkMain(append([]string{"sh", "-c",
		`"$0" mount /srv/wsyswin /wm "$wmpass"; unset wmpass; exec "$@"`, self()}, args...))
}

func self() string {
	if exe, err := os.Executable(); err == nil {
		return exe
	}
	return "p9"
}
