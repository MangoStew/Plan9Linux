package main

// With -bus we are the D-Bus session bus (gui/session/msgbus), at
// $XDG_RUNTIME_DIR/bus, where programs look if nobody tells them of another.
// So notifications, icons, players and portals need no dbus-daemon.
//
//	p9msg -r bus/names     who is there: NAME OWNER PID
//
// Programs that are on it end with us, or go on without, as they would without
// dbus-daemon.

import (
	"cmp"
	"log"
	"net"
	"os"
	"path/filepath"

	"plan9linux/9p/srv9p"
	"plan9linux/gui/session/msgbus"
)

// listenBus is the socket, if nobody answers there.
func listenBus(sock string) (*net.UnixListener, error) {
	if c, err := net.Dial("unix", sock); err == nil {
		c.Close()
		return nil, os.ErrExist
	}
	os.Remove(sock) // of one that is gone
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
	if err == nil {
		os.Chmod(sock, 0600)
	}
	return l, err
}

func newBus(sock string) *msgbus.Bus {
	b := msgbus.New()
	b.Log = func(s string) { log.Print("bus: ", s) }
	b.Env = []string{"DBUS_SESSION_BUS_ADDRESS=" + unixAddr(sock)}
	data := cmp.Or(os.Getenv("XDG_DATA_DIRS"), "/usr/local/share:/usr/share")
	dirs := []string{os.Getenv("XDG_RUNTIME_DIR"), cmp.Or(os.Getenv("XDG_DATA_HOME"), home(".local/share"))}
	for _, d := range append(dirs, filepath.SplitList(data)...) {
		b.Dirs = append(b.Dirs, filepath.Join(d, "dbus-1", "services"))
	}
	return b
}

// startOwnBus is /wm/bus, or nil: there is another, or it can't be. want is
// what else we are.
func startOwnBus(want map[string]bool) srv9p.Node {
	dir := os.Getenv("XDG_RUNTIME_DIR")
	sock := filepath.Join(dir, "bus")
	if a := sessionBus(); dir == "" || a != "" && a != unixAddr(sock) {
		log.Print("bus: there is another, or no $XDG_RUNTIME_DIR")
		return nil
	}
	l, err := listenBus(sock)
	if err != nil {
		log.Printf("bus: %s: %v", sock, err)
		return nil
	}
	b := newBus(sock)
	for service, name := range map[string]string{"dbus": notifier, "tray": watcher, "portal": portalName} {
		if want[service] { // ours come at once: nobody else's is started
			b.Wait = append(b.Wait, name)
		}
	}
	go b.Serve(l)
	return srv9p.NewDir("/", 0500, &srv9p.TextFile{Name: "names", Perm: 0400, Get: func() (string, error) { return b.Names(), nil }})
}
