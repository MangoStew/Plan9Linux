package main

import (
	"errors"
	"fmt"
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

// importCmd: import [-abcC] [-u user] host tree [mountpoint [spec]]. p9d
// makes the connection (its keys file has the passwords) and serves it to
// the kernel, which never sees the other machine's bytes.
func importCmd(args []string) error {
	usage := errors.New("usage: import [-abcC] [-u user] host tree [mountpoint [spec]]")
	user := ""
	var opts []string
	for len(args) > 0 && strings.HasPrefix(args[0], "-") {
		if args[0] == "-u" {
			if len(args) < 2 {
				return usage
			}
			user, args = args[1], args[2:]
			continue
		}
		opts, args = append(opts, args[0]), args[1:]
	}
	f, rest, err := parseFlags(opts)
	if err != nil || len(rest) != 0 || len(args) < 2 || len(args) > 4 {
		return fmt.Errorf("%w%s", usage, errSuffix(err))
	}
	host, tree, old, spec := args[0], args[1], args[1], ""
	if len(args) > 2 {
		old = args[2]
	}
	if len(args) > 3 {
		spec = args[3]
	}
	if old, err = absClean(old); err != nil {
		return err
	}
	_, out, err := ctl(map[string]any{"op": "import", "host": host, "user": user, "tree": tree, "spec": spec != ""}, nil)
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
