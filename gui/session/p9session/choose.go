package main

// /wm/choose, which files? A program asks, and the user is shown a window to
// choose in:
//
//	ask       open it, write what is wanted, a line each, and read: the read
//	          waits for the user, then gives a path a line, or nothing: none
//	          was chosen. Closing it takes the question back
//	event     read: "ask N" for each question that is there, then as they
//	          come; "gone N"
//	N/question  one, as JSON
//	N/event   for who shows it: it is being shown while this is open. Read:
//	          "gone" when the program doesn't want to know any more. If it is
//	          closed without an answer, none was chosen
//	N/ctl     pick PATH, for each; then answer, or answer I: the Ith of the
//	          filters was on. Or cancel
//
// What is wanted:
//
//	kind open | save | folder
//	title WORDS
//	many 1
//	folder PATH           where to begin
//	name WORDS            what to save it as
//	accept WORDS          on the button
//	filter WORDS	*.png *.jpg     only such files; each line is one to choose from
//
//	exec 3<>/wm/choose/ask; echo filter 'Pictures	*.png' >&3; cat <&3
//
// The window manager is told "do choose N", and warren then starts "p9ui
// :choose N". If nobody shows it soon, we start that. Programs that know only
// D-Bus ask by portal.go.
//
// A program in a window of its own namespace (p9wm -ns) has ask only.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"plan9linux/9p/srv9p"
	"plan9linux/gui/wmsrv"
)

const (
	maxQuestions = 8
	maxQuestion  = 64 << 10 // bytes
	maxFilters   = 50
)

type filter struct {
	Name  string   `json:"name"`
	Globs []string `json:"globs"`
}

type question struct {
	ID      int      `json:"id"`
	Kind    string   `json:"kind"`
	Title   string   `json:"title"`
	Many    bool     `json:"many"`
	Folder  string   `json:"folder"`
	Name    string   `json:"name"`
	Accept  string   `json:"accept"`
	Filters []filter `json:"filters"`
	Filter  int      `json:"filter"` // the one that is on, from 1

	// these with chooser.mu held, until done is closed
	picked []string
	shown  int // how many have event open
	events wmsrv.Events
	dir    srv9p.Node
	done   chan struct{}
	ok     bool
}

type chooser struct {
	*srv9p.StaticDir
	wm   *wmsrv.WM
	show func(id int) error // p9ui
	// how long until we show one ourselves, and then until we give up
	askWait, showWait time.Duration
	events            wmsrv.Events

	mu   sync.Mutex
	last int
	l    []*question
}

func newChooser(w *wmsrv.WM, set *settings) *chooser {
	c := &chooser{wm: w, askWait: 3 * time.Second, showWait: 10 * time.Second}
	c.show = func(id int) error {
		p := exec.Command("p9ui", append([]string{":choose", strconv.Itoa(id)}, set.theme()...)...)
		p.Stderr = os.Stderr
		return p.Run()
	}
	c.StaticDir = srv9p.NewDir("/", 0500, c.askFile(), eventFile(&c.events, c.asks))
	return c
}

func (c *chooser) view() srv9p.Node { return srv9p.NewDir("/", 0555, c.askFile()) }

func (c *chooser) asks() (l []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, q := range c.l {
		l = append(l, fmt.Sprint("ask ", q.ID))
	}
	return l
}

