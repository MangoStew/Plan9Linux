package usage

import (
	"flag"
	"strings"
	"testing"
)

func TestHelp(t *testing.T) {
	f := flag.NewFlagSet("x", flag.ContinueOnError)
	f.String("srv", "/srv", "where")
	f.Bool("in", false, Internal+"never shown")
	f.Func("session", "one more", func(string) error { return nil })
	if err := f.Parse([]string{"-srv", "/tmp"}); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	text := "\nusage: x [flags]\n       x -y\n\nX does it.\n"
	Help(&b, text, f)
	got := b.String()
	for _, want := range []string{"usage: x [flags]\n", "X does it.\n", "-srv", `(default "/srv")`, "-session"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "never shown") {
		t.Errorf("an internal flag in:\n%s", got)
	}
	if s := Short(text); s != "usage: x [flags]\n       x -y" {
		t.Errorf("Short: %q", s)
	}
}
