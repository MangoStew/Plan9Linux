// Package msgbus is a D-Bus message bus, what dbus-daemon is elsewhere, for the
// programs of one user: names, match rules, files that come with messages, and
// services that are started when they are called.
//
// Not here: policies (all are the same user's), eavesdropping but by
// BecomeMonitor, systemd's activation, and other transports than a unix socket.
package msgbus

import (
	"bufio"
	"cmp"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
)

const (
	busName  = "org.freedesktop.DBus"
	busPath  = "/org/freedesktop/DBus"
	errorIs  = busName + ".Error."
	maxConns = 1000
	maxRules = 5000 // of one program
	maxNames = 1000
)

// Bus is one. Its fields are set before Serve.
type Bus struct {
	Dirs []string     // where the .service files are, the first wins
	Wait []string     // names that will be there soon: a call waits, and nothing is started
	Env  []string     // for what it starts, besides our own
	Log  func(string) // may be nil

	id string

	mu       sync.Mutex
	serial   uint32
	last     int
	conns    map[*conn]bool
	names    map[string][]owner // the first has it, the others wait
	starting map[string]*start
}

type owner struct {
	c             *conn
	yields, leave bool // allow replacement; do not queue
}

func New() *Bus {
	id := make([]byte, 16)
	rand.Read(id)
	return &Bus{id: hex.EncodeToString(id), conns: map[*conn]bool{}, names: map[string][]owner{}, starting: map[string]*start{}}
}

func (b *Bus) log(s string) {
	if b.Log != nil {
		b.Log(s)
	}
}

// Serve is the bus, until l is closed.
func (b *Bus) Serve(l *net.UnixListener) error {
	defer func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		for c := range b.conns {
			c.c.Close()
		}
	}()
	for {
		nc, err := l.AcceptUnix()
		if errors.Is(err, net.ErrClosed) {
			return err
		} else if err != nil { // no more files, say
			b.log(err.Error())
			time.Sleep(100 * time.Millisecond)
			continue
		}
		c := &conn{b: b, c: nc, owes: map[call]bool{}}
		c.in = bufio.NewReaderSize(c, 32<<10)
		c.wake = sync.NewCond(&c.mu)
		b.mu.Lock()
		full := len(b.conns) >= maxConns
		if !full {
			b.conns[c] = true
		}
		b.mu.Unlock()
		if full {
			nc.Close()
			continue
		}
		go c.serve()
	}
}

// Names is who is there, a line each: a name, its owner's number and process.
func (b *Bus) Names() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	var l []string
	for n, o := range b.names {
		l = append(l, fmt.Sprintf("%s %s %d\n", n, o[0].c.name, o[0].c.pid))
	}
	slices.Sort(l)
	return strings.Join(l, "")
}

// ---- where messages go; all with b.mu held ----

// take is a message from c. false: it goes.
func (b *Bus) take(c *conn, m *message) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if c.monitor || m.typ < dbus.TypeMethodCall || m.typ > dbus.TypeSignal {
		return !c.monitor
	}
	dest := m.field[fDestination]
	if c.name == "" && (dest != busName || m.field[fMember] != "Hello") {
		return false
	}
	m.field[fSender] = c.name
	if dest == busName || dest == "" && m.typ == dbus.TypeMethodCall {
		if m.typ == dbus.TypeMethodCall {
			b.show(m)
			b.driver(c, m)
		}
		return true
	}
	if dest == "" {
		b.show(m)
		b.tell(c, m)
		return true
	}
	to := b.owner(dest)
	if to == nil {
		if m.typ != dbus.TypeMethodCall {
			return true
		}
		if m.flags&byte(dbus.FlagNoAutoStart) != 0 || dest[0] == ':' || !b.start(dest, waiting{c, m}) {
			b.fail(c, m, "ServiceUnknown", "Nobody has the name "+dest)
		}
		return true
	}
	b.pass(c, m, to)
	return true
}

// pass gives m to one.
func (b *Bus) pass(c *conn, m *message, to *conn) {
	if m.nfds > 0 && !to.takesFDs {
		b.fail(c, m, "NotSupported", "It takes no files")
		return
	}
	switch m.typ {
	case dbus.TypeMethodCall:
		if m.flags&byte(dbus.FlagNoReplyExpected) == 0 {
			to.owes[call{c, m.serial}] = true
		}
	case dbus.TypeMethodReply, dbus.TypeError:
		k := call{to, m.replySerial}
		if !c.owes[k] { // nobody asked
			return
		}
		delete(c.owes, k)
	}
	b.show(m)
	to.send(m)
}

