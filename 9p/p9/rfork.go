package main

// rfork [cmd ...]: run cmd (default $SHELL) in a new namespace, like Plan 9's
// rfork n: a new user namespace + mount namespace whose root is a copy of
// the current one.
//
// The uid/gid stay the same inside (no fake root). CAP_SYS_ADMIN is raised
// as an *ambient* capability so it survives exec: every process inside can
// bind/mount, as in Plan 9. The capability is scoped to the new user
// namespace: it grants nothing over the host, and the kernel ignores setuid
// bits of files whose owner is not mapped (root isn't), so binding over e.g.
// /etc/passwd cannot be used to gain privilege; no_new_privs is set as well.
// Mounts made inside are not visible outside.
//
// The new root is a tmpfs holding every top-level directory of the current
// root, bound recursively (so mounts like /net and unions are copied, as
// rfork n copies a Plan 9 namespace), symlinks copied. Started from the
// host, it also gets the Plan 9 mount points: empty /net, /n, /wm and
// /mnt/term, and
// /srv bound to the user's p9d srv directory ($P9SRV, default
// $XDG_RUNTIME_DIR/p9/srv, else /tmp/p9-$USER/srv), in place of the host's /srv if it has one.
// /env has a file for each environment variable, private to the namespace;
// Linux programs have their own copies, so a change there is seen by those
// that read the file, and by what "p9 env cmd" runs.
// /.p9ns/log records plain binds for ns and is copied into child namespaces.
//
// Stage 1 clones the namespaces; stage 2 runs inside them (Go cannot run
// code between clone and exec), builds the root, pivot_roots into it and
// execs the command.

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
)

const (
	capSysAdmin    = 21
	prSetNoNewPriv = 38
	stageEnv       = "P9RFORK_STAGE2"
	nsDir          = "/.p9ns"
	nsLog          = nsDir + "/log"
)

var planMounts = []string{"net", "srv", "n", "wm"}

func rforkMain(args []string) error {
	if len(args) == 0 {
		sh := os.Getenv("SHELL")
		if sh == "" {
			sh = "sh"
		}
		args = []string{sh}
	}
	uid, gid := os.Getuid(), os.Getgid()
	cmd := exec.Command("/proc/self/exe", args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.Env = append(os.Environ(), stageEnv+"=1", fmt.Sprintf("P9NS=%d", os.Getpid()))
	if _, err := os.Stat(nsLog); err == nil {
		// Already inside an rfork namespace, where we hold CAP_SYS_ADMIN: a
		// new mount namespace in the same user namespace suffices. A new
		// user namespace would make every inherited mount "locked" (the
		// kernel forbids unmounting what a more privileged namespace
		// mounted), so the child could not replace a union it inherited.
		cmd.SysProcAttr = &syscall.SysProcAttr{
			Cloneflags:  syscall.CLONE_NEWNS,
			AmbientCaps: []uintptr{capSysAdmin},
		}
	} else {
		cmd.SysProcAttr = &syscall.SysProcAttr{
			Cloneflags:                 syscall.CLONE_NEWUSER | syscall.CLONE_NEWNS,
			UidMappings:                []syscall.SysProcIDMap{{ContainerID: uid, HostID: uid, Size: 1}},
			GidMappings:                []syscall.SysProcIDMap{{ContainerID: gid, HostID: gid, Size: 1}},
			GidMappingsEnableSetgroups: false,
			AmbientCaps:                []uintptr{capSysAdmin},
		}
	}
	// We only wait, but who started us knows our pid and not the command's: what
	// it is told by a signal goes on to it. A terminal's ^C and ^\ it has got too.
	sig := make(chan os.Signal, 8)
	signal.Notify(sig, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGUSR1, syscall.SIGUSR2, syscall.SIGINT, syscall.SIGQUIT)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() {
		for s := range sig {
			if s != syscall.SIGINT && s != syscall.SIGQUIT {
				cmd.Process.Signal(s)
			}
		}
	}()
	if err := cmd.Wait(); err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			if st, ok := ee.Sys().(syscall.WaitStatus); ok && st.Signaled() {
				os.Exit(128 + int(st.Signal())) // as a shell says it
			}
			os.Exit(ee.ExitCode())
		}
		return err
	}
	return nil
}

