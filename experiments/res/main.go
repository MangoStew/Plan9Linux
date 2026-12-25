// Command res posts /srv/res: what this machine has and how busy it is, as
// files (res.go says which).
package main

import (
	"log"
	"os"
	"path/filepath"

	"plan9linux/9p/srv9p"
)

func main() {
	dir := os.Getenv("P9SRV")
	if dir == "" {
		dir = filepath.Join(os.Getenv("XDG_RUNTIME_DIR"), "p9", "srv")
	}
	path := filepath.Join(dir, "res")
	l, err := srv9p.Listen("unix!" + path)
	if err != nil {
		log.Fatal(err)
	}
	os.Chmod(path, 0600) // only this user may connect
	root := New()
	s := &srv9p.Server{Attach: func(_, _ string) (srv9p.Node, error) { return root, nil }}
	log.Fatal(s.Serve(l))
}