// tell gives a signal to those who want it. from is nil for our own.
func (b *Bus) tell(from *conn, m *message) {
	owns := func(name string) bool { return from != nil && b.owner(name) == from }
	for c := range b.conns {
		if c.monitor || c.name == "" || m.nfds > 0 && !c.takesFDs {
			continue
		}
		for i := range c.rules {
			if c.rules[i].fits(m, owns) {
				c.send(m)
				break
			}
		}
	}
}

// show gives it to the monitors.
func (b *Bus) show(m *message) {
	for c := range b.conns {
		if !c.monitor || m.nfds > 0 && !c.takesFDs {
			continue
		}
		from := b.owner(m.field[fSender])
		owns := func(name string) bool { return from != nil && b.owner(name) == from }
		if len(c.rules) == 0 || slices.ContainsFunc(c.rules, func(r rule) bool { return r.fits(m, owns) }) {
			c.send(m)
		}
	}
}

func (b *Bus) owner(name string) *conn {
	if o := b.names[name]; len(o) > 0 {
		return o[0].c
	}
	if strings.HasPrefix(name, ":") {
		for c := range b.conns {
			if c.name == name {
				return c
			}
		}
	}
	return nil
}

// ours is a message of the bus itself.
func (b *Bus) ours(typ dbus.Type, to *conn, args ...any) *message {
	b.serial = max(1, b.serial+1)
	m := &message{typ: typ, flags: byte(dbus.FlagNoReplyExpected), serial: b.serial}
	m.field[fSender] = busName
	if to != nil {
		m.field[fDestination] = to.name
	}
	m.setBody(args...)
	return m
}

func (b *Bus) answer(c *conn, to *message, args ...any) {
	if to.flags&byte(dbus.FlagNoReplyExpected) != 0 {
		return
	}
	m := b.ours(dbus.TypeMethodReply, c, args...)
	m.replySerial = to.serial
	b.show(m)
	c.send(m)
}

func (b *Bus) fail(c *conn, to *message, name, text string) {
	if to.typ != dbus.TypeMethodCall || to.flags&byte(dbus.FlagNoReplyExpected) != 0 {
		return
	}
	b.failed(c, to.serial, name, text)
}

func (b *Bus) failed(c *conn, serial uint32, name, text string) {
	m := b.ours(dbus.TypeError, c, text)
	m.field[fError], m.replySerial = errorIs+name, serial
	b.show(m)
	c.send(m)
}

// signal is one of ours, to one, or, nil, to those who want it.
func (b *Bus) signal(to *conn, name string, args ...any) {
	m := b.ours(dbus.TypeSignal, to, args...)
	m.field[fPath], m.field[fInterface], m.field[fMember] = busPath, busName, name
	b.show(m)
	if to != nil {
		to.send(m)
	} else {
		b.tell(nil, m)
	}
}

// ---- names ----

var goodName = regexp.MustCompile(`^[A-Za-z_-][A-Za-z0-9_-]*(\.[A-Za-z_-][A-Za-z0-9_-]*)+$`)

// moved is after the owner of name changed: was and is may be nil.
func (b *Bus) moved(name string, was, is *conn) {
	if was == is {
		return
	}
	of := func(c *conn) string {
		if c == nil {
			return ""
		}
		return c.name
	}
	b.signal(nil, "NameOwnerChanged", name, of(was), of(is))
	if was != nil && !was.gone {
		b.signal(was, "NameLost", name)
	}
	if is != nil {
		b.signal(is, "NameAcquired", name)
		b.started(name, is)
	}
}