func srvDir() string {
	if d := os.Getenv("P9SRV"); d != "" {
		return d
	}
	if d := os.Getenv("XDG_RUNTIME_DIR"); d != "" {
		return filepath.Join(d, "p9", "srv")
	}
	// p9d's own fallback. Anyone can make a directory in /tmp first: it has
	// to be ours.
	d := filepath.Join(os.TempDir(), "p9-"+os.Getenv("USER"), "srv")
	for _, p := range []string{filepath.Dir(d), d} {
		var st syscall.Stat_t
		if syscall.Lstat(p, &st) != nil || st.Mode&syscall.S_IFMT != syscall.S_IFDIR || int(st.Uid) != os.Getuid() {
			return ""
		}
	}
	return d
}

func stage2(args []string) error {
	cwd, _ := os.Getwd()
	parentLog, err := os.ReadFile(nsLog)
	nested := err == nil
	srv := srvDir()
	if fi, err := os.Stat(srv); err != nil || !fi.IsDir() {
		srv = ""
	}

	if err := syscall.Mount("", "/", "", syscall.MS_REC|syscall.MS_PRIVATE, ""); err != nil {
		return fmt.Errorf("make / private: %w", err)
	}
	stage, err := os.MkdirTemp("", "p9root.")
	if err != nil {
		return err
	}
	if err := syscall.Mount("p9root", stage, "tmpfs", syscall.MS_NOSUID|syscall.MS_NODEV, "mode=0755"); err != nil {
		return fmt.Errorf("tmpfs root: %w", err)
	}

	ents, err := os.ReadDir("/")
	if err != nil {
		return err
	}
	have := map[string]bool{}
	for _, e := range ents {
		name := e.Name()
		if "/"+name == nsDir {
			continue
		}
		if name == "env" && nested {
			continue // a new one, below
		}
		if name == "srv" && !nested && srv != "" {
			continue // the host's own /srv (most distributions have one)
		}
		have[name] = true
		src, dst := "/"+name, filepath.Join(stage, name)
		switch {
		case e.Type()&os.ModeSymlink != 0:
			l, err := os.Readlink(src)
			if err == nil {
				err = os.Symlink(l, dst)
			}
			if err != nil {
				return fmt.Errorf("copy /%s: %w", name, err)
			}
		case e.IsDir():
			if err := os.Mkdir(dst, 0755); err != nil {
				return err
			}
			if name == "mnt" && mntTerm(src, dst) {
				continue
			}
			if err := syscall.Mount(src, dst, "", syscall.MS_BIND|syscall.MS_REC, ""); err != nil {
				return fmt.Errorf("bind /%s: %w", name, err)
			}
		default: // regular or special file at the top level
			f, err := os.Create(dst)
			if err != nil {
				return err
			}
			f.Close()
			if err := syscall.Mount(src, dst, "", syscall.MS_BIND, ""); err != nil {
				return fmt.Errorf("bind /%s: %w", name, err)
			}
		}
	}
	for _, p := range planMounts {
		if have[p] {
			continue // copied from the current namespace
		}
		dst := filepath.Join(stage, p)
		if err := os.Mkdir(dst, 0755); err != nil {
			return err
		}
		if p == "srv" && srv != "" {
			if err := syscall.Mount(srv, dst, "", syscall.MS_BIND, ""); err != nil {
				return fmt.Errorf("bind %s on /srv: %w", srv, err)
			}
		}
	}
	if !have["mnt"] {
		if err := os.MkdirAll(filepath.Join(stage, "mnt/term"), 0755); err != nil {
			return err
		}
	}
	if err := makeEnv(filepath.Join(stage, "env"), have["env"]); err != nil {
		return fmt.Errorf("/env: %w", err)
	}
	if err := os.Mkdir(filepath.Join(stage, nsDir), 0700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(stage, nsLog), parentLog, 0600); err != nil {
		return err
	}

	// pivot_root(".", ".") stacks the old root on the new one; detaching "."
	// removes the old root from this namespace.
	if err := os.Chdir(stage); err != nil {
		return err
	}
	if err := syscall.PivotRoot(".", "."); err != nil {
		return fmt.Errorf("pivot_root: %w", err)
	}
	if err := syscall.Unmount(".", syscall.MNT_DETACH); err != nil {
		return fmt.Errorf("detach old root: %w", err)
	}
	// The recursive bind of /tmp captured the staging mount; drop that copy
	// and remove the staging directory.
	syscall.Unmount(stage, syscall.MNT_DETACH)
	os.Remove(stage)

	if err := os.Chdir(cwd); err != nil {
		os.Chdir("/")
	}
	if _, _, e := syscall.RawSyscall6(syscall.SYS_PRCTL, prSetNoNewPriv, 1, 0, 0, 0, 0); e != 0 {
		return fmt.Errorf("no_new_privs: %w", e)
	}
	path, err := exec.LookPath(args[0])
	if err != nil {
		return err
	}
	return syscall.Exec(path, args, os.Environ())
}

