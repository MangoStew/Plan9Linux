package main

// The portals (org.freedesktop.portal.Desktop): what browsers and other
// programs ask the desktop for by D-Bus.
//
//	FileChooser   a question in /wm/choose (choose.go)
//	Settings      dark or light, and the accent colour, as in /wm/settings
//	Screenshot    p9ui :shot, so it is the user who marks what is in it
//
// The others of xdg-desktop-portal (OpenURI, Print, ScreenCast...) aren't
// here. Two programs can't have the name: if that one runs, we wait.
//
// Each call gives a Request's path at once, and what came of it later, by that
// one's signal Response, which only who asked gets.

import (
	"bufio"
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"log"
	"mime"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
)

const (
	portalName   = "org.freedesktop.portal.Desktop"
	portalObj    = "/org/freedesktop/portal/desktop"
	portalIface  = "org.freedesktop.portal."
	requestIface = portalIface + "Request"
	looksSpace   = "org.freedesktop.appearance"
	maxRequests  = 16
	shotStays    = time.Minute // its file
)

// A Response's first number.
const (
	done uint32 = iota
	cancelled
	failed
)

type vardict = map[string]dbus.Variant

type portal struct {
	choose *chooser
	set    *settings
	shot   func(ctx context.Context, file string) error

	mu   sync.Mutex
	c    *dbus.Conn // nil: no bus
	reqs map[dbus.ObjectPath]*request
}

// request is one that the user hasn't answered.
type request struct {
	from string
	stop context.CancelFunc
}

func newPortal(c *chooser, set *settings) *portal {
	p := &portal{choose: c, set: set, reqs: map[dbus.ObjectPath]*request{}}
	p.shot = func(ctx context.Context, file string) error {
		c := exec.CommandContext(ctx, "p9ui", append([]string{":shot", "-quiet", "-nopaste", "-file", file}, set.theme()...)...)
		c.Stderr = os.Stderr
		return c.Run()
	}
	set.changed = p.looksChanged
	return p
}

// watch is on the bus until that ends.
func (p *portal) watch(addr string) error {
	c, told, err := dialBus(addr)
	if err != nil {
		return err
	}
	defer c.Close()
	type choosing = func(from dbus.Sender, parent, title string, o vardict) (dbus.ObjectPath, *dbus.Error)
	file := func(kind string) choosing {
		return func(from dbus.Sender, _, title string, o vardict) (dbus.ObjectPath, *dbus.Error) {
			return p.chooseFile(kind, string(from), title, o)
		}
	}
	for iface, methods := range map[string]map[string]any{
		portalIface + "FileChooser": {"OpenFile": file("open"), "SaveFile": file("save"), "SaveFiles": file("folder")},
		portalIface + "Settings":    {"Read": p.read, "ReadOne": p.readOne, "ReadAll": p.readAll},
		portalIface + "Screenshot":  {"Screenshot": p.screenshot},
		propIface: {
			"Get": func(iface, name string) (dbus.Variant, *dbus.Error) {
				if v, ok := portalProps[iface][name]; ok {
					return v, nil
				}
				return dbus.Variant{}, dbus.MakeFailedError(errors.New("no such property"))
			},
			"GetAll": func(iface string) (vardict, *dbus.Error) {
				if v := portalProps[iface]; v != nil {
					return v, nil
				}
				return vardict{}, nil
			},
		},
		"org.freedesktop.DBus.Introspectable": {
			"Introspect": func() (string, *dbus.Error) { return portalXML, nil },
		},
	} {
		if err := c.ExportMethodTable(methods, portalObj, iface); err != nil {
			return err
		}
	}
	if err := c.ExportSubtreeMethodTable(map[string]any{"Close": p.closeRequest}, portalObj+"/request", requestIface); err != nil {
		return err
	}
	// of the programs that leave
	if err := c.AddMatchSignal(dbus.WithMatchSender(busName), dbus.WithMatchMember("NameOwnerChanged"), dbus.WithMatchArg(2, "")); err != nil {
		return err
	}
	p.mu.Lock()
	p.c = c
	p.mu.Unlock()
	defer func() {
		p.stop(func(*request) bool { return true })
		p.mu.Lock()
		p.c = nil
		p.mu.Unlock()
	}()
	v, err := call(c, busName, busObj, busName+".RequestName", portalName, uint32(0))
	if err != nil {
		return err
	}
	if len(v) == 1 && v[0] == uint32(dbus.RequestNameReplyInQueue) {
		log.Print("portal: another program (xdg-desktop-portal) has the portals of this session bus; ours come when it ends")
	}
	for s := range told {
		if s.Name == busName+".NameOwnerChanged" && len(s.Body) == 3 && s.Body[2] == "" {
			p.stop(func(r *request) bool { return r.from == s.Body[0] })
		}
	}
	return errors.New("the bus is gone")
}

