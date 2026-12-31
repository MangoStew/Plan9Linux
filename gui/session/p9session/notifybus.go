package main

// The notifications of programs that know only D-Bus
// (org.freedesktop.Notifications) come into /wm/notify, too: this is what mako
// or dunst is elsewhere. It says back what became of them.
//
// Not here: pictures, sounds, and markup, which is taken out.

import (
	"crypto/rand"
	"errors"
	"log"
	"regexp"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
)

const (
	notifier    = "org.freedesktop.Notifications"
	notifierObj = "/org/freedesktop/Notifications"
	maxChoices  = 4
	maxChoice   = 30 // characters
)

// Why one went, as D-Bus counts it.
const (
	expired uint32 = 1 + iota
	dismissed
	closed // by its program
	pushed // out, by others
)

// watch is on the bus until that ends.
func (s *notes) watch(addr string) error {
	c, told, err := dialBus(addr)
	if err != nil {
		return err
	}
	defer c.Close()
	for iface, methods := range map[string]map[string]any{
		notifier: {
			"GetCapabilities": func() ([]string, *dbus.Error) {
				return []string{"actions", "body", "persistence"}, nil
			},
			"GetServerInformation": func() (name, vendor, version, spec string, _ *dbus.Error) {
				return "p9session", "plan9linux", "1", "1.2", nil
			},
			"Notify": func(from dbus.Sender, app string, old uint32, _, title, body string, actions []string, hints map[string]dbus.Variant, ms int32) (uint32, *dbus.Error) {
				n, stay := fromBus(app, title, body, actions, hints, ms)
				n.from = string(from)
				n.tell = func(l []signal) {
					for _, m := range l {
						if m.name == "ActionInvoked" {
							if t := s.token(); t != "" {
								c.Emit(notifierObj, notifier+".ActivationToken", m.args[0], t)
							}
						}
						c.Emit(notifierObj, notifier+"."+m.name, m.args...)
					}
				}
				id, err := s.put(n, int(old), stay)
				if err != nil {
					return 0, dbus.MakeFailedError(err)
				}
				return uint32(id), nil
			},
			"CloseNotification": func(from dbus.Sender, id uint32) *dbus.Error {
				s.mu.Lock()
				defer s.mu.Unlock()
				if n := s.find(int(id)); n != nil && n.from == string(from) {
					s.drop(n, closed)
				}
				return nil
			},
		},
		"org.freedesktop.DBus.Introspectable": {
			"Introspect": func() (string, *dbus.Error) { return notifierXML, nil },
		},
	} {
		if err := c.ExportMethodTable(methods, notifierObj, iface); err != nil {
			return err
		}
	}
	// We wait in line if another program shows them.
	v, err := call(c, busName, busObj, busName+".RequestName", notifier, uint32(0))
	if err != nil {
		return err
	}
	if len(v) == 1 && v[0] == uint32(dbus.RequestNameReplyInQueue) {
		log.Print("notify: another program (mako?) shows the notifications of this session bus; ours come when it ends")
	}
	for range told {
	}
	return errors.New("the bus is gone")
}

// token lets the program whose notification was clicked bring its window to the
// front: p9wl knows it, too.
func (s *notes) token() string {
	if s.wm == nil {
		return ""
	}
	t := rand.Text()
	if err := s.wm.Ctl("token " + t); err != nil {
		return ""
	}
	return t
}

// fromBus is a notification as D-Bus has it, and how long it stays; 0: until it
// is dismissed.
func fromBus(app, title, body string, actions []string, hints map[string]dbus.Variant, ms int32) (*note, time.Duration) {
	n := &note{Title: title, Body: plain(body), App: app}
	if app == "notify-send" { // says nothing
		n.App = ""
	}
	if strings.TrimSpace(title) == "" { // some have only a body, or only a name
		n.Title, n.Body, _ = strings.Cut(strings.TrimSpace(n.Body), "\n")
		if n.Title == "" {
			n.Title = app
		}
	}
	level, _ := hints["urgency"].Value().(byte)
	n.Urgent = level == 2
	n.resident, _ = hints["resident"].Value().(bool)
	n.keys = []string{""}
	for i := 0; i+1 < len(actions); i += 2 { // key, words, key, words
		if actions[i] == "default" {
			n.Default, n.keys[0] = true, actions[i]
		} else if l := clean(strings.ReplaceAll(actions[i+1], "\n", " "), maxChoice); l != "" && len(n.Choices) < maxChoices {
			n.Choices = append(n.Choices, l)
			n.keys = append(n.keys, actions[i])
		}
	}
	switch {
	case ms > 0:
		return n, time.Duration(ms) * time.Millisecond
	case ms == 0 || n.Urgent:
		return n, 0
	}
	return n, stay
}

var (
	markup   = regexp.MustCompile(`(?i)</?(b|i|u|a|img)(\s[^<>]*)?/?>`)
	entities = strings.NewReplacer("&lt;", "<", "&gt;", ">", "&quot;", `"`, "&apos;", "'", "&#39;", "'", "&amp;", "&")
)

// plain is a body without markup. We say that we have none, but not all ask.
func plain(s string) string { return entities.Replace(markup.ReplaceAllString(s, "")) }

const notifierXML = `<!DOCTYPE node PUBLIC "-//freedesktop//DTD D-BUS Object Introspection 1.0//EN" "http://www.freedesktop.org/standards/dbus/1.0/introspect.dtd">
<node><interface name="org.freedesktop.Notifications">
<method name="GetCapabilities"><arg type="as" direction="out"/></method>
<method name="GetServerInformation"><arg type="s" direction="out"/><arg type="s" direction="out"/><arg type="s" direction="out"/><arg type="s" direction="out"/></method>
<method name="Notify"><arg type="s" direction="in"/><arg type="u" direction="in"/><arg type="s" direction="in"/><arg type="s" direction="in"/><arg type="s" direction="in"/><arg type="as" direction="in"/><arg type="a{sv}" direction="in"/><arg type="i" direction="in"/><arg type="u" direction="out"/></method>
<method name="CloseNotification"><arg type="u" direction="in"/></method>
<signal name="NotificationClosed"><arg type="u"/><arg type="u"/></signal>
<signal name="ActivationToken"><arg type="u"/><arg type="s"/></signal>
<signal name="ActionInvoked"><arg type="u"/><arg type="s"/></signal>
</interface></node>`
