//go:build cgo

package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"plan9linux/9p/proto"
	"plan9linux/9p/srv9p"
	"plan9linux/gui/p9wm/wm"
)

// Panels are the parts of a desktop that aren't windows: bars, wallpapers,
// launchers, notifications. No window manager moves them or hears of them.
// They are in the session's tree only, as they can cover all and take the
// keyboard. As in /net,
//
//	panel/clone    opening it makes a panel, and it is then that panel's
//	               ctl: a read gives its number, writes set it up. The
//	               panel lasts as long as the open file
//	panel/N/ctl    read: where it is, as win/N/ctl; then its settings, as
//	               they are written. Write: one or more of these, a line each,
//	               and either all or none are done
//
//		layer background | bottom | top | overlay | lock
//			the first two are below the windows; top (as it is at first)
//			gives way to a fullscreen window; lock is there only while
//			the screen is locked, and gets no key and no mouse (lock.go)
//		anchor [top] [bottom] [left] [right]
//			the edges it sticks to; at none, or two that are opposite,
//			it is in the middle
//		size W H	0: all the room there is
//		margin TOP RIGHT BOTTOM LEFT
//		reserve N	windows and other panels leave N pixels at its
//			edge; -1: it goes over what others reserve (a wallpaper)
//		output NAME	its monitor, and none if that isn't there. Unless told, the
//			one the pointer was on, or else the first
//		keyboard none | click | exclusive
//		input all | none | X0 Y0 X1 Y1 ...
//			where it takes the mouse; elsewhere that goes to what is below
//		window ID
//			it is the title bar of that window: inside its border, at the top, as
//			wide as it, and as high as size says. It moves, shows and goes with
//			it. No other setting but input counts, and it has no keyboard
//
//	               or, for a title bar with a button pressed in it: drag move,
//	               drag size: the window goes with the pointer from now on
//	               or, alone: hide | show | delete | run COMMAND (a Plan 9
//	               program, that has the panel for its window)
//	panel/N/...    else the files of a window: mouse, cons, kbd, shm, draw/, ...
//
// A panel has no border, its picture has alpha (premultiplied, a8r8g8b8), and it
// isn't there until something was drawn in it. If the pointer leaves it,
// mouse has one more record, outside of it; and so has a press elsewhere, if
// it has the keyboard.

func panelIDs() ([]int, error) {
	s, err := wm.Request("panels")
	if err != nil {
		return nil, err
	}
	var ids []int
	for _, f := range strings.Fields(s) {
		if id, err := strconv.Atoi(f); err == nil {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

func panelCtl(id int, m string) error {
	m = strings.TrimSpace(m)
	switch cmd, rest := word(m); cmd {
	case "":
		return nil
	case "run":
		if rest = strings.TrimSpace(rest); rest == "" {
			return errors.New("run what?")
		}
		return start(id, rest, "")
	case "hide", "show", "delete":
		if rest != "" {
			return errWctlExtra
		}
		_, err := wm.Request(fmt.Sprintf("wctl %d %s", id, cmd))
		return err
	case "drag":
		_, err := wm.Request(fmt.Sprintf("wctl %d %s", id, m))
		return err
	}
	_, err := wm.Request(fmt.Sprintf("panel %d %s", id, strings.ReplaceAll(m, "\n", " ; ")))
	return err
}

func panelState(id int) (string, error) {
	r, err := wm.Request(fmt.Sprintf("wread %d", id))
	if err != nil {
		return "", err
	}
	s, err := wm.Request(fmt.Sprintf("panel %d", id))
	return r + "\n" + s, err
}

type panelsDir struct {
	path  uint64
	clone srv9p.Node
}

func newPanelsDir() *panelsDir {
	return &panelsDir{srv9p.NewPath(), &devFile{name: "clone", perm: 0600, path: srv9p.NewPath(), open: openPanel}}
}

func openPanel(uint8) (srv9p.Handle, error) {
	s, err := wm.Request("panel new")
	if err != nil {
		return nil, err
	}
	id, err := strconv.Atoi(s)
	if err != nil {
		return nil, err
	}
	return &devHandle{
		read: func(_ context.Context, _ int, off int64) ([]byte, error) {
			if off > 0 {
				return nil, nil
			}
			return fmt.Appendf(nil, "%d\n", id), nil
		},
		write: func(p []byte) error { return panelCtl(id, string(p)) },
		close: func() { deleteOwn(id) },
	}, nil
}

func (d *panelsDir) Stat() (proto.Dir, error) { return dirStat("panel", d.path) }

func (d *panelsDir) dir(id int) srv9p.Node {
	winMu.Lock()
	defer winMu.Unlock()
	if n := winDirs[id]; n != nil {
		return n
	}
	files := winFiles(id, "ctl", nil)
	files[0] = &srv9p.TextFile{Name: "ctl", Perm: 0600,
		Get: func() (string, error) { return panelState(id) },
		Put: func(m string) error { return panelCtl(id, m) }}
	n := srv9p.NewDir(strconv.Itoa(id), 0500, files...)
	winDirs[id] = n
	return n
}

func (d *panelsDir) Walk(name string) (srv9p.Node, error) {
	if name == "clone" {
		return d.clone, nil
	}
	id, err := strconv.Atoi(name)
	if err != nil || strconv.Itoa(id) != name {
		return nil, srv9p.ErrNotFound
	}
	ids, err := panelIDs()
	if err != nil {
		return nil, err
	}
	if !slices.Contains(ids, id) {
		return nil, srv9p.ErrNotFound
	}
	return d.dir(id), nil
}

func (d *panelsDir) List() ([]srv9p.Node, error) {
	ids, err := panelIDs()
	l := []srv9p.Node{d.clone}
	for _, id := range ids {
		l = append(l, d.dir(id))
	}
	return l, err
}
