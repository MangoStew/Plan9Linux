package main

import (
	"bufio"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

// Scripts are the user's own, and those agents wrote for the next agent: files
// in ~/.config/p9wm/scripts. The list is made from the files, so that there is
// nothing else to keep up to date. A .lua is p9ui's; the rest are programs.

func scriptDir() string {
	d := os.Getenv("XDG_CONFIG_HOME")
	if d == "" {
		d = filepath.Join(os.Getenv("HOME"), ".config")
	}
	return filepath.Join(d, "p9wm", "scripts")
}

func script(args []string) {
	if len(args) == 0 {
		s, err := scripts(scriptDir())
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			log.Fatal(err)
		}
		if s == "" {
			s = "none yet; p9msg script -h says how to add one\n"
		}
		fmt.Print(s)
		return
	}
	argv, err := scriptArgv(scriptDir(), args)
	if err != nil {
		log.Fatal(err)
	}
	bin, err := exec.LookPath(argv[0])
	if err == nil {
		err = syscall.Exec(bin, argv, os.Environ())
	}
	log.Fatalf("%s: %v", args[0], err)
}

// scripts has a line for each in dir: its name, and what its first comment says.
func scripts(dir string) (string, error) {
	ents, err := os.ReadDir(dir)
	var b strings.Builder
	for _, e := range ents {
		if fi, err := os.Stat(filepath.Join(dir, e.Name())); err != nil || !fi.Mode().IsRegular() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		fmt.Fprintf(&b, "%-20s %s\n", strings.TrimSuffix(e.Name(), ".lua"), about(filepath.Join(dir, e.Name())))
	}
	return b.String(), err
}

func about(file string) string {
	f, err := os.Open(file)
	if err != nil {
		return err.Error()
	}
	defer f.Close()
	for s := bufio.NewScanner(f); s.Scan(); {
		l := strings.TrimSpace(s.Text())
		if l == "" || strings.HasPrefix(l, "#!") {
			continue
		}
		if c := strings.TrimLeft(l, "#-/ \t"); c != l && c != "" {
			return c
		}
		break
	}
	return "(no comment at its top says what it does)"
}

func scriptArgv(dir string, args []string) ([]string, error) {
	name := args[0]
	if name != filepath.Base(name) || strings.HasPrefix(name, ".") {
		return nil, fmt.Errorf("%s: not the name of a script", name)
	}
	p := filepath.Join(dir, name)
	if fi, err := os.Stat(p); err == nil && !strings.HasSuffix(name, ".lua") {
		if fi.Mode()&0111 == 0 {
			return nil, fmt.Errorf("%s: not executable: chmod +x %s", name, p)
		}
		return append([]string{p}, args[1:]...), nil
	}
	p = strings.TrimSuffix(p, ".lua") + ".lua"
	if _, err := os.Stat(p); err != nil {
		return nil, fmt.Errorf("%s: no such script in %s; p9msg script lists them", name, dir)
	}
	return append([]string{"p9ui", p}, args[1:]...), nil
}