func (b *Bus) request(c *conn, name string, flags uint32) uint32 {
	o := b.names[name]
	me := owner{c, flags&1 != 0, flags&4 != 0}
	at := slices.IndexFunc(o, func(o owner) bool { return o.c == c })
	switch {
	case at == 0:
		o[0] = me
		return uint32(dbus.RequestNameReplyAlreadyOwner)
	case len(o) == 0:
		b.names[name] = []owner{me}
		b.moved(name, nil, c)
		return uint32(dbus.RequestNameReplyPrimaryOwner)
	case flags&2 != 0 && o[0].yields:
		if at > 0 {
			o = slices.Delete(o, at, at+1)
		}
		was := o[0]
		if was.leave {
			o = o[1:]
		}
		b.names[name] = append([]owner{me}, o...)
		b.moved(name, was.c, c)
		return uint32(dbus.RequestNameReplyPrimaryOwner)
	case me.leave:
		if at > 0 {
			b.names[name] = slices.Delete(o, at, at+1)
		}
		return uint32(dbus.RequestNameReplyExists)
	case at > 0:
		o[at] = me
	default:
		b.names[name] = append(o, me)
	}
	return uint32(dbus.RequestNameReplyInQueue)
}

func (b *Bus) release(c *conn, name string) uint32 {
	o := b.names[name]
	if len(o) == 0 {
		return uint32(dbus.ReleaseNameReplyNonExistent)
	}
	at := slices.IndexFunc(o, func(o owner) bool { return o.c == c })
	if at < 0 {
		return uint32(dbus.ReleaseNameReplyNotOwner)
	}
	if o = slices.Delete(o, at, at+1); len(o) == 0 {
		delete(b.names, name)
	} else {
		b.names[name] = o
	}
	if at == 0 {
		b.moved(name, c, b.owner(name))
	}
	return uint32(dbus.ReleaseNameReplyReleased)
}

// leave is the end of c.
func (b *Bus) leave(c *conn) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.conns[c] {
		return
	}
	c.gone = true
	delete(b.conns, c)
	for other := range b.conns {
		for k := range other.owes {
			if k.from == c {
				delete(other.owes, k)
			}
		}
	}
	for _, s := range b.starting {
		s.wait = slices.DeleteFunc(s.wait, func(w waiting) bool {
			if w.from == c {
				w.m.fds.drop()
			}
			return w.from == c
		})
	}
	var had []string
	for n, o := range b.names {
		if slices.ContainsFunc(o, func(o owner) bool { return o.c == c }) {
			had = append(had, n)
		}
	}
	slices.Sort(had)
	for _, n := range had {
		b.release(c, n)
	}
	if c.name != "" && !c.monitor {
		b.moved(c.name, c, nil)
	}
	for k := range c.owes {
		if !k.from.gone {
			b.failed(k.from, k.serial, "NoReply", "It went without an answer")
		}
	}
	c.owes = nil
}

// ---- what the bus itself is asked ----

