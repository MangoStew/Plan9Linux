// Command errmap finds which 9P error strings Linux v9fs (9p2000) maps to
// which errno. Each file NAME fails to open with error string NAME's entry;
// cat'ing it through a v9fs mount shows the errno the kernel chose.
// Strings it doesn't know come back as errno 526 (ESERVERFAULT).
//
//	errmap -a sock    then mount sock and run: for f in m/*; do cat $f; done
package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"strconv"

	"plan9linux/proto"
	"plan9linux/srv9p"
)

var candidates = []string{
	// Plan 9 / 9front spellings (devip, sysfile)
	"connection refused", "i/o on hungup channel", "hungup", "connection timed out",
	"network unreachable", "address in use", "unknown control request",
	"bad address", "interrupted", "not connected", "file does not exist",
	"permission denied", "file already exists",
	// Linux strerror spellings
	"Connection refused", "Broken pipe", "Connection reset by peer",
	"Connection timed out", "Network is unreachable", "No route to host",
	"Address already in use", "Interrupted system call", "Transport endpoint is not connected",
	"Invalid argument", "Operation not supported", "Input/output error",
	// Go's (lowercase) errno text
	"broken pipe", "connection reset by peer", "no route to host",
	"network is unreachable", "address already in use", "invalid argument",
}

type failFile struct{ i int }

func (f failFile) Stat() (proto.Dir, error) {
	return proto.Dir{Qid: proto.Qid{Path: uint64(f.i + 100)}, Mode: 0444, Name: strconv.Itoa(f.i),
		Uid: "u", Gid: "u", Muid: "u"}, nil
}
func (f failFile) Open(context.Context, uint8) (srv9p.Handle, error) {
	return nil, errors.New(candidates[f.i])
}

func main() {
	addr := flag.String("a", "/tmp/errmap.sock", "listen address")
	flag.Parse()
	root := srv9p.NewDir("/", 0555)
	for i := range candidates {
		root.Add(failFile{i})
	}
	s := &srv9p.Server{Attach: func(_, _ string) (srv9p.Node, error) { return root, nil }}
	l, err := srv9p.Listen(*addr)
	if err != nil {
		log.Fatal(err)
	}
	for i, c := range candidates {
		log.Printf("%d\t%s", i, c)
	}
	log.Fatal(s.Serve(l))
}
