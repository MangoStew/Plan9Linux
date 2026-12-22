// Package rcscript makes and reads the rc scripts that 9front's rimport,
// rcpu and rexport send to a CPU server. We never run one: Read finds which
// of the three it is and the variables set before it, and the caller does
// what that one would have done, or refuses.
package rcscript

import (
	"errors"
	"strings"
)

// The functions as in 9front's /rc/bin/rcpu and rexport.
const cpuServer = `fn server {
	mount -nc /fd/0 /mnt/term || exit
	bind -q /mnt/term/dev/cons /dev/cons
	</mnt/term/fd/10 >/mnt/term/fd/11 >[2]/mnt/term/fd/12 {
		~ $#dir 0 || cd $"dir || echo 'can''t change directory: '^$"dir >[1=2]
		switch($#cmd){
		case 0;	cmd=(rc -li)
		case 1; cmd=(rc -lc $cmd)
		case *; cmd=(rc -lc '$*' $cmd)
		}
	 	rm -f /env/^(cmd dir 'fn#server')
	 	service=cpu exec $cmd
	} &
	if(test -d /mnt/term/mnt/cpunote) {
		rfork e
		mainproc=$apid
		rm -f /mnt/term/env/rfailed
		{cat; echo -n hangup} </mnt/term/mnt/cpunote/data >/proc/$mainproc/notepg &
		noteproc=$apid
		wait $mainproc
		echo -n $status >/mnt/term/env/rstatus >[2]/dev/null
		echo -n hangup >/proc/$noteproc/notepg
	}
}
server
`

const doMount = `fn domount {
	if(~ $#sname 1){
		rm -f /srv/$sname
		echo -n 0 >/srv/$sname
	}
	~ $#mtpt 0 || mount -n $mopt /fd/0 $mtpt || exit
	~ $#cmd 0 || service=import exec $cmd </dev/null >/dev/null >[2=1]
}
domount
`

const exportfs = "exec /bin/exportfs -r $tree"

func quote(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\r\n#;&|^$=`'{}()<>*?[]~@!\"\\") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

func set(name string, v []string) string {
	q := make([]string, len(v))
	for i := range v {
		q[i] = quote(v[i])
	}
	if len(q) == 1 {
		return name + "=" + q[0] + "\n"
	}
	return name + "=(" + strings.Join(q, " ") + ")\n"
}

// Import is rimport's: serve tree.
func Import(tree string) string {
	return "tree='" + strings.ReplaceAll(tree, "'", "''") + "'\n" + exportfs + "\n"
}

// CPU is rcpu's: run cmd (nil: a shell) in dir, with our tree mounted.
func CPU(dir string, cmd []string) string {
	return set("dir", []string{dir}) + set("cmd", cmd) + cpuServer
}

// Export is rexport's: post our tree as name, mount it on mtpt, run cmd;
// each only if not empty.
func Export(name, mtpt string, mopt, cmd []string) string {
	one := func(s string) []string {
		if s == "" {
			return nil
		}
		return []string{s}
	}
	return set("sname", one(name)) + set("mtpt", one(mtpt)) + set("mopt", mopt) + set("cmd", cmd) + doMount
}

type Kind int

const (
	KImport Kind = iota + 1
	KCPU
	KExport
)

type Script struct {
	Kind Kind
	Vars map[string][]string
}

// Var is name's value if it is one word, else "".
func (s *Script) Var(name string) string {
	if v := s.Vars[name]; len(v) == 1 {
		return v[0]
	}
	return ""
}

var errScript = errors.New("asks for something other than rimport, rcpu or rexport")

// Read reads a script. What rc prints of a function (whatis) is laid out
// differently from its source, so the functions are told by their main line.
func Read(text string) (*Script, error) {
	s := &Script{Vars: map[string][]string{}}
	p := text
	for {
		p = strings.TrimLeft(p, " \t\n;")
		i := 0
		for i < len(p) && (p[i] == '_' || p[i]|0x20 >= 'a' && p[i]|0x20 <= 'z') {
			i++
		}
		if i == 0 || i == len(p) || p[i] != '=' {
			break
		}
		name := p[:i]
		v, rest, err := value(p[i+1:])
		if err != nil {
			return nil, err
		}
		s.Vars[name], p = v, rest
	}
	p = strings.TrimRight(p, " \t\n;")
	last := p[strings.LastIndexAny(p, "\n;")+1:]
	switch {
	case p == exportfs && len(s.Vars) == 1 && s.Var("tree") != "":
		s.Kind = KImport
	case strings.HasPrefix(p, "fn server") && last == "server" &&
		strings.Contains(p, "mount -nc /fd/0 /mnt/term") && strings.Contains(p, "/mnt/term/fd/10"):
		s.Kind = KCPU
	case strings.HasPrefix(p, "fn domount") && last == "domount" && strings.Contains(p, "/srv/$sname"):
		s.Kind = KExport
	default:
		return nil, errScript
	}
	return s, nil
}

// value reads a word or a list, up to the end of its line.
func value(p string) (v []string, rest string, err error) {
	list := strings.HasPrefix(p, "(")
	if list {
		p = p[1:]
	}
	for {
		if list {
			p = strings.TrimLeft(p, " \t\n")
			if strings.HasPrefix(p, ")") {
				p = p[1:]
				break
			}
		}
		w, r, err := word(p)
		if err != nil {
			return nil, "", err
		}
		v, p = append(v, w), r
		if !list {
			break
		}
	}
	p = strings.TrimLeft(p, " \t")
	if p != "" && p[0] != '\n' && p[0] != ';' {
		return nil, "", errScript
	}
	return v, p, nil
}

func word(p string) (string, string, error) {
	var b strings.Builder
	i, quoted := 0, false
	for i < len(p) {
		c := p[i]
		if c == '\'' {
			quoted = true
			for i++; ; i++ {
				if i >= len(p) {
					return "", "", errScript
				}
				if p[i] == '\'' {
					if i+1 < len(p) && p[i+1] == '\'' {
						i++
					} else {
						break
					}
				}
				b.WriteByte(p[i])
			}
			i++
			continue
		}
		if strings.IndexByte(" \t\n;)", c) >= 0 {
			break
		}
		if strings.IndexByte("(`$&|<>{}^", c) >= 0 { // only plain words
			return "", "", errScript
		}
		b.WriteByte(c)
		i++
	}
	if i == 0 && !quoted {
		return "", "", errScript
	}
	return b.String(), p[i:], nil
}
