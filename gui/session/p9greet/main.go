// P9greet is the login screen: a p9wm with nothing in it but p9ui's :login. It
// isn't root; greetd, which is, starts it as a user of its own, checks the
// passwords and starts the sessions (greetd.go; doc/INSTALL.org). Between greetd
// and the screen it serves /wm/login:
//
//	ctl       user NAME | answer TEXT | cancel | start SESSION | poweroff |
//	          reboot | suspend
//	event     ask, show, say, error, denied, ready, started
//	users     who can log in here, a line each: NAME, a tab, their full name
//	sessions  what they can start, a line each; the first is the usual one
//	last      who was the last, and in the next line their session
//	host      this machine's name
//
// So a login screen of your own is a script (-ui FILE), or any program that
// can read and write files.
//
//	p9greet [-users NAME,...] [-session 'NAME=COMMAND']... [-wallpaper FILE]
//	        [-init FILE] [-ui FILE] [theme.KEY=VALUE...]
//
// Sessions are p9wm (p9run), those of -session (before it), and the Wayland ones in
// $XDG_DATA_DIRS/wayland-sessions. The log is ~/.local/state/p9/greet.log.
package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"plan9linux/9p/srv9p"
	"plan9linux/9p/usage"
	"plan9linux/gui/lua"
	"plan9linux/gui/wmsrv"
)

type choice struct{ name, cmd string }

type greeter struct {
	todo     chan string // for greetd
	events   wmsrv.Events
	users    string
	sessions []choice
	state    string // the directory of last

	mu         sync.Mutex
	user, sess string // being tried
}

func (g *greeter) ctl(m string) error {
	m = strings.TrimSuffix(m, "\n") // and no more: a password may end in a space
	if strings.ContainsAny(m, "\n\x00") || len(m) > 4000 {
		return errors.New("one line, not that long")
	}
	verb, rest, _ := strings.Cut(m, " ")
	g.mu.Lock()
	defer g.mu.Unlock()
	switch verb {
	case "user":
		if rest == "" {
			return errors.New("user NAME")
		}
		g.user = rest
	case "answer":
	case "cancel", "poweroff", "reboot", "suspend":
		m = verb
	case "start":
		i := slices.IndexFunc(g.sessions, func(c choice) bool { return c.name == rest })
		if i < 0 {
			return errors.New("no such session")
		}
		g.sess = rest
		m = "start " + g.sessions[i].cmd
	default:
		return errors.New("want user, answer, cancel, start, poweroff, reboot or suspend")
	}
	select {
	case g.todo <- m:
		return nil
	default:
		return errors.New("greetd is still busy")
	}
}

// started remembers who it was, for last.
func (g *greeter) started() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := os.WriteFile(filepath.Join(g.state, "last"), []byte(g.user+"\n"+g.sess+"\n"), 0600); err != nil {
		log.Print(err)
	}
}

// people are the users of a passwd file that are persons.
func people(passwd string) string {
	var b strings.Builder
	for l := range strings.Lines(passwd) {
		f := strings.Split(strings.TrimSpace(l), ":")
		if len(f) != 7 {
			continue
		}
		uid, err := strconv.Atoi(f[2])
		shell := filepath.Base(f[6])
		if err != nil || uid < 1000 || uid >= 60000 || shell == "nologin" || shell == "false" {
			continue
		}
		full, _, _ := strings.Cut(f[4], ",")
		fmt.Fprintf(&b, "%s\t%s\n", f[0], full)
	}
	return b.String()
}

