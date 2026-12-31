package main

import (
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
	"plan9linux/9p/srv9p"
	"plan9linux/gui/wmsrv"
)

// /wm/media, the program that plays music or a film (MPRIS, which is D-Bus):
//
//	state     a line of JSON: player, name, status (playing, paused or
//	          stopped), title, artist, album, art (a file, or ""), length
//	          (seconds), next and previous (whether there is one); {} if
//	          nothing plays
//	event     read: the state, then each change of it
//	position  how far it is, in seconds
//	players   all of them, a line each; * is before the one that this is about
//	ctl       toggle | play | pause | stop | next | previous | seek SECONDS,
//	          from where it is | player NAME, to be the one
//
// Of several it is the one that began to play last.

const (
	mpris      = "org.mpris.MediaPlayer2."
	mprisObj   = "/org/mpris/MediaPlayer2"
	mprisIface = "org.mpris.MediaPlayer2.Player"
	maxPlayers = 30
)

type player struct {
	bus, owner string
	rank       int // the higher the sooner
	news       int // times it said something
	known      bool
	asked      bool // and hasn't answered yet

	Player   string  `json:"player"`
	Name     string  `json:"name"`
	Status   string  `json:"status"`
	Title    string  `json:"title"`
	Artist   string  `json:"artist"`
	Album    string  `json:"album"`
	Art      string  `json:"art"`
	Length   float64 `json:"length"`
	Next     bool    `json:"next"`
	Previous bool    `json:"previous"`
}

type media struct {
	mu     sync.Mutex
	c      *dbus.Conn
	rank   int
	l      []*player
	shown  string
	events wmsrv.Events
}

func (m *media) current() *player { // with mu held
	var l []*player // that have said what they play
	for _, p := range m.l {
		if p.known {
			l = append(l, p)
		}
	}
	if len(l) == 0 {
		return nil
	}
	return slices.MaxFunc(l, func(a, b *player) int { return a.rank - b.rank })
}

func (m *media) state() string { // with mu held
	p := m.current()
	if p == nil {
		return "{}"
	}
	var b strings.Builder
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	e.Encode(p)
	return strings.TrimSpace(b.String())
}

func (m *media) say() { // with mu held
	if s := m.state(); s != m.shown {
		m.shown = s
		m.events.Send(s)
	}
}

// watch is on the bus until that ends.
func (m *media) watch(addr string) error {
	c, told, err := dialBus(addr)
	if err != nil {
		return err
	}
	m.mu.Lock()
	m.c = c
	m.mu.Unlock()
	defer func() {
		c.Close()
		m.mu.Lock()
		defer m.mu.Unlock()
		m.l, m.c = nil, nil
		m.say()
	}()
	for _, rule := range []string{
		"type='signal',interface='" + propIface + "',member='PropertiesChanged',path='" + mprisObj + "'",
		"type='signal',sender='" + busName + "',member='NameOwnerChanged',arg0namespace='org.mpris.MediaPlayer2'",
	} {
		if _, err := call(c, busName, busObj, busName+".AddMatch", rule); err != nil {
			return err
		}
	}
	v, err := call(c, busName, busObj, busName+".ListNames")
	if err != nil {
		return err
	}
	if l, ok := v[0].([]string); ok {
		for _, n := range l {
			if strings.HasPrefix(n, mpris) {
				if v, err := call(c, busName, busObj, busName+".GetNameOwner", n); err == nil {
					owner, _ := v[0].(string)
					m.came(c, n, owner)
				}
			}
		}
	}
	for s := range told {
		switch {
		case s.Name == busName+".NameOwnerChanged" && s.Sender == busName:
			var name, was, is string
			if dbus.Store(s.Body, &name, &was, &is) != nil || !strings.HasPrefix(name, mpris) {
				break
			}
			m.mu.Lock()
			m.l = slices.DeleteFunc(m.l, func(p *player) bool { return p.bus == name })
			m.say()
			m.mu.Unlock()
			if is != "" {
				m.came(c, name, is)
			}
		case s.Name == propIface+".PropertiesChanged" && s.Path == mprisObj && len(s.Body) >= 2:
			if s.Body[0] != mprisIface {
				break
			}
			m.mu.Lock()
			for _, p := range m.l {
				if p.owner == s.Sender {
					p.news++
					m.set(p, dict(s.Body[1]))
					if !p.known && !p.asked { // it wasn't ready when it came
						p.asked = true
						go m.ask(c, p)
					}
				}
			}
			m.say()
			m.mu.Unlock()
		}
	}
	return errors.New("the bus is gone")
}

// came is a new player. What it plays it is asked for meanwhile: one that hangs
// mustn't keep the others waiting.
func (m *media) came(c *dbus.Conn, bus, owner string) {
	p := &player{bus: bus, owner: owner, asked: true, Player: clean(strings.TrimPrefix(bus, mpris), maxApp), Status: "stopped"}
	p.Name = p.Player
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.l) >= maxPlayers {
		return
	}
	m.l = append(m.l, p)
	go m.ask(c, p)
}

