package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"plan9linux/gui/wmsrv"
)

// The text of a terminal's window, and the last command in it. setup.sh puts
// two things in place for that:
//
//   - foot has a key that no keyboard has, which we press there; at it, foot
//     gives its text to "wmfs -pipe text", which hands it to us.
//   - bash (shell.bash) writes to runDir()/shell/PID what it runs, and how that ended.

var pipeKeys = map[string]uint32{"text": 191, "view": 192, "output": 193} // XF86Launch7 to 9 in our keymap: foot has
// nothing to send for these, so where it doesn't take them no program gets them

var errNoText = errors.New("this window's text can't be had: that takes a foot started since wmfs/setup.sh ran; see the picture instead")

var errSilent = errors.New("foot doesn't answer")

func runDir() string {
	return filepath.Join(os.Getenv("XDG_RUNTIME_DIR"), "wmfs", filepath.Base(os.Getenv("WAYLAND_DISPLAY")))
}

// pipe is what foot starts, its text on standard input.
func pipe(kind string) error {
	c, err := net.Dial("unix", runDir()+"/pipe")
	if err != nil {
		return err
	}
	defer c.Close()
	fmt.Fprintf(c, "%d %s\n", os.Getppid(), kind)
	_, err = io.Copy(c, os.Stdin)
	return err
}

type terminals struct {
	press func(w Win, k []Key) error
	one   sync.Mutex // one question at a time
	mu    sync.Mutex
	want  string // the line that the answer begins with
	came  chan string
}

func (t *terminals) listen() error {
	if err := os.MkdirAll(runDir()+"/shell", 0700); err != nil {
		return err
	}
	os.Remove(runDir() + "/pipe")
	l, err := net.Listen("unix", runDir()+"/pipe")
	if err != nil {
		return err
	}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				c.SetDeadline(time.Now().Add(10 * time.Second))
				b, err := io.ReadAll(c)
				who, text, _ := strings.Cut(string(b), "\n")
				t.mu.Lock()
				defer t.mu.Unlock()
				if err == nil && who == t.want {
					t.want = ""
					t.came <- text
				}
			}()
		}
	}()
	return nil
}

func (t *terminals) ask(w Win, kind string, wait time.Duration) (string, error) {
	if b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/comm", w.Pid)); strings.TrimSpace(string(b)) != "foot" {
		return "", errNoText
	}
	t.one.Lock()
	defer t.one.Unlock()
	came := make(chan string, 1)
	t.mu.Lock()
	t.want, t.came = fmt.Sprintf("%d %s", w.Pid, kind), came
	t.mu.Unlock()
	if err := t.press(w, []Key{{Code: pipeKeys[kind]}}); err != nil {
		return "", err
	}
	select {
	case s := <-came:
		if s = strings.TrimRight(s, "\n"); s != "" {
			s += "\n"
		}
		return s, nil
	case <-time.After(wait):
		return "", errSilent
	}
}

// text is all there is, or what shows while a program has the whole window to
// itself (vim): foot doesn't answer for the rest then.
func (t *terminals) text(w Win) (string, error) {
	s, err := t.ask(w, "text", time.Second)
	if err == errSilent {
		if s, err = t.ask(w, "view", 2*time.Second); err == errSilent {
			err = errNoText
		}
	}
	return s, err
}

// shell is the innermost shell in w: what it last said, and when.
func shell(w Win) (state string, at time.Time, err error) {
	files, _ := filepath.Glob(runDir() + "/shell/*")
	best := 0
	for _, f := range files {
		pid, _ := strconv.Atoi(filepath.Base(f))
		if _, err := os.Stat(fmt.Sprintf("/proc/%d", pid)); err != nil {
			os.Remove(f)
			continue
		}
		depth := 0
		for p := pid; p > 1 && p != w.Pid; depth++ {
			p = parent(p)
			if p <= 1 {
				depth = -1
				break
			}
		}
		if depth > best {
			for range 20 { // it may be writing just now
				b, _ := os.ReadFile(f)
				if strings.Contains(string(b), "\n") {
					break
				}
				time.Sleep(time.Millisecond)
			}
			b, err1 := os.ReadFile(f)
			i, err2 := os.Stat(f)
			if err1 == nil && err2 == nil {
				best, state, at = depth, string(b), i.ModTime()
			}
		}
	}
	if best == 0 {
		return "", at, errors.New("no shell here that tells what it does: that takes a bash started since wmfs/setup.sh ran, and no other window of the same program")
	}
	return state, at, nil
}

func parent(pid int) int {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return 0
	}
	f := strings.Fields(string(b[strings.LastIndexByte(string(b), ')')+1:])) // the name may have anything in it
	if len(f) < 2 {
		return 0
	}
	p, _ := strconv.Atoi(f[1])
	return p
}

// command is win/N/cmd, as p9wm has it.
func (t *terminals) command(w Win) (string, error) {
	state, at, err := shell(w)
	if err != nil {
		return "", err
	}
	var c wmsrv.Command
	head, cmd, _ := strings.Cut(state, "\n")
	c.Cmd = strings.TrimRight(cmd, "\n")
	st, done := strings.CutPrefix(head, "prompt ")
	c.Prompt = done
	c.Status, _ = strconv.Atoi(st)
	switch {
	case c.Cmd == "": // none yet
	case !done || strings.Contains(c.Cmd, "clear") || strings.Contains(c.Cmd, "reset"):
		s, err := t.text(w)
		if err != nil {
			return "", err
		}
		c.Output = wmsrv.LastOutput(s, c.Cmd, "", done)
	default:
		// The shell was perhaps faster than foot, which takes what is printed
		// and our key in any order; but by a second key it has it all.
		if time.Since(at) < 300*time.Millisecond {
			t.ask(w, "view", time.Second)
		}
		if c.Output, err = t.ask(w, "output", time.Second); err == errSilent || err == nil && c.Output == "" {
			// No marks, or nothing between them. foot 1.28 says that also of the
			// command with which a window is full for the first time.
			var s string
			if s, err = t.text(w); err == nil {
				last := c.Cmd[strings.LastIndexByte(c.Cmd, '\n')+1:]
				if c.Cut = !strings.Contains(s, last); c.Cut { // more than foot keeps
					s = strings.TrimSuffix(s, "\n")
					s = strings.TrimRight(s[:strings.LastIndexByte(s, '\n')+1], "\n") // without the prompt, and a blank line before it
					c.Output = s + "\n"
				} else {
					c.Output = wmsrv.LastOutput(s, c.Cmd, "", done)
				}
			}
		}
		if err != nil {
			return "", err
		}
	}
	b, err := json.Marshal(c)
	return string(b) + "\n", err
}

// bracketed is text for a shell to take as one, line breaks and all.
func bracketed(w Win, s string) string {
	if state, _, err := shell(w); err == nil && strings.HasPrefix(state, "prompt ") {
		return "\x1b[200~" + s + "\x1b[201~"
	}
	return s
}

func terminalCommand() string {
	for _, c := range []string{"omarchy-launch-terminal", "xdg-terminal-exec", "foot", "kitty", "alacritty"} {
		if _, err := exec.LookPath(c); err == nil {
			return c
		}
	}
	return "foot"
}