// entry is what a .desktop file starts, if it is to be offered.
func entry(text string) (c choice, ok bool) {
	in := false
	for l := range strings.Lines(text) {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, "[") {
			in = l == "[Desktop Entry]"
			continue
		}
		k, v, _ := strings.Cut(l, "=")
		if k, v = strings.TrimSpace(k), strings.TrimSpace(v); !in {
			continue
		}
		switch k {
		case "Name":
			c.name = v
		case "Exec":
			var f []string
			for _, w := range strings.Fields(v) {
				if len(w) != 2 || w[0] != '%' { // %U and the like
					f = append(f, w)
				}
			}
			c.cmd = "exec " + strings.ReplaceAll(strings.Join(f, " "), "%%", "%")
		case "TryExec":
			if _, err := exec.LookPath(v); err != nil {
				return c, false
			}
		case "Hidden", "NoDisplay":
			if v == "true" {
				return c, false
			}
		}
	}
	return c, c.name != "" && c.cmd != ""
}

func installed() (l []choice) {
	dirs := os.Getenv("XDG_DATA_DIRS")
	if dirs == "" {
		dirs = "/usr/local/share:/usr/share:/run/current-system/profile/share"
	}
	for _, d := range filepath.SplitList(dirs) {
		files, _ := filepath.Glob(filepath.Join(d, "wayland-sessions", "*.desktop"))
		for _, f := range files {
			b, err := os.ReadFile(f)
			if err != nil {
				continue
			}
			if c, ok := entry(string(b)); ok {
				l = append(l, c)
			}
		}
	}
	return l
}