func (m *media) ask(c *dbus.Conn, p *player) {
	name := ""
	if v, err := call(c, p.bus, mprisObj, propIface+".Get", "org.mpris.MediaPlayer2", "Identity"); err == nil && len(v) == 1 {
		if w, ok := v[0].(dbus.Variant); ok {
			name, _ = w.Value().(string)
		}
	}
	for {
		m.mu.Lock()
		news := p.news
		m.mu.Unlock()
		v, err := call(c, p.bus, mprisObj, propIface+".GetAll", mprisIface)
		m.mu.Lock()
		if err == nil && len(v) == 1 && p.news != news { // the answer may be older than that
			m.mu.Unlock()
			time.Sleep(50 * time.Millisecond)
			continue
		}
		defer m.mu.Unlock()
		p.asked = false
		if err != nil || len(v) != 1 {
			return
		}
		p.known = true
		if name != "" {
			p.Name = clean(name, maxApp)
		}
		m.set(p, dict(v[0]))
		m.say()
		return
	}
}

// set is with mu held.
func (m *media) set(p *player, d map[string]any) {
	if s, ok := d["PlaybackStatus"].(string); ok {
		s = strings.ToLower(s)
		if s != "playing" && s != "paused" {
			s = "stopped"
		}
		if s == "playing" && p.Status != s {
			m.rank++
			p.rank = m.rank
		}
		p.Status = s
	}
	if b, ok := d["CanGoNext"].(bool); ok {
		p.Next = b
	}
	if b, ok := d["CanGoPrevious"].(bool); ok {
		p.Previous = b
	}
	w, ok := d["Metadata"].(map[string]dbus.Variant)
	if !ok {
		return
	}
	t := dict(w)
	line := func(k string) string {
		s, _ := t[k].(string)
		if l, ok := t[k].([]string); ok {
			s = strings.Join(l, ", ")
		}
		return clean(strings.ReplaceAll(s, "\n", " "), maxTitle)
	}
	p.Title, p.Artist, p.Album, p.Art, p.Length = line("xesam:title"), line("xesam:artist"), line("xesam:album"), "", 0
	switch n := t["mpris:length"].(type) {
	case int64:
		p.Length = float64(n/1000) / 1000
	case uint64:
		p.Length = float64(n/1000) / 1000
	}
	if s, _ := t["mpris:artUrl"].(string); s != "" {
		if u, err := url.Parse(s); err == nil && u.Scheme == "file" { // we fetch nothing
			p.Art = u.Path
		}
	}
}

func (m *media) which() (*dbus.Conn, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.current()
	if p == nil || m.c == nil {
		return nil, "", errors.New("nothing plays")
	}
	return m.c, p.bus, nil
}

func (m *media) position() (string, error) {
	c, bus, err := m.which()
	if err != nil {
		return "", err
	}
	v, err := call(c, bus, mprisObj, propIface+".Get", mprisIface, "Position")
	if err != nil {
		return "", err
	}
	if len(v) != 1 {
		return "", errors.New("it doesn't say")
	}
	w, _ := v[0].(dbus.Variant)
	n, _ := w.Value().(int64)
	return strconv.FormatFloat(float64(n)/1e6, 'f', 1, 64) + "\n", nil
}

func (m *media) players() (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var b strings.Builder
	now := m.current()
	for _, p := range m.l {
		if !p.known {
			continue
		}
		mark := " "
		if p == now {
			mark = "*"
		}
		b.WriteString(mark + " " + p.Player + " " + p.Status + "\n")
	}
	return b.String(), nil
}

func (m *media) ctl(l string) error {
	f := strings.Fields(l)
	if len(f) == 2 && f[0] == "player" {
		m.mu.Lock()
		defer m.mu.Unlock()
		i := slices.IndexFunc(m.l, func(p *player) bool { return p.known && p.Player == f[1] })
		if i < 0 {
			return errors.New("no such player")
		}
		m.rank++
		m.l[i].rank = m.rank
		m.say()
		return nil
	}
	var args []any
	method := ""
	if len(f) == 1 {
		method = map[string]string{"toggle": "PlayPause", "play": "Play", "pause": "Pause", "stop": "Stop", "next": "Next", "previous": "Previous"}[f[0]]
	} else if len(f) == 2 && f[0] == "seek" {
		if s, err := strconv.ParseFloat(f[1], 64); err == nil && s > -1e6 && s < 1e6 {
			method, args = "Seek", []any{int64(s * float64(time.Second/time.Microsecond))}
		}
	}
	if method == "" {
		return errors.New("want toggle, play, pause, stop, next, previous, seek SECONDS or player NAME")
	}
	c, bus, err := m.which()
	if err != nil {
		return err
	}
	_, err = call(c, bus, mprisObj, mprisIface+"."+method, args...)
	return err
}

func (m *media) tree() srv9p.Node {
	return srv9p.NewDir("/", 0500,
		&srv9p.TextFile{Name: "state", Perm: 0400, Get: func() (string, error) {
			m.mu.Lock()
			defer m.mu.Unlock()
			return m.state() + "\n", nil
		}},
		&srv9p.TextFile{Name: "position", Perm: 0400, Get: m.position},
		&srv9p.TextFile{Name: "players", Perm: 0400, Get: m.players},
		&srv9p.TextFile{Name: "ctl", Perm: 0200, Put: m.ctl},
		eventFile(&m.events, func() []string {
			m.mu.Lock()
			defer m.mu.Unlock()
			return []string{m.state()}
		}))
}
