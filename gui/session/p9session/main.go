// P9session is what a p9wm desktop has beside its window manager, as files in
// p9wm's /wm (gui/p9wm/services.go): /wm/notify, the notifications (notify.go);
// /wm/tray, other programs' icons for the bar (tray.go);
// /wm/media, what plays (media.go); /wm/clip, what was in the snarf buffer
// (clip.go); /wm/choose, which file a program may have (choose.go); /wm/settings,
// colours and wallpaper (settings.go); and /wm/session, which keeps the
// desktop's programs running, and locks and ends it:
//
//	ctl        lock | logout | idle MINUTES | restart NAME | stop NAME | start NAME
//	state      locked or unlocked
//	event      read: the state, then each change of it
//	programs   what it runs, a line each: NAME running|stopped|ended PID
//	idle       after how many minutes without input it locks; 0: never
//	power      the same and the others, a line each: idle, off, suspend, awake
//
// ctl also takes off MINUTES, when the monitors go off (a minute if it is
// locked), suspend MINUTES [battery], when the machine sleeps, and awake 1:
// none of these, for now. A little before the first of them it is dimmed.
//
//	p9msg -w session/ctl lock
//
// A program in a window of its own namespace (p9wm -ns) has state and event
// only.
//
//	p9session [-bus] [-only NAME,...] [COMMAND...]
//
// -only: these of session, settings, notify, clip, choose, tray, media, dbus,
// which is D-Bus's notifications in notify, and portal, D-Bus's questions in
// choose and more (portal.go). Without it tray, media, dbus and portal are only
// for p9run's own p9wm: another mustn't take the icons and notifications of the
// desktop it is in. Without session nothing locks,
// and no COMMAND is run: for a p9wm in a window, say.
//
// -bus: if there is no D-Bus session bus, be it (bus.go).
//
// Each COMMAND, and each line of ~/.config/p9wm/session/run, is a shell
// command, whose name is its first word's last part. One that fails is
// started again; one that exits with 0 is done. They end with p9wm.
//
// It locks when nobody has touched anything for a while, unless a window
// shows what is watched, like a film (/wm/idle), before the machine sleeps
// (sleep.go), and when the lid closes or the machine wakes up (wake.go). The minutes are in ~/.config/p9wm/session/idle; 10
// without it. off, beside it, is 11, and suspend 0.
//
// It is p9wm that locks the screen (gui/p9wm/lock.go), so nothing that
// happens to p9session, or to what it runs, unlocks it.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"plan9linux/9p/srv9p"
	"plan9linux/9p/usage"
	"plan9linux/gui/wmsrv"
)

type program struct {
	name, cmd string
	want      bool
	pid       int           // 0: not running
	wake      chan struct{} // want changed, or a restart is asked for
}

type session struct {
	wm     *wmsrv.WM
	events wmsrv.Events

	mu       sync.Mutex
	locked   bool
	toldLock bool // by an event
	ending   bool
	after    times
	awake    bool
	touched  bool // since the last look
	real     bool // p9wm has the display: not in a window, nor a test
	light    light
	reidle   chan struct{} // idle changed, or it was unlocked
	progs    []*program
	left     sync.WaitGroup
}

func (s *session) state() string { // with mu held
	if s.locked {
		return "locked"
	}
	return "unlocked"
}

// told is a line of p9wm's event.
func (s *session) told(line string) {
	switch {
	case line == "locked 1", line == "locked 0":
		s.mu.Lock()
		defer s.mu.Unlock()
		s.locked, s.toldLock = line == "locked 1", true
		s.events.Send(s.state())
		s.poke()
	case line == "touched", line == "screen on":
		s.mu.Lock()
		defer s.mu.Unlock()
		s.touched = true
		s.poke()
	case line == "lid 1":
		go s.lidClosed()
	case strings.HasPrefix(line, "nolock "): // the lock key: nobody else to tell
		go s.complain(strings.TrimPrefix(line, "nolock "))
	}
}

func (s *session) complain(m string) {
	log.Print(m)
	if err := s.wm.Write("notify/urgent", m); err != nil {
		log.Printf("notify: %v", err)
	}
}

func (s *session) ctl(m string) error {
	f := strings.Fields(m)
	switch {
	case len(f) == 1 && f[0] == "lock":
		return s.wm.Ctl("lock")
	case len(f) >= 2 && (f[0] == "idle" || f[0] == "off" || f[0] == "suspend"):
		s.mu.Lock()
		defer s.mu.Unlock()
		if err := s.after.set(f); err != nil {
			return err
		}
		s.poke()
		return nil
	case m == "awake 1", m == "awake 0":
		s.mu.Lock()
		defer s.mu.Unlock()
		s.awake = m == "awake 1"
		s.poke()
		return nil
	case len(f) == 1 && f[0] == "logout":
		// p9run looks for it, to end the login too
		os.WriteFile(filepath.Join(wmsrv.SrvDir(), "logout"), nil, 0600)
		return s.wm.Ctl("quit")
	case len(f) == 2 && (f[0] == "start" || f[0] == "stop" || f[0] == "restart"):
		s.mu.Lock()
		defer s.mu.Unlock()
		i := slices.IndexFunc(s.progs, func(p *program) bool { return p.name == f[1] })
		if i < 0 {
			return errors.New("no such program")
		}
		p := s.progs[i]
		p.want = f[0] != "stop"
		if p.pid != 0 && f[0] != "start" {
			syscall.Kill(-p.pid, syscall.SIGTERM)
		}
		select {
		case p.wake <- struct{}{}:
		default:
		}
		return nil
	}
	return errors.New("want lock, logout, idle, off or suspend and minutes, awake 0 or 1, or start, stop or restart and a program")
}

