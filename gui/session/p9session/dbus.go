package main

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/godbus/dbus/v5"
	"plan9linux/9p/srv9p"
	"plan9linux/gui/wmsrv"
)

// D-Bus, by godbus: what other programs only say there, p9session puts into
// files (tray.go, notifybus.go) or acts on (sleep.go).

const (
	busName = "org.freedesktop.DBus"
	busObj  = "/org/freedesktop/DBus"
)

// dialBus connects to a bus. Signals come one after another, as they were
// sent; at the end their channel is closed.
func dialBus(addr string) (*dbus.Conn, <-chan *dbus.Signal, error) {
	ctx, cancel := context.WithCancel(context.Background())
	late := time.AfterFunc(10*time.Second, cancel)
	defer late.Stop()
	c, err := dbus.Connect(addr, dbus.WithContext(ctx),
		dbus.WithSignalHandler(dbus.NewSequentialSignalHandler()),
		dbus.WithIncomingInterceptor(closeFDs))
	if err != nil {
		cancel()
		return nil, nil, err
	}
	told := make(chan *dbus.Signal, 16)
	c.Signal(told)
	return c, told, nil
}

// closeFDs closes what comes with calls and signals: we take none.
func closeFDs(m *dbus.Message) {
	if m.Type != dbus.TypeMethodCall && m.Type != dbus.TypeSignal {
		return
	}
	for _, v := range m.Body {
		switch v := v.(type) {
		case dbus.UnixFD:
			syscall.Close(int(v))
		case []dbus.UnixFD:
			for _, fd := range v {
				syscall.Close(int(fd))
			}
		}
	}
}

// call calls a method, "interface.name", and waits a little: the program may
// hang.
func call(c *dbus.Conn, dest string, path dbus.ObjectPath, method string, args ...any) ([]any, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	r := c.Object(dest, path).CallWithContext(ctx, method, 0, args...)
	return r.Body, r.Err
}

// sessionBus is the address of the session's bus, or "".
func sessionBus() string {
	if a := os.Getenv("DBUS_SESSION_BUS_ADDRESS"); strings.Contains(a, "unix:") {
		return a
	}
	if d := os.Getenv("XDG_RUNTIME_DIR"); d != "" {
		if p := filepath.Join(d, "bus"); exists(p) {
			return unixAddr(p)
		}
	}
	return ""
}

// onBus runs watch, which is there until the bus ends, whenever there is one.
func onBus(name string, watch func(addr string) error) {
	said := ""
	for {
		if addr := sessionBus(); addr != "" {
			if err := watch(addr); err != nil && err.Error() != said {
				said = err.Error()
				log.Printf("%s: %s", name, said)
			}
		}
		time.Sleep(3 * time.Second)
	}
}

// eventFile is what is told by e, after what first gives.
func eventFile(e *wmsrv.Events, first ...func() []string) srv9p.Node {
	return &srv9p.OpenFile{Name: "event", Perm: 0400, New: func(context.Context, uint8) (srv9p.Handle, error) {
		var l []string
		for _, f := range first {
			l = f()
		}
		return e.Open(l...), nil
	}}
}

func unixAddr(path string) string { return "unix:path=" + dbus.EscapeBusAddressValue(path) }

func exists(p string) bool { _, err := os.Stat(p); return err == nil }
