package main

import (
	"errors"
	"strings"
)

const p9Help = `usage: p9 command [args ...]

The Plan 9 namespace toolkit. p9 command -h says more about one.

  rfork [cmd ...]                    a new namespace, a copy of this one
  newns [-n nsfile] [cmd ...]        a new namespace, built from a file
  bind [-abcC] new old               bind (or union) new onto old
  mount [-abcC] srvfile old [spec]   mount a 9P service, as /srv/net
  import [flags] host tree [old]     mount another machine's tree
  exportfs [-r] tree                 serve a tree on standard input and output
  rexport [flags] tree host [cmd]    give another machine a tree of ours
  rcpu [-h host] [-c cmd ...]        run on another machine, with our files
  env [cmd ...]                      run cmd with the environment in /env
  view cmd ...                       run cmd with a window's files on /wm
  unmount [new] old                  undo a bind or mount
  ns                                 print the namespace
  vnet [cmd ...]                     run cmd with its connections made by /net

A link to p9 named after a command is that command (bin/9/bind).
bind, mount, import and unmount work only in a namespace of rfork.
`

const unionHelp = `
  -b  before what is in old: a union
  -a  after it
  -c  files made in the union go into this part
  -C  accepted, does nothing
`

// help is what each command prints for -h. The first line is also what it
// says when it is called wrongly.
var help = map[string]string{
	"rfork": `usage: rfork [cmd ...]

Run cmd ($SHELL without one) in a new namespace, a copy of this one. Binds and
mounts made there are seen only there. Setuid programs, as sudo, don't work in it.
`,
	"newns": `usage: newns [-n nsfile] [cmd ...]

Run cmd ($SHELL without one) in a new namespace built from nsfile.

  -n nsfile  default: $P9NAMESPACE, else ~/.config/p9/namespace, else one
             that mounts /srv/net on /net

Lines of the file: mount, bind and unmount as the commands; cd dir; . file, to
include one; # comment. $VAR is replaced from the environment.
`,
	"bind": `usage: bind [-abcC] new old

Show new at old, in this namespace. In bash bind is a builtin: say p9 bind.
` + unionHelp,
	"mount": `usage: mount [-abcC] srvfile old [spec]

Mount the 9P service at the socket srvfile (as /srv/net) on old. spec is the
attach name.
` + unionHelp,
	"import": `usage: import [-abcC] [-ssh] [-p prog] [-u user] host tree [mountpoint [spec]]

Mount another machine's tree on mountpoint (default: the same path as there). p9d
makes the connection, with the keys in ~/.config/p9/keys.

  -ssh      go by ssh, which runs p9 exportfs there; no p9d has to listen
  -p prog   with -ssh: p9's path there
  -u user   who to be there
` + unionHelp,
	"exportfs": `usage: exportfs [-r] tree

Serve tree by 9P on the standard input and output: a directory, or /net, /dev,
/proc, /sd or /srv/NAME. import -ssh runs this at the other end.

  -r  read only
`,
	"rexport": `usage: rexport [-abcC] [-u user] [-s name] [-m mountpoint] tree host [cmd ...]

Give host our tree, and run cmd there. One of -s and -m is needed.

  -s name        post it there as /srv/name
  -m mountpoint  mount it there; -a, -b, -c and -C are for this mount
  -u user        who to be there
`,
	"rcpu": `usage: rcpu [-n] [-u user] [-h host] [-c cmd ...]

Run cmd, or a shell, on another machine, with our files on /mnt/term there.

  -h host  the machine (default: $cpu). Without a host, -h prints this
  -u user  who to be there
  -n       don't give it our files
  -c cmd   all that follows is the command
`,
	"env": `usage: env [cmd ...]

Run cmd with the environment that is in /env; without cmd, print it. Only in
a namespace of rfork.
`,
	"view": `usage: view cmd [arg ...]

Run cmd with a window's files on /wm; p9wm -ns starts its programs so. $wmpass
says which window. sudo works there if p9view is installed setuid root.
`,
	"unmount": `usage: unmount [new | host!tree] old

Undo a bind, mount or import on old. With new, take only that out of the union there.
`,
	"ns": `usage: ns

Print this namespace, as the commands that would make it again.
`,
}

// badUsage is the error of a command that was called wrongly.
func badUsage(cmd string) error {
	s, _, _ := strings.Cut(help[cmd], "\n")
	return errors.New(s)
}
