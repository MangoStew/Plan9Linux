package main

// newns [-n nsfile] [cmd ...]: rfork, then build the namespace from a file
// in the namespace(6) format, then run cmd (default $SHELL).
//
//	mount [-abcC] srvfile old [spec]
//	bind [-abcC] new old
//	unmount [new] old
//	cd dir
//	. file          (include)
//	# comment       ($VAR and ${VAR} are expanded from the environment)
//
// Default file: $P9NAMESPACE, else ~/.config/p9/namespace, else a built-in
// one that mounts /srv/net on /net. Errors are reported and skipped, like
// Plan 9's newns. Inside an existing namespace, newns starts from a copy of
// it (there is no way back to the host's clean root from inside).

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

const builtinNS = `# built-in namespace (create ~/.config/p9/namespace to replace it)
mount /srv/net /net
`

func nsFile() string {
	if f := os.Getenv("P9NAMESPACE"); f != "" {
		return f
	}
	if h, err := os.UserHomeDir(); err == nil {
		f := filepath.Join(h, ".config", "p9", "namespace")
		if _, err := os.Stat(f); err == nil {
			return f
		}
	}
	return ""
}

func newnsCmd(args []string) error {
	file := nsFile()
	if len(args) >= 2 && args[0] == "-n" {
		file, args = args[1], args[2:]
	}
	if file != "" {
		var err error
		if file, err = filepath.Abs(file); err != nil {
			return err
		}
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	return rforkMain(append([]string{self, "nsrun", file, "--"}, args...))
}

// nsrun file -- [cmd ...]: run inside the new namespace (internal).
func nsrunCmd(args []string) error {
	if len(args) < 2 || args[1] != "--" {
		return errors.New("usage: nsrun nsfile -- [cmd ...]")
	}
	file, cmd := args[0], args[2:]
	var err error
	if file == "" {
		err = runNS(strings.NewReader(builtinNS), "builtin", 0)
	} else {
		err = runNSFile(file, 0)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "newns:", err)
	}
	if len(cmd) == 0 {
		cmd = []string{envOr("SHELL", "sh")}
	}
	path, err := exec.LookPath(cmd[0])
	if err != nil {
		return err
	}
	return syscall.Exec(path, cmd, os.Environ())
}

func runNSFile(file string, depth int) error {
	if depth > 8 {
		return errors.New(file + ": includes nested too deeply")
	}
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	return runNS(f, file, depth)
}

func runNS(r interface{ Read([]byte) (int, error) }, name string, depth int) error {
	sc := bufio.NewScanner(r)
	for n := 1; sc.Scan(); n++ {
		line := sc.Text()
		if i := strings.IndexByte(line, '#'); i >= 0 {
			line = line[:i]
		}
		f := strings.Fields(os.ExpandEnv(line))
		if len(f) == 0 {
			continue
		}
		var err error
		switch f[0] {
		case "mount":
			err = mountCmd(f[1:])
		case "bind":
			err = bindCmd(f[1:])
		case "unmount":
			err = unmountCmd(f[1:])
		case "cd":
			if len(f) != 2 {
				err = errors.New("usage: cd dir")
			} else {
				err = os.Chdir(f[1])
			}
		case ".":
			if len(f) != 2 {
				err = errors.New("usage: . file")
			} else {
				err = runNSFile(f[1], depth+1)
			}
		default:
			err = fmt.Errorf("unknown command %q", f[0])
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "newns: %s:%d: %v\n", name, n, err)
		}
	}
	return sc.Err()
}