// mntTerm makes dst the host's /mnt with a mount point term in it, for rcpu:
// a directory of our own with what is in /mnt bound there. False: /mnt has
// one already (a copied namespace), or can't be done so.
func mntTerm(src, dst string) bool {
	if _, err := os.Lstat(src + "/term"); err == nil {
		return false
	}
	ents, err := os.ReadDir(src)
	if err != nil {
		return false
	}
	for _, e := range ents {
		if e.Type()&os.ModeSymlink == 0 && !e.IsDir() {
			return false
		}
	}
	for _, e := range ents {
		from, to := filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())
		if l, err := os.Readlink(from); err == nil {
			os.Symlink(l, to)
		} else if os.Mkdir(to, 0755) == nil {
			syscall.Mount(from, to, "", syscall.MS_BIND|syscall.MS_REC, "")
		}
	}
	return os.Mkdir(dst+"/term", 0755) == nil
}

// makeEnv makes /env at dst, unless the host has something of that name.
func makeEnv(dst string, taken bool) error {
	if taken {
		return nil
	}
	if err := os.Mkdir(dst, 0700); err != nil {
		return err
	}
	if err := syscall.Mount("env", dst, "tmpfs", syscall.MS_NOSUID|syscall.MS_NODEV, "mode=0700"); err != nil {
		return err
	}
	for _, e := range os.Environ() {
		k, v, _ := strings.Cut(e, "=")
		if k == "" || k == "." || k == ".." || k == stageEnv || strings.Contains(k, "/") || len(k) > 255 {
			continue
		}
		if err := os.WriteFile(filepath.Join(dst, k), []byte(v), 0600); err != nil {
			return err
		}
	}
	return nil
}

// envCmd: env [cmd ...]: run cmd with the environment that /env has.
func envCmd(args []string) error {
	if _, err := os.Stat(nsLog); err != nil {
		return errors.New("not in a namespace of p9 rfork")
	}
	ents, err := os.ReadDir("/env")
	if err != nil {
		return err
	}
	var env []string
	for _, e := range ents {
		if !e.Type().IsRegular() {
			continue
		}
		b, err := os.ReadFile("/env/" + e.Name())
		if err != nil {
			return err
		}
		if strings.IndexByte(string(b), 0) >= 0 {
			// rc's lists are zero-terminated words
			b = []byte(strings.ReplaceAll(strings.TrimRight(string(b), "\x00"), "\x00", " "))
		}
		env = append(env, e.Name()+"="+string(b))
		if e.Name() == "PATH" {
			os.Setenv("PATH", string(b)) // for LookPath
		}
	}
	if len(args) == 0 {
		for _, e := range env {
			fmt.Println(e)
		}
		return nil
	}
	path, err := exec.LookPath(args[0])
	if err != nil {
		return err
	}
	return syscall.Exec(path, args, env)
}
