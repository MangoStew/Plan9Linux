// Command p9 is the Plan 9 namespace toolkit for Linux, one binary for
// several commands. Call it as "p9 <cmd> args" or through a link named after
// the command (bin/9/bind, ...; put bin/9 in PATH, e.g. for rc).
//
//	rfork [cmd ...]                      new namespace (copy of this one)
//	newns [-n nsfile] [cmd ...]          new namespace built from a file
//	bind [-abcC] new old                 bind (or union) new onto old
//	mount [-abcC] srvfile old [spec]     mount a 9P service (e.g. /srv/net)
//	import [-abcC] [-ssh] [-u user] host tree [old [spec]]
//	                                     mount another machine's tree; -ssh:
//	                                     by ssh, which runs exportfs there
//	exportfs [-r] tree                   serve a tree on standard input and output
//	rexport [-u user] [-s name] [-m mtpt] tree host [cmd ...]
//	                                     give another machine a tree of ours
//	rcpu [-n] [-u user] [-h host] [-c cmd ...]
//	                                     run there, our namespace on /mnt/term;
//	                                     host any: the least busy one of
//	                                     ~/.config/p9/cpus
//	env [cmd ...]                        run cmd with the environment in /env
//	view cmd ...                         run cmd with a window's files on /wm,
//	                                     as p9wm -ns does; sudo works there
//	unmount [new] old                    undo a bind or mount
//	ns                                   print the namespace
//	vnet [cmd ...]                       run cmd with its connections made by /net
//
// p9d makes the connections; outside a namespace p9 finds it through $P9SRV.
// bind, mount, import and unmount only work inside an rfork namespace. In
// bash, `bind` is a builtin: use `p9 bind` there.
package main

import (
	"fmt"
	"os"
	"path/filepath"
)

var cmds = map[string]func([]string) error{
	"rfork":    rforkMain,
	"newns":    newnsCmd,
	"nsrun":    nsrunCmd,
	"bind":     bindCmd,
	"mount":    mountCmd,
	"import":   importCmd,
	"exportfs": exportfsCmd,
	"rexport":  rexportCmd,
	"rcpu":     rcpuCmd,
	"env":      envCmd,
	"view":     viewCmd,
	"unmount":  unmountCmd,
	"ns":       nsCmd,
	"vnet":     vnetCmd,
}

func main() {
	if os.Getenv(stageEnv) != "" { // rfork stage 2, inside the new namespace
		os.Unsetenv(stageEnv)
		if err := stage2(os.Args[1:]); err != nil {
			fmt.Fprintln(os.Stderr, "rfork:", err)
			os.Exit(1)
		}
		return
	}
	if st := os.Getenv(vnetEnv); st != "" {
		if err := vnetStage(st, os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, "vnet:", err)
			os.Exit(1)
		}
		return
	}
	name, args := filepath.Base(os.Args[0]), os.Args[1:]
	if _, ok := cmds[name]; !ok {
		if len(args) == 0 {
			fmt.Fprintln(os.Stderr, "usage: p9 rfork|newns|bind|mount|import|exportfs|rexport|rcpu|env|view|unmount|ns|vnet args...")
			os.Exit(2)
		}
		name, args = args[0], args[1:]
	}
	run, ok := cmds[name]
	if !ok {
		fmt.Fprintf(os.Stderr, "p9: unknown command %q\n", name)
		os.Exit(2)
	}
	if err := run(args); err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", name, err)
		os.Exit(1)
	}
}
