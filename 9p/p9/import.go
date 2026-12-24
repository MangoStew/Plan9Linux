package main

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"syscall"

	"plan9linux/9p/internal/mountapi"
)

const (
	labelImport  = "p9import!" // then host!tree
	importMember = "import:"   // a union's member that is one, the same
)

// hostTree splits host!tree, where host may have a !port.
func hostTree(s string) (host, tree string) {
	i := max(strings.Index(s, "!/"), 0)
	return s[:i], strings.TrimPrefix(s[i:], "!")
}

// importCmd: import [-abcC] [-ssh] [-p prog] [-u user] host tree [mountpoint
// [spec]]. -ssh is short for ssh!host: log in there by ssh, where prog
// (default p9) exports the tree, and p9d needn't listen. Otherwise p9d
// makes the connection (its keys file has the passwords) and serves it to
// the kernel, which never sees the other machine's bytes.
func importCmd(args []string) error {
	usage := errors.New("usage: import [-abcC] [-ssh] [-p prog] [-u user] host tree [mountpoint [spec]]")
	user, prog, ssh := "", "", false
	var opts []string
	for len(args) > 0 && strings.HasPrefix(args[0], "-") {
		if args[0] == "-ssh" {
			ssh, args = true, args[1:]
			continue
		}
		if p := map[string]*string{"-u": &user, "-p": &prog}[args[0]]; p != nil {
			if len(args) < 2 {
				return usage
			}
			*p, args = args[1], args[2:]
			continue
		}
		opts, args = append(opts, args[0]), args[1:]
	}
	f, rest, err := parseFlags(opts)
	if err != nil || len(rest) != 0 || len(args) < 2 || len(args) > 4 {
		return fmt.Errorf("%w%s", usage, errSuffix(err))
	}
	host, tree, old, spec := args[0], args[1], args[1], ""
	if ssh && !strings.HasPrefix(host, "ssh!") {
		host = "ssh!" + host
	}
	if prog != "" && !strings.HasPrefix(host, "ssh!") {
		return errors.New("-p goes with -ssh")
	}
	if len(args) > 2 {
		old = args[2]
	}
	if len(args) > 3 {
		spec = args[3]
	}
	if old, err = absClean(old); err != nil {
		return err
	}
	_, out, err := ctl(map[string]any{"op": "import", "host": host, "user": user, "tree": tree, "spec": spec != "",
		"prog": prog, "agent": os.Getenv("SSH_AUTH_SOCK")}, nil)
	if err != nil {
		return err
	}
	if len(out) != 1 {
		return errors.New("p9d sent no connection")
	}
	mfd, err := kernelMount(out[0], labelImport+host+"!"+tree, spec)
	syscall.Close(out[0])
	if err != nil {
		return err
	}
	defer syscall.Close(mfd)
	if !f.a && !f.b {
		return mountapi.MoveMount(mfd, old)
	}
	return addMember(old, member{Path: importMember + host + "!" + tree, Create: f.c}, mfd, f)
}
