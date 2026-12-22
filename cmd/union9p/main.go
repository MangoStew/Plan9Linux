// Command union9p serves a union of host directories over 9P2000.
//
//	union9p [-v] [-a addr] [-c] dir [-c] dir ...
//
// Directories are searched in the order given (the first behaves like
// bind -b, later ones like bind -a). -c marks the next directory as the
// target for creates, like bind -c.
package main

import (
	"flag"
	"fmt"
	"log"
	"os"

	"plan9linux/dev/ufs"
	"plan9linux/dev/union"
	"plan9linux/srv9p"
)

func main() {
	addr := flag.String("a", "unix!/tmp/union9p.sock", "listen address")
	verbose := flag.Bool("v", false, "log every 9P message")
	firstC := flag.Bool("c", false, "mark the next dir as create target (may repeat between dirs)")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: union9p [-v] [-a addr] [-c] dir [-c] dir ...")
		flag.PrintDefaults()
	}
	flag.Parse()

	var members []union.Member
	create := *firstC
	for _, a := range flag.Args() {
		if a == "-c" {
			create = true
			continue
		}
		d, err := ufs.New(a)
		if err != nil {
			log.Fatal(err)
		}
		members = append(members, union.Member{Dir: d, Create: create})
		create = false
	}
	if len(members) == 0 {
		flag.Usage()
		os.Exit(2)
	}
	root := union.New("/", members...)

	s := &srv9p.Server{Attach: func(_, _ string) (srv9p.Node, error) { return root, nil }}
	if *verbose {
		s.Log = log.New(os.Stderr, "union9p ", log.Lmicroseconds)
	}
	l, err := srv9p.Listen(*addr)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("serving union of %d dirs on %s", len(members), *addr)
	log.Fatal(s.Serve(l))
}
