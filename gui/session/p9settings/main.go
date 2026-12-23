// P9settings keeps the settings of a p9wm desktop. Its files are p9wm's
// /wm/settings (gui/p9wm/services.go):
//
//	colors      KEY=RRGGBB lines. Write some to change them, "KEY=" to have
//	            the theme's again, "reset" for all of the theme's
//	wallpaper   a file name; "reset"
//	event       read: the name of each of these once, then as it changes
//
//	p9msg -w settings/colors accent=5891d5
//	cat palette.sh >/wm/settings/colors
//
// Programs in windows of their own namespace (p9wm -ns) can only read them.
//
// What was written is kept in ~/.config/p9wm/settings; the rest comes from
// the theme: ~/.config/theme/{current.sh,wallpaper}, else $RICE_PALETTE and
// $RICE_WALLPAPER. The window manager is told of new colours by "do settings
// KEY=RRGGBB ...", all of them, and of a wallpaper by "do wallpaper FILE". It ends when p9wm does.
package main

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"plan9linux/9p/srv9p"
	"plan9linux/gui/wmsrv"
)

func main() {
	log.SetFlags(0)
	log.SetPrefix("p9settings: ")
	if len(os.Args) > 1 {
		log.Fatal("usage: p9settings")
	}
	conf := cmp.Or(os.Getenv("XDG_CONFIG_HOME"), filepath.Join(os.Getenv("HOME"), ".config"))
	s := &settings{
		dir:       filepath.Join(conf, "p9wm", "settings"),
		palette:   []string{filepath.Join(conf, "theme", "current.sh"), os.Getenv("RICE_PALETTE")},
		wallpaper: []string{filepath.Join(conf, "theme", "wallpaper"), os.Getenv("RICE_WALLPAPER")},
	}
	w, _ := wmsrv.Dial(nil)
	s.wm = w
	if err := wmsrv.Serve(w, "settings", s.tree(true), s.tree(false)); err != nil {
		log.Fatal(err)
	}
}

type settings struct {
	dir                string
	palette, wallpaper []string // the theme's: the first that exists
	wm                 *wmsrv.WM

	mu     sync.Mutex // the files in dir
	events wmsrv.Events
}

// tree is all of it, or what any program may have.
func (s *settings) tree(rw bool) srv9p.Node {
	colors := &srv9p.TextFile{Name: "colors", Perm: 0444, Get: s.getColors}
	wall := &srv9p.TextFile{Name: "wallpaper", Perm: 0444, Get: s.getWallpaper}
	if rw {
		colors.Perm, colors.Put = 0644, s.putColors
		wall.Perm, wall.Put = 0644, s.putWallpaper
	}
	return srv9p.NewDir("/", 0555, colors, wall, &srv9p.OpenFile{Name: "event", Perm: 0444,
		New: func(context.Context, uint8) (srv9p.Handle, error) {
			return s.events.Open("colors", "wallpaper"), nil
		}})
}

// ---- colours ----

var (
	colorLine = regexp.MustCompile(`^([a-z][a-z0-9_]{0,31})=#?([0-9a-fA-F]{6})?$`)
	errColor  = errors.New("want KEY=RRGGBB, KEY= or reset")
)

const maxColors = 200

// colorsIn reads a palette's KEY=RRGGBB lines, passing over anything else.
func colorsIn(file string) (map[string]string, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	c := map[string]string{}
	for sc := bufio.NewScanner(f); sc.Scan(); {
		if m := colorLine.FindStringSubmatch(strings.TrimSpace(sc.Text())); m != nil && m[2] != "" {
			c[m[1]] = strings.ToLower(m[2])
		}
	}
	return c, nil
}

func (s *settings) colors() map[string]string {
	c := map[string]string{}
	for _, f := range s.palette {
		if t, err := colorsIn(f); err == nil {
			c = t
			break
		}
	}
	own, _ := colorsIn(filepath.Join(s.dir, "colors"))
	maps.Copy(c, own)
	return c
}

func format(c map[string]string, sep string) string {
	var b strings.Builder
	for _, k := range slices.Sorted(maps.Keys(c)) {
		fmt.Fprintf(&b, "%s=%s%s", k, c[k], sep)
	}
	return b.String()
}

func (s *settings) getColors() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return format(s.colors(), "\n"), nil
}

// putColors takes all of m or nothing.
func (s *settings) putColors(m string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	file := filepath.Join(s.dir, "colors")
	own, err := colorsIn(file)
	if err != nil {
		own = map[string]string{}
	}
	some := false
	for line := range strings.Lines(m) {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		for _, w := range strings.Fields(line) {
			some = true
			if w == "reset" {
				clear(own)
				continue
			}
			f := colorLine.FindStringSubmatch(w)
			if f == nil {
				return errColor
			}
			if f[2] == "" {
				delete(own, f[1])
			} else {
				own[f[1]] = strings.ToLower(f[2])
			}
		}
	}
	if !some {
		return errColor
	}
	if len(own) > maxColors {
		return errors.New("too many colors")
	}
	if err := keep(file, format(own, "\n")); err != nil {
		return err
	}
	if err := s.wm.Ctl("do settings " + strings.TrimSpace(format(s.colors(), " "))); err != nil {
		log.Printf("p9wm: %v", err)
	}
	s.events.Send("colors")
	return nil
}

// ---- wallpaper ----

func (s *settings) getWallpaper() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.wall(), nil
}

func (s *settings) wall() string { // with mu held
	if b, err := os.ReadFile(filepath.Join(s.dir, "wallpaper")); err == nil && len(b) > 0 {
		return string(b)
	}
	for _, f := range s.wallpaper {
		if _, err := os.Stat(f); err == nil {
			return f + "\n"
		}
	}
	return ""
}

func (s *settings) putWallpaper(m string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	m = strings.TrimSpace(m)
	if m == "reset" {
		m = ""
	} else {
		if !filepath.IsAbs(m) || strings.ContainsAny(m, "\n\x00") {
			return errors.New("want a full file name, or reset")
		}
		if st, err := os.Stat(m); err != nil {
			return err
		} else if !st.Mode().IsRegular() {
			return errors.New("not a file")
		}
		m += "\n"
	}
	if err := keep(filepath.Join(s.dir, "wallpaper"), m); err != nil {
		return err
	}
	if f := strings.TrimSpace(s.wall()); f != "" {
		if err := s.wm.Ctl("do wallpaper " + f); err != nil {
			log.Printf("p9wm: %v", err)
		}
	}
	s.events.Send("wallpaper")
	return nil
}

// keep writes file, whole or not at all; nothing to keep removes it.
func keep(file, text string) error {
	if text == "" {
		if err := os.Remove(file); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
		return err
	}
	if err := os.WriteFile(file+".new", []byte(text), 0644); err != nil {
		return err
	}
	return os.Rename(file+".new", file)
}
