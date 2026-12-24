// Command p9desk opens the desktop of another machine in a window here:
//
//	p9desk [-u user] [-sound=false] [-mic=false] host [p9wm flags]
//
// It is a new desktop, p9wm with its default policy, not what is on that
// machine's screen. Programs in it are that machine's, and use its network;
// the screen, keyboard, mouse, snarf buffer, speakers and microphone are
// ours. It ends when the window is closed, the desktop is quit, or the
// connection is lost.
//
// The window has all the keys, those that are bound here too. super-escape
// takes them back, and gives them again.
//
// Here it needs p9wm, p9d and p9mountd; there, this package, p9d -listen,
// p9mountd, and a line "cpu rw USER" in ~/.config/p9/exports. rcpu does the
// connecting: while the desktop is open, that machine can read and write our
// files, as with any rcpu.
//
// How: "p9desk -in" runs here in a namespace of its own, with a new window on
// /wm and our sound (/srv/dev) in a directory, and calls rcpu. That runs
// "p9desk -there" on the other machine, which finds both under /mnt/term, and
// starts a p9d and "p9wm -b win" for this desktop alone.
package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

type list []string

func (l *list) String() string     { return strings.Join(*l, " ") }
func (l *list) Set(s string) error { *l = append(*l, s); return nil }

var (
	in    = flag.Bool("in", false, "for p9desk itself: in the namespace here")
	there = flag.Bool("there", false, "for p9desk itself: on the other machine")
	user  = flag.String("u", "", "`user` to be there: picks a key from ~/.config/p9/keys")
	path  = flag.String("p", "p9desk", "p9desk's `path` there, if it isn't in $PATH")
	sound = flag.Bool("sound", true, "play its sound here")
	mic   = flag.Bool("mic", true, "programs there may record from the microphone here")
	dev   = flag.String("dev", "", "for p9desk itself: where our sound is, there")
	xkb   list
)

func main() {
	log.SetFlags(0)
	log.SetPrefix("p9desk: ")
	flag.Var(&xkb, "xkb", "for p9desk itself: a variable of the keyboard's `layout`")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: p9desk [-u user] [-p path] [-sound=false] [-mic=false] host [p9wm flags]\n"+
			"super-escape in the window: keys for the desktop here, or there again")
	}
	flag.Parse()
	var err error
	switch {
	case *there:
		err = far(flag.Args())
	case flag.NArg() < 1:
		flag.Usage()
		os.Exit(2)
	case *in:
		err = near(flag.Arg(0), flag.Args()[1:])
	default:
		err = enter()
	}
	if ee := (*exec.ExitError)(nil); errors.As(err, &ee) && ee.ExitCode() > 0 {
		os.Exit(ee.ExitCode()) // it has said why
	} else if err != nil {
		log.Fatal(err)
	}
}

// beside is a program of ours: next to this one, else in $PATH.
func beside(name string) string {
	if exe, err := os.Executable(); err == nil {
		p := filepath.Join(filepath.Dir(exe), name)
		if syscall.Access(p, 1) == nil {
			return p
		}
	}
	return name
}

func p9(args ...string) error {
	c := exec.Command(beside("p9"), args...)
	c.Stderr = os.Stderr
	return c.Run()
}

// ---- here ----

// enter runs p9desk again, in a new namespace.
func enter() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	p, err := exec.LookPath(beside("p9"))
	if err != nil {
		return err
	}
	return syscall.Exec(p, append([]string{"p9", "rfork", exe, "-in"}, os.Args[1:]...), os.Environ())
}

func near(host string, args []string) error {
	if _, err := os.Stat("/srv/wsyswin"); err != nil {
		return errors.New("no p9wm here to show it in (no /srv/wsyswin)")
	}
	if err := p9("mount", "/srv/wsyswin", "/wm", "new"); err != nil {
		return fmt.Errorf("no window: %w", err)
	}
	if err := os.WriteFile("/wm/label", []byte(host), 0); err != nil {
		log.Print(err)
	}
	cmd := []string{*path, "-there", fmt.Sprintf("-sound=%t", *sound), fmt.Sprintf("-mic=%t", *mic)}
	if *sound || *mic {
		dir, err := os.MkdirTemp(os.Getenv("XDG_RUNTIME_DIR"), "p9desk-dev.")
		if err != nil {
			return err
		}
		defer os.Remove(dir)
		if err := p9("mount", "/srv/dev", dir); err != nil {
			log.Printf("no sound: %v", err)
		} else {
			defer p9("unmount", dir)
			cmd = append(cmd, "-dev", dir)
		}
	}
	for _, k := range []string{"RULES", "MODEL", "LAYOUT", "VARIANT", "OPTIONS"} {
		if v := os.Getenv("XKB_DEFAULT_" + k); v != "" {
			cmd = append(cmd, "-xkb", "XKB_DEFAULT_"+k+"="+v)
		}
	}
	rcpu := []string{"rcpu"}
	if *user != "" {
		rcpu = append(rcpu, "-u", *user)
	}
	rcpu = append(append(append(rcpu, "-h", host, "-c"), append(cmd, "--")...), args...)
	c := exec.Command(beside("p9"), rcpu...) // no terminal: its input is /dev/null
	c.Dir = "/"
	c.Stdout, c.Stderr = os.Stderr, os.Stderr
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // signals come by us

	sig := make(chan os.Signal, 4)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	closed := make(chan bool, 1)
	go func() {
		untilClosed()
		closed <- true
	}()
	if err := c.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- c.Wait() }()
	select {
	case err := <-done:
		return err
	case <-closed:
	case <-sig:
	}
	// p9wm there sees the window go. If the connection is dead it doesn't:
	// rcpu hangs up after two seconds.
	c.Process.Signal(syscall.SIGHUP)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		c.Process.Kill()
		<-done
	}
	return nil
}