func (s *session) programs() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var b strings.Builder
	for _, p := range s.progs {
		switch {
		case p.pid != 0:
			fmt.Fprintf(&b, "%s running %d\n", p.name, p.pid)
		case p.want:
			fmt.Fprintf(&b, "%s ended\n", p.name)
		default:
			fmt.Fprintf(&b, "%s stopped\n", p.name)
		}
	}
	return b.String(), nil
}

func (s *session) add(cmd string) {
	f := strings.Fields(cmd)
	if len(f) == 0 {
		return
	}
	base := filepath.Base(f[0])
	name := base
	for n := 2; slices.ContainsFunc(s.progs, func(p *program) bool { return p.name == name }); n++ {
		name = fmt.Sprintf("%s.%d", base, n)
	}
	s.progs = append(s.progs, &program{name: name, cmd: cmd, want: true, wake: make(chan struct{}, 1)})
}

// keep runs p for as long as it is wanted.
func (s *session) keep(p *program) {
	defer s.left.Done()
	runtime.LockOSThread() // Pdeathsig is about the thread
	again := time.Second
	for {
		c := exec.Command("sh", "-c", "exec "+p.cmd)
		c.Stdout, c.Stderr = os.Stderr, os.Stderr
		c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGTERM}
		var err error
		s.mu.Lock()
		if s.ending {
			s.mu.Unlock()
			return
		}
		run := p.want
		if run {
			if err = c.Start(); err == nil {
				p.pid = c.Process.Pid
			}
		}
		s.mu.Unlock()
		t0 := time.Now()
		if run && err == nil {
			err = c.Wait()
			s.mu.Lock()
			p.pid = 0
			s.mu.Unlock()
		}
		var wait <-chan time.Time // nil: until it is asked for
		s.mu.Lock()
		run = run && p.want && !s.ending
		s.mu.Unlock()
		if run && err != nil {
			if time.Since(t0) > time.Minute {
				again = time.Second
			}
			log.Printf("%s: %v; again in %v", p.name, err, again)
			wait = time.After(again)
			again = min(2*again, time.Minute)
		}
		select {
		case <-p.wake:
			again = time.Second
		case <-wait:
		}
	}
}

// end stops them all.
func (s *session) end() {
	s.mu.Lock()
	s.ending = true
	for _, p := range s.progs {
		if p.pid != 0 {
			syscall.Kill(-p.pid, syscall.SIGTERM)
		}
		select {
		case p.wake <- struct{}{}:
		default:
		}
	}
	s.mu.Unlock()
	gone := make(chan struct{})
	go func() { s.left.Wait(); close(gone) }()
	select {
	case <-gone:
	case <-time.After(3 * time.Second):
	}
}

func (s *session) own() {
	dir, err := os.UserConfigDir()
	if err != nil {
		return
	}
	f, err := os.Open(filepath.Join(dir, "p9wm", "session", "run"))
	if err != nil {
		return
	}
	defer f.Close()
	for sc := bufio.NewScanner(f); sc.Scan(); {
		if l := strings.TrimSpace(sc.Text()); !strings.HasPrefix(l, "#") {
			s.add(l)
		}
	}
}

const help = `usage: p9session [-bus] [-only NAME,...] [COMMAND...]

What a p9wm desktop has beside its window manager, as files in /wm: notify,
settings, tray, media, clip, choose and session, which locks, logs out and keeps programs running. warren
starts it.

Each COMMAND, and each line of ~/.config/p9wm/session/run, is a shell command
to keep running. p9msg -w session/ctl lock, logout or idle MINUTES tells it what to do.
`

