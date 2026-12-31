package main

import (
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"

	"github.com/godbus/dbus/v5"
)

// The panel's brightness, made less a little before the screen locks, and
// given back. Who may write it differs: us (a udev rule), logind for us, or
// brightnessctl.

var sysfs = "/sys" // a test has another

type lamp struct {
	name           string
	before, dimmed int
}

type light struct {
	on    bool // it is ours to dim
	lamps []lamp
	said  bool
}

func (l *light) dim() {
	if !l.on || len(l.lamps) > 0 {
		return
	}
	dirs, _ := filepath.Glob(filepath.Join(sysfs, "class/backlight/*"))
	for _, d := range dirs {
		v, err := strconv.Atoi(readLine(d + "/brightness"))
		if err != nil || v < 4 {
			continue
		}
		a := lamp{filepath.Base(d), v, max(1, v*3/10)}
		if l.set(a.name, a.dimmed) {
			l.lamps = append(l.lamps, a)
		}
	}
}

// restore leaves a lamp that somebody else has set meanwhile.
func (l *light) restore() {
	for _, a := range l.lamps {
		if readLine(filepath.Join(sysfs, "class/backlight", a.name, "brightness")) == strconv.Itoa(a.dimmed) {
			l.set(a.name, a.before)
		}
	}
	l.lamps = nil
}

func (l *light) set(name string, v int) bool {
	s := strconv.Itoa(v)
	err := os.WriteFile(filepath.Join(sysfs, "class/backlight", name, "brightness"), []byte(s), 0)
	if err == nil {
		return true
	}
	if sysfs == "/sys" {
		if c, _, e := dialBus(unixAddr(busSocket())); e == nil {
			defer c.Close()
			if _, e = call(c, login1, dbus.ObjectPath("/org/freedesktop/login1/session/auto"), login1+".Session.SetBrightness", "backlight", name, uint32(v)); e == nil {
				return true
			}
		}
		if exec.Command("brightnessctl", "-q", "-c", "backlight", "-d", name, "set", s).Run() == nil {
			return true
		}
	}
	if !l.said {
		l.said = true
		log.Printf("the screen can't be dimmed: %v, nor by logind or brightnessctl", err)
	}
	return false
}
