// Command hello9p serves a tiny synthetic tree, the step-0 smoke test:
//
//	/hello   read: a greeting
//	/time    read: the time at open (each open is a fresh snapshot)
//	/echo    write: store a message; read: get it back
package main

import (
	"flag"
	"log"
	"os"
	"sync"
	"time"

	"plan9linux/srv9p"
)

func main() {
	addr := flag.String("a", "unix!/tmp/hello9p.sock", "listen address")
	verbose := flag.Bool("v", false, "log every 9P message")
	flag.Parse()

	var mu sync.Mutex
	echo := "nothing yet\n"
	root := srv9p.NewDir("/", 0555,
		&srv9p.TextFile{Name: "hello", Perm: 0444,
			Get: func() (string, error) { return "hello from Linux 9P\n", nil }},
		&srv9p.TextFile{Name: "time", Perm: 0444,
			Get: func() (string, error) { return time.Now().Format(time.RFC3339Nano) + "\n", nil }},
		&srv9p.TextFile{Name: "echo", Perm: 0666,
			Get: func() (string, error) { mu.Lock(); defer mu.Unlock(); return echo, nil },
			Put: func(s string) error { mu.Lock(); echo = s; mu.Unlock(); return nil }},
	)

	s := &srv9p.Server{Attach: func(_, _ string) (srv9p.Node, error) { return root, nil }}
	if *verbose {
		s.Log = log.New(os.Stderr, "hello9p ", log.Lmicroseconds)
	}
	l, err := srv9p.Listen(*addr)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("serving on %s", *addr)
	log.Fatal(s.Serve(l))
}
