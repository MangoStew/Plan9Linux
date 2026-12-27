//go:build cgo

// Package wm is p9wm's C core (windows, compositing, rio UI, devdraw for
// plan9port clients) and its Go interface. The core runs on one OS-locked
// thread; Go talks to it with synchronous requests and reads its events.
//
// Build with plan9port's headers and libraries ($PLAN9, see build.sh):
//
//	CGO_CFLAGS=-I$PLAN9/include CGO_LDFLAGS=-L$PLAN9/lib
package wm

/*
#cgo CFLAGS: -std=gnu11 -Wno-parentheses -Wno-missing-braces -Wno-switch -Wno-comment -Wno-sign-compare -Wno-unused-variable -Wno-unused-function -Wno-unused-but-set-variable
#cgo pkg-config: pixman-1 lua-5.4
#cgo LDFLAGS: -lmemlayer -lmemdraw -ldraw -lmux -l9 -lpthread -lm
#include <stdlib.h>
#include "wm.h"
*/
import "C"

import (
	_ "embed"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unsafe"

	"plan9linux/gui/lua"
)

// Run runs the core on the calling goroutine's locked OS thread until it
// quits. backend is "kms", "win" or "headless"; drawname names the devdraw
// socket in plan9port's namespace directory; arg is passed to the backend.
func Run(backend string, w, h int, drawname, arg string) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	addModules()
	cb, cd, ca := C.CString(backend), C.CString(drawname), C.CString(arg)
	defer C.free(unsafe.Pointer(cb))
	defer C.free(unsafe.Pointer(cd))
	defer C.free(unsafe.Pointer(ca))
	if C.wm_main(cb, C.int(w), C.int(h), cd, ca) != 0 {
		return errors.New("p9wm core failed to start")
	}
	return nil
}

// StartLocked, before Run, has the screen locked from its first frame on.
func StartLocked() { C.wm_startlocked() }

// Request sends one request to the core and waits for the reply.
func Request(req string) (string, error) {
	cr := C.CString(req)
	defer C.free(unsafe.Pointer(cr))
	r := C.wm_request(cr)
	s := C.GoString(r)
	C.free(unsafe.Pointer(r))
	if e, ok := strings.CutPrefix(s, "!"); ok {
		return "", errors.New(e)
	}
	return s, nil
}

// Msec is the time as mouse events give it.
func Msec() uint32 { return uint32(C.wm_msec()) }

// Event blocks for the next event line; ok is false once the core quit.
func Event() (string, bool) {
	r := C.wm_event()
	if r == nil {
		return "", false
	}
	s := C.GoString(r)
	C.free(unsafe.Pointer(r))
	return s, true
}

//go:embed prelude.lua
var prelude string

// The policy modules built into p9wm: prelude (always run first) and warren
// (the default). A file of the same name in ~/.config/p9wm wins.
var modules = map[string]string{"prelude": prelude, "warren": lua.Warren}

// WriteInit makes ~/.config/p9wm/init.lua, with all of warren's keys and
// settings in it, for someone who has none. $P9WM_MOD, if set, is its modifier.
func WriteInit() (string, error) {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		home := os.Getenv("HOME")
		if home == "" {
			return "", nil
		}
		dir = filepath.Join(home, ".config")
	}
	name := filepath.Join(dir, "p9wm", "init.lua")
	if _, err := os.Lstat(name); err == nil {
		return "", nil // theirs, or a link of theirs that leads nowhere now
	}
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		return "", err
	}
	src := lua.Init
	if mod := os.Getenv("P9WM_MOD"); mod == "alt" || mod == "ctl" {
		src = strings.Replace(src, `local mod = "super"`, `local mod = "`+mod+`"`, 1)
	}
	// whole or not at all: a half would be taken for theirs the next time
	f, err := os.CreateTemp(filepath.Dir(name), ".init.lua.*")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(src)
	err = errors.Join(err, f.Chmod(0o644), f.Close())
	if err == nil {
		err = os.Link(f.Name(), name) // unlike a rename, never over another
	}
	if err != nil {
		return "", err
	}
	return name, nil
}

func addModules() {
	for name, src := range modules {
		cn, cs := C.CString(name), C.CString(src)
		C.policy_addmodule(cn, cs)
		C.free(unsafe.Pointer(cn))
		C.free(unsafe.Pointer(cs))
	}
}

// Module returns a built-in policy module's source (for p9wm -module).
func Module(name string) (string, error) {
	if name == "init" {
		return lua.Init, nil
	}
	src, ok := modules[name]
	if !ok {
		return "", errors.New("no module " + name + " built in")
	}
	return src, nil
}
