package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"syscall"
	"time"

	"github.com/godbus/dbus/v5"
)

// Before the machine sleeps, logind (systemd's or elogind) tells who asks,
// and waits a few seconds for those that hold a "delay" inhibitor: a file
// descriptor, which we close once the screen is locked. Without a logind
// nothing here happens.

const (
	login1   = "org.freedesktop.login1"
	loginObj = "/org/freedesktop/login1"
	manager  = "org.freedesktop.login1.Manager"
)

// beforeSleep calls lock each time the machine is about to sleep.
func beforeSleep(lock func()) {
	addr := busSocket()
	if _, err := os.Stat(addr); err != nil {
		return
	}
	said := ""
	for {
		t := time.Now()
		if err := watchSleep(unixAddr(addr), lock); err != nil && err.Error() != said {
			said = err.Error()
			log.Printf("logind: %s; will not lock before sleep until it is there", said)
		}
		if time.Since(t) > time.Minute {
			said = ""
		}
		time.Sleep(10 * time.Second) // the bus was restarted, or there is no logind
	}
}

// busSocket is the system bus's.
func busSocket() string {
	for a := range strings.SplitSeq(os.Getenv("DBUS_SYSTEM_BUS_ADDRESS"), ";") {
		if a, ok := strings.CutPrefix(a, "unix:path="); ok {
			a, _, _ = strings.Cut(a, ",")
			return a
		}
	}
	return "/run/dbus/system_bus_socket"
}

// watchSleep does it until something fails.
func watchSleep(addr string, lock func()) error {
	c, told, err := dialWith(addr, func(m *dbus.Message) {
		if m.Type != dbus.TypeMethodReply { // one is what we ask for
			closeFDs(m)
		}
	})
	if err != nil {
		return err
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := c.AddMatchSignalContext(ctx, dbus.WithMatchSender(login1), dbus.WithMatchObjectPath(loginObj),
		dbus.WithMatchInterface(manager), dbus.WithMatchMember("PrepareForSleep")); err != nil {
		return err
	}
	if _, err := call(c, busName, busObj, busName+".AddMatch", "type='signal',sender='"+busName+"',member='NameOwnerChanged',arg0='"+login1+"'"); err != nil {
		return err
	}
	delay := dbus.UnixFD(-1)
	letGo := func() {
		if delay >= 0 {
			syscall.Close(int(delay))
		}
		delay = -1
	}
	defer letGo()
	inhibit := func() error {
		letGo()
		v, err := call(c, login1, loginObj, manager+".Inhibit", "sleep", "p9wm", "lock the screen", "delay")
		if err != nil {
			return err
		}
		if err := dbus.Store(v, &delay); err != nil {
			return fmt.Errorf("Inhibit gave no file descriptor: %w", err)
		}
		return nil
	}
	if err := inhibit(); err != nil {
		return err
	}
	for m := range told {
		// another logind knows nothing of what the one before had promised
		var name, was, is string
		if m.Name == busName+".NameOwnerChanged" && m.Sender == busName && dbus.Store(m.Body, &name, &was, &is) == nil && name == login1 && is != "" {
			if err := inhibit(); err != nil {
				return err
			}
			continue
		}
		if m.Name != manager+".PrepareForSleep" || len(m.Body) != 1 {
			continue
		}
		if m.Body[0] == true { // it will sleep
			lock()
			letGo()
		} else if err := inhibit(); err != nil { // it woke up
			return err
		}
	}
	return errors.New("the bus is gone")
}
