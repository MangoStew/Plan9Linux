// Package usage is what our commands with flags say for -h, and for a flag
// they don't know.
package usage

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Internal begins the description of a flag that -h leaves out: the program
// gives it to itself.
const Internal = "internal: "

// Parse is flag.Parse for a command that text describes: its first lines, up
// to an empty one, say how to call it. -h prints text and the flags on the
// standard output; a wrong flag, only how to call it.
func Parse(text string) {
	f := flag.CommandLine
	f.Init(os.Args[0], flag.ContinueOnError)
	f.Usage = func() {} // it would come before the error, and on stderr
	f.SetOutput(io.Discard)
	err := f.Parse(os.Args[1:])
	f.SetOutput(nil)
	switch {
	case errors.Is(err, flag.ErrHelp):
		Help(os.Stdout, text, f)
		os.Exit(0)
	case err != nil:
		fmt.Fprintf(os.Stderr, "%s: %v\n", filepath.Base(os.Args[0]), err)
		Fail(text)
	}
}

// Asked says if arg asks for help.
func Asked(arg string) bool { return arg == "-h" || arg == "-help" || arg == "--help" }

// Help writes text and the flags of f.
func Help(w io.Writer, text string, f *flag.FlagSet) {
	fmt.Fprintln(w, strings.TrimSpace(text))
	show, n := flag.NewFlagSet("", flag.ContinueOnError), 0
	f.VisitAll(func(l *flag.Flag) {
		if !strings.HasPrefix(l.Usage, Internal) {
			show.Var(l.Value, l.Name, l.Usage)
			show.Lookup(l.Name).DefValue = l.DefValue // not what was set before the -h
			n++
		}
	})
	if n > 0 {
		fmt.Fprintln(w, "\nFlags:")
		show.SetOutput(w)
		show.PrintDefaults()
	}
}

// Short is how to call the command, without the rest of text.
func Short(text string) string {
	s, _, _ := strings.Cut(strings.TrimSpace(text), "\n\n")
	return s
}

// Fail says on stderr how to call the command, and exits.
func Fail(text string) {
	fmt.Fprintln(os.Stderr, Short(text)+"\n-h says more")
	os.Exit(2)
}
