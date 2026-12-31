package main

// /wm/tray, the icons that programs want on the bar while they have no window
// (StatusNotifier, which is D-Bus; not the older one of X):
//
//	event    read, to show them: "item JSON" for each that is there, and as
//	         they come and change (id, name, title, tip, icon, urgent, menu,
//	         onlymenu); "gone ID". icon is a png file, or "" if there is none
//	ID/menu  what is in its menu, a JSON list: id, label, off, check or radio
//	         (true or false), sub (a list); or line: true. menu above says
//	         whether it has one
//	ctl      click ID X Y | middle ID X Y | menu ID X Y (for one without the
//	         file; it shows its own) | scroll ID N; X and Y are the pointer's
//	         place | choose ID N, which was in its menu
//
// "p9ui :bar -tray" shows them; warren has that in its bar. It takes a session
// bus, at $DBUS_SESSION_BUS_ADDRESS or $XDG_RUNTIME_DIR/bus. Where nothing else
// starts one, a line of ~/.config/p9wm/session/run does:
//
//	dbus-daemon --session --nofork --address=unix:path=$XDG_RUNTIME_DIR/bus

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"image"
	"image/png"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
	"plan9linux/9p/srv9p"
	"plan9linux/gui/wmsrv"
)

const (
	watcher    = "org.kde.StatusNotifierWatcher"
	watcherObj = "/StatusNotifierWatcher"
	itemIface  = "org.kde.StatusNotifierItem"
	menuIface  = "com.canonical.dbusmenu"
	propIface  = "org.freedesktop.DBus.Properties"
	maxItems   = 100
)

type trayItem struct {
	ID       int    `json:"id"`
	Name     string `json:"name"`
	Title    string `json:"title"`
	Tip      string `json:"tip"`
	Icon     string `json:"icon"`
	Urgent   bool   `json:"urgent"`
	Menu     bool   `json:"menu"`
	OnlyMenu bool   `json:"onlymenu"`

	service string // as it registered, and
	path    dbus.ObjectPath
	owner   string          // the connection's own name
	menu    dbus.ObjectPath // that object
	shown   string          // the event that was sent last
	made    string          // the icon file, if it is ours
	dirty   chan struct{}
	dir     srv9p.Node
}

type tray struct {
	*srv9p.StaticDir
	icons string // our directory for them

	mu     sync.Mutex
	c      *dbus.Conn
	last   int
	items  []*trayItem
	events wmsrv.Events
}

func newTray() *tray {
	t := &tray{}
	t.StaticDir = srv9p.NewDir("/", 0500,
		&srv9p.OpenFile{Name: "event", Perm: 0400, New: func(context.Context, uint8) (srv9p.Handle, error) {
			t.mu.Lock()
			defer t.mu.Unlock()
			var l []string
			for _, i := range t.items {
				if i.shown != "" {
					l = append(l, i.shown)
				}
			}
			return t.events.Open(l...), nil
		}},
		&srv9p.TextFile{Name: "ctl", Perm: 0200, Put: t.ctl})
	return t
}

func (t *tray) find(id int) *trayItem { // with mu held
	for _, i := range t.items {
		if i.ID == id {
			return i
		}
	}
	return nil
}

func (t *tray) Walk(name string) (srv9p.Node, error) {
	if n, err := t.StaticDir.Walk(name); err == nil {
		return n, nil
	}
	id, _ := strconv.Atoi(name)
	t.mu.Lock()
	defer t.mu.Unlock()
	if i := t.find(id); i != nil && strconv.Itoa(id) == name {
		return i.dir, nil
	}
	return nil, srv9p.ErrNotFound
}

func (t *tray) List() ([]srv9p.Node, error) {
	l, err := t.StaticDir.List()
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, i := range t.items {
		l = append(l, i.dir)
	}
	return l, err
}

// run is the watcher, whenever there is a bus.
func (t *tray) run() {
	dir, err := os.MkdirTemp(wmsrv.SrvDir(), "tray")
	if err != nil {
		log.Printf("tray: %v", err)
		return
	}
	t.icons = dir
	said := ""
	for {
		if addr := sessionBus(); addr != "" {
			if err := t.watch(addr); err != nil && err.Error() != said {
				said = err.Error()
				log.Printf("tray: %s", said)
			}
		}
		time.Sleep(3 * time.Second)
	}
}

