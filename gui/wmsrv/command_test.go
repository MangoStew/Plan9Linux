package wmsrv

import "testing"

func TestLastOutput(t *testing.T) {
	for _, c := range []struct {
		what, text, cmd, out string
		done                 bool
		want                 string
	}{
		{"kitty is right", "$ echo a\na\n$ ", "echo a", "a\n", true, "a\n"},
		{"nothing written", "$ echo prev\nprev\n$ true\n$ ", "true", "prev\n", true, ""},
		{"the first writes nothing", "$ true\n$ ", "true", "", true, ""},
		{"the same command, now silent", "$ cat f\na\n$ cat f\n$ ", "cat f", "a\n", true, ""},
		{"the same output again", "$ echo a\na\n$ echo a\na\n$ ", "echo a", "a\n", true, "a\n"},
		{"no line end", "$ echo prev\nprev\n$ printf x\nx$ ", "printf x", "prev\n", true, "x"},
		{"another prompt", "/a$ cd /; pwd\n/\n/$ ", "cd /; pwd", "/\n", true, "/\n"},
		{"runs, silent so far", "$ echo prev\nprev\n$ sleep 9\n", "sleep 9", "prev\n", false, ""},
		{"cleared", "x\n$ ", "clear; echo x", "x\n", true, "x\n"},
		{"several lines typed", "$ for i in 1\n> do echo $i; done\n1\n$ ", "for i in 1\ndo echo $i; done", "1\n", true, "1\n"},
		{"the output has the command", "$ echo echo x\necho x\n$ ", "echo echo x", "echo x\n", true, "echo x\n"},
		{"cd, silent", "a$ echo p\np\na$ cd b\nb$ ", "cd b", "p\n", true, ""},
		{"cleared, silent", "$ ", "rm x; clear", "old\n", true, ""},
		{"cleared, no line end before", "x\ny\n$ ", "clear; f", "old\n", true, "x\ny\n"},
		{"longer than the window remembers", "8\n9\n$ ", "seq 9", "8\n9\n", true, "8\n9\n"},
		{"none yet", "$ ", "", "", true, ""},
	} {
		if got := LastOutput(c.text, c.cmd, c.out, c.done); got != c.want {
			t.Errorf("%s: got %q, want %q", c.what, got, c.want)
		}
	}
}