func (b *Bus) driver(c *conn, m *message) {
	args := m.arguments()
	str := func(i int) string {
		if i < len(args) {
			s, _ := args[i].(string)
			return s
		}
		return ""
	}
	num := func(i int) uint32 {
		if i < len(args) {
			n, _ := args[i].(uint32)
			return n
		}
		return 0
	}
	bad := func(text string) { b.fail(c, m, "InvalidArgs", text) }
	sig := m.field[fSignature]
	iface, member := m.field[fInterface], m.field[fMember]
	if want, known := calls[member]; known && want != sig {
		bad(fmt.Sprintf("%s takes %q, not %q", member, want, sig))
		return
	}
	of := func() *conn { // whom it asks of
		o := b.owner(str(0))
		if o == nil && str(0) != busName {
			b.fail(c, m, "NameHasNoOwner", "Nobody has the name "+str(0))
		}
		return o
	}
	switch iface {
	case "", busName:
	case busName + ".Peer", busName + ".Introspectable", busName + ".Properties", busName + ".Monitoring":
		if !strings.Contains(map[string]string{"Peer": " Ping GetMachineId ", "Introspectable": " Introspect ", "Properties": " Get GetAll Set ",
			"Monitoring": " BecomeMonitor "}[iface[len(busName)+1:]], " "+member+" ") {
			member = ""
		}
	default:
		b.fail(c, m, "UnknownInterface", "No interface "+iface)
		return
	}
	switch member {
	case "Hello":
		if c.name != "" {
			b.fail(c, m, "Failed", "Hello was said already")
			return
		}
		b.last++
		c.name = fmt.Sprintf(":1.%d", b.last)
		b.answer(c, m, c.name)
		b.signal(nil, "NameOwnerChanged", c.name, "", c.name)
		b.signal(c, "NameAcquired", c.name)
	case "RequestName", "ReleaseName":
		n := str(0)
		if n == busName || len(n) > 255 || !goodName.MatchString(n) {
			bad("A bad name: " + n)
		} else if member == "ReleaseName" {
			b.answer(c, m, b.release(c, n))
		} else if b.names[n] == nil && len(b.names) >= maxNames {
			b.fail(c, m, "LimitsExceeded", "Too many names")
		} else {
			// what comes of it is told first, as by dbus-daemon
			b.answer(c, m, b.request(c, n, num(1)))
		}
	case "ListQueuedOwners":
		l := []string{}
		if str(0) == busName {
			l = []string{busName}
		} else if o := of(); o == nil {
			return
		} else if str(0)[0] == ':' {
			l = []string{o.name}
		}
		for _, o := range b.names[str(0)] {
			l = append(l, o.c.name)
		}
		b.answer(c, m, l)
	case "ListNames":
		l := []string{busName}
		for n := range b.names {
			l = append(l, n)
		}
		for o := range b.conns {
			if o.name != "" && !o.monitor {
				l = append(l, o.name)
			}
		}
		b.answer(c, m, l)
	case "ListActivatableNames":
		b.answer(c, m, append([]string{busName}, b.services()...))
	case "NameHasOwner":
		b.answer(c, m, str(0) == busName || b.owner(str(0)) != nil)
	case "GetNameOwner":
		if str(0) == busName {
			b.answer(c, m, busName)
		} else if o := of(); o != nil {
			b.answer(c, m, o.name)
		}
	case "StartServiceByName":
		switch n := str(0); {
		case n == busName || b.owner(n) != nil:
			b.answer(c, m, uint32(2)) // it runs
		case !b.start(n, waiting{c, m}):
			b.fail(c, m, "ServiceUnknown", "No service file has the name "+n)
		}
	case "UpdateActivationEnvironment":
		env, _ := args[0].(map[string]string)
		for k, v := range env {
			b.Env = append(slices.DeleteFunc(b.Env, func(e string) bool { return strings.HasPrefix(e, k+"=") }), k+"="+v)
		}
		b.answer(c, m)
	case "GetConnectionUnixUser", "GetConnectionUnixProcessID", "GetConnectionCredentials":
		uid, pid := uint32(os.Getuid()), uint32(os.Getpid())
		if o := of(); o != nil {
			uid, pid = o.uid, o.pid
		} else if str(0) != busName {
			return
		}
		switch member {
		case "GetConnectionUnixUser":
			b.answer(c, m, uid)
		case "GetConnectionUnixProcessID":
			b.answer(c, m, pid)
		default:
			b.answer(c, m, map[string]dbus.Variant{"UnixUserID": dbus.MakeVariant(uid), "ProcessID": dbus.MakeVariant(pid)})
		}
	case "AddMatch", "RemoveMatch":
		r, err := parseRule(str(0))
		if err != nil {
			b.fail(c, m, "MatchRuleInvalid", str(0))
			return
		}
		if member == "AddMatch" {
			if len(c.rules) >= maxRules {
				b.fail(c, m, "LimitsExceeded", "Too many match rules")
				return
			}
			c.rules = append(c.rules, r)
		} else {
			i := slices.IndexFunc(c.rules, func(o rule) bool { return reflect.DeepEqual(o, r) })
			if i < 0 {
				b.fail(c, m, "MatchRuleNotFound", str(0))
				return
			}
			c.rules = slices.Delete(c.rules, i, i+1)
		}
		b.answer(c, m)
	case "BecomeMonitor":
		l, _ := args[0].([]string)
		rules := []rule{}
		for _, s := range l {
			r, err := parseRule(s)
			if err != nil {
				b.fail(c, m, "MatchRuleInvalid", s)
				return
			}
			rules = append(rules, r)
		}
		b.answer(c, m)
		for n, o := range b.names {
			if slices.ContainsFunc(o, func(o owner) bool { return o.c == c }) {
				b.release(c, n)
			}
		}
		b.moved(c.name, c, nil)
		c.rules, c.monitor = rules, true
	case "GetId":
		b.answer(c, m, b.id)
	case "ReloadConfig", "Ping":
		b.answer(c, m)
	case "GetMachineId":
		b.answer(c, m, machine(b.id))
	case "Introspect":
		b.answer(c, m, introspection())
	case "Get":
		if v, ok := properties[str(1)]; ok && str(0) == busName {
			b.answer(c, m, v)
			return
		}
		b.fail(c, m, "UnknownProperty", str(1))
	case "GetAll":
		b.answer(c, m, properties)
	default:
		b.fail(c, m, "UnknownMethod", "No method "+cmp.Or(iface, busName)+"."+m.field[fMember])
	}
}