// watch is on the bus until that ends.
func (t *tray) watch(addr string) error {
	c, told, err := dialBus(addr)
	if err != nil {
		return err
	}
	t.mu.Lock()
	t.c = c
	t.mu.Unlock()
	defer func() {
		c.Close()
		t.mu.Lock()
		defer t.mu.Unlock()
		for len(t.items) > 0 {
			t.drop(t.items[0])
		}
	}()
	if err := t.export(c); err != nil {
		return err
	}
	for _, rule := range []string{
		"type='signal',interface='" + itemIface + "'",
		"type='signal',sender='" + busName + "',member='NameOwnerChanged'",
	} {
		if _, err := call(c, busName, busObj, busName+".AddMatch", rule); err != nil {
			return err
		}
	}
	// We wait in line if another desktop has it.
	v, err := call(c, busName, busObj, busName+".RequestName", watcher, uint32(0))
	if err != nil {
		return err
	}
	if len(v) == 1 && v[0] == uint32(dbus.RequestNameReplyInQueue) {
		log.Print("tray: another program shows the icons of this session bus; ours is empty until it ends")
	}
	c.Emit(watcherObj, watcher+".StatusNotifierHostRegistered")
	for m := range told {
		t.told(m)
	}
	return errors.New("the bus is gone")
}

// told is a signal: an item changed, or its program is gone.
func (t *tray) told(m *dbus.Signal) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if m.Name == busName+".NameOwnerChanged" && m.Sender == busName {
		var name, was, is string
		if dbus.Store(m.Body, &name, &was, &is) != nil || is != "" {
			return
		}
		for _, i := range slices.Clone(t.items) {
			if i.owner == name || i.service == name {
				t.drop(i)
			}
		}
	} else if strings.HasPrefix(m.Name, itemIface+".New") {
		for _, i := range t.items {
			if i.owner == m.Sender && i.path == m.Path {
				i.poke()
			}
		}
	}
}

// export has the bus's programs find the watcher at c.
func (t *tray) export(c *dbus.Conn) error {
	props := func() map[string]dbus.Variant {
		l := []string{}
		t.mu.Lock()
		defer t.mu.Unlock()
		for _, i := range t.items {
			l = append(l, i.service+string(i.path))
		}
		return map[string]dbus.Variant{
			"RegisteredStatusNotifierItems":  dbus.MakeVariant(l),
			"IsStatusNotifierHostRegistered": dbus.MakeVariant(true),
			"ProtocolVersion":                dbus.MakeVariant(int32(0)),
		}
	}
	for iface, methods := range map[string]map[string]any{
		watcher: {
			"RegisterStatusNotifierHost": func(string) *dbus.Error { return nil },
			"RegisterStatusNotifierItem": func(sender dbus.Sender, what string) *dbus.Error {
				if what == "" {
					return &dbus.ErrMsgInvalidArg
				}
				go t.add(c, string(sender), what)
				return nil
			},
		},
		propIface: {
			"GetAll": func(string) (map[string]dbus.Variant, *dbus.Error) { return props(), nil },
			"Get": func(_, name string) (dbus.Variant, *dbus.Error) {
				v, ok := props()[name]
				if !ok {
					return v, dbus.NewError(busName+".Error.UnknownProperty", nil)
				}
				return v, nil
			},
		},
		"org.freedesktop.DBus.Introspectable": {
			"Introspect": func() (string, *dbus.Error) { return introspection, nil },
		},
	} {
		if err := c.ExportMethodTable(methods, watcherObj, iface); err != nil {
			return err
		}
	}
	return nil
}

const introspection = `<!DOCTYPE node PUBLIC "-//freedesktop//DTD D-BUS Object Introspection 1.0//EN" "http://www.freedesktop.org/standards/dbus/1.0/introspect.dtd">
<node><interface name="org.kde.StatusNotifierWatcher">
<method name="RegisterStatusNotifierItem"><arg name="service" type="s" direction="in"/></method>
<method name="RegisterStatusNotifierHost"><arg name="service" type="s" direction="in"/></method>
<property name="RegisteredStatusNotifierItems" type="as" access="read"/>
<property name="IsStatusNotifierHostRegistered" type="b" access="read"/>
<property name="ProtocolVersion" type="i" access="read"/>
<signal name="StatusNotifierItemRegistered"><arg type="s"/></signal>
<signal name="StatusNotifierItemUnregistered"><arg type="s"/></signal>
<signal name="StatusNotifierHostRegistered"/>
</interface></node>`

