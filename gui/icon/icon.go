// Package icon finds the pictures of programs, by the names that desktop files
// and tray icons give.
package icon

import (
	"fmt"
	"hash/fnv"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

func exists(name string) bool {
	_, err := os.Stat(name)
	return err == nil
}

var found sync.Map // name and directory -> file

// Find looks for a named icon: near 32 pixels, hicolor's if it can. An svg
// is drawn by rsvg-convert, where there is one, into the directory made. dir, if it
// isn't "", is searched first. "": there is none.
func Find(name, dir, made string) string {
	if name == "" {
		return ""
	}
	if name[0] == '/' {
		if strings.HasSuffix(name, ".png") && exists(name) {
			return name
		}
		return ""
	}
	if strings.ContainsAny(name, "/*?[\\") {
		return ""
	}
	key := name + "\x00" + dir
	if f, ok := found.Load(key); ok {
		return f.(string)
	}
	data := os.Getenv("XDG_DATA_HOME")
	if data == "" {
		data = filepath.Join(os.Getenv("HOME"), ".local/share")
	}
	dirs := os.Getenv("XDG_DATA_DIRS")
	if dirs == "" {
		dirs = "/usr/local/share:/usr/share"
	}
	var l []string
	if dir != "" && dir[0] == '/' {
		d := strings.NewReplacer("*", `\*`, "?", `\?`, "[", `\[`, `\`, `\\`).Replace(dir)
		for _, g := range []string{"/", "/*/", "/*/*/", "/*/*/*/"} {
			for _, e := range []string{".png", ".svg"} {
				m, _ := filepath.Glob(d + g + name + e)
				l = append(l, m...)
			}
		}
	}
	for _, d := range append([]string{data}, filepath.SplitList(dirs)...) {
		if len(l) > 0 || d == "" {
			continue
		}
		for _, g := range []string{"/icons/hicolor/*/*/", "/icons/*/*/*/", "/pixmaps/"} {
			for _, e := range []string{".png", ".svg"} {
				if len(l) == 0 {
					l, _ = filepath.Glob(d + g + name + e)
				}
			}
		}
	}
	best, off := "", 0
	for _, f := range l {
		size := 48 // of an svg, or in no directory that says
		for _, p := range strings.Split(f, "/") {
			p, _, _ = strings.Cut(p, "x")
			if n, err := strconv.Atoi(p); err == nil && n > 0 {
				size = n
			}
		}
		d := size - 32
		if d < 0 {
			d = -4 * d // better smaller than larger
		}
		if best == "" || d < off {
			best, off = f, d
		}
	}
	if strings.HasSuffix(best, ".svg") {
		sum := fnv.New64a()
		sum.Write([]byte(best))
		out := filepath.Join(made, fmt.Sprintf("svg-%x.png", sum.Sum64()))
		if !exists(out) && exec.Command("rsvg-convert", "-w", "48", "-h", "48", "-o", out, best).Run() != nil {
			os.Remove(out)
			out = ""
		}
		best = out
	}
	if best != "" { // else it may come yet
		found.Store(key, best)
	}
	return best
}
