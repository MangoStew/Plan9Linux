package main

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

type item struct {
	id       string // for usage
	name     string
	about    string   // in a few words
	also     []string // other names to find it by
	argv     []string
	dir      string
	terminal bool
	command  bool // from $PATH: after the applications
	used     int
}

// applications are those of the desktop files, one for each id: the first
// directory that has it wins, even if only to say that it is hidden.
func applications() []item {
	home := cmp.Or(os.Getenv("XDG_DATA_HOME"), filepath.Join(os.Getenv("HOME"), ".local/share"))
	dirs := cmp.Or(os.Getenv("XDG_DATA_DIRS"), "/usr/local/share:/usr/share")
	seen := map[string]bool{}
	var items []item
	for _, d := range append([]string{home}, filepath.SplitList(dirs)...) {
		if d == "" {
			continue
		}
		root := filepath.Join(d, "applications")
		var walk func(dir string)
		walk = func(dir string) {
			es, err := os.ReadDir(dir)
			if err != nil {
				return
			}
			for _, e := range es {
				f := filepath.Join(dir, e.Name())
				if st, err := os.Stat(f); err == nil && st.IsDir() {
					walk(f)
					continue
				}
				rel, _ := filepath.Rel(root, f)
				id := strings.ReplaceAll(rel, "/", "-")
				if !strings.HasSuffix(id, ".desktop") || seen[id] {
					continue
				}
				seen[id] = true
				b, err := os.ReadFile(f)
				if err != nil {
					continue
				}
				if it, ok := desktop(string(b), f, os.Getenv); ok {
					it.id = id
					items = append(items, it)
				}
			}
		}
		walk(root)
	}
	return items
}