var portalProps = map[string]vardict{
	portalIface + "FileChooser": {"version": dbus.MakeVariant(uint32(4))},
	portalIface + "Settings":    {"version": dbus.MakeVariant(uint32(2))},
	portalIface + "Screenshot":  {"version": dbus.MakeVariant(uint32(1))},
}

// ---- requests ----

var goodToken = regexp.MustCompile(`^[A-Za-z0-9_]{1,200}$`)

// begin answers a call with a request's path; then work, which gives what its
// Response says.
func (p *portal) begin(from string, o vardict, work func(ctx context.Context) (uint32, vardict)) (dbus.ObjectPath, *dbus.Error) {
	token, _ := o["handle_token"].Value().(string)
	if !goodToken.MatchString(token) {
		token = rand.Text()
	}
	path := dbus.ObjectPath(portalObj + "/request/" + strings.ReplaceAll(strings.TrimPrefix(from, ":"), ".", "_") + "/" + token)
	ctx, stop := context.WithCancel(context.Background())
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.reqs[path] != nil || len(p.reqs) >= maxRequests || p.c == nil {
		stop()
		return "/", dbus.MakeFailedError(errors.New("too many requests"))
	}
	r := &request{from, stop}
	p.reqs[path] = r
	c := p.c
	go func() {
		defer stop()
		told := time.After(50 * time.Millisecond) // the path, by then
		code, results := work(ctx)
		<-told
		p.mu.Lock()
		delete(p.reqs, path)
		p.mu.Unlock()
		if ctx.Err() != nil { // nobody wants to know
			return
		}
		if results == nil {
			results = vardict{}
		}
		c.Send(&dbus.Message{Type: dbus.TypeSignal, Headers: map[dbus.HeaderField]dbus.Variant{
			dbus.FieldDestination: dbus.MakeVariant(from),
			dbus.FieldPath:        dbus.MakeVariant(path),
			dbus.FieldInterface:   dbus.MakeVariant(requestIface),
			dbus.FieldMember:      dbus.MakeVariant("Response"),
			dbus.FieldSignature:   dbus.MakeVariant(dbus.SignatureOf(code, results)),
		}, Body: []any{code, results}}, nil)
	}()
	return path, nil
}

// stop ends those that which says.
func (p *portal) stop(which func(*request) bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, r := range p.reqs {
		if which(r) {
			r.stop()
		}
	}
}

func (p *portal) closeRequest(m dbus.Message) *dbus.Error {
	path, _ := m.Headers[dbus.FieldPath].Value().(dbus.ObjectPath)
	from, _ := m.Headers[dbus.FieldSender].Value().(string)
	p.mu.Lock()
	defer p.mu.Unlock()
	r := p.reqs[path]
	if r == nil || r.from != from {
		return dbus.NewError("org.freedesktop.DBus.Error.UnknownObject", []any{"no such request"})
	}
	r.stop()
	return nil
}

// ---- files ----

type busFilter struct {
	Name  string
	Rules []busRule
}

