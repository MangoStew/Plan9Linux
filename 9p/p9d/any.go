package main

// rcpu -h any: the least busy of the machines in <conf>/cpus, a line each:
//
//	# host[!port]  [user]
//	box
//	attic!17020    glenda
//
// Each of them needs two lines in its exports, for us: /res (9p/dev/res, how
// busy it is) and cpu.

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"plan9linux/9p/dev/res"
	"plan9linux/9p/internal/dp9ik"
	"plan9linux/9p/proto"
)

const (
	loadFresh  = 5 * time.Second // how often Linux itself counts
	downFor    = 30 * time.Second
	probeTime  = 5 * time.Second
	loadPeriod = 60.0 // seconds, of the load average
)

type machine struct {
	host, user string
	cores      int
	load       float64
	at         time.Time // of these, or of err
	err        error
	jobs       map[*job]bool // ours, there now
}

type job struct{ began time.Time }

type machines struct {
	mu sync.Mutex
	m  map[string]*machine
}

// busy is how much each core has to do if one more job goes there. The load
// average gets to know a job slowly: after t seconds 1-exp(-t/60) of it is
// in. The rest is added for our own jobs, else all that begin together (make
// -j) would go to one machine.
func (m *machine) busy() float64 {
	n := m.load + 1
	for j := range m.jobs {
		n += math.Exp(-max(0, m.at.Sub(j.began).Seconds()) / loadPeriod)
	}
	return n / float64(m.cores)
}

// cpus reads the list; user, if any, goes before the ones there.
func (n *network) cpus(user string) ([]*machine, error) {
	name := filepath.Join(n.conf, "cpus")
	f, err := os.Open(name)
	if err != nil {
		return nil, fmt.Errorf("which machines? %w", err)
	}
	defer f.Close()
	var l []*machine
	seen := map[string]bool{}
	sc := bufio.NewScanner(f)
	for ln := 1; sc.Scan(); ln++ {
		w, err := dp9ik.Fields(sc.Text())
		if err == nil && (len(w) == 0 || strings.HasPrefix(w[0], "#")) {
			continue
		}
		if err == nil && len(w) > 2 {
			err = errors.New("want: host [user]")
		}
		if err == nil {
			_, err = address(w[0])
		}
		if err != nil {
			return nil, fmt.Errorf("%s:%d: %w", name, ln, err)
		}
		u := user
		if u == "" && len(w) == 2 {
			u = w[1]
		}
		key := w[0] + "\n" + u
		if seen[key] {
			continue
		}
		seen[key] = true
		m := n.any.m[key]
		if m == nil {
			m = &machine{host: w[0], user: u, jobs: map[*job]bool{}}
			if n.any.m == nil {
				n.any.m = map[string]*machine{}
			}
			n.any.m[key] = m
		}
		l = append(l, m)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(l) == 0 {
		return nil, fmt.Errorf("%s: no machine in it", name)
	}
	return l, nil
}

// ask reads how busy a machine is.
func (n *network) ask(host, user string) (cores int, load float64, err error) {
	c, err := n.dial(host, user, "/res")
	if err != nil {
		return 0, 0, err
	}
	defer c.Close()
	c9, err := start9p(c)
	if err != nil {
		return 0, 0, err
	}
	defer c9.Close()
	c.SetDeadline(time.Now().Add(probeTime))
	root, err := c9.Attach("", "")
	if err != nil {
		return 0, 0, fmt.Errorf("/res: %w", err)
	}
	f, err := root.OpenPath(context.Background(), "cpu", proto.OREAD)
	if err != nil {
		return 0, 0, fmt.Errorf("/res/cpu: %w", err)
	}
	b := make([]byte, 4096)
	k, err := f.ReadAt(context.Background(), b, 0)
	if err != nil {
		return 0, 0, fmt.Errorf("/res/cpu: %w", err)
	}
	return res.ParseCPU(string(b[:k]))
}

// probe asks all of l at once, and waits for the slow ones only so long.
func (n *network) probe(l []*machine) {
	type answer struct {
		cores int
		load  float64
		err   error
	}
	limit := time.Now().Add(probeTime)
	answers := make([]chan answer, len(l))
	for i, m := range l {
		c, host, user := make(chan answer, 1), m.host, m.user
		answers[i] = c
		go func() {
			var a answer
			a.cores, a.load, a.err = n.ask(host, user)
			c <- a
		}()
	}
	for i, m := range l {
		var a answer
		select {
		case a = <-answers[i]:
		case <-time.After(time.Until(limit)):
			a.err = errors.New("no answer")
		}
		if a.err != nil && m.err == nil {
			log.Printf("rcpu any: %s: %v", m.host, a.err)
		}
		m.cores, m.load, m.err, m.at = a.cores, a.load, a.err, time.Now()
	}
}

// pick chooses a machine and counts a job there, until done is called.
func (n *network) pick(user string) (m *machine, done func(), err error) {
	n.any.mu.Lock()
	defer n.any.mu.Unlock()
	l, err := n.cpus(user)
	if err != nil {
		return nil, nil, err
	}
	var old, down []*machine
	for _, m := range l {
		switch age := time.Since(m.at); {
		case m.at.IsZero(), m.err == nil && age > loadFresh, m.err != nil && age > downFor:
			old = append(old, m)
		case m.err != nil:
			down = append(down, m)
		}
	}
	n.probe(old)
	best := func() (b *machine) {
		for _, m := range l {
			if m.err == nil && (b == nil || m.busy() < b.busy()) {
				b = m
			}
		}
		return b
	}
	if m = best(); m == nil && len(down) > 0 { // perhaps one is back
		n.probe(down)
		m = best()
	}
	if m == nil {
		var why []string
		for _, m := range l {
			s := m.err.Error()
			if !strings.HasPrefix(s, m.host+": ") {
				s = m.host + ": " + s
			}
			why = append(why, s)
		}
		return nil, nil, fmt.Errorf("no machine to run on: %s", strings.Join(why, "; "))
	}
	j := &job{time.Now()}
	m.jobs[j] = true
	return m, func() {
		n.any.mu.Lock()
		delete(m.jobs, j)
		n.any.mu.Unlock()
	}, nil
}

// connectAny is connect to the least busy machine. Call done when the
// connection has ended.
func (n *network) connectAny(user, script string) (net.Conn, func(), error) {
	for tries := 1; ; tries++ {
		m, done, err := n.pick(user)
		if err != nil {
			return nil, nil, err
		}
		c, err := n.connect(m.host, m.user, script)
		if err == nil {
			log.Printf("rcpu any: %s", m.host)
			return c, done, nil
		}
		done()
		log.Printf("rcpu any: %s: %v", m.host, err)
		n.any.mu.Lock()
		m.err, m.at = err, time.Now() // so the next is another, or none
		n.any.mu.Unlock()
		if tries == 5 { // it answers, but doesn't take the job
			return nil, nil, err
		}
	}
}
