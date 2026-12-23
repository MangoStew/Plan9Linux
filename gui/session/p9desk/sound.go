package main

// The desktop's sound: a sink and a source in this machine's sound server
// (PipeWire's, or PulseAudio), each with a fifo, which we join to the audio
// file of the machine that has the window. Programs that speak PulseAudio's
// protocol find them by $PULSE_SINK and $PULSE_SOURCE.
//
// The far file is open only while a program here plays or records. For the
// microphone that is the point: it isn't on because a desktop is open.

import (
	"bufio"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

// 93 ms of sound: what a round trip may take.
const chunk = 16384

func pactl(args ...string) (string, error) {
	c := exec.Command("pactl", args...)
	c.Env = append(os.Environ(), "LC_ALL=C")
	b, err := c.Output()
	if ee := (*exec.ExitError)(nil); errors.As(err, &ee) && len(ee.Stderr) > 0 {
		err = errors.New(strings.TrimSpace(string(ee.Stderr)))
	}
	if err != nil {
		return "", fmt.Errorf("pactl %s: %w", args[0], err)
	}
	return strings.TrimSpace(string(b)), nil
}

// port is one direction.
type port struct {
	kind    string // sink, source
	users   string // pactl's list of those that use one
	name    string
	fifo    *os.File
	audio   string // the far file
	mu      sync.Mutex
	stop    chan struct{} // nil: idle
	stopped chan struct{}
}

func startSound(dir, audio string, play, record bool) (undo func(), err error) {
	var modules []string
	var ports []*port
	undo = func() {
		for _, p := range ports {
			p.set(false)
		}
		for _, m := range modules {
			pactl("unload-module", m)
		}
	}
	for _, p := range []*port{{kind: "sink", users: "sink-inputs"}, {kind: "source", users: "source-outputs"}} {
		if p.kind == "sink" && !play || p.kind == "source" && !record {
			continue
		}
		p.audio = audio
		p.name = filepath.Base(dir) + "-" + p.kind
		file := filepath.Join(dir, p.kind)
		m, err := pactl("load-module", "module-pipe-"+p.kind, p.kind+"_name="+p.name, "file="+file,
			"format=s16le", "rate=44100", "channels=2")
		if err != nil {
			return undo, err
		}
		modules = append(modules, m)
		if p.fifo, err = os.OpenFile(file, os.O_RDWR|syscall.O_NONBLOCK, 0); err != nil {
			return undo, err
		}
		os.Setenv("PULSE_"+strings.ToUpper(p.kind), p.name)
		ports = append(ports, p)
	}
	c := child("pactl", "subscribe")
	c.Stdout = nil
	c.Env = append(os.Environ(), "LC_ALL=C")
	out, err := c.StdoutPipe()
	if err == nil {
		err = c.Start()
	}
	if err != nil {
		return undo, err
	}
	first := undo
	undo = func() { c.Process.Kill(); c.Wait(); first() }
	go func() {
		for s := bufio.NewScanner(out); s.Scan(); {
			for _, p := range ports {
				if strings.Contains(s.Text(), " on "+strings.TrimSuffix(p.users, "s")+" ") {
					p.look()
				}
			}
		}
	}()
	return undo, nil
}

// look starts or stops p, by whether anyone uses it.
func (p *port) look() {
	id := ""
	l, err := pactl("list", "short", p.kind+"s")
	for line := range strings.Lines(l) {
		if f := strings.Fields(line); len(f) > 1 && f[1] == p.name {
			id = f[0]
		}
	}
	if err != nil || id == "" {
		p.set(false)
		return
	}
	l, _ = pactl("list", "short", p.users)
	used := false
	for line := range strings.Lines(l) {
		if f := strings.Fields(line); len(f) > 1 && f[1] == id {
			used = true
		}
	}
	p.set(used)
}

func (p *port) set(on bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if on == (p.stop != nil) {
		return
	}
	if !on {
		close(p.stop)
		p.fifo.SetDeadline(time.Now())
		<-p.stopped
		p.stop = nil
		return
	}
	p.stop, p.stopped = make(chan struct{}), make(chan struct{})
	p.fifo.SetDeadline(time.Time{})
	go func(stop, stopped chan struct{}) {
		defer close(stopped)
		if err := p.run(stop); err != nil {
			log.Printf("sound: %s: %v", p.kind, err)
		}
	}(p.stop, p.stopped)
}

func (p *port) run(stop chan struct{}) error {
	b := make([]byte, chunk)
	ended := func() bool {
		select {
		case <-stop:
			return true
		default:
			return false
		}
	}
	mode := os.O_WRONLY
	if p.kind == "source" {
		mode = os.O_RDONLY
	}
	f, err := os.OpenFile(p.audio, mode, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	for !ended() {
		if p.kind == "sink" {
			n, err := p.fifo.Read(b)
			if n > 0 {
				_, err = f.Write(b[:n])
			}
			if err != nil && !ended() {
				return err
			}
			continue
		}
		n, err := f.Read(b[:chunk/4])
		if err != nil {
			return err
		}
		if n == 0 {
			return errors.New("recording ended")
		}
		// full, it isn't being read: what is late is of no use
		p.fifo.SetWriteDeadline(time.Now().Add(20 * time.Millisecond))
		if _, err := p.fifo.Write(b[:n]); err != nil && !errors.Is(err, os.ErrDeadlineExceeded) {
			return err
		}
	}
	return nil
}
