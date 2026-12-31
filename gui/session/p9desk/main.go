// Command p9desk opens the desktop of another machine in a window here, by ssh:
//
//	p9desk [-sound=false] [-mic=false] [user@]host[!port] [p9wm flags]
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
// Here it needs p9wm, p9d, p9mountd and ssh; there, this package, p9mountd and
// sshd. That machine gets the window and our sound, no files.
//
// How: "p9desk -in" runs here in a namespace of its own, with a new window on
// /wm and our sound (/srv/dev) in a directory, and serves both to ssh (ssh.go).
// That runs "p9desk -there" on the other machine, which mounts them on /mnt/term,
// and starts a p9d and "p9wm -b win" for this desktop alone.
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

	"plan9linux/9p/usage"
	"runtime"
	"strings"
	"syscall"
	"time"
)

var (
	in    = flag.Bool("in", false, usage.Internal+"in the namespace here")
	there = flag.Bool("there", false, usage.Internal+"on the other machine, at the end of an ssh")
	path  = flag.String("p", "", "p9desk's `path` there, if it isn't in $PATH")
	sound = flag.Bool("sound", true, "play its sound here")
	films = flag.Int("jpeg", 75, "`quality`, 1 to 100, of what moves and is no text, until it is still; 0: as good as there, but slow")
	mic   = flag.Bool("mic", true, "programs there may record from the microphone here")
)

const help = `usage: p9desk [flags] [user@]host[!port] [p9wm flags]

Open a new desktop of another machine in a window here, by ssh, with our sound
and microphone. super-escape in the window: keys for the desktop here, or there
again.
`

func main() {
	log.SetFlags(0)
	log.SetPrefix("p9desk: ")
	usage.Parse(help)
	var err error
	switch {
	case *there:
		err = enterThere()
	case flag.NArg() < 1:
		usage.Fail(help)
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
	dir := "" // where our sound is
	if *sound || *mic {
		d, err := os.MkdirTemp(os.Getenv("XDG_RUNTIME_DIR"), "p9desk-dev.")
		if err != nil {
			return err
		}
		defer os.Remove(d)
		if err := p9("mount", "/srv/dev", d); err != nil {
			log.Printf("no sound: %v", err)
			*sound, *mic = false, false
		} else {
			defer p9("unmount", d)
			dir = d
		}
	}
	var xkb []string
	for _, k := range []string{"RULES", "MODEL", "LAYOUT", "VARIANT", "OPTIONS"} {
		if v := os.Getenv("XKB_DEFAULT_" + k); v != "" {
			xkb = append(xkb, "XKB_DEFAULT_"+k+"="+v)
		}
	}
	c, serve, err := overSSH(host, dir, request{Sound: *sound, Mic: *mic, JPEG: films, XKB: xkb, Args: args})
	if err != nil {
		return err
	}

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
	go func() {
		serve() // until the connection ends
		done <- c.Wait()
	}()
	select {
	case err := <-done:
		return err
	case <-closed:
	case <-sig:
	}
	// p9wm there sees the window go, and p9desk there the connection.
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

func far() error {
	runtime.LockOSThread() // Pdeathsig is about this thread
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

	r, err := takeStdio(srv, func() {
		select {
		case sig <- syscall.SIGHUP:
		default:
		}
	})
	if err != nil {
		return err
	}
	for _, v := range r.XKB {
		if k, v, _ := strings.Cut(v, "="); strings.HasPrefix(k, "XKB_DEFAULT_") {
			os.Setenv(k, v)
		}
	}
	if r.JPEG != nil {
		os.Setenv("P9WM_JPEG", fmt.Sprint(*r.JPEG))
	}
	if r.Sound || r.Mic {
		undo, err := startSound(dir, "/mnt/term/audio", r.Sound, r.Mic)
		if err != nil {
			log.Printf("no sound: %v", err)
		}
		defer undo()
	}

	argv := append([]string{beside("p9wm"), "-b", "win", "-wl", "-srv", srv}, r.Args...)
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
