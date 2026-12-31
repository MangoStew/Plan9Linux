package main

import (
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"plan9linux/9p/srv9p"
	"plan9linux/gui/wmsrv"
)

// /wm/clip, what was in the snarf buffer lately:
//
//	list     the last first, a line of JSON each: id, text (its beginning),
//	         size
//	event    read: a line whenever that changes
//	ctl      use ID: into the snarf buffer again | forget ID | forget all
//
// It is only in memory, and ends with p9session. What a password manager
// copies isn't in it: those say so (x-kde-passwordManagerHint), and p9wm's
// event is "snarf secret".

const (
	clipWait    = 50 * time.Millisecond
	maxClips    = 50
	maxClip     = 1 << 20
	maxClipHead = 300 // characters
)

type clip struct {
	id   int
	text string
}

type clips struct {
	wm     *wmsrv.WM
	mu     sync.Mutex
	last   int
	copies atomic.Int64 // p9wm said so many: snarf, or snarf secret
	l      []clip       // the last first
	events wmsrv.Events
}

// told is after p9wm's event snarf.
func (c *clips) told() {
	n := c.copies.Load()
	s, err := c.wm.Read("snarf")
	// What we got may be a later one, and a password: p9wm says so at the same
	// time. A later one that isn't is read again anyway.
	time.Sleep(clipWait)
	if err == nil && c.copies.Load() == n {
		c.add(s)
	}
}

func (c *clips) add(s string) {
	if strings.TrimSpace(s) == "" || len(s) > maxClip {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.l) > 0 && c.l[0].text == s {
		return
	}
	i := slices.IndexFunc(c.l, func(o clip) bool { return o.text == s })
	if i >= 0 {
		o := c.l[i]
		c.l = slices.Insert(slices.Delete(c.l, i, i+1), 0, o)
	} else {
		c.last++
		c.l = slices.Insert(c.l, 0, clip{c.last, s})
		c.l = c.l[:min(len(c.l), maxClips)]
	}
	c.events.Send("changed")
}

func (c *clips) list() (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var b strings.Builder
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	for _, o := range c.l {
		e.Encode(struct {
			ID   int    `json:"id"`
			Text string `json:"text"`
			Size int    `json:"size"`
		}{o.id, clean(o.text, maxClipHead), len(o.text)})
	}
	return b.String(), nil
}

func (c *clips) ctl(m string) error {
	f := strings.Fields(m)
	if len(f) != 2 || f[0] != "use" && f[0] != "forget" {
		return errors.New("want use ID, forget ID or forget all")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if m := f[1]; f[0] == "forget" && m == "all" {
		c.l = nil
		c.events.Send("changed")
		return nil
	}
	id, _ := strconv.Atoi(f[1])
	i := slices.IndexFunc(c.l, func(o clip) bool { return o.id == id })
	if i < 0 {
		return errors.New("no such text")
	}
	if f[0] == "forget" {
		c.l = slices.Delete(c.l, i, i+1)
		c.events.Send("changed")
		return nil
	}
	return c.wm.Write("snarf", c.l[i].text)
}

func (c *clips) tree() srv9p.Node {
	return srv9p.NewDir("/", 0500,
		&srv9p.TextFile{Name: "list", Perm: 0400, Get: c.list},
		&srv9p.TextFile{Name: "ctl", Perm: 0200, Put: c.ctl},
		eventFile(&c.events))
}
