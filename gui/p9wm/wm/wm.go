//go:build cgo

// Package wm is p9wm's C core (windows, compositing, rio UI, devdraw for
// plan9port clients) and its Go interface. The core runs on one OS-locked
// thread; Go talks to it with synchronous requests and reads its events.
//
// Build with plan9port's headers and libraries ($PLAN9, see build.sh):
//
//	CGO_CFLAGS=-I$PLAN9/include CGO_LDFLAGS=-L$PLAN9/lib
//
// The nested Wayland backend (development only) needs -tags nested.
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
	"runtime"
	"strings"
	"unsafe"

	"plan9linux/gui/lua"
)

// Run runs the core on the calling goroutine's locked OS thread until it
// quits. backend is "kms", "win", "nested" or "headless"; drawname names the devdraw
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
	src, ok := modules[name]
	if !ok {
		return "", errors.New("no module " + name + " built in")
	}
	return src, nil
}