var properties = map[string]dbus.Variant{"Features": dbus.MakeVariant([]string{}), "Interfaces": dbus.MakeVariant([]string{busName + ".Monitoring"})}

// calls is what each takes.
var calls = map[string]string{"Hello": "", "RequestName": "su", "ReleaseName": "s", "ListQueuedOwners": "s", "ListNames": "", "ListActivatableNames": "",
	"NameHasOwner": "s", "GetNameOwner": "s", "StartServiceByName": "su", "UpdateActivationEnvironment": "a{ss}", "GetConnectionUnixUser": "s",
	"GetConnectionUnixProcessID": "s", "GetConnectionCredentials": "s", "AddMatch": "s", "RemoveMatch": "s", "BecomeMonitor": "asu", "GetId": "",
	"ReloadConfig": "", "Ping": "", "GetMachineId": "", "Introspect": "", "Get": "ss", "GetAll": "s"}

// gives is what each answers, if not nothing.
var gives = map[string]string{"Hello": "s", "RequestName": "u", "ReleaseName": "u", "ListQueuedOwners": "as", "ListNames": "as", "ListActivatableNames": "as",
	"NameHasOwner": "b", "GetNameOwner": "s", "StartServiceByName": "u", "GetConnectionUnixUser": "u", "GetConnectionUnixProcessID": "u",
	"GetConnectionCredentials": "a{sv}", "GetId": "s", "GetMachineId": "s", "Introspect": "s", "Get": "v", "GetAll": "a{sv}"}

func introspection() string {
	var s strings.Builder
	s.WriteString(`<!DOCTYPE node PUBLIC "-//freedesktop//DTD D-BUS Object Introspection 1.0//EN" "http://www.freedesktop.org/standards/dbus/1.0/introspect.dtd">` + "\n<node>\n")
	for _, i := range []struct{ name, calls string }{
		{"", "Hello RequestName ReleaseName ListQueuedOwners ListNames ListActivatableNames NameHasOwner GetNameOwner StartServiceByName UpdateActivationEnvironment GetConnectionUnixUser GetConnectionUnixProcessID GetConnectionCredentials AddMatch RemoveMatch GetId ReloadConfig"},
		{".Peer", "Ping GetMachineId"}, {".Introspectable", "Introspect"}, {".Properties", "Get GetAll"}, {".Monitoring", "BecomeMonitor"},
	} {
		fmt.Fprintf(&s, "<interface name=%q>\n", busName+i.name)
		for _, n := range strings.Fields(i.calls) {
			fmt.Fprintf(&s, "<method name=%q>", n)
			for _, w := range []struct{ sig, way string }{{calls[n], "in"}, {gives[n], "out"}} {
				for sig := w.sig; sig != ""; { // each of them is one letter, a letter, or a{..}
					k := 1
					if sig[0] == 'a' {
						if k = 2; sig[1] == '{' {
							k = 5
						}
					}
					fmt.Fprintf(&s, "<arg type=%q direction=%q/>", sig[:k], w.way)
					sig = sig[k:]
				}
			}
			s.WriteString("</method>\n")
		}
		if i.name == "" {
			s.WriteString(`<signal name="NameOwnerChanged"><arg type="s"/><arg type="s"/><arg type="s"/></signal><signal name="NameLost"><arg type="s"/></signal><signal name="NameAcquired"><arg type="s"/></signal>` + "\n")
		}
		s.WriteString("</interface>\n")
	}
	return s.String() + "</node>\n"
}

// machine is this machine's number, or else other.
func machine(other string) string {
	for _, f := range []string{"/etc/machine-id", "/var/lib/dbus/machine-id"} {
		if b, err := os.ReadFile(f); err == nil && len(strings.TrimSpace(string(b))) == 32 {
			return strings.TrimSpace(string(b))
		}
	}
	return other
}