// ask puts q to the user; q.done is closed when there is an answer.
func (c *chooser) ask(q *question) error {
	if q.Kind == "" {
		q.Kind = "open"
	}
	if q.Kind != "open" && q.Kind != "save" && q.Kind != "folder" {
		return errors.New("kind is open, save or folder")
	}
	if q.Kind == "save" {
		q.Many = false
	}
	if len(q.Filters) > maxFilters {
		return errors.New("too many filters")
	}
	if q.Filter < 1 || q.Filter > len(q.Filters) {
		q.Filter = min(1, len(q.Filters))
	}
	q.Title, q.Accept = oneLine(q.Title), oneLine(q.Accept)
	q.Name = filepath.Base("/" + clean(strings.ReplaceAll(q.Name, "\n", " "), 255))
	if q.Name == "/" {
		q.Name = ""
	}
	if !filepath.IsAbs(q.Folder) || strings.ContainsAny(q.Folder, "\n\x00") {
		q.Folder = ""
	}
	q.done = make(chan struct{})
	c.mu.Lock()
	if len(c.l) >= maxQuestions {
		c.mu.Unlock()
		return errors.New("too many questions")
	}
	c.last++
	q.ID = c.last
	q.dir = c.files(q)
	c.l = append(c.l, q)
	c.events.Send(fmt.Sprint("ask ", q.ID))
	c.mu.Unlock()
	go c.shown(q)
	return nil
}

func oneLine(s string) string { return clean(strings.ReplaceAll(s, "\n", " "), maxTitle) }