// add takes an item. what is a name on the bus, or an object of the sender's.
func (t *tray) add(c *dbus.Conn, sender, what string) {
	i := &trayItem{service: what, path: "/StatusNotifierItem", owner: sender, dirty: make(chan struct{}, 1)}
	if what[0] == '/' {
		i.service, i.path = sender, dbus.ObjectPath(what)
	} else if what != sender {
		v, err := call(c, busName, busObj, busName+".GetNameOwner", what)
		if err != nil || len(v) != 1 {
			return
		}
		i.owner, _ = v[0].(string)
	}
	t.mu.Lock()
	if t.c != c || len(t.items) >= maxItems || slices.ContainsFunc(t.items, func(o *trayItem) bool { return o.owner == i.owner && o.path == i.path }) {
		t.mu.Unlock()
		return
	}
	t.last++
	i.ID = t.last
	i.dir = srv9p.NewDir(strconv.Itoa(i.ID), 0500, &srv9p.TextFile{Name: "menu", Perm: 0400, Get: func() (string, error) { return t.menu(i.ID) }})
	t.items = append(t.items, i)
	i.poke() // before drop can close it
	t.mu.Unlock()
	c.Emit(watcherObj, watcher+".StatusNotifierItemRegistered", i.service+string(i.path))
	for range i.dirty { // until drop
		t.ask(c, i)
		time.Sleep(50 * time.Millisecond) // it says all that is new at once
	}
}

func (i *trayItem) poke() {
	select {
	case i.dirty <- struct{}{}:
	default:
	}
}

// drop is called with mu held.
func (t *tray) drop(i *trayItem) {
	n := slices.Index(t.items, i)
	if n < 0 {
		return
	}
	t.items = slices.Delete(t.items, n, n+1)
	close(i.dirty)
	if i.shown != "" {
		t.events.Send(fmt.Sprintf("gone %d", i.ID))
	}
	if i.made != "" {
		os.Remove(i.made)
	}
	c := t.c
	go c.Emit(watcherObj, watcher+".StatusNotifierItemUnregistered", i.service+string(i.path))
}

