package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Hyprland, as it comes: by its two sockets, the Lua it runs for us (0.55 and
// later, with a Lua configuration), our keyboard and mouse, and grim.
type hypr struct {
	dir     string // of its sockets
	version string
	in      *inputs

	doing sync.Mutex // one change at a time
	asks  chan struct{}
	mu    sync.Mutex
	addr  map[string]string // a window's address there -> its stableId
	deco  decoration
	was   map[string]Win // stableId -> a window as hide found it: Hyprland moves those at an edge a little
}

const hiddenAt = "wmfs-hidden" // a special workspace: they don't show unless asked for

// openHypr finds the Hyprland that this runs in, or else the only one of ours.
func openHypr() (*hypr, error) {
	run := filepath.Join(os.Getenv("XDG_RUNTIME_DIR"), "hypr")
	sig := os.Getenv("HYPRLAND_INSTANCE_SIGNATURE")
	if sig == "" {
		var live []string
		all, _ := filepath.Glob(run + "/*/.socket.sock")
		for _, s := range all {
			if c, err := net.Dial("unix", s); err == nil {
				c.Close() // it waits for a request up to its limit, or for this
				live = append(live, filepath.Base(filepath.Dir(s)))
			}
		}
		if len(live) != 1 {
			return nil, fmt.Errorf("%d Hyprlands run here: start this in the one meant, or set HYPRLAND_INSTANCE_SIGNATURE", len(live))
		}
		sig = live[0]
	}
	h := &hypr{asks: make(chan struct{}, 4), dir: filepath.Join(run, sig), addr: map[string]string{}, was: map[string]Win{}}
	lock, err := os.ReadFile(h.dir + "/hyprland.lock") // its process, its Wayland socket
	if f := strings.Fields(string(lock)); err == nil && len(f) > 1 {
		os.Setenv("WAYLAND_DISPLAY", f[1]) // for grim and wl-copy too
	}
	var v struct{ Version string }
	if err := h.ask("j/version", &v); err != nil {
		return nil, err
	}
	h.version = v.Version
	if err := h.lua(""); err != nil {
		return nil, fmt.Errorf("Hyprland %s doesn't run Lua for us; it must be 0.55 or later, with hyprland.lua and not hyprland.conf: %w", v.Version, err)
	}
	if h.in, err = dialInputs(os.Getenv("WAYLAND_DISPLAY")); err != nil {
		return nil, err
	}
	return h, nil
}

func (h *hypr) About() string { return "Hyprland " + h.version }

func (h *hypr) request(r string) (string, error) {
	h.asks <- struct{}{} // Hyprland answers one at a time, and lets few wait
	defer func() { <-h.asks }()
	c, err := net.Dial("unix", h.dir+"/.socket.sock")
	for i := 0; i < 40 && errors.Is(err, syscall.EAGAIN); i++ { // others ask too
		time.Sleep(25 * time.Millisecond)
		c, err = net.Dial("unix", h.dir+"/.socket.sock")
	}
	if errors.Is(err, syscall.EAGAIN) {
		return "", errors.New("Hyprland is too busy to answer")
	}
	if err != nil {
		return "", errors.New("Hyprland is gone")
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := io.WriteString(c, r); err != nil {
		return "", err
	}
	b, err := io.ReadAll(c)
	return string(b), err
}

func (h *hypr) ask(r string, v any) error {
	s, err := h.request(r)
	if err != nil {
		return err
	}
	if err := json.Unmarshal([]byte(s), v); err != nil {
		return fmt.Errorf("Hyprland's answer to %s: %.200s", r, s)
	}
	return nil
}

// lua has Hyprland run code, all of it before anything else happens there. d
// is hl.dispatch, p is hl.dsp.
func (h *hypr) lua(code string) error {
	s, err := h.request("/eval local d, p = hl.dispatch, hl.dsp " + code)
	if err == nil && strings.TrimSpace(s) != "ok" {
		err = errors.New(strings.TrimSpace(s))
	}
	return err
}

func quote(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, c := range []byte(s) {
		if c < ' ' || c == '"' || c == '\\' || c == 0x7f {
			fmt.Fprintf(&b, `\%03d`, c)
		} else {
			b.WriteByte(c)
		}
	}
	return b.String() + `"`
}

type hyprWin struct {
	Address, StableID, Title, Class string
	Mapped, Hidden, Floating        bool
	Xwayland, Pinned                bool
	At, Size                        [2]int
	Tags                            []string
	Workspace                       struct{ Name string }
	Fullscreen, Pid, FocusHistoryID int
}

// decoration is what windows have around them by the configuration: a border,
// and title bars if there is the plugin hyprbars, as in Omarchy.
type decoration struct {
	border, bar int
	tag         string // only floating windows with this have one; "": all
	at          time.Time
}

func (h *hypr) decorations() decoration {
	h.mu.Lock()
	d := h.deco
	h.mu.Unlock()
	if time.Since(d.at) < 5*time.Second {
		return d
	}
	var o struct {
		Int int
		Str string
	}
	get := func(name string) bool {
		o.Int, o.Str = 0, ""
		return h.ask("j/getoption "+name, &o) == nil
	}
	d = decoration{at: time.Now()}
	if get("general:border_size") {
		d.border = o.Int
	}
	if get("plugin:hyprbars:bar_height") && o.Int > 0 {
		d.bar = o.Int
		if get("plugin:hyprbars:workspace_tag") {
			d.tag = o.Str
		}
	}
	h.mu.Lock()
	h.deco = d
	h.mu.Unlock()
	return d
}

func (d decoration) frame(w hyprWin) [4]int {
	if w.Fullscreen > 1 {
		return [4]int{}
	}
	top := d.border
	if d.tag == "" || w.Floating && (slices.Contains(w.Tags, d.tag) || slices.Contains(w.Tags, d.tag+"*")) {
		top += d.bar
	}
	return [4]int{d.border, top, d.border, d.border}
}

func (h *hypr) Windows() ([]Win, error) {
	var l []hyprWin
	if err := h.ask("j/clients", &l); err != nil {
		return nil, err
	}
	mon, err := h.monitors()
	if err != nil {
		return nil, err
	}
	var now struct{ Address string }
	if err := h.ask("j/activewindow", &now); err != nil {
		return nil, err
	}
	deco := h.decorations()
	shown := map[string]bool{}
	for _, m := range mon {
		shown[m.ActiveWorkspace.Name] = true
		shown[m.SpecialWorkspace.Name] = true
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	var wins []Win
	for _, w := range l {
		h.addr[w.Address] = w.StableID
		n := Win{Key: w.StableID, Title: w.Title, App: w.Class, X: w.At[0], Y: w.At[1], W: w.Size[0], H: w.Size[1],
			Workspace: w.Workspace.Name, Focused: w.Address == now.Address, Visible: (shown[w.Workspace.Name] || w.Pinned) && !w.Hidden,
			Hidden: w.Workspace.Name == "special:"+hiddenAt, Floating: w.Floating, Full: w.Fullscreen > 1, X11: w.Xwayland, Pid: w.Pid}
		n.Frame = deco.frame(w)
		if was, ok := h.was[n.Key]; ok && n.Hidden {
			n.Workspace = was.Workspace
			if n.Floating && was.Floating {
				n.X, n.Y, n.W, n.H = was.X, was.Y, was.W, was.H
			}
		}
		wins = append(wins, n)
	}
	return wins, nil
}

type hyprMon struct {
	Name                              string
	X, Y, Width, Height, Transform    int
	Scale                             float64
	Reserved                          [4]int
	Focused, Disabled, DpmsStatus     bool
	ActiveWorkspace, SpecialWorkspace struct{ Name string }
}

func (h *hypr) monitors() (l []hyprMon, err error) { return l, h.ask("j/monitors", &l) }

// exactScale is s, of which Hyprland gives two digits, as it was: a multiple of
// 1/120 by which the monitor's size can be divided.
func exactScale(s float64, w, h int) float64 {
	for n := int(math.Ceil((s - .0051) * 120)); float64(n) <= (s+.0051)*120; n++ {
		if n > 0 && w*120%n == 0 && h*120%n == 0 {
			return float64(n) / 120
		}
	}
	return s
}

func (h *hypr) Screens() ([]Screen, error) {
	mon, err := h.monitors()
	var l []Screen
	for _, m := range mon {
		if m.Disabled || m.Scale <= 0 {
			continue
		}
		k := exactScale(m.Scale, m.Width, m.Height)
		w, t := int(math.Round(float64(m.Width)/k)), int(math.Round(float64(m.Height)/k))
		if m.Transform%2 == 1 { // on its side
			w, t = t, w
		}
		r := m.Reserved // left, top, right, bottom
		l = append(l, Screen{Name: m.Name, X: m.X, Y: m.Y, W: w, H: t, Scale: k, Workspace: m.ActiveWorkspace.Name, Focused: m.Focused, Off: !m.DpmsStatus,
			UseX: m.X + r[0], UseY: m.Y + r[1], UseW: w - r[0] - r[2], UseH: t - r[1] - r[3]})
	}
	return l, err
}

func (h *hypr) Locked() bool {
	var l struct{ Locked bool }
	return h.ask("j/locked", &l) == nil && l.Locked
}

func (h *hypr) Workspaces() ([]Workspace, error) {
	var l []struct {
		Name, Monitor string
		Windows       int
	}
	if err := h.ask("j/workspaces", &l); err != nil {
		return nil, err
	}
	mon, err := h.monitors()
	var out []Workspace
	for _, w := range l {
		if w.Name == "special:"+hiddenAt {
			continue
		}
		s := Workspace{Name: w.Name, Screen: w.Monitor, Windows: w.Windows}
		for _, m := range mon {
			s.Shown = s.Shown || m.ActiveWorkspace.Name == w.Name || m.SpecialWorkspace.Name == w.Name
		}
		out = append(out, s)
	}
	return out, err
}

// space is how Hyprland's selectors name a workspace: numbers as they are.
func space(name string) string {
	if _, err := strconv.Atoi(name); err == nil || strings.HasPrefix(name, "special:") || strings.HasPrefix(name, "name:") {
		return name
	}
	return "name:" + name
}

// selector is w for Hyprland's Lua.
func (h *hypr) selector(w Win) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for a, k := range h.addr {
		if k == w.Key {
			return quote("address:" + a), nil
		}
	}
	return "", errors.New("the window is gone")
}

const showIt = `d(p.focus{window=w}) d(p.window.alter_zorder{mode="top", window=w}) `

func (h *hypr) Do(w Win, verb string, n []int, word string) error {
	h.doing.Lock()
	defer h.doing.Unlock()
	sel, err := h.selector(w)
	if err != nil {
		return err
	}
	pre := "local w = " + sel + " "
	const loose = `d(p.window.float{action="on", window=w}) `
	move := func(x, y int) string { return fmt.Sprintf(`d(p.window.move{x=%d, y=%d, window=w}) `, x, y) }
	size := func(x, y int) string { return fmt.Sprintf(`d(p.window.resize{x=%d, y=%d, window=w}) `, x, y) }
	// It resizes about the middle and rounds, so that an odd difference is one
	// too many; the second time there is none.
	place := func(x, y, w, h int) string { return strings.Repeat(size(w, h)+move(x, y), 2) }
	to := func(s string) string {
		return fmt.Sprintf(`d(p.window.move{workspace=%s, follow=false, window=w}) `, quote(s))
	}
	show := func() (string, error) { // back to where it was, or if that is gone to where we are
		h.mu.Lock()
		_, known := h.was[w.Key]
		h.mu.Unlock()
		s := w.Workspace
		if !known { // hidden by another wmfs before us
			s = ""
			mon, err := h.monitors()
			if err != nil {
				return "", err
			}
			for _, m := range mon {
				if m.Focused || s == "" {
					s = m.ActiveWorkspace.Name
				}
			}
		}
		if w.Floating && known {
			return to(space(s)) + place(w.X, w.Y, w.W, w.H), nil
		}
		return to(space(s)), nil
	}
	if w.Hidden && (verb == "focus" || verb == "click" || verb == "scroll" || verb == "show") {
		s, err := show()
		if err != nil {
			return err
		}
		pre += s
	}
	if w.Hidden && (verb == "place" || verb == "move" || verb == "size") { // where it will show
		at := w
		switch verb {
		case "place":
			at.X, at.Y, at.W, at.H = n[0], n[1], n[2], n[3]
		case "move":
			at.X, at.Y = n[0], n[1]
		case "size":
			at.W, at.H = n[0], n[1]
		}
		at.Floating = true
		h.mu.Lock()
		h.was[w.Key] = at
		h.mu.Unlock()
	}
	switch verb {
	case "place":
		return h.lua(pre + loose + place(n[0], n[1], n[2], n[3]))
	case "move":
		return h.lua(pre + loose + place(n[0], n[1], w.W, w.H)) // one that was tiled has another size of its own
	case "size":
		return h.lua(pre + loose + place(w.X, w.Y, n[0], n[1]))
	case "focus":
		return h.lua(pre + showIt)
	case "top", "bottom":
		return h.lua(pre + `d(p.window.alter_zorder{mode="` + verb + `", window=w})`)
	case "hide":
		if w.Hidden {
			return nil
		}
		h.mu.Lock()
		h.was[w.Key] = w
		h.mu.Unlock()
		return h.lua(pre + to("special:"+hiddenAt))
	case "show":
		return h.lua(pre)
	case "close":
		return h.lua(pre + `d(p.window.close{window=w})`)
	case "tile":
		return h.lua(pre + `d(p.window.float{action="off", window=w})`)
	case "float":
		return h.lua(pre + loose)
	case "fullscreen":
		return h.lua(pre + `d(p.window.fullscreen{action="` + map[bool]string{true: "set", false: "unset"}[word == "on"] + `", window=w})`)
	case "workspace":
		return h.lua(pre + to(space(word)))
	case "click", "double", "scroll":
		if err := h.lua(pre + showIt + fmt.Sprintf(`d(p.cursor.move{x=%d, y=%d})`, w.X+n[0], w.Y+n[1])); err != nil {
			return err
		}
		switch {
		case verb == "scroll":
			return h.in.scroll(n[2])
		case verb == "double":
			return h.in.click(272, 2)
		}
		return h.in.click(map[string]uint32{"": 272, "left": 272, "right": 273, "middle": 274}[word], 1)
	}
	return errors.New("Hyprland can't " + verb)
}

// ours is for the beginning of Lua that presses keys: it fails if programs
// don't have our keymap now. An input method (fcitx) gets it first and passes
// it on a little later; and the user may press a key any time.
func ours(extra []rune) string {
	return `if hl.get_devices then local ok for _, k in ipairs(hl.get_devices()) do ok = ok or k.main and k.active_keymap == "` +
		keymapName(extra) + `" end if not ok then error("not our keymap") end end `
}

func (h *hypr) Keys(w *Win, keys []Key) error {
	h.doing.Lock()
	defer h.doing.Unlock()
	if w == nil {
		for _, part := range split(keys, 500) {
			if err := h.in.ready(part); err != nil {
				return err
			}
			if err := h.in.press(part); err != nil {
				return err
			}
		}
		return nil
	}
	sel, err := h.selector(*w)
	if err != nil {
		return err
	}
	woken := false
	for _, part := range split(keys, 200) {
		if err := h.in.ready(part); err != nil {
			return err
		}
		var b strings.Builder
		b.WriteString(ours(h.in.extra) + "local w = " + sel + " ")
		// Hyprland gives an X window's keys to the current one if that is X's too.
		back := false
		if w.X11 {
			var now hyprWin
			if err := h.ask("j/activewindow", &now); err != nil {
				return err
			}
			// From a Wayland window it gives the X window X's focus with the
			// first key, which gets there before that: so one for nobody.
			if !now.Xwayland && !woken {
				woken = true
				if err := h.lua("d(p.send_shortcut{mods=\"\", key=\"code:" + fmt.Sprint(pipeKeys["text"]) + "\", window=" + sel + "})"); err != nil {
					return err
				}
				time.Sleep(80 * time.Millisecond)
			}
			if back = now.Xwayland && now.StableID != w.Key; back {
				b.WriteString("d(p.focus{window=w}) ")
				defer h.lua("d(p.focus{window=" + quote("address:"+now.Address) + "})")
			}
		}
		b.WriteString("for m, k in ([[")
		for _, k := range part {
			code, mods := where(k, h.in.extra)
			fmt.Fprintf(&b, "%d:%d ", mods, code)
		}
		b.WriteString(`]]):gmatch"(%d+):(%d+)" do local m = tonumber(m) d(p.send_shortcut{` +
			`mods=(m&1>0 and "SHIFT " or "")..(m&4>0 and "CTRL " or "")..(m&8>0 and "ALT " or "")..(m&64>0 and "SUPER" or ""), key="code:"..k, window=w}) end`)
		for try := 1; ; try++ {
			err := h.lua(b.String())
			if err == nil {
				break
			}
			if !strings.Contains(err.Error(), "not our keymap") {
				return err
			}
			if try == 200 {
				return errors.New("another keyboard is in the way: Hyprland doesn't take our keymap")
			}
			time.Sleep(2 * time.Millisecond)
			if try%10 == 0 {
				if err := h.in.ready(part); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (h *hypr) Run(command string) error { return h.lua("d(p.exec_cmd(" + quote(command) + "))") }

func (h *hypr) GoTo(name string) error {
	return h.lua("d(p.focus{workspace=" + quote(space(name)) + "})")
}

func (h *hypr) Picture(ctx context.Context, w *Win, format string) ([]byte, error) {
	a := []string{"-s", "1", "-t", format}
	if w != nil {
		a = append(a, "-T", w.Key)
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if w != nil && !w.Visible {
		// The first picture of a window that doesn't show is of how it was when it
		// last did; it draws itself anew when asked, for the next.
		exec.CommandContext(ctx, "grim", append(a, "-")...).Run()
		time.Sleep(150 * time.Millisecond)
	}
	c := exec.CommandContext(ctx, "grim", append(a, "-")...)
	var out, bad bytes.Buffer
	c.Stdout, c.Stderr = &out, &bad
	if err := c.Run(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return nil, errors.New("pictures need the program grim, 1.5 or later")
		}
		if ctx.Err() != nil {
			return nil, errors.New("no picture within 5 s")
		}
		return nil, fmt.Errorf("grim: %s", strings.TrimSpace(bad.String()+" "+err.Error()))
	}
	return out.Bytes(), nil
}

func (h *hypr) Events(f func(Event)) error {
	c, err := net.Dial("unix", h.dir+"/.socket2.sock")
	if err != nil {
		return err
	}
	defer c.Close()
	h.Windows() // so that a close has its name
	r := bufio.NewReader(c)
	for {
		l, err := r.ReadString('\n')
		if err != nil {
			return errors.New("Hyprland is gone")
		}
		what, data, _ := strings.Cut(strings.TrimRight(l, "\n"), ">>")
		a, rest, _ := strings.Cut(data, ",")
		key := func() string {
			h.mu.Lock()
			defer h.mu.Unlock()
			return h.addr["0x"+a]
		}
		switch what {
		case "openwindow":
			h.Windows()
			p := strings.SplitN(data, ",", 4)
			f(Event{"new", key(), p[len(p)-1]})
		case "closewindow":
			f(Event{"close", key(), ""})
			h.mu.Lock()
			delete(h.was, h.addr["0x"+a])
			delete(h.addr, "0x"+a)
			h.mu.Unlock()
		case "activewindowv2":
			if a != "" {
				f(Event{"focus", key(), ""})
			}
		case "windowtitlev2":
			f(Event{"title", key(), rest})
		case "urgent":
			f(Event{"urgent", key(), ""})
		case "movewindowv2":
			_, name, _ := strings.Cut(rest, ",")
			if name != "special:"+hiddenAt {
				f(Event{"workspace", key(), name})
			}
		case "workspacev2":
			f(Event{"show-workspace", "", rest})
		case "fullscreen":
			f(Event{"fullscreen", "", map[string]string{"1": "on"}[a] + map[string]string{"0": "off"}[a]})
		case "monitoradded", "monitorremoved":
			f(Event{"screen", "", strings.TrimPrefix(what, "monitor") + " " + data})
		}
	}
}