// desktop reads a desktop file; not ok if it isn't for menus, or not here.
func desktop(s, file string, env func(string) string) (it item, ok bool) {
	keys := map[string]string{}
	in := false
	for l := range strings.Lines(s) {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, "[") {
			in = l == "[Desktop Entry]"
			continue
		}
		if k, v, ok := strings.Cut(l, "="); ok && in && !strings.HasPrefix(l, "#") {
			keys[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	lang, _, _ := strings.Cut(cmp.Or(env("LC_ALL"), env("LC_MESSAGES"), env("LANG")), ".")
	short, _, _ := strings.Cut(lang, "_")
	local := func(k string) string {
		return unescape(cmp.Or(keys[k+"["+lang+"]"], keys[k+"["+short+"]"], keys[k]))
	}
	if keys["Type"] != "Application" || keys["NoDisplay"] == "true" || keys["Hidden"] == "true" {
		return it, false
	}
	here := strings.Split(env("XDG_CURRENT_DESKTOP"), ":")
	among := func(k string) bool {
		return slices.ContainsFunc(strings.Split(keys[k], ";"), func(d string) bool {
			return d != "" && slices.Contains(here, d)
		})
	}
	if keys["OnlyShowIn"] != "" && !among("OnlyShowIn") || among("NotShowIn") {
		return it, false
	}
	if t := unescape(keys["TryExec"]); t != "" && !executable(t, env("PATH")) {
		return it, false
	}
	it = item{name: local("Name"), about: cmp.Or(local("GenericName"), local("Comment")),
		dir: unescape(keys["Path"]), terminal: keys["Terminal"] == "true"}
	it.argv = command(unescape(keys["Exec"]), it.name, unescape(keys["Icon"]), file)
	if it.name == "" || len(it.argv) == 0 {
		return it, false
	}
	it.also = append(strings.Split(local("Keywords"), ";"), unescape(keys["Name"]), local("GenericName"), filepath.Base(it.argv[0]))
	return it, true
}

func unescape(s string) string {
	return strings.NewReplacer(`\s`, " ", `\n`, "\n", `\t`, "\t", `\r`, "\r", `\\`, `\`).Replace(s)
}

// command splits an Exec line, whose %f, %U and so on have nothing to name here.
func command(s, name, icon, file string) []string {
	var argv []string
	var w strings.Builder
	have, quoted := false, false
	end := func() {
		if have {
			argv = append(argv, w.String())
		}
		w.Reset()
		have = false
	}
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '"':
			quoted, have = !quoted, true
		case quoted && c == '\\' && i+1 < len(s):
			i++
			w.WriteByte(s[i])
		case !quoted && (c == ' ' || c == '\t' || c == '\n'):
			end()
		case c == '%' && i+1 < len(s):
			i++
			switch s[i] {
			case '%':
				w.WriteByte('%')
				have = true
			case 'c':
				w.WriteString(name)
				have = true
			case 'k':
				w.WriteString(file)
				have = true
			case 'i':
				if icon != "" && !have {
					argv = append(argv, "--icon", icon)
				}
			}
		default:
			w.WriteByte(c)
			have = true
		}
	}
	end()
	return argv
}

func isExec(f string) bool {
	st, err := os.Stat(f)
	return err == nil && st.Mode().IsRegular() && st.Mode()&0111 != 0
}

func executable(name, path string) bool {
	if strings.Contains(name, "/") {
		return isExec(name)
	}
	return slices.ContainsFunc(filepath.SplitList(path), func(d string) bool {
		return d != "" && isExec(filepath.Join(d, name))
	})
}

// commands are the programs in the directories of path.
func commands(path string) []item {
	seen := map[string]bool{}
	var items []item
	for _, d := range filepath.SplitList(path) {
		es, err := os.ReadDir(d)
		if d == "" || err != nil {
			continue
		}
		for _, e := range es {
			n := e.Name()
			if seen[n] || strings.HasPrefix(n, ".") || !isExec(filepath.Join(d, n)) {
				continue
			}
			seen[n] = true
			items = append(items, item{id: n, name: n, argv: []string{n}, command: true})
		}
	}
	return items
}

func byUse(items []item) {
	slices.SortStableFunc(items, func(a, b item) int {
		c := 0
		if a.command != b.command {
			c = -1
			if a.command {
				c = 1
			}
		}
		return cmp.Or(cmp.Compare(b.used, a.used), c,
			cmp.Compare(strings.ToLower(a.name), strings.ToLower(b.name)))
	})
}

// match is an item that matches, by the letters at these places of its name.
type match struct {
	item  *item
	at    []int
	score int
}

// search is the items that match every word of q, the best first, and else in
// the order they were in.
func search(items []item, q string) []match {
	words := strings.Fields(strings.ToLower(q))
	var ms []match
next:
	for i := range items {
		it := &items[i]
		m := match{item: it, score: 20 * min(it.used, 20)}
		if it.command {
			m.score -= 450 // there are so many: after what an application is for, but before letters inside its name
		}
		for _, w := range words {
			s, at, ok := score([]rune(w), it.name)
			for _, a := range it.also {
				// only as it is: letters from here and there of a description match anything
				if as, _, aok := score([]rune(w), a); aok && as >= whole && as-400 > s {
					s, at, ok = as-400, nil, true
				}
			}
			if !ok {
				continue next
			}
			m.score += s
			m.at = append(m.at, at...)
		}
		ms = append(ms, m)
	}
	if len(words) > 0 {
		slices.SortStableFunc(ms, func(a, b match) int { return cmp.Compare(b.score, a.score) })
	}
	return ms
}

const whole = 1000 // the least score if the letters are together

// score says how well w, in small letters, matches s, and where.
func score(w []rune, s string) (int, []int, bool) {
	r := []rune(s)
	low := make([]rune, len(r))
	for i, c := range r {
		low[i] = unicode.ToLower(c)
	}
	starts := func(i int) bool { // a word
		return i == 0 || !unicode.IsLetter(r[i-1]) && !unicode.IsDigit(r[i-1]) || unicode.IsUpper(r[i]) && unicode.IsLower(r[i-1])
	}
	best, from := -1, 0
	for i := 0; i+len(w) <= len(low); i++ {
		if slices.Equal(low[i:i+len(w)], w) {
			v := whole
			switch {
			case i == 0 && len(w) == len(low):
				v += 1000
			case i == 0:
				v += 500
			case starts(i):
				v += 300
			}
			if v > best {
				best, from = v, i
			}
		}
	}
	short := min(len(r), 100) // the shorter the better
	if best >= 0 {
		at := make([]int, len(w))
		for i := range at {
			at[i] = from + i
		}
		return best + 100 - short, at, true
	}
	// here and there: from each place that has the first letter
	best = -1 << 30
	var where []int
	for i := range low {
		if low[i] != w[0] {
			continue
		}
		at := []int{i}
		v := 500
		if !starts(i) {
			v -= 150
		}
		for j := i + 1; j < len(low) && len(at) < len(w); j++ {
			if low[j] != w[len(at)] {
				continue
			}
			if gap := j - at[len(at)-1] - 1; gap > 0 && !starts(j) {
				v -= 30 + 10*gap
			}
			at = append(at, j)
		}
		if len(at) == len(w) && v > best {
			best, where = v, at
		}
	}
	if where == nil || best < 0 {
		return 0, nil, false
	}
	return best + 100 - short, where, true
}

// usage is how often each was run.
type usage map[string]int

func usageFile() string {
	return filepath.Join(cmp.Or(os.Getenv("XDG_CACHE_HOME"), filepath.Join(os.Getenv("HOME"), ".cache")), "p9menu")
}

func readUsage() usage {
	u := usage{}
	b, _ := os.ReadFile(usageFile())
	for l := range strings.Lines(string(b)) {
		n, id, _ := strings.Cut(strings.TrimSuffix(l, "\n"), " ")
		if v, err := strconv.Atoi(n); err == nil && v > 0 && id != "" {
			u[id] = v
		}
	}
	return u
}

func (u usage) add(id string) error {
	u[id]++
	var b strings.Builder
	for id, n := range u {
		fmt.Fprintln(&b, n, id)
	}
	f := usageFile()
	if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.%d", f, os.Getpid())
	if err := os.WriteFile(tmp, []byte(b.String()), 0o600); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, f)
}
