// Command p9d serves Plan 9 style devices for one user and posts each one
// in the srv directory (Plan 9's /srv), default $XDG_RUNTIME_DIR/p9/srv.
// rfork binds that directory on /srv, so inside a namespace:
//
//	mount /srv/net /net
//
// Devices: net (#I: tcp, udp, cs, dns), dev (sound, camera, screen), proc
// (#p, this user's processes), sd (disks).
// <srv>/p9d is the control socket the namespace tools use to build union
// directories (ctl.go).
//
// p9d is also the network's end of things (net.go): it imports trees from
// other machines (p9 import) and, with -listen, exports some of ours.
package main

import (
	"flag"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"plan9linux/9p/dev/ipnet"
	"plan9linux/9p/dev/media"
	"plan9linux/9p/dev/proc"
	"plan9linux/9p/dev/sd"
	"plan9linux/9p/srv9p"
	"plan9linux/9p/usage"
)

func defaultSrv() string {
	if d := os.Getenv("XDG_RUNTIME_DIR"); d != "" {
		return filepath.Join(d, "p9", "srv")
	}
	return filepath.Join(os.TempDir(), "p9-"+os.Getenv("USER"), "srv")
}

func defaultConf() string {
	if d, err := os.UserConfigDir(); err == nil {
		return filepath.Join(d, "p9")
	}
	return "/nonexistent"
}

const help = `usage: p9d [flags]

Serve /net, /dev, /proc and /sd for one user, as sockets in the srv
directory. The commands of p9 (p9 -h) need it running, once per login.
`

func main() {
	srvDir := flag.String("srv", defaultSrv(), "directory to post services in")
	listen := flag.String("listen", "", "serve other machines what <conf>/exports allows, e.g. on tcp!*!17019")
	conf := flag.String("conf", defaultConf(), "directory with keys and exports")
	verbose := flag.Bool("v", false, "log every 9P message")
	usage.Parse(help)

	if err := os.MkdirAll(*srvDir, 0700); err != nil {
		log.Fatal(err)
	}
	var lg *log.Logger
	if *verbose {
		lg = log.New(os.Stderr, "p9d ", log.Lmicroseconds)
	}

	// Started with & or nohup, p9d ignores these, and so would all that rcpu
	// runs. Caught and dropped is the same for p9d, but isn't passed on.
	for _, s := range []os.Signal{syscall.SIGINT, syscall.SIGQUIT, syscall.SIGHUP} {
		if signal.Ignored(s) {
			signal.Notify(make(chan os.Signal, 1), s)
		}
	}

	devices := map[string]srv9p.Node{
		"net":  ipnet.New("/net").Root(),
		"dev":  media.New(*srvDir),
		"proc": proc.New(),
		"sd":   sd.New(),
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
	n := &network{conf: *conf, srv: *srvDir, devices: devices, log: lg}
	if *listen != "" {
		l, err := n.listen(*listen)
		if err != nil {
			log.Fatal(err)
		}
		log.Printf("listening on %s", l.Addr())
		go func() { errc <- n.serve(l) }()
	}
	go func() { errc <- serveCtl(filepath.Join(*srvDir, "p9d"), n, lg) }()
	log.Printf("control socket %s", filepath.Join(*srvDir, "p9d"))
	log.Fatal(<-errc)
}
