package main

import (
	"bufio"
	"os"
	"strings"
)

type mountEnt struct {
	ID, Parent string
	Root       string // path inside the filesystem that is mounted
	Point      string // mount point
	FSType     string
	Source     string
}

// unescape undoes mountinfo's octal escapes (\040 for space, etc).
func unescape(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+4 <= len(s) {
			if v := s[i+1 : i+4]; v[0] >= '0' && v[0] <= '3' {
				b.WriteByte((v[0]-'0')<<6 | (v[1]-'0')<<3 | (v[2] - '0'))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func mounts() ([]mountEnt, error) {
	f, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []mountEnt
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		sep := -1
		for i, x := range f {
			if x == "-" {
				sep = i
				break
			}
		}
		if len(f) < 5 || sep < 0 || sep+2 >= len(f) {
			continue
		}
		out = append(out, mountEnt{ID: f[0], Parent: f[1], Root: unescape(f[3]),
			Point: unescape(f[4]), FSType: f[sep+1], Source: unescape(f[sep+2])})
	}
	return out, sc.Err()
}

// topMount returns the visible (last) mount whose mount point is path.
func topMount(path string) *mountEnt {
	ms, err := mounts()
	if err != nil {
		return nil
	}
	var top *mountEnt
	for i := range ms {
		if ms[i].Point == path {
			top = &ms[i]
		}
	}
	return top
}