type busRule struct {
	Kind uint32 // 0: a glob; 1: a mime type
	Text string
}

// option stores o[k] in to, if it is there and of that type.
func option(o vardict, k string, to any) bool {
	v, ok := o[k]
	return ok && dbus.Store([]any{v.Value()}, to) == nil
}

// pathIn is a file name as D-Bus has it, bytes with a 0 at the end.
func pathIn(b []byte) string { return strings.TrimRight(string(b), "\x00") }

// chooseFile: kind folder is SaveFiles, or OpenFile for a directory.
func (p *portal) chooseFile(kind, from, title string, o vardict) (dbus.ObjectPath, *dbus.Error) {
	q := &question{Kind: kind, Title: title}
	var names []string // SaveFiles'
	if kind == "folder" {
		var l [][]byte
		option(o, "files", &l)
		for _, b := range l {
			if n := filepath.Base(pathIn(b)); n != "." && n != ".." && n != "/" {
				names = append(names, n)
			}
		}
		if len(names) == 0 {
			return "/", dbus.MakeFailedError(errors.New("no files"))
		}
	}
	var dir bool
	if option(o, "directory", &dir); dir && kind == "open" {
		q.Kind = "folder"
	}
	if kind == "open" {
		option(o, "multiple", &q.Many)
	}
	option(o, "accept_label", &q.Accept)
	q.Accept = mnemonic.ReplaceAllString(q.Accept, "$1")
	option(o, "current_name", &q.Name)
	var b []byte
	if option(o, "current_folder", &b) {
		q.Folder = pathIn(b)
	}
	if option(o, "current_file", &b) {
		q.Folder, q.Name = filepath.Split(pathIn(b))
	}
	var fs []busFilter
	var now busFilter
	option(o, "filters", &fs)
	if option(o, "current_filter", &now); now.Name != "" {
		is := func(f busFilter) bool { return f.Name == now.Name && slices.Equal(f.Rules, now.Rules) }
		if q.Filter = slices.IndexFunc(fs, is) + 1; q.Filter == 0 && len(fs) == 0 {
			fs = []busFilter{now}
		}
	}
	for _, f := range fs {
		q.Filters = append(q.Filters, filter{oneLine(f.Name), globsOf(f.Rules)})
	}
	// what else it asks we don't show: as it was
	var extra []struct {
		ID, Words string
		Of        []struct{ ID, Words string }
		First     string
	}
	option(o, "choices", &extra)
	type pair struct{ ID, Is string }
	choices := []pair{}
	for _, e := range extra {
		is := e.First
		if is == "" && len(e.Of) > 0 {
			is = e.Of[0].ID
		} else if is == "" {
			is = "false"
		}
		choices = append(choices, pair{e.ID, is})
	}
	return p.begin(from, o, func(ctx context.Context) (uint32, vardict) {
		none := vardict{"uris": dbus.MakeVariant([]string{})} // GTK looks there in any case, and crashes
		if err := p.choose.ask(q); err != nil {
			log.Printf("portal: %v", err)
			return failed, none
		}
		select {
		case <-q.done:
		case <-ctx.Done():
			p.choose.end(q, false)
			return cancelled, none
		}
		if !q.ok {
			return cancelled, none
		}
		uris := []string{}
		for _, f := range q.picked {
			if names == nil {
				uris = append(uris, fileURI(f))
			}
			for _, n := range names { // each in that folder, as a file that isn't there
				uris = append(uris, fileURI(unused(filepath.Join(f, n), uris)))
			}
		}
		r := vardict{"uris": dbus.MakeVariant(uris), "choices": dbus.MakeVariant(choices)}
		if q.Filter > 0 && q.Filter <= len(fs) {
			r["current_filter"] = dbus.MakeVariant(fs[q.Filter-1])
		}
		return done, r
	})
}

var mnemonic = regexp.MustCompile(`_(.)`) // GTK's