// ask reads what the item is now, and tells of it.
func (t *tray) ask(c *dbus.Conn, i *trayItem) {
	v, err := call(c, i.owner, i.path, propIface+".GetAll", itemIface)
	if err != nil || len(v) != 1 {
		return
	}
	d := dict(v[0])
	s := func(k string) string { v, _ := d[k].(string); return clean(v, maxTitle) }
	urgent := s("Status") == "NeedsAttention"
	icon, made := "", ""
	kinds := []string{"Icon"}
	if urgent {
		kinds = []string{"AttentionIcon", "Icon"}
	}
	for _, k := range kinds {
		if icon != "" {
			break
		}
		name, _ := d[k+"Name"].(string)
		dir, _ := d["IconThemePath"].(string)
		if icon = findIcon(name, dir, t.icons); icon == "" {
			made = t.pixmap(i.ID, d[k+"Pixmap"])
			icon = made
		}
	}
	tip := ""
	if l, _ := d["ToolTip"].([]any); len(l) == 4 { // (sa(iiay)ss)
		a, _ := l[2].(string)
		b, _ := l[3].(string)
		tip = clean(strings.TrimSpace(a+"\n"+b), maxTitle)
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	if !slices.Contains(t.items, i) {
		if made != "" {
			os.Remove(made)
		}
		return
	}
	if i.made != "" && i.made != made {
		os.Remove(i.made)
	}
	i.Name, i.Title, i.Tip, i.Icon, i.made, i.Urgent = s("Id"), s("Title"), tip, icon, made, urgent
	i.menu, _ = d["Menu"].(dbus.ObjectPath)
	if m, ok := d["Menu"].(string); ok {
		i.menu = dbus.ObjectPath(m)
	}
	if i.menu == "/" || i.menu == "/NO_DBUSMENU" {
		i.menu = ""
	}
	i.Menu = i.menu != ""
	i.OnlyMenu, _ = d["ItemIsMenu"].(bool)
	if s("Status") == "Passive" {
		if i.shown != "" {
			t.events.Send(fmt.Sprintf("gone %d", i.ID))
		}
		i.shown = ""
		return
	}
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	e.Encode(i)
	if l := "item " + strings.TrimSpace(b.String()); l != i.shown {
		i.shown = l
		t.events.Send(l)
	}
}

// pixmap makes a file of an a(iiay), its largest up to 64 pixels: another name
// for another picture, as they are kept by those who draw them.
func (t *tray) pixmap(id int, v any) string {
	l, _ := v.([][]any)
	var w, h int
	var pix []byte
	for _, f := range l {
		if len(f) != 3 {
			continue
		}
		x, _ := f[0].(int32)
		y, _ := f[1].(int32)
		p, _ := f[2].([]byte)
		if x < 1 || y < 1 || x > 1024 || y > 1024 || len(p) != 4*int(x)*int(y) {
			continue
		}
		if pix == nil || w > 64 && int(x) < w || int(x) <= 64 && int(x) > w {
			w, h, pix = int(x), int(y), p
		}
	}
	if pix == nil {
		return ""
	}
	m := image.NewNRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < len(pix); i += 4 { // ARGB
		m.Pix[i], m.Pix[i+1], m.Pix[i+2], m.Pix[i+3] = pix[i+1], pix[i+2], pix[i+3], pix[i]
	}
	sum := fnv.New64a()
	binary.Write(sum, binary.LittleEndian, int64(w))
	sum.Write(pix)
	name := filepath.Join(t.icons, fmt.Sprintf("%d-%x.png", id, sum.Sum64()))
	if exists(name) {
		return name
	}
	f, err := os.Create(name)
	if err != nil {
		return ""
	}
	defer f.Close()
	if png.Encode(f, m) != nil {
		return ""
	}
	return name
}

var foundIcons sync.Map // name and directory -> file

// findIcon looks for a named icon: near 32 pixels, hicolor's if it can. An svg
// is drawn by rsvg-convert, where there is one. "": there is none.
func findIcon(name, dir, made string) string {
	if name == "" {
		return ""
	}
	if name[0] == '/' {
		if strings.HasSuffix(name, ".png") && exists(name) {
			return name
		}
		return ""
	}
	if strings.ContainsAny(name, "/*?[\\") {
		return ""
	}
	key := name + "\x00" + dir
	if f, ok := foundIcons.Load(key); ok {
		return f.(string)
	}
	data := os.Getenv("XDG_DATA_HOME")
	if data == "" {
		data = filepath.Join(os.Getenv("HOME"), ".local/share")
	}
	dirs := os.Getenv("XDG_DATA_DIRS")
	if dirs == "" {
		dirs = "/usr/local/share:/usr/share"
	}
	var l []string
	if dir != "" && dir[0] == '/' {
		d := strings.NewReplacer("*", `\*`, "?", `\?`, "[", `\[`, `\`, `\\`).Replace(dir)
		for _, g := range []string{"/", "/*/", "/*/*/", "/*/*/*/"} {
			for _, e := range []string{".png", ".svg"} {
				m, _ := filepath.Glob(d + g + name + e)
				l = append(l, m...)
			}
		}
	}
	for _, d := range append([]string{data}, filepath.SplitList(dirs)...) {
		if len(l) > 0 || d == "" {
			continue
		}
		for _, g := range []string{"/icons/hicolor/*/*/", "/icons/*/*/*/", "/pixmaps/"} {
			for _, e := range []string{".png", ".svg"} {
				if len(l) == 0 {
					l, _ = filepath.Glob(d + g + name + e)
				}
			}
		}
	}
	best, off := "", 0
	for _, f := range l {
		size := 48 // of an svg, or in no directory that says
		for _, p := range strings.Split(f, "/") {
			p, _, _ = strings.Cut(p, "x")
			if n, err := strconv.Atoi(p); err == nil && n > 0 {
				size = n
			}
		}
		d := size - 32
		if d < 0 {
			d = -4 * d // better smaller than larger
		}
		if best == "" || d < off {
			best, off = f, d
		}
	}
	if strings.HasSuffix(best, ".svg") {
		sum := fnv.New64a()
		sum.Write([]byte(best))
		out := filepath.Join(made, fmt.Sprintf("svg-%x.png", sum.Sum64()))
		if !exists(out) && exec.Command("rsvg-convert", "-w", "48", "-h", "48", "-o", out, best).Run() != nil {
			os.Remove(out)
			out = ""
		}
		best = out
	}
	if best != "" { // else it may come yet
		foundIcons.Store(key, best)
	}
	return best
}

func (t *tray) ctl(m string) error {
	f := strings.Fields(m)
	want := errors.New("want click, middle or menu ID X Y; scroll ID N; choose ID N")
	if len(f) < 3 {
		return want
	}
	n := make([]int32, len(f))
	for k, s := range f[1:] {
		v, err := strconv.ParseInt(s, 10, 32)
		if err != nil {
			return want
		}
		n[k] = int32(v)
	}
	t.mu.Lock()
	i, c := t.find(int(n[0])), t.c
	var menu dbus.ObjectPath
	if i != nil {
		menu = i.menu
	}
	t.mu.Unlock()
	if i == nil {
		return errors.New("no such item")
	}
	method := map[string]string{"click": "Activate", "middle": "SecondaryActivate", "menu": "ContextMenu"}[f[0]]
	switch {
	case method != "" && len(f) == 4:
		// some answer only when their window closed
		go call(c, i.owner, i.path, itemIface+"."+method, n[1], n[2])
	case f[0] == "scroll" && len(f) == 3:
		go call(c, i.owner, i.path, itemIface+".Scroll", n[1], "vertical")
	case f[0] == "choose" && len(f) == 3 && menu != "":
		_, err := call(c, i.owner, menu, menuIface+".Event", n[1], "clicked", dbus.MakeVariant(int32(0)), uint32(time.Now().Unix()))
		return err
	default:
		return want
	}
	return nil
}

type entry struct {
	ID    int32   `json:"id"`
	Label string  `json:"label"`
	Line  bool    `json:"line,omitempty"`
	Off   bool    `json:"off,omitempty"`
	Check *bool   `json:"check,omitempty"`
	Radio *bool   `json:"radio,omitempty"`
	Sub   []entry `json:"sub,omitempty"`
}

func (t *tray) menu(id int) (string, error) {
	t.mu.Lock()
	i, c := t.find(id), t.c
	path := dbus.ObjectPath("")
	if i != nil {
		path = i.menu
	}
	t.mu.Unlock()
	if path == "" {
		return "", errors.New("it has no menu")
	}
	call(c, i.owner, path, menuIface+".AboutToShow", int32(0)) // some make it only now
	v, err := call(c, i.owner, path, menuIface+".GetLayout", int32(0), int32(-1), []string{})
	if err != nil {
		return "", err
	}
	l := []entry{}
	if len(v) == 2 {
		if top, _ := v[1].([]any); len(top) == 3 {
			l = entries(top[2], 0)
		}
	}
	b, err := json.Marshal(l)
	return string(b) + "\n", err
}

// dict is an a{sv}, without the variants.
func dict(v any) map[string]any {
	d := map[string]any{}
	m, _ := v.(map[string]dbus.Variant)
	for k, v := range m {
		d[k] = v.Value()
	}
	return d
}

// entries are those of an av of (ia{sv}av).
func entries(v any, depth int) []entry {
	l := []entry{}
	kids, _ := v.([]dbus.Variant)
	for _, k := range kids {
		f, _ := k.Value().([]any)
		if len(f) != 3 || depth > 8 || len(l) >= 500 {
			continue
		}
		d := dict(f[1])
		if on, ok := d["visible"].(bool); ok && !on {
			continue
		}
		var e entry
		e.ID, _ = f[0].(int32)
		if d["type"] == "separator" {
			l = append(l, entry{ID: e.ID, Line: true})
			continue
		}
		s, _ := d["label"].(string)
		// _x is x, underlined; __ is _
		e.Label = clean(strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(s, "__", "\x00"), "_", ""), "\x00", "_"), maxTitle)
		if on, ok := d["enabled"].(bool); ok && !on {
			e.Off = true
		}
		on := d["toggle-state"] == int32(1)
		switch d["toggle-type"] {
		case "checkmark":
			e.Check = &on
		case "radio":
			e.Radio = &on
		}
		if d["children-display"] == "submenu" {
			e.Sub = entries(f[2], depth+1)
		}
		l = append(l, e)
	}
	return l
}
