package main

import (
	"cmp"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	lua "github.com/yuin/gopher-lua"
)

type entry struct {
	name string
	dir  bool
	fs.FileInfo
}

// listing is what is in dir: the folders, and the files that one of globs
// matches, whatever the case; nil: all. A name that is no line is left out.
func listing(dir string, globs []string, hidden bool) ([]entry, error) {
	d, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for i := range globs {
		globs[i] = strings.ToLower(globs[i])
	}
	var l []entry
	for _, e := range d {
		n := e.Name()
		if !hidden && n[0] == '.' || strings.ContainsAny(n, "\r\n") {
			continue
		}
		st, err := os.Stat(filepath.Join(dir, n)) // where a link goes
		if err != nil {
			continue
		}
		fits := st.IsDir() || globs == nil || slices.ContainsFunc(globs, func(g string) bool {
			ok, _ := filepath.Match(g, strings.ToLower(n))
			return ok
		})
		if fits {
			l = append(l, entry{n, st.IsDir(), st})
		}
	}
	slices.SortFunc(l, func(a, b entry) int {
		if a.dir != b.dir {
			if a.dir {
				return -1
			}
			return 1
		}
		return cmp.Or(strings.Compare(strings.ToLower(a.name), strings.ToLower(b.name)), strings.Compare(a.name, b.name))
	})
	return l, nil
}

// files(dir, globs, hidden)
func (h *host) files(L *lua.LState) (int, error) {
	var globs []string
	if t, ok := L.Get(2).(*lua.LTable); ok {
		globs = []string{}
		t.ForEach(func(_, v lua.LValue) { globs = append(globs, v.String()) })
	}
	l, err := listing(L.CheckString(1), globs, L.ToBool(3))
	if err != nil {
		var p *fs.PathError
		if errors.As(err, &p) {
			err = p.Err
		}
		L.Push(lua.LNil)
		L.Push(lua.LString(err.Error()))
		return 2, nil
	}
	t := L.CreateTable(len(l), 0)
	for _, e := range l {
		r := L.NewTable()
		r.RawSetString("name", lua.LString(e.name))
		r.RawSetString("dir", lua.LBool(e.dir))
		r.RawSetString("size", lua.LNumber(e.Size()))
		r.RawSetString("time", lua.LNumber(e.ModTime().Unix()))
		t.Append(r)
	}
	L.Push(t)
	return 1, nil
}