func fileURI(f string) string { return (&url.URL{Scheme: "file", Path: f}).String() }

// unused is f, or "f (1)" and so on if that is there, or in uris.
func unused(f string, uris []string) string {
	ext := filepath.Ext(f)
	g := f
	for n := 1; n < 1000; n++ {
		if _, err := os.Lstat(g); err != nil && !slices.Contains(uris, fileURI(g)) {
			break
		}
		g = strings.TrimSuffix(f, ext) + " (" + strconv.Itoa(n) + ")" + ext
	}
	return g
}

// globsOf is a filter as file names. A mime type that nothing is known of
// lets all through: better too many than none.
func globsOf(rules []busRule) (l []string) {
	for _, r := range rules {
		if r.Kind == 0 {
			l = append(l, r.Text)
			continue
		}
		g := globsOfType(r.Text)
		if len(g) == 0 {
			return []string{"*"}
		}
		l = append(l, g...)
	}
	if len(l) == 0 {
		return []string{"*"}
	}
	slices.Sort(l)
	return slices.Compact(l)
}

// globsOfType: text/html, or image/*.
func globsOfType(t string) (l []string) {
	t = strings.ToLower(t)
	kind, all := strings.CutSuffix(t, "*")
	data := cmp.Or(os.Getenv("XDG_DATA_DIRS"), "/usr/local/share:/usr/share")
	for _, d := range append([]string{cmp.Or(os.Getenv("XDG_DATA_HOME"), home(".local/share"))}, filepath.SplitList(data)...) {
		f, err := os.Open(filepath.Join(d, "mime", "globs2"))
		if err != nil {
			continue
		}
		for sc := bufio.NewScanner(f); sc.Scan(); { // 50:image/png:*.png
			if w := strings.Split(sc.Text(), ":"); len(w) >= 3 && (w[1] == t || all && strings.HasPrefix(w[1], kind)) {
				l = append(l, w[2])
			}
		}
		f.Close()
	}
	if l == nil && !all {
		ext, _ := mime.ExtensionsByType(t)
		for _, e := range ext {
			l = append(l, "*"+e)
		}
	}
	return l
}

// ---- the looks ----

type rgb struct{ R, G, B float64 }

func (p *portal) looks() vardict {
	p.set.mu.Lock()
	c := p.set.colors()
	p.set.mu.Unlock()
	of := func(k, other string) rgb {
		n, err := strconv.ParseUint(c[k], 16, 32)
		if err != nil || c[k] == "" {
			n, _ = strconv.ParseUint(other, 16, 32)
		}
		return rgb{float64(n>>16) / 255, float64(n>>8&255) / 255, float64(n&255) / 255}
	}
	bg := of("bg", "1b1916") // warren's
	scheme := uint32(1)      // dark
	if 0.299*bg.R+0.587*bg.G+0.114*bg.B > 0.5 {
		scheme = 2
	}
	return vardict{"color-scheme": dbus.MakeVariant(scheme), "accent-color": dbus.MakeVariant(of("accent", "336b78")), "contrast": dbus.MakeVariant(uint32(0))}
}

func (p *portal) readOne(space, key string) (dbus.Variant, *dbus.Error) {
	if space == looksSpace {
		if v, ok := p.looks()[key]; ok {
			return v, nil
		}
	}
	return dbus.Variant{}, dbus.NewError(portalIface+"Error.NotFound", []any{"no such setting"})
}

// read is the older one, which has a variant too many.
func (p *portal) read(space, key string) (dbus.Variant, *dbus.Error) {
	v, err := p.readOne(space, key)
	if err != nil {
		return v, err
	}
	return dbus.MakeVariant(v), nil
}

func (p *portal) readAll(spaces []string) (map[string]vardict, *dbus.Error) {
	wanted := len(spaces) == 0
	for _, s := range spaces {
		begin, all := strings.CutSuffix(s, "*")
		wanted = wanted || s == "" || s == looksSpace || all && strings.HasPrefix(looksSpace, begin)
	}
	if !wanted {
		return map[string]vardict{}, nil
	}
	return map[string]vardict{looksSpace: p.looks()}, nil
}

