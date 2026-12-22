// Command p9d serves Plan 9 style devices for one user and posts each one
// in the srv directory (Plan 9's /srv), default $XDG_RUNTIME_DIR/p9/srv.
// rfork binds that directory on /srv, so inside a namespace:
//
//	mount /srv/net /net
//
// Devices so far: net (#I: tcp, udp, cs, dns). <srv>/p9d is the control
// socket the namespace tools use to build union directories (ctl.go).
package main

import (
	"flag"
	"log"
	"os"
	"path/filepath"

	"plan9linux/dev/ipnet"
	"plan9linux/srv9p"
)

func defaultSrv() string {
	if d := os.Getenv("XDG_RUNTIME_DIR"); d != "" {
		return filepath.Join(d, "p9", "srv")
	}
	return filepath.Join(os.TempDir(), "p9-"+os.Getenv("USER"), "srv")
}

func main() {
	srvDir := flag.String("srv", defaultSrv(), "directory to post services in")
	verbose := flag.Bool("v", false, "log every 9P message")
	flag.Parse()

	if err := os.MkdirAll(*srvDir, 0700); err != nil {
		log.Fatal(err)
	}
	var lg *log.Logger
	if *verbose {
		lg = log.New(os.Stderr, "p9d ", log.Lmicroseconds)
	}

	devices := map[string]srv9p.Node{
		"net": ipnet.New("/net").Root(),
	}
	errc := make(chan error)
	for name, root := range devices {
		path := filepath.Join(*srvDir, name)
		l, err := srv9p.Listen("unix!" + path)
		if err != nil {
			log.Fatal(err)
		}
		os.Chmod(path, 0600) // only this user may connect
		s := &srv9p.Server{Attach: func(_, _ string) (srv9p.Node, error) { return root, nil }, Log: lg}
		log.Printf("posted %s", path)
		go func() { errc <- s.Serve(l) }()
	}
	go func() { errc <- serveCtl(filepath.Join(*srvDir, "p9d"), lg) }()
	log.Printf("control socket %s", filepath.Join(*srvDir, "p9d"))
	log.Fatal(<-errc)
}