func quoted(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func start(name string, args ...string) (*exec.Cmd, error) {
	c := exec.Command(name, args...)
	c.Stdout, c.Stderr = os.Stderr, os.Stderr
	return c, c.Start()
}

const help = `usage: p9greet [flags] [theme.KEY=VALUE...]

The login screen, for greetd to start (doc/INSTALL.org). It offers p9wm, the
sessions of -session, and the Wayland ones that are installed. The log is
~/.local/state/p9/greet.log.
`

func main() {
	log.SetFlags(log.LstdFlags)
	log.SetPrefix("p9greet: ")
	users := flag.String("users", "", "who to offer, NAME,NAME (default: all persons in /etc/passwd; none: a name is typed)")
	wallpaper := flag.String("wallpaper", ":pines", "a png or jpeg; empty: none")
	init := flag.String("init", "", "p9wm's policy, in place of our own")
	ui := flag.String("ui", ":login", "p9ui's script")
	backend := flag.String("b", "kms", "p9wm's backend; headless is for tests")
	size := flag.String("size", "1024x768", "headless: the screen's")
	g := &greeter{todo: make(chan string, 16)}
	flag.Func("session", "NAME=COMMAND: a session to offer; the first is the usual one", func(s string) error {
		name, cmd, ok := strings.Cut(s, "=")
		if !ok || name == "" || cmd == "" {
			return errors.New("want NAME=COMMAND")
		}
		g.sessions = append(g.sessions, choice{name, cmd})
		return nil
	})
	usage.Parse(help)

	path := os.Getenv("GREETD_SOCK")
	if path == "" {
		log.Fatal("greetd starts this (no $GREETD_SOCK)")
	}
	os.Unsetenv("GREETD_SOCK")
	conn, err := net.Dial("unix", path)
	if err != nil {
		log.Fatal(err)
	}

	home, _ := os.UserHomeDir()
	g.state = filepath.Join(home, ".local", "state", "p9")
	if err := os.MkdirAll(g.state, 0700); err != nil {
		log.Print(err)
	} else if f, err := os.Create(filepath.Join(g.state, "greet.log")); err != nil {
		log.Print(err)
	} else {
		os.Stderr = f
		log.SetOutput(f)
	}

	switch *users {
	case "":
		b, err := os.ReadFile("/etc/passwd")
		if err != nil {
			log.Print(err)
		}
		g.users = people(string(b))
	case "none":
	default:
		g.users = strings.ReplaceAll(*users, ",", "\n") + "\n"
	}
	if self, err := os.Executable(); err == nil {
		run := filepath.Join(filepath.Dir(self), "p9run")
		if _, err := os.Stat(run); err == nil {
			g.sessions = append(g.sessions, choice{"p9wm", "exec " + quoted(run)})
		}
	}
	g.sessions = append(g.sessions, installed()...)
	seen := map[string]bool{}
	g.sessions = slices.DeleteFunc(g.sessions, func(c choice) bool {
		was := seen[c.name]
		seen[c.name] = true
		return was
	})

	os.Exit(g.run(conn, *backend, *size, *init, *ui, *wallpaper, flag.Args()))
}

func (g *greeter) run(conn net.Conn, backend, size, init, ui, wallpaper string, theme []string) int {
	srv := wmsrv.SrvDir()
	if err := os.MkdirAll(srv, 0700); err != nil {
		log.Print(err)
		return 1
	}
	os.Setenv("P9SRV", srv)
	os.Remove(filepath.Join(srv, "wsys")) // the last one's, if it was killed
	if init == "" {
		init = filepath.Join(srv, "greet.lua")
		if err := os.WriteFile(init, lua.Greet, 0600); err != nil {
			log.Print(err)
			return 1
		}
	}
	os.Setenv("P9GREET_WALLPAPER", wallpaper)
	term := make(chan os.Signal, 1) // greetd is stopped: p9wm mustn't keep the screen
	signal.Notify(term, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	wm, err := start("p9wm", "-b", backend, "-size", size, "-srv", srv, "-init", init)
	if err != nil {
		log.Print(err)
		return 1
	}
	ended := make(chan error, 1)
	go func() { ended <- wm.Wait() }()

	var w *wmsrv.WM
	for w == nil {
		if w, err = wmsrv.Dial(nil); err == nil {
			break
		}
		select {
		case err := <-ended:
			log.Printf("p9wm: %v", err)
			return 1
		case <-term:
			wm.Process.Signal(syscall.SIGTERM)
			return 1
		case <-time.After(20 * time.Millisecond):
		}
	}
	go func() {
		if err := wmsrv.Serve(w, "login", g.tree(), nil); err != nil {
			log.Print(err)
			w.Ctl("quit")
		}
	}()
	go func() { // the screen, for as long as there is one
		for {
			if _, err := w.Read("login/host"); err != nil { // not served yet
				time.Sleep(20 * time.Millisecond)
				continue
			}
			c, err := start("p9ui", append([]string{ui}, theme...)...)
			if err == nil {
				err = c.Wait()
			}
			log.Printf("p9ui %s ended: %v; again", ui, err)
			time.Sleep(time.Second)
		}
	}()
	in := make(chan bool, 1)
	go func() {
		err := (&greetd{conn: conn, event: g.events.Send}).serve(g.todo)
		if err != nil {
			log.Printf("greetd: %v", err)
		} else {
			g.started()
		}
		in <- err == nil
	}()
	ok := false
	select {
	case err := <-ended:
		log.Printf("p9wm: %v", err)
		return 1
	case <-term:
	case ok = <-in:
	}
	w.Ctl("quit")
	select {
	case <-ended:
	case <-time.After(2 * time.Second):
		wm.Process.Kill()
		<-ended
	}
	if !ok {
		return 1
	}
	return 0
}

func (g *greeter) tree() srv9p.Node {
	text := func(name string, get func() (string, error)) srv9p.Node {
		return &srv9p.TextFile{Name: name, Perm: 0400, Get: get}
	}
	return srv9p.NewDir("/", 0555,
		&srv9p.TextFile{Name: "ctl", Perm: 0200, Put: g.ctl},
		&srv9p.OpenFile{Name: "event", Perm: 0400, New: func(context.Context, uint8) (srv9p.Handle, error) {
			return g.events.Open(), nil
		}},
		text("users", func() (string, error) { return g.users, nil }),
		text("sessions", func() (string, error) {
			var b bytes.Buffer
			for _, c := range g.sessions {
				fmt.Fprintln(&b, c.name)
			}
			return b.String(), nil
		}),
		text("last", func() (string, error) {
			b, _ := os.ReadFile(filepath.Join(g.state, "last"))
			return string(b), nil
		}),
		text("host", func() (string, error) {
			h, err := os.Hostname()
			return h + "\n", err
		}))
}