// looksChanged is after someone wrote settings/colors.
func (p *portal) looksChanged() {
	p.mu.Lock()
	c := p.c
	p.mu.Unlock()
	if c == nil {
		return
	}
	l := p.looks()
	for _, k := range []string{"color-scheme", "accent-color"} {
		c.Emit(portalObj, portalIface+"Settings.SettingChanged", looksSpace, k, l[k])
	}
}

// ---- pictures ----

func (p *portal) screenshot(from dbus.Sender, _ string, o vardict) (dbus.ObjectPath, *dbus.Error) {
	return p.begin(string(from), o, func(ctx context.Context) (uint32, vardict) {
		dir, err := os.MkdirTemp("", "p9shot")
		if err != nil {
			log.Printf("portal: %v", err)
			return failed, nil
		}
		gone := func() { os.RemoveAll(dir) }
		file := filepath.Join(dir, "screenshot.png")
		err = p.shot(ctx, file)
		if !exists(file) { // escape: it ends well, without one
			gone()
			if err != nil && ctx.Err() == nil {
				log.Printf("portal: p9ui :shot: %v", err)
				return failed, nil
			}
			return cancelled, nil
		}
		time.AfterFunc(shotStays, gone)
		return done, vardict{"uri": dbus.MakeVariant(fileURI(file))}
	})
}

const portalXML = `<!DOCTYPE node PUBLIC "-//freedesktop//DTD D-BUS Object Introspection 1.0//EN" "http://www.freedesktop.org/standards/dbus/1.0/introspect.dtd">
<node>
<interface name="org.freedesktop.portal.FileChooser">
<method name="OpenFile"><arg type="s" name="parent_window" direction="in"/><arg type="s" name="title" direction="in"/><arg type="a{sv}" name="options" direction="in"/><arg type="o" name="handle" direction="out"/></method>
<method name="SaveFile"><arg type="s" name="parent_window" direction="in"/><arg type="s" name="title" direction="in"/><arg type="a{sv}" name="options" direction="in"/><arg type="o" name="handle" direction="out"/></method>
<method name="SaveFiles"><arg type="s" name="parent_window" direction="in"/><arg type="s" name="title" direction="in"/><arg type="a{sv}" name="options" direction="in"/><arg type="o" name="handle" direction="out"/></method>
<property name="version" type="u" access="read"/>
</interface>
<interface name="org.freedesktop.portal.Settings">
<method name="ReadAll"><arg type="as" name="namespaces" direction="in"/><arg type="a{sa{sv}}" name="value" direction="out"/></method>
<method name="Read"><arg type="s" name="namespace" direction="in"/><arg type="s" name="key" direction="in"/><arg type="v" name="value" direction="out"/></method>
<method name="ReadOne"><arg type="s" name="namespace" direction="in"/><arg type="s" name="key" direction="in"/><arg type="v" name="value" direction="out"/></method>
<signal name="SettingChanged"><arg type="s" name="namespace"/><arg type="s" name="key"/><arg type="v" name="value"/></signal>
<property name="version" type="u" access="read"/>
</interface>
<interface name="org.freedesktop.portal.Screenshot">
<method name="Screenshot"><arg type="s" name="parent_window" direction="in"/><arg type="a{sv}" name="options" direction="in"/><arg type="o" name="handle" direction="out"/></method>
<property name="version" type="u" access="read"/>
</interface>
<interface name="org.freedesktop.DBus.Properties">
<method name="Get"><arg type="s" direction="in"/><arg type="s" direction="in"/><arg type="v" direction="out"/></method>
<method name="GetAll"><arg type="s" direction="in"/><arg type="a{sv}" direction="out"/></method>
</interface>
</node>`
