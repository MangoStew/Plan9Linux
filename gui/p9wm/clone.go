//go:build cgo

package main

import (
	"context"
	"fmt"
	"sync"

	"plan9linux/9p/proto"
	"plan9linux/9p/srv9p"
	"plan9linux/gui/p9wm/wm"
)

// clone, as in /net: opening it makes a window and reading it gives the
// window's id, whose files are in win/N. The window lasts as long as the
// open file, so a program that needs a second one has a way, on another
// machine too, and leaves none behind. Opened for reading and writing, what
// is read is the id and the window's width and height now, and what is written
// goes to its shm: with "sock" there a program needs no other file. shm: may it?
func cloneFile(shm bool, newWindow func() (int, error)) srv9p.Node {
	return &devFile{name: "clone", perm: 0600, path: srv9p.NewPath(), open: func(mode uint8) (srv9p.Handle, error) {
		id, err := newWindow()
		if err != nil {
			return nil, err
		}
		size := ""
		if mode&3 == proto.ORDWR {
			size = cloneSize(id)
		}
		var mu sync.Mutex
		var s *session
		var h *devHandle
		return &devHandle{
			write: func(p []byte) error {
				if !shm {
					return srv9p.ErrPerm
				}
				mu.Lock()
				defer mu.Unlock()
				if h == nil {
					t, err := openSession(id, false)
					if err != nil {
						return err
					}
					if h, err = openShm(t, proto.ORDWR); err != nil {
						t.release()
						return err
					}
					s = t
				}
				return h.write(p)
			},
			read: func(_ context.Context, _ int, off int64) ([]byte, error) {
				if off > 0 {
					return nil, nil
				}
				return fmt.Appendf(nil, "%11d %s", id, size), nil
			},
			close: func() {
				deleteOwn(id) // first: nothing has to keep its picture then
				if h != nil {
					h.close()
					s.release()
				}
			},
		}, nil
	}}
}

// cloneSize is what window id has inside its border, as shm would say it: a
// program that knows can go on while it opens the window's files. Empty if the
// window is gone already.
func cloneSize(id int) string {
	r, err := wm.Request(fmt.Sprintf("size %d", id))
	var w, h int
	if n, _ := fmt.Sscan(r, &w, &h); err != nil || n != 2 {
		return ""
	}
	return fmt.Sprintf("%11d %11d ", w, h)
}