// untilClosed returns when the window is gone.
func untilClosed() {
	id, err := os.ReadFile("/wm/winid")
	if err != nil {
		return
	}
	f, err := os.Open("/wm/event")
	if err != nil {
		return
	}
	defer f.Close()
	want := "close " + strings.TrimSpace(string(id))
	for s := bufio.NewScanner(f); s.Scan(); {
		if s.Text() == want {
			return
		}
	}
}

// ---- there ----

func far(args []string) error {
	runtime.LockOSThread() // Pdeathsig is about this thread
	if _, err := os.Stat("/wm/winid"); err != nil {
		return errors.New("rcpu brought no window (no /wm/winid): does p9mountd run on this machine?")
	}
	// Its sockets are its own: this machine may have a p9wm already.
	dir, err := os.MkdirTemp(os.Getenv("XDG_RUNTIME_DIR"), "p9desk.")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	srv, ns := filepath.Join(dir, "srv"), filepath.Join(dir, "ns")
	if err := errors.Join(os.Mkdir(srv, 0700), os.Mkdir(ns, 0700)); err != nil {
		return err
	}
	for _, k := range []string{"WAYLAND_DISPLAY", "WAYLAND_SOCKET", "DISPLAY", "XAUTHORITY", "winid", "wsysid", "DEVDRAW", "WM", "P9CTL"} {
		os.Unsetenv(k)
	}
	if os.Getenv("XDG_RUNTIME_DIR") == "" {
		os.Setenv("XDG_RUNTIME_DIR", dir)
	}
	for _, v := range xkb {
		if k, v, _ := strings.Cut(v, "="); strings.HasPrefix(k, "XKB_DEFAULT_") {
			os.Setenv(k, v)
		}
	}
	if exe, err := os.Executable(); err == nil { // p9wm runs p9
		os.Setenv("PATH", filepath.Dir(exe)+":"+os.Getenv("PATH"))
	}
	os.Setenv("P9SRV", srv)
	os.Setenv("NAMESPACE", ns)
	if err := p9("bind", srv, "/srv"); err != nil { // or programs would mount what the machine's p9d has
		return err
	}

	sig := make(chan os.Signal, 4)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)

	p9dPath := os.Getenv("P9D")
	if p9dPath == "" {
		p9dPath = beside("p9d")
	}
	d := child(p9dPath, "-srv", srv)
	if err := d.Start(); err != nil {
		return err
	}
	defer func() {
		d.Process.Signal(syscall.SIGTERM)
		d.Wait()
	}()
	for i := 0; ; i++ {
		if _, err := os.Stat(filepath.Join(srv, "p9d")); err == nil {
			break
		} else if i == 100 {
			return errors.New("p9d didn't start")
		}
		time.Sleep(20 * time.Millisecond)
	}

	if *dev != "" {
		undo, err := startSound(dir, filepath.Join("/mnt/term", *dev, "audio"), *sound, *mic)
		if err != nil {
			log.Printf("no sound: %v", err)
		}
		defer undo()
	}

	argv := append([]string{beside("p9wm"), "-b", "win", "-wl", "-srv", srv}, args...)
	if run := beside("p9run"); filepath.IsAbs(run) { // it knows where plan9port and kitty are
		argv = append([]string{run, "-env"}, argv...)
	}
	w := child(argv[0], argv[1:]...)
	if err := w.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- w.Wait() }()
	select {
	case err = <-done:
		return err
	case <-sig:
		w.Process.Signal(syscall.SIGTERM)
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		w.Process.Kill()
		<-done
	}
	return nil
}

// child is a program that doesn't outlive us.
func child(name string, args ...string) *exec.Cmd {
	c := exec.Command(name, args...)
	c.Dir = os.Getenv("HOME")
	c.Stdout, c.Stderr = os.Stderr, os.Stderr
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGTERM}
	return c
}