// shown sees to it that somebody shows q.
func (c *chooser) shown(q *question) {
	if err := c.wm.Ctl(fmt.Sprint("do choose ", q.ID)); err != nil {
		log.Printf("p9wm: %v", err)
	}
	is := func(wait time.Duration) bool { // or it is over
		select {
		case <-q.done:
			return true
		case <-time.After(wait):
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		return q.shown > 0
	}
	if is(c.askWait) {
		return
	}
	failed := make(chan error, 1)
	go func() { failed <- c.show(q.ID) }()
	select {
	case err := <-failed:
		if err != nil {
			log.Printf("choose: p9ui: %v", err)
		}
	case <-q.done:
		return
	case <-time.After(c.showWait):
	}
	if !is(0) {
		c.end(q, false)
	}
}

// end is the answer.
func (c *chooser) end(q *question, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	i := slices.Index(c.l, q)
	if i < 0 { // it was answered
		return
	}
	c.l = slices.Delete(c.l, i, i+1)
	q.ok = ok
	close(q.done)
	q.events.Send("gone")
	c.events.Send(fmt.Sprint("gone ", q.ID))
}

// ---- the files ----

func (c *chooser) Walk(name string) (srv9p.Node, error) {
	if n, err := c.StaticDir.Walk(name); err == nil {
		return n, nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, q := range c.l {
		if strconv.Itoa(q.ID) == name {
			return q.dir, nil
		}
	}
	return nil, srv9p.ErrNotFound
}

func (c *chooser) List() ([]srv9p.Node, error) {
	l, err := c.StaticDir.List()
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, q := range c.l {
		l = append(l, q.dir)
	}
	return l, err
}

func (c *chooser) files(q *question) srv9p.Node {
	return srv9p.NewDir(strconv.Itoa(q.ID), 0500,
		&srv9p.TextFile{Name: "question", Perm: 0400, Get: func() (string, error) {
			c.mu.Lock()
			defer c.mu.Unlock()
			b, err := json.Marshal(q)
			return string(b) + "\n", err
		}},
		&srv9p.TextFile{Name: "ctl", Perm: 0200, Put: func(m string) error { return c.ctl(q, m) }},
		&srv9p.OpenFile{Name: "event", Perm: 0400, New: func(context.Context, uint8) (srv9p.Handle, error) {
			c.mu.Lock()
			defer c.mu.Unlock()
			if !slices.Contains(c.l, q) {
				return nil, srv9p.ErrNotFound
			}
			q.shown++
			return &showing{q.events.Open(), c, q}, nil
		}})
}

// showing is N/event while somebody has it open.
type showing struct {
	srv9p.Handle
	c *chooser
	q *question
}

func (*showing) IsStream() {}

func (s *showing) Close() error {
	s.c.mu.Lock()
	s.q.shown--
	last := s.q.shown == 0
	s.c.mu.Unlock()
	if last {
		s.c.end(s.q, false)
	}
	return s.Handle.Close()
}

func (c *chooser) ctl(q *question, m string) error {
	what, arg, _ := strings.Cut(strings.TrimSuffix(m, "\n"), " ")
	switch what {
	case "pick":
		if !filepath.IsAbs(arg) || strings.ContainsAny(arg, "\n\x00") {
			return errors.New("want a full file name")
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		if !slices.Contains(c.l, q) {
			return srv9p.ErrNotFound
		}
		if len(q.picked) > 0 && !q.Many {
			return errors.New("only one is wanted")
		}
		q.picked = append(q.picked, filepath.Clean(arg))
		return nil
	case "answer":
		c.mu.Lock()
		n := len(q.picked)
		if i, err := strconv.Atoi(arg); err == nil && i >= 1 && i <= len(q.Filters) && slices.Contains(c.l, q) {
			q.Filter = i
		}
		c.mu.Unlock()
		if n == 0 {
			return errors.New("nothing is picked")
		}
		c.end(q, true)
		return nil
	case "cancel":
		c.end(q, false)
		return nil
	}
	return errors.New("want pick PATH, answer or cancel")
}

// askFile is ask: a question for each open.
func (c *chooser) askFile() srv9p.Node {
	return &srv9p.OpenFile{Name: "ask", Perm: 0666, New: func(context.Context, uint8) (srv9p.Handle, error) {
		return &asking{c: c}, nil
	}}
}

type asking struct {
	c    *chooser
	mu   sync.Mutex
	text string
	q    *question // once it is asked
	out  []byte    // of the answer, what wasn't read; after got
	got  bool
}

func (*asking) IsStream() {}

func (a *asking) Write(_ context.Context, p []byte, _ int64) (int, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.q != nil {
		return 0, errors.New("it is asked already")
	}
	if len(a.text)+len(p) > maxQuestion {
		return 0, errors.New("too long")
	}
	a.text += string(p)
	return len(p), nil
}

// Read: a shell's echo has moved the offset, so it means nothing here.
func (a *asking) Read(ctx context.Context, p []byte, _ int64) (int, error) {
	a.mu.Lock()
	if a.q == nil {
		q, err := parseQuestion(a.text)
		if err == nil {
			err = a.c.ask(q)
		}
		if err != nil {
			a.mu.Unlock()
			return 0, err
		}
		a.q = q
	}
	q := a.q
	a.mu.Unlock()
	select {
	case <-q.done:
	case <-ctx.Done():
		return 0, ctx.Err()
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.got {
		a.got = true
		if q.ok {
			a.out = []byte(strings.Join(q.picked, "\n") + "\n")
		}
	}
	n := copy(p, a.out)
	a.out = a.out[n:]
	return n, nil
}

func (a *asking) Close() error {
	a.mu.Lock()
	q := a.q
	a.mu.Unlock()
	if q != nil {
		a.c.end(q, false)
	}
	return nil
}

func parseQuestion(text string) (*question, error) {
	q := &question{}
	for l := range strings.Lines(text) {
		k, v, _ := strings.Cut(strings.TrimSpace(l), " ")
		switch k {
		case "":
		case "kind":
			q.Kind = v
		case "title":
			q.Title = v
		case "many":
			q.Many = v == "1"
		case "folder":
			q.Folder = v
		case "name":
			q.Name = v
		case "accept":
			q.Accept = v
		case "filter":
			name, globs, _ := strings.Cut(v, "\t")
			f := filter{oneLine(name), strings.Fields(globs)}
			if len(f.Globs) == 0 {
				f.Globs = []string{"*"}
			}
			q.Filters = append(q.Filters, f)
		default:
			return nil, fmt.Errorf("no %q: want kind, title, many, folder, name, accept or filter", k)
		}
	}
	return q, nil
}

// theme is the colours, as p9ui's scripts take them.
func (s *settings) theme() (args []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.colors()
	for _, k := range []string{"bg", "fg", "dim", "border", "accent", "urgent"} {
		if v := c[k]; v != "" {
			args = append(args, "theme."+k+"="+v)
		}
	}
	return args
}

// home is the user's, for a file name.
func home(elem ...string) string {
	h, _ := os.UserHomeDir()
	return filepath.Join(append([]string{h}, elem...)...)
}
