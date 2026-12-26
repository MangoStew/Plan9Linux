// P9msg talks to p9wm, for scripts and bars:
//
//	p9msg MESSAGE...	write to ctl: p9msg do view 3
//	p9msg -r FILE		print a file of the tree: status, outputs, win/3/label
//	p9msg -f FILE		the same, as it comes, for ever: event
//	p9msg -l DIR		list a directory, a name a line: win
//	p9msg -w FILE TEXT...	write to a file: settings/colors accent=5891d5
//	p9msg run COMMAND...	in a new terminal, and print what it answers: run.go
//	p9msg wait FILE REGEXP	until a line of the file matches
//	p9msg shot FILE.jpg	a picture of the screen
//	p9msg script [NAME ...]	run a script of the user's or an agent's; list them
//
// It uses the full tree, $P9SRV/wsys.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"strings"

	"plan9linux/9p/proto"
	"plan9linux/9p/usage"
	"plan9linux/gui/wmsrv"
)

const help = `usage: p9msg MESSAGE...
       p9msg -r FILE | -f FILE | -l DIR | -w FILE TEXT...
       p9msg run COMMAND... | wait FILE REGEXP | shot FILE.jpg | script [NAME ARGS]

Talk to the running p9wm by its files; without a flag, write MESSAGE to ctl.
More about each:

  p9msg -mh      the messages
  p9msg do -h    what warren, the window manager, does on request
  p9msg -rh      files to read
  p9msg -fh      files to follow
  p9msg -wh      files to write
  p9msg run -h   type a command into a terminal, and print its output
  p9msg wait -h  wait until a file has some text
  p9msg shot -h  a picture of the screen
  p9msg script   the scripts there are; script -h: how to add one

For example:

  p9msg do view 3
  p9msg -r status
  p9msg -f event
  p9msg -l win
  p9msg -w settings/colors accent=5891d5
  p9msg run uname -r
`

func main() {
	log.SetFlags(0)
	log.SetPrefix("p9msg: ")
	read := flag.String("r", "", "print this `file`")
	follow := flag.String("f", "", "print this `file` as it grows")
	list := flag.String("l", "", "list this `directory`")
	write := flag.String("w", "ctl", "write to this `file`")
	if len(os.Args) > 1 {
		if s := topic(os.Args[1:]); s != "" {
			fmt.Print(s)
			return
		}
	}
	usage.Parse(help)
	piped := false // the text to write is on standard input
	flag.Visit(func(f *flag.Flag) { piped = piped || f.Name == "w" })
	if fi, err := os.Stdin.Stat(); err != nil || fi.Mode()&(os.ModeNamedPipe|os.ModeSocket) == 0 && !fi.Mode().IsRegular() || flag.NArg() > 0 {
		piped = false
	}
	if (*read+*follow+*list == "") == (flag.NArg() == 0) && !piped {
		usage.Fail(help)
	}
	if flag.Arg(0) == "script" && *read+*follow+*list == "" && *write == "ctl" {
		script(flag.Args()[1:]) // without p9wm too
		return
	}
	w, err := wmsrv.Dial(nil)
	if err != nil {
		log.Fatal(err)
	}
	if t := tasks[flag.Arg(0)]; t != nil && *read+*follow+*list == "" && *write == "ctl" {
		t(w, flag.Args()[1:])
		return
	}
	if *list != "" {
		names, err := dir(w, *list)
		if err != nil {
			log.Fatal(err)
		}
		for _, n := range names {
			fmt.Println(n)
		}
		return
	}
	if *read == "" && *follow == "" {
		text := strings.Join(flag.Args(), " ")
		if piped {
			b, err := io.ReadAll(os.Stdin)
			if err != nil {
				log.Fatal(err)
			}
			text = string(b)
		}
		if *write == "ctl" && flag.Arg(0) == "key" {
			text += "\n" // ctl takes one off, as echo's
		}
		if err := w.Write(*write, text); err != nil && flag.Arg(0) != "quit" { // it hangs up on us
			log.Fatal(err)
		}
		return
	}
	f, err := w.Open(*read+*follow, proto.OREAD)
	if err != nil {
		log.Fatal(err)
	}
	buf := make([]byte, 8000)
	for off := int64(0); ; {
		n, err := f.ReadAt(context.Background(), buf, off)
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

// dir is the names in a directory, in its order: for win, bottom to top.
func dir(w *wmsrv.WM, name string) ([]string, error) {
	f, err := w.Open(name, proto.OREAD)
	if err != nil {
		return nil, err
	}
	defer f.Forget()
	b, err := f.ReadAll(context.Background())
	var names []string
	for err == nil && len(b) > 2 {
		n := 2 + int(b[0]) + int(b[1])<<8
		if n > len(b) {
			return nil, fmt.Errorf("%s: not a directory", name)
		}
		var d proto.Dir
		if d, err = proto.UnmarshalDir(b[:n]); err == nil {
			names = append(names, d.Name)
		}
		b = b[n:]
	}
	return names, err
}
