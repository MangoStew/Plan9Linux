package msgbus

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

func serve(t *testing.T, set func(*Bus)) string {
	sock := filepath.Join(t.TempDir(), "bus")
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	b := New()
	b.Log = func(s string) { t.Log(s) }
	b.Env = []string{"DBUS_SESSION_BUS_ADDRESS=unix:path=" + sock}
	if set != nil {
		set(b)
	}
	done := make(chan bool)
	go func() { b.Serve(l); close(done) }()
	t.Cleanup(func() { l.Close(); <-done })
	return "unix:path=" + sock
}

func dial(t *testing.T, addr string) (*dbus.Conn, chan *dbus.Signal) {
	t.Helper()
	c, err := dbus.Connect(addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	told := make(chan *dbus.Signal, 1000)
	c.Signal(told)
	return c, told
}

func hear(t *testing.T, told chan *dbus.Signal, name string) *dbus.Signal {
	t.Helper()
	for {
		select {
		case s := <-told:
			if s.Name == name || strings.HasSuffix(s.Name, "."+name) {
				return s
			}
		case <-time.After(3 * time.Second):
			t.Fatal("not told: ", name)
		}
	}
}

func quiet(t *testing.T, told chan *dbus.Signal, name string) {
	t.Helper()
	for {
		select {
		case s := <-told:
			if strings.HasSuffix(s.Name, name) {
				t.Error("told: ", s)
			}
		case <-time.After(50 * time.Millisecond):
			return
		}
	}
}

func errName(err error) string {
	e, _ := err.(dbus.Error)
	return strings.TrimPrefix(e.Name, errorIs)
}

func TestNames(t *testing.T) {
	addr := serve(t, nil)
	a, atold := dial(t, addr)
	b, btold := dial(t, addr)
	a.AddMatchSignal(dbus.WithMatchMember("NameOwnerChanged"), dbus.WithMatchArg(0, "x.y"))
	ask := func(c *dbus.Conn, f dbus.RequestNameFlags) dbus.RequestNameReply {
		t.Helper()
		r, err := c.RequestName("x.y", f)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	owner := func() (s string) { a.BusObject().Call(busName+".GetNameOwner", 0, "x.y").Store(&s); return s }
	an, bn := a.Names()[0], b.Names()[0]
	if r := ask(a, 0); r != 1 || owner() != an {
		t.Error(r)
	}
	if s := hear(t, atold, "NameOwnerChanged"); !reflect.DeepEqual(s.Body, []any{"x.y", "", an}) {
		t.Error(s)
	}
	if r := ask(a, dbus.NameFlagAllowReplacement); r != 4 {
		t.Error(r)
	}
	if r := ask(b, dbus.NameFlagDoNotQueue); r != 3 {
		t.Error(r)
	}
	if r := ask(b, 0); r != 2 || owner() != an {
		t.Error(r)
	}
	if r := ask(b, dbus.NameFlagReplaceExisting); r != 1 || owner() != bn {
		t.Error(r)
	}
	hear(t, atold, "NameLost")
	var l []string
	a.BusObject().Call(busName+".ListQueuedOwners", 0, "x.y").Store(&l)
	if !slices.Equal(l, []string{bn, an}) {
		t.Error(l)
	}
	b.Close()
	if s := hear(t, atold, "NameOwnerChanged"); !reflect.DeepEqual(s.Body, []any{"x.y", bn, an}) {
		t.Error(s)
	}
	if r, _ := a.ReleaseName("x.y"); r != 1 || owner() != "" {
		t.Error(r)
	}
	if r, _ := a.ReleaseName("x.y"); r != 2 {
		t.Error(r)
	}
	for _, bad := range []string{"x", ":1.9", busName, "a..b", "1.2", strings.Repeat("a", 250) + ".bcdefg"} {
		if _, err := a.RequestName(bad, 0); errName(err) != "InvalidArgs" {
			t.Error(bad, err)
		}
	}
	_ = btold
}

func TestCalls(t *testing.T) {
	addr := serve(t, nil)
	a, _ := dial(t, addr)
	b, told := dial(t, addr)
	c, ctold := dial(t, addr)
	busy := make(chan bool)
	b.ExportMethodTable(map[string]any{
		"Echo":  func(s, n string) (string, string, *dbus.Error) { return s, n, nil },
		"Hang":  func() *dbus.Error { busy <- true; <-busy; return nil },
		"Three": func(f dbus.UnixFD) (string, *dbus.Error) { s := readFD(int(f)); return s, nil },
	}, "/o", "x.y")
	to := b.Names()[0]
	big := strings.Repeat("0123456789", 1<<20) // bytes are slow, in godbus
	var all sync.WaitGroup
	for i := range 20 {
		all.Go(func() {
			n := big
			if i > 2 {
				n = big[:i*1000]
			}
			var s, got string
			if err := a.Object(to, "/o").Call("x.y.Echo", 0, fmt.Sprint(i), n).Store(&s, &got); err != nil || s != fmt.Sprint(i) || got != n {
				t.Error(i, s, len(got), err)
			}
		})
	}
	all.Wait()

	// files go along
	r, w, _ := os.Pipe()
	io.WriteString(w, "in a pipe")
	w.Close()
	var s string
	if err := a.Object(to, "/o").Call("x.y.Three", 0, dbus.UnixFD(r.Fd())).Store(&s); err != nil || s != "in a pipe" {
		t.Error(s, err)
	}
	r.Close()

	// signals to who wants them, in order
	b.AddMatchSignal(dbus.WithMatchInterface("s.i"), dbus.WithMatchArg(1, "yes"))
	b.BusObject().Call(busName+".AddMatch", 0, "type='signal',path_namespace='/a/b'")
	for i := range 100 {
		a.Emit("/o", "s.i.M", int32(i), "yes")
		a.Emit("/o", "s.i.M", int32(i), "no")
	}
	a.Emit("/a/bc", "q.i.N")
	a.Emit("/a/b/c", "q.i.O")
	for i := range 100 {
		if s := hear(t, told, "M"); s.Body[0] != int32(i) || s.Body[1] != "yes" || s.Sender != a.Names()[0] {
			t.Fatal(i, s)
		}
	}
	if s := <-told; s.Name != "q.i.O" {
		t.Error(s)
	}
	if err := b.RemoveMatchSignal(dbus.WithMatchInterface("s.i"), dbus.WithMatchArg(1, "no")); errName(err) != "MatchRuleNotFound" {
		t.Error(err)
	}
	b.RemoveMatchSignal(dbus.WithMatchInterface("s.i"), dbus.WithMatchArg(1, "yes"))
	a.Emit("/o", "s.i.M", int32(1), "yes")
	quiet(t, told, "M")
	quiet(t, ctold, "M")

	// nobody there, and one that goes before it answers
	if err := a.Object("no.body", "/o").Call("x.y.Z", 0).Err; errName(err) != "ServiceUnknown" {
		t.Error(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- a.Object(to, "/o").Call("x.y.Hang", 0).Err }()
	<-busy
	b.Close()
	select {
	case err := <-ended:
		if errName(err) != "NoReply" {
			t.Error(err)
		}
	case <-time.After(3 * time.Second):
		t.Error("it waits for ever")
	}
	close(busy)

	// an answer that nobody asked for
	c.Send(&dbus.Message{Type: dbus.TypeMethodReply, Headers: map[dbus.HeaderField]dbus.Variant{
		dbus.FieldDestination: dbus.MakeVariant(a.Names()[0]), dbus.FieldReplySerial: dbus.MakeVariant(uint32(3))}}, nil)
	var id string
	if err := a.BusObject().Call(busName+".GetId", 0).Store(&id); err != nil || len(id) != 32 {
		t.Error(id, err)
	}
	if err := a.BusObject().Call(busName+".Nothing", 0).Err; errName(err) != "UnknownMethod" {
		t.Error(err)
	}
	if err := a.BusObject().Call(busName+".AddMatch", 0, uint32(1)).Err; errName(err) != "InvalidArgs" {
		t.Error(err)
	}
}

func readFD(fd int) string {
	f := os.NewFile(uintptr(fd), "")
	defer f.Close()
	b, _ := io.ReadAll(f)
	return string(b)
}

func TestRules(t *testing.T) {
	m := func(path, member string, args ...any) *message {
		m := &message{typ: dbus.TypeSignal, serial: 1}
		m.field[fPath], m.field[fInterface], m.field[fMember], m.field[fSender] = path, "i.f", member, ":1.1"
		m.setBody(args...)
		return m
	}
	for _, c := range []struct {
		rule string
		m    *message
		want bool
	}{
		{"", m("/", "M"), true},
		{"type='signal', interface='i.f',member=M", m("/", "M"), true},
		{"type='error'", m("/", "M"), false},
		{"sender='own.ed'", m("/", "M"), true},
		{"sender='an.other'", m("/", "M"), false},
		{"path_namespace='/'", m("/a", "M"), true},
		{"path_namespace='/a'", m("/a", "M"), true},
		{"path_namespace='/a'", m("/ab", "M"), false},
		{"arg0='x'", m("/", "M", "x"), true},
		{"arg0=''", m("/", "M", "x"), false},
		{"arg1='x'", m("/", "M", "x"), false},
		{"arg0='x'", m("/", "M", uint32(1)), false},
		{"arg1='x,y'", m("/", "M", uint32(1), "x,y"), true},
		{`arg0='it'\''s'`, m("/", "M", "it's"), true},
		{"arg0namespace='a.b'", m("/", "M", "a.b.c"), true},
		{"arg0namespace='a.b'", m("/", "M", "a.bc"), false},
		{"arg0path='/a/'", m("/", "M", "/a/b"), true},
		{"arg0path='/a/b'", m("/", "M", "/a/"), true},
		{"arg0path='/a/b'", m("/", "M", dbus.ObjectPath("/a/b")), true},
		{"arg0path='/a/b'", m("/", "M", "/a/b/c"), false},
	} {
		r, err := parseRule(c.rule)
		if err != nil || r.fits(c.m, func(n string) bool { return n == "own.ed" }) != c.want {
			t.Error(c.rule, c.want, err)
		}
	}
	for _, bad := range []string{"what='x'", "type='x'", "member='M", "arg64='x'", "argx='y'", "member"} {
		if _, err := parseRule(bad); err == nil {
			t.Error(bad)
		}
	}
}

// Both byte orders, and back.
func TestMessages(t *testing.T) {
	for _, o := range []binary.ByteOrder{binary.LittleEndian, binary.BigEndian} {
		d := &dbus.Message{Type: dbus.TypeMethodCall, Headers: map[dbus.HeaderField]dbus.Variant{dbus.FieldPath: dbus.MakeVariant(dbus.ObjectPath("/a")), dbus.FieldMember: dbus.MakeVariant("M"),
			dbus.FieldDestination: dbus.MakeVariant("a.b"), dbus.FieldSignature: dbus.MakeVariant(dbus.ParseSignatureMust("sx"))}, Body: []any{"x", int64(7)}}
		var b bytes.Buffer
		d.EncodeTo(&b, o)
		w := b.Bytes()
		o.PutUint32(w[8:], 5) // a serial
		m, err := readMessage(bytes.NewReader(w))
		if err != nil {
			t.Fatal(err)
		}
		m.field[fSender] = ":1.1"
		got, err := dbus.DecodeMessage(bytes.NewReader(m.bytes()))
		if err != nil || got.Serial() != 5 || got.Headers[dbus.FieldSender].Value() != ":1.1" || got.Headers[dbus.FieldMember].Value() != "M" || !reflect.DeepEqual(got.Body, d.Body) {
			t.Error(o, got, err)
		}
	}
}

func FuzzMessage(f *testing.F) {
	m := &message{typ: dbus.TypeSignal, serial: 1}
	m.field[fPath], m.field[fMember] = "/", "M"
	m.setBody("x", uint32(1))
	f.Add(m.bytes())
	f.Fuzz(func(t *testing.T, b []byte) {
		defer func(at time.Time) { // the whole bus would wait
			if d := time.Since(at); d > time.Second {
				t.Errorf("%v: %q", d, b)
			}
		}(time.Now())
		if m, err := readMessage(bytes.NewReader(b)); err == nil {
			m.arguments()
			if _, err := readMessage(bytes.NewReader(m.bytes())); err != nil {
				t.Error("what we send isn't good:", err)
			}
		}
	})
}

func TestStart(t *testing.T) {
	startTime = 2 * time.Second
	dir := t.TempDir()
	service := func(file, name, cmd string) {
		os.WriteFile(filepath.Join(dir, file+".service"), []byte("[D-BUS Service]\nName="+name+"\nExec="+cmd+"\n"), 0644)
	}
	self, _ := os.Executable()
	service("a.b", "a.b", "env P9_BUS_SERVICE=a.b '"+self+"' -test.run=TestBeService")
	service("other", "c.d", "env P9_BUS_SERVICE=c.d "+self+" -test.run=TestBeService")
	service("bad.one", "bad.one", "false")
	service("no.file", "no.file", "/nonexistent")
	addr := serve(t, func(b *Bus) { b.Dirs = []string{"/nonexistent", dir}; b.Wait = []string{"will.come"} })
	a, _ := dial(t, addr)
	var s string
	for range 2 { // the second finds it there
		if err := a.Object("a.b", "/o").Call("x.y.Who", 0).Store(&s); err != nil || s != "a.b" {
			t.Error(s, err)
		}
	}
	var n uint32
	for want := range 2 {
		if err := a.BusObject().Call(busName+".StartServiceByName", 0, "c.d", uint32(0)).Store(&n); err != nil || int(n) != want+1 {
			t.Error(n, err)
		}
	}
	if err := a.Object("a.c", "/o").Call("x.y.Who", 0).Err; errName(err) != "ServiceUnknown" {
		t.Error(err)
	}
	if err := a.Object("bad.one", "/o").Call("x.y.Who", 0).Err; errName(err) != "Spawn.ChildExited" {
		t.Error(err)
	}
	if err := a.Object("no.file", "/o").Call("x.y.Who", 0).Err; errName(err) != "Spawn.ExecFailed" {
		t.Error(err)
	}
	var l []string
	a.BusObject().Call(busName+".ListActivatableNames", 0).Store(&l)
	if !slices.Equal(l, []string{busName, "a.b", "bad.one", "c.d", "no.file", "will.come"}) {
		t.Error(l)
	}
	go func() {
		time.Sleep(100 * time.Millisecond)
		c, err := dbus.Connect(addr)
		if err != nil {
			return
		}
		c.ExportMethodTable(map[string]any{"Who": func() (string, *dbus.Error) { return "late", nil }}, "/o", "x.y")
		c.RequestName("will.come", 0)
	}()
	if err := a.Object("will.come", "/o").Call("x.y.Who", 0).Store(&s); err != nil || s != "late" {
		t.Error(s, err)
	}
}

func TestBeService(t *testing.T) {
	name := os.Getenv("P9_BUS_SERVICE")
	if name == "" {
		t.Skip("for TestStart")
	}
	c, err := dbus.ConnectSessionBus()
	if err != nil {
		t.Fatal(err)
	}
	c.ExportMethodTable(map[string]any{"Who": func() (string, *dbus.Error) { return name, nil }}, "/o", "x.y")
	c.RequestName(name, 0)
	select {
	case <-c.Context().Done():
	case <-time.After(20 * time.Second):
	}
}

// Those that don't read, don't log in, or send nonsense, leave the others be.
func TestRude(t *testing.T) {
	addr := serve(t, nil)
	sock := strings.TrimPrefix(addr, "unix:path=")
	hello := "\x00AUTH EXTERNAL " + fmt.Sprintf("%x", fmt.Sprint(os.Getuid())) + "\r\n"
	for _, s := range []string{"", "GET / HTTP/1.0\r\n\r\n", "\x00AUTH EXTERNAL 39393939\r\nBEGIN\r\n", "\x00BEGIN\r\n", hello + "BEGIN\r\n" + strings.Repeat("x", 100),
		hello + "BEGIN\r\nl\x01\x00\x01\xff\xff\xff\x07\x01\x00\x00\x00\xff\xff\xff\x03"} {
		nc, err := net.Dial("unix", sock)
		if err != nil {
			t.Fatal(err)
		}
		io.WriteString(nc, s)
		nc.(*net.UnixConn).CloseWrite()
		nc.SetReadDeadline(time.Now().Add(3 * time.Second))
		b, err := io.ReadAll(nc)
		if err != nil && !strings.Contains(err.Error(), "reset") {
			t.Errorf("%.20q: %v", s, err)
		}
		if strings.Contains(s, "39393939") && strings.Contains(string(b), "OK") {
			t.Error("another user is let in")
		}
		nc.Close()
	}
	a, _ := dial(t, addr)
	lazy, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer lazy.Close()
	m := &message{typ: dbus.TypeMethodCall, serial: 1}
	m.field[fPath], m.field[fMember], m.field[fDestination] = "/", "Hello", busName
	r := &message{typ: dbus.TypeMethodCall, serial: 2}
	r.field = m.field
	r.field[fMember] = "AddMatch"
	r.setBody("type='signal'")
	io.WriteString(lazy, hello+"BEGIN\r\n"+string(m.bytes())+string(r.bytes()))
	time.Sleep(100 * time.Millisecond)
	big := strings.Repeat("x", 8<<20)
	for range maxQueued/len(big) + 3 {
		a.Emit("/", "x.y.Z", big)
	}
	var l []string
	if err := a.BusObject().Call(busName+".ListNames", 0).Store(&l); err != nil || len(l) != 2 {
		t.Error("the one that doesn't read is still there:", l, err)
	}
}

// GLib's and libdbus's own tools.
func TestTools(t *testing.T) {
	addr := serve(t, nil)
	b, _ := dial(t, addr)
	b.ExportMethodTable(map[string]any{"Two": func(s string) (string, *dbus.Error) { return s + s, nil }}, "/o", "x.y")
	b.RequestName("x.y", 0)
	for _, c := range []struct{ cmd, want string }{
		{"dbus-send --session --print-reply --dest=x.y /o x.y.Two string:ab", `string "abab"`},
		{"dbus-send --session --print-reply --dest=org.freedesktop.DBus / org.freedesktop.DBus.ListNames", `string "x.y"`},
		{"gdbus call --session --dest x.y --object-path /o --method x.y.Two ab", "('abab',)"},
		{"gdbus introspect --session --dest org.freedesktop.DBus --object-path /org/freedesktop/DBus", "RequestName("},
		{"timeout 1 dbus-monitor --session interface=s.i", "member=Heard"},
	} {
		f := strings.Fields(c.cmd)
		tool := f[0]
		if tool == "timeout" {
			tool = f[2]
		}
		if _, err := exec.LookPath(tool); err != nil {
			t.Log("no", tool)
			continue
		}
		e := exec.Command(f[0], f[1:]...)
		e.Env = append(os.Environ(), "DBUS_SESSION_BUS_ADDRESS="+addr)
		if f[0] == "timeout" {
			go func() { time.Sleep(500 * time.Millisecond); b.Emit("/o", "s.i.Heard") }()
		}
		if out, _ := e.CombinedOutput(); !strings.Contains(string(out), c.want) {
			t.Errorf("%s: %s", c.cmd, out)
		}
	}
}
