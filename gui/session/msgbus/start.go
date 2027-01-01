package msgbus

import (
	"bufio"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

var startTime = 25 * time.Second

// start is a service that was called and isn't there yet.
type start struct {
	wait  []waiting
	timer *time.Timer
}

// waiting is a call to it, or a StartServiceByName.
type waiting struct {
	from *conn
	m    *message
}

// start has w wait for name, which it starts. false: nobody knows how.
func (b *Bus) start(name string, w waiting) bool {
	s := b.starting[name]
	if s == nil {
		var cmd []string
		if !slices.Contains(b.Wait, name) {
			if cmd = b.command(name); cmd == nil {
				return false
			}
		}
		s = &start{}
		b.starting[name] = s
		s.timer = time.AfterFunc(startTime, func() { b.gaveUp(name, s, "TimedOut", name+" was started, and didn't come") })
		if cmd != nil {
			c := exec.Command(cmd[0], cmd[1:]...)
			c.Env = append(append(os.Environ(), b.Env...), "DBUS_STARTER_BUS_TYPE=session")
			c.Stderr = os.Stderr
			c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
			go func() {
				err := c.Run()
				if err != nil {
					b.log(name + ": " + err.Error())
				}
				// one that ends well may have left another behind
				var e *exec.ExitError
				if errors.As(err, &e) {
					b.gaveUp(name, s, "Spawn.ChildExited", name+": "+err.Error())
				} else if err != nil {
					b.gaveUp(name, s, "Spawn.ExecFailed", name+": "+err.Error())
				}
			}()
		}
	}
	w.m.fds.hold()
	s.wait = append(s.wait, w)
	return true
}

// started is when c has name: it gets what waited.
func (b *Bus) started(name string, c *conn) {
	s := b.starting[name]
	if s == nil {
		return
	}
	delete(b.starting, name)
	s.timer.Stop()
	for _, w := range s.wait {
		if w.m.field[fDestination] == name {
			b.pass(w.from, w.m, c)
		} else {
			b.answer(w.from, w.m, uint32(1))
		}
		w.m.fds.drop()
	}
}

func (b *Bus) gaveUp(name string, s *start, why, text string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.starting[name] != s {
		return
	}
	delete(b.starting, name)
	s.timer.Stop()
	for _, w := range s.wait {
		b.fail(w.from, w.m, why, text)
		w.m.fds.drop()
	}
}

// serviceIn reads a .service file.
func serviceIn(file string) (name, cmd string) {
	f, err := os.Open(file)
	if err != nil {
		return "", ""
	}
	defer f.Close()
	in := false
	for s := bufio.NewScanner(f); s.Scan(); {
		l := strings.TrimSpace(s.Text())
		if strings.HasPrefix(l, "[") {
			in = l == "[D-BUS Service]"
		}
		k, v, _ := strings.Cut(l, "=")
		if k, v = strings.TrimSpace(k), strings.TrimSpace(v); in && k == "Name" {
			name = v
		} else if in && k == "Exec" {
			cmd = v
		}
	}
	return name, cmd
}

// command is how to start name. Its file is mostly called so, but needn't be.
func (b *Bus) command(name string) []string {
	if !goodName.MatchString(name) {
		return nil
	}
	for _, d := range b.Dirs {
		if n, c := serviceIn(filepath.Join(d, name+".service")); n == name {
			return split(c)
		}
		l, _ := filepath.Glob(filepath.Join(d, "*.service"))
		for _, f := range l {
			if n, c := serviceIn(f); n == name {
				return split(c)
			}
		}
	}
	return nil
}

func (b *Bus) services() (names []string) {
	names = append(names, b.Wait...)
	for _, d := range b.Dirs {
		l, _ := filepath.Glob(filepath.Join(d, "*.service"))
		for _, f := range l {
			if n, _ := serviceIn(f); goodName.MatchString(n) {
				names = append(names, n)
			}
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// split is a command's words, quoted as for a shell; nil: none, or a quote
// that doesn't end.
func split(s string) (words []string) {
	var w []byte
	in, quote := false, byte(0)
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case quote != 0 && c == quote:
			quote = 0
		case c == '\\' && quote != '\'' && i+1 < len(s):
			i++
			w, in = append(w, s[i]), true
		case quote != 0:
			w = append(w, c)
		case c == '"' || c == '\'':
			quote, in = c, true
		case c == ' ' || c == '\t':
			if in {
				words = append(words, string(w))
			}
			w, in = nil, false
		default:
			w, in = append(w, c), true
		}
	}
	if quote != 0 {
		return nil
	}
	if in {
		words = append(words, string(w))
	}
	return words
}