func main() {
	log.SetFlags(0)
	log.SetPrefix("p9session: ")
	names := []string{"notify", "settings", "session", "tray", "dbus", "media", "clip", "choose", "portal"}
	only := flag.String("only", strings.Join(names, ","), "which of these to be")
	bus := flag.Bool("bus", false, "be the D-Bus session bus, if there is none")
	usage.Parse(help)
	want := map[string]bool{}
	for _, n := range strings.Split(*only, ",") {
		if !slices.Contains(names, n) {
			log.Fatalf("-only: no %q; there are %s", n, strings.Join(names, ", "))
		}
		want[n] = true
	}
	explicit := false
	flag.Visit(func(f *flag.Flag) { explicit = explicit || f.Name == "only" })
	if srv := os.Getenv("P9SRV"); !explicit && (srv == "" || os.Getenv("P9WM_SESSION") != srv) {
		want["tray"], want["dbus"], want["media"], want["portal"] = false, false, false, false
	}
	if explicit && want["dbus"] && !want["notify"] {
		log.Fatal("dbus needs notify")
	}
	if explicit && want["portal"] && !want["choose"] {
		log.Fatal("portal needs choose")
	}
	s := &session{after: times{lock: defaultIdle, off: defaultOff}, reidle: make(chan struct{}, 1)}
	var clips clips
	snarfed := make(chan struct{}, 1)
	told := func(l string) {
		if want["session"] {
			s.told(l)
		}
		if l == "snarf" || l == "snarf secret" {
			clips.copies.Add(1)
		}
		if l == "snarf" && want["clip"] {
			select {
			case snarfed <- struct{}{}:
			default:
			}
		}
	}
	if !want["session"] {
		if !want["clip"] {
			told = nil
		}
		if flag.NArg() > 0 {
			log.Fatal("only session runs commands")
		}
	}
	w, err := wmsrv.Dial(told)
	if err != nil {
		log.Fatalf("no p9wm here: %v", err)
	}
	s.wm = w
	var all sync.WaitGroup // each until p9wm ends; one that can't be leaves the others
	serve := func(name string, full, view srv9p.Node) {
		if want[name] {
			all.Go(func() {
				if err := wmsrv.Serve(w, name, full, view); err != nil {
					log.Printf("%s: %v", name, err)
				}
			})
		}
	}
	if *bus {
		want["bus"] = true
		if b := startOwnBus(want); b != nil {
			serve("bus", b, nil)
		}
	}
	n := &notes{wm: w}
	if want["dbus"] {
		go onBus("notify", n.watch)
	}
	full, view := n.trees()
	serve("notify", full, view)
	set := newSettings(w)
	files := newChooser(w, set)
	if want["portal"] {
		go onBus("portal", newPortal(files, set).watch)
	}
	serve("choose", files, files.view())
	serve("settings", set.tree(true), set.tree(false))
	if want["tray"] {
		t := newTray()
		go t.run()
		defer func() { os.RemoveAll(t.icons) }()
		serve("tray", t, nil)
	}
	if want["media"] {
		m := &media{}
		go onBus("media", m.watch)
		serve("media", m.tree(), nil)
	}
	if want["clip"] {
		clips.wm = w
		go func() {
			for range snarfed {
				clips.told()
			}
		}()
		serve("clip", clips.tree(), nil)
	}
	if want["session"] {
		s.run(flag.Args())
	}
	all.Wait()
}

// run is /wm/session, until p9wm ends.
func (s *session) run(cmds []string) {
	w := s.wm
	if l, err := w.Read("locked"); err == nil && strings.TrimSpace(l) == "1" {
		s.mu.Lock()
		if !s.toldLock { // an event is newer than what we read
			s.locked = true
			s.events.Send(s.state())
		}
		s.mu.Unlock()
	}
	for _, c := range cmds {
		s.add(c)
	}
	s.own()
	s.ownIdle()
	b, _ := w.Read("backend")
	s.real = strings.TrimSpace(b) == "kms"
	s.light.on = s.real
	go s.watchIdle()
	go beforeSleep(s.lockForSleep)
	go afterSleep(func() {
		if err := s.wm.Ctl("lock"); err != nil {
			s.complain("the machine slept, and the screen can't lock: " + err.Error())
		}
	})

	files := func() []srv9p.Node {
		return []srv9p.Node{
			&srv9p.TextFile{Name: "state", Perm: 0444, Get: func() (string, error) {
				s.mu.Lock()
				defer s.mu.Unlock()
				return s.state() + "\n", nil
			}},
			&srv9p.OpenFile{Name: "event", Perm: 0444, New: func(context.Context, uint8) (srv9p.Handle, error) {
				s.mu.Lock()
				defer s.mu.Unlock()
				return s.events.Open(s.state()), nil
			}},
		}
	}
	full := srv9p.NewDir("/", 0555, append(files(),
		&srv9p.TextFile{Name: "ctl", Perm: 0200, Put: s.ctl},
		&srv9p.TextFile{Name: "idle", Perm: 0400, Get: func() (string, error) {
			s.mu.Lock()
			defer s.mu.Unlock()
			return fmt.Sprintln(s.after.lock.Minutes()), nil
		}},
		&srv9p.TextFile{Name: "power", Perm: 0400, Get: func() (string, error) {
			s.mu.Lock()
			defer s.mu.Unlock()
			battery, awake := "", 0
			if s.after.battery {
				battery = " battery"
			}
			if s.awake {
				awake = 1
			}
			return fmt.Sprintf("idle %v\noff %v\nsuspend %v%s\nawake %d\n", s.after.lock.Minutes(), s.after.off.Minutes(), s.after.suspend.Minutes(), battery, awake), nil
		}},
		&srv9p.TextFile{Name: "programs", Perm: 0400, Get: s.programs})...)
	s.left.Add(len(s.progs))
	for _, p := range s.progs {
		go s.keep(p)
	}
	err := wmsrv.Serve(w, "session", full, srv9p.NewDir("/", 0555, files()...))
	s.end()
	s.light.restore()
	if err != nil {
		log.Fatal(err)
	}
}
