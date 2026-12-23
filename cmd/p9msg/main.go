// P9msg talks to p9wm, for scripts and bars:
//
//	p9msg MESSAGE...	write to ctl: p9msg do view 3
//	p9msg -r FILE		print a file of the tree: status, outputs, win/3/label
//	p9msg -f FILE		the same, as it comes, for ever: event
//	p9msg -w FILE TEXT...	write to a file: settings/colors accent=5891d5
//
// It uses the full tree, $P9SRV/wsys.
package main

import (
	"context"
	"flag"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"

	"plan9linux/client9p"
	"plan9linux/proto"
)

func srvDir() string {
	if d := os.Getenv("P9SRV"); d != "" {
		return d
	}
	if d := os.Getenv("XDG_RUNTIME_DIR"); d != "" {
		return filepath.Join(d, "p9", "srv")
	}
	return filepath.Join(os.TempDir(), "p9-"+os.Getenv("USER"), "srv")
}

func main() {
	log.SetFlags(0)
	log.SetPrefix("p9msg: ")
	read := flag.String("r", "", "print this `file`")
	follow := flag.String("f", "", "print this `file` as it grows")
	write := flag.String("w", "ctl", "write to this `file`")
	flag.Parse()
	if (*read == "" && *follow == "") == (flag.NArg() == 0) {
		log.Fatal("usage: p9msg MESSAGE... | -r FILE | -f FILE | -w FILE TEXT...")
	}
	nc, err := net.Dial("unix", filepath.Join(srvDir(), "wsys"))
	if err != nil {
		log.Fatal(err)
	}
	c, err := client9p.Dial(nc)
	if err != nil {
		log.Fatal(err)
	}
	root, err := c.Attach(os.Getenv("USER"), "")
	if err != nil {
		log.Fatal(err)
	}
	ctx := context.Background()
	if *read == "" && *follow == "" {
		f, err := root.OpenPath(ctx, *write, proto.OWRITE)
		if err == nil {
			_, err = f.WriteAt(ctx, []byte(strings.Join(flag.Args(), " ")), 0)
		}
		if err == nil {
			err = f.Clunk()
		}
		if err != nil && flag.Arg(0) != "quit" { // it hangs up on us
			log.Fatal(err)
		}
		return
	}
	f, err := root.OpenPath(ctx, *read+*follow, proto.OREAD)
	if err != nil {
		log.Fatal(err)
	}
	buf := make([]byte, 8000)
	for off := int64(0); ; {
		n, err := f.ReadAt(ctx, buf, off)
		if n > 0 {
			off += int64(n)
			if _, err := os.Stdout.Write(buf[:n]); err != nil {
				return
			}
		}
		if n == 0 && (err == nil || err == io.EOF) {
			return
		}
		if err != nil {
			log.Fatal(err)
		}
	}
}
