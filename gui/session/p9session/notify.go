package main

// /wm/notify, the desktop's notifications:
//
//	send     write a notification: a line to head it, then more if need be.
//	         It goes after a few seconds. Each write is one
//	urgent   the same, but it stays until it is dismissed
//	event    read, to show them: "new JSON" for each that is there, then as
//	         they come (id, urgent, title, body); "gone ID". A new one with
//	         an ID that is there takes its place. From D-Bus there may be
//	         app, whose it is; choices, a list of what it asks; and
//	         default: true, if it takes a click
//	ctl      dismiss ID | dismiss all | choose ID N: the first of its choices
//	         is 1, and 0 is the click
//	         quiet 1: only the urgent are shown, the others are in history;
//	         quiet 0 | seen: nothing in it is new | forget ID | forget all
//	log      the last ones, a line each; ! marks the urgent
//	history  the same, a line of JSON each: id, time, urgent, title, body,
//	         app, seen
//	state    a line of JSON: unread, how many nobody dealt with, and quiet.
//	         event has "state JSON" when that changes
//
//	make; echo make is done >/wm/notify/send
//	p9msg -w notify/urgent disk full
//
// A program in a window of its own namespace (p9wm -ns) has send and urgent
// only: the others' notifications aren't its business.
//
// "p9ui :osd" shows them; warren starts it. What programs send by
// D-Bus comes here too (notifybus.go).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	maxApp   = 40
	maxShown = 50 // then the oldest go
	maxLog   = 200
)

type note struct {
	ID     int    `json:"id"`
	Urgent bool   `json:"urgent"`
	Title  string `json:"title"`
	Body   string `json:"body"`

	App     string   `json:"app,omitempty"`
	Default bool     `json:"default,omitempty"`
	Choices []string `json:"choices,omitempty"`

	from     string         // its program on the bus, or ""
	keys     []string       // what that calls the default, and the choices
	resident bool           // it stays when one is chosen
	tell     func([]signal) // that program; nil: nobody
}

// signal is something to tell the program that sent one.
type signal struct {
	name string
	args []any
}

func (n *note) event() string {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	e.Encode(n)
	return "new " + strings.TrimSpace(b.String())
}

// past is one in the history.
type past struct {
	ID     int    `json:"id"`
	Time   int64  `json:"time"`
	Urgent bool   `json:"urgent"`
	Title  string `json:"title"`
	Body   string `json:"body"`
	App    string `json:"app"`
	Seen   bool   `json:"seen"`
	from   string // if it wasn't shown
}

type notes struct {
	mu     sync.Mutex
	quiet  bool
	past   []*past
	told   string // the state, as last said
	last   int
	shown  []*note
	log    []string
	events wmsrv.Events

	wm *wmsrv.WM // nil in a test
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
	after := stay
	if urgent {
		after = 0
	}
	_, err := s.put(&note{Urgent: urgent, Title: title, Body: body}, 0, after)
	return err
}

// put shows n, in the place of old if that is there and of the same program,
// until after has passed; 0: until it is dismissed.
func (s *notes) put(n *note, old int, after time.Duration) (int, error) {
	n.Title, n.Body = clean(strings.ReplaceAll(n.Title, "\n", " "), maxTitle), clean(n.Body, maxBody)
	n.App = clean(strings.ReplaceAll(n.App, "\n", " "), maxApp)
	if n.Title == "" {
		return 0, errors.New("want a line of text")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	hidden := false
	if o := s.find(old); o != nil && o.from != "" && o.from == n.from {
		n.ID = old
		s.shown[slices.Index(s.shown, o)] = n
	} else {
		if n.from != "" && slices.ContainsFunc(s.past, func(p *past) bool { return p.ID == old && p.from == n.from }) {
			n.ID = old // one that wasn't shown: the same line in the list again
		} else {
			s.last++
			n.ID = s.last
		}
		hidden = s.quiet && !n.Urgent
		if !hidden && len(s.shown) == maxShown {
			// an urgent one only for want of others: nobody is to push it out
			i := max(0, slices.IndexFunc(s.shown, func(n *note) bool { return !n.Urgent }))
			s.drop(s.shown[i], pushed)
		}
		if !hidden {
			s.shown = append(s.shown, n)
		}
	}
	s.remember(n)
	if hidden {
		s.past[len(s.past)-1].from = n.from
	}
	mark := " "
	if n.Urgent {
		mark = "!"
	}
	line := time.Now().Format("2006-01-02 15:04:05 ") + mark + " "
	if n.App != "" && n.App != n.Title {
		line += "[" + n.App + "] "
	}
	line += n.Title
	if n.Body != "" {
		line += ": " + strings.Join(strings.Fields(n.Body), " ")
	}
	if len(s.log) == maxLog {
		s.log = s.log[1:]
	}
	s.log = append(s.log, line+"\n")
	s.state(true)
	if hidden {
		if n.tell != nil {
			time.AfterFunc(100*time.Millisecond, func() { // first it is to know the number
				n.tell([]signal{{"NotificationClosed", []any{uint32(n.ID), expired}}})
			})
		}
		return n.ID, nil
	}
	s.events.Send(n.event())
	if after > 0 {
		time.AfterFunc(after, func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.drop(n, expired)
		})
	}
	return n.ID, nil
}

