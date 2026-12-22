//go:build cgo

package main

import (
	"context"
	"fmt"

	"plan9linux/srv9p"
	"plan9linux/wm"
)

// clone, as in /net: opening it makes a window and reading it gives the
// window's id, whose files are in win/N. The window lasts as long as the
// open file, so a program that needs a second one has a way, on another
// machine too, and leaves none behind.
func cloneFile(newWindow func() (int, error)) srv9p.Node {
	return &devFile{name: "clone", perm: 0400, path: srv9p.NewPath(), open: func(uint8) (srv9p.Handle, error) {
		id, err := newWindow()
		if err != nil {
			return nil, err
		}
		return &devHandle{
			read: func(_ context.Context, _ int, off int64) ([]byte, error) {
				if off > 0 {
					return nil, nil
				}
				return fmt.Appendf(nil, "%11d ", id), nil
			},
			close: func() {
				wm.Request(fmt.Sprintf("wctl %d delete", id))
				programEnded(id)
			},
		}, nil
	}}
}
