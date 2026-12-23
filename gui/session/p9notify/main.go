// P9notify keeps the notifications of a p9wm desktop. Its files are p9wm's
// /wm/notify (gui/p9wm/services.go):
//
//	send     write a notification: a line to head it, then more if need be.
//	         It goes after a few seconds. Each write is one
//	urgent   the same, but it stays until it is dismissed
//	event    read, to show them: "new JSON" for each that is there, then as
//	         they come (id, urgent, title, body); "gone ID"
//	ctl      dismiss ID | dismiss all
//	log      the last ones, a line each; ! marks the urgent
//
//	make; echo make is done >/wm/notify/send
//	p9msg -w notify/urgent disk full
//
// A program in a window of its own namespace (p9wm -ns) has send and urgent
// only: the others' notifications aren't its business.
//
// "p9ui :osd" shows them; warren starts it. Programs that notify by D-Bus don't
// come here.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"plan9linux/9p/srv9p"
	"plan9linux/gui/wmsrv"
)

const (
	stay     = 6 * time.Second
	maxTitle = 200  // characters
	maxBody  = 1000 // so that an event fits in one read of 8000 bytes
	maxShown = 50   // then the oldest go
	maxLog   = 200
)

type note struct {
	ID     int    `json:"id"`
	Urgent bool   `json:"urgent"`
	Title  string `json:"title"`
	Body   string `json:"body"`
}

func (n note) event() string {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	e.Encode(n)
	return "new " + strings.TrimSpace(b.String())
}

type notes struct {
	mu     sync.Mutex
	last   int
	shown  []note
	log    []string
	events wmsrv.Events
}

// clean leaves text that is safe to show: no control characters, nor those
// that turn the writing direction around.
func clean(s string, most int) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '\n':
			return r
		case r == '\t':
			return ' '
		case unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) || r == '\u2028' || r == '\u2029':
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, "\ufffd"))
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > most {
		s = string(r[:most-1]) + "…"
	}
	return s
}

func (s *notes) add(m string, urgent bool) error {
	title, body, _ := strings.Cut(strings.TrimLeft(m, " \t\r\n"), "\n")
	n := note{Urgent: urgent, Title: clean(title, maxTitle), Body: clean(body, maxBody)}
	if n.Title == "" {
		return errors.New("want a line of text")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.last++
	n.ID = s.last
	if len(s.shown) == maxShown {
		// an urgent one only for want of others: nobody is to push it out
		i := max(0, slices.IndexFunc(s.shown, func(n note) bool { return !n.Urgent }))
		s.drop(s.shown[i].ID)
	}
	s.shown = append(s.shown, n)
	mark := " "
	if urgent {
		mark = "!"
	}
	line := time.Now().Format("2006-01-02 15:04:05 ") + mark + " " + n.Title
	if n.Body != "" {
		line += ": " + strings.Join(strings.Fields(n.Body), " ")
	}
	if len(s.log) == maxLog {
		s.log = s.log[1:]
	}
	s.log = append(s.log, line+"\n")
	s.events.Send(n.event())
	if !urgent {
		time.AfterFunc(stay, func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.drop(n.ID)
		})
	}
	return nil
}

// drop is called with mu held.
func (s *notes) drop(id int) bool {
	i := slices.IndexFunc(s.shown, func(n note) bool { return n.ID == id })
	if i < 0 {
		return false
	}
	s.shown = slices.Delete(s.shown, i, i+1)
	s.events.Send(fmt.Sprintf("gone %d", id))
	return true
}

func (s *notes) ctl(m string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := strings.Fields(m)
	if len(f) != 2 || f[0] != "dismiss" {
		return errors.New("want dismiss ID, or dismiss all")
	}
	if f[1] == "all" {
		for len(s.shown) > 0 {
			s.drop(s.shown[0].ID)
		}
		return nil
	}
	if id, err := strconv.Atoi(f[1]); err != nil || !s.drop(id) {
		return errors.New("no such notification")
	}
	return nil
}

func (s *notes) open(context.Context, uint8) (srv9p.Handle, error) {
	s.mu.Lock() // none comes between the list and the open
	defer s.mu.Unlock()
	var l []string
	for _, n := range s.shown {
		l = append(l, n.event())
	}
	return s.events.Open(l...), nil
}

func main() {
	log.SetFlags(0)
	log.SetPrefix("p9notify: ")
	if len(os.Args) > 1 {
		log.Fatal("usage: p9notify")
	}
	s := &notes{}
	write := func() []srv9p.Node {
		return []srv9p.Node{
			&srv9p.TextFile{Name: "send", Perm: 0222, Put: func(m string) error { return s.add(m, false) }},
			&srv9p.TextFile{Name: "urgent", Perm: 0222, Put: func(m string) error { return s.add(m, true) }},
		}
	}
	full := srv9p.NewDir("/", 0555, append(write(),
		&srv9p.TextFile{Name: "ctl", Perm: 0200, Put: s.ctl},
		&srv9p.TextFile{Name: "log", Perm: 0400, Get: func() (string, error) {
			s.mu.Lock()
			defer s.mu.Unlock()
			return strings.Join(s.log, ""), nil
		}},
		&srv9p.OpenFile{Name: "event", Perm: 0400, New: s.open})...)
	w, _ := wmsrv.Dial(nil)
	if err := wmsrv.Serve(w, "notify", full, srv9p.NewDir("/", 0555, write()...)); err != nil {
		log.Fatal(err)
	}
}