// remember is with mu held.
func (s *notes) remember(n *note) {
	p := &past{n.ID, time.Now().Unix(), n.Urgent, n.Title, n.Body, n.App, false, ""}
	if i := slices.IndexFunc(s.past, func(p *past) bool { return p.ID == n.ID }); i >= 0 {
		s.past = slices.Delete(s.past, i, i+1)
	}
	if len(s.past) == maxLog {
		s.past = slices.Delete(s.past, 0, 1)
	}
	s.past = append(s.past, p)
}

func (s *notes) seen(id int) { // with mu held; 0: all
	for _, p := range s.past {
		if id == 0 || p.ID == id {
			p.Seen = true
		}
	}
}

// state is with mu held; tell: the readers of event, if it is news.
func (s *notes) state(tell bool) string {
	n := 0
	for _, p := range s.past {
		if !p.Seen {
			n++
		}
	}
	l := fmt.Sprintf(`{"unread":%d,"quiet":%v}`, n, s.quiet)
	if tell && l != s.told {
		s.told = l
		s.events.Send("state " + l)
	}
	return l
}

func (s *notes) history() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var b strings.Builder
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	for _, p := range s.past {
		e.Encode(p)
	}
	return b.String(), nil
}

func (s *notes) find(id int) *note { // with mu held
	for _, n := range s.shown {
		if n.ID == id {
			return n
		}
	}
	return nil
}

// drop is called with mu held. Its program is told first, and why it went.
func (s *notes) drop(n *note, why uint32, first ...signal) {
	i := slices.Index(s.shown, n)
	if i < 0 { // gone, or replaced
		return
	}
	s.shown = slices.Delete(s.shown, i, i+1)
	if why == dismissed || why == closed {
		s.seen(n.ID)
		s.state(true)
	}
	s.events.Send(fmt.Sprintf("gone %d", n.ID))
	if n.tell != nil {
		go n.tell(append(first, signal{"NotificationClosed", []any{uint32(n.ID), why}}))
	}
}

// choose is with mu held, too.
func (s *notes) choose(n *note, c int) error {
	if c < 0 || c >= len(n.keys) || c == 0 && !n.Default {
		return errors.New("no such choice")
	}
	m := signal{"ActionInvoked", []any{uint32(n.ID), n.keys[c]}}
	if n.resident {
		go n.tell([]signal{m})
	} else {
		s.drop(n, dismissed, m)
	}
	return nil
}

func (s *notes) ctl(m string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := strings.Fields(m)
	switch l := strings.Join(f, " "); {
	case l == "quiet 0", l == "quiet 1":
		s.quiet = l == "quiet 1"
		s.state(true)
		return nil
	case l == "seen":
		s.seen(0)
		s.state(true)
		return nil
	case len(f) == 2 && f[0] == "forget":
		id, _ := strconv.Atoi(f[1])
		n := len(s.past)
		s.past = slices.DeleteFunc(s.past, func(p *past) bool { return f[1] == "all" || p.ID == id })
		if len(s.past) == n && f[1] != "all" {
			return errors.New("no such notification")
		}
		if f[1] == "all" {
			s.log = nil
		}
		s.state(true)
		return nil
	}
	choose := len(f) == 3 && f[0] == "choose"
	if !choose && (len(f) != 2 || f[0] != "dismiss") {
		return errors.New("want dismiss ID, dismiss all, choose ID N, quiet 0 or 1, seen, forget ID or forget all")
	}
	if !choose && f[1] == "all" {
		for len(s.shown) > 0 {
			s.drop(s.shown[0], dismissed)
		}
		return nil
	}
	id, _ := strconv.Atoi(f[1])
	n := s.find(id)
	if n == nil {
		return errors.New("no such notification")
	}
	if choose {
		c, err := strconv.Atoi(f[2])
		if err != nil {
			c = -1
		}
		return s.choose(n, c)
	}
	s.drop(n, dismissed)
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

// trees are all of it, and what any program may have.
func (s *notes) trees() (full, view srv9p.Node) {
	write := func() []srv9p.Node {
		return []srv9p.Node{
			&srv9p.TextFile{Name: "send", Perm: 0222, Put: func(m string) error { return s.add(m, false) }},
			&srv9p.TextFile{Name: "urgent", Perm: 0222, Put: func(m string) error { return s.add(m, true) }},
		}
	}
	full = srv9p.NewDir("/", 0555, append(write(),
		&srv9p.TextFile{Name: "ctl", Perm: 0200, Put: s.ctl},
		&srv9p.TextFile{Name: "log", Perm: 0400, Get: func() (string, error) {
			s.mu.Lock()
			defer s.mu.Unlock()
			return strings.Join(s.log, ""), nil
		}},
		&srv9p.TextFile{Name: "history", Perm: 0400, Get: s.history},
		&srv9p.TextFile{Name: "state", Perm: 0400, Get: func() (string, error) {
			s.mu.Lock()
			defer s.mu.Unlock()
			return s.state(false) + "\n", nil
		}},
		&srv9p.OpenFile{Name: "event", Perm: 0400, New: s.open})...)
	return full, srv9p.NewDir("/", 0555, write()...)
}
