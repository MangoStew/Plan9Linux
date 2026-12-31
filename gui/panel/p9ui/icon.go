package main

import (
	"os"
	"path/filepath"
	"sync"

	lua "github.com/yuin/gopher-lua"

	"plan9linux/gui/icon"
)

var iconing sync.Mutex // one at a time: they are many, and nobody waits

// icon(name): "icon", with the name and its file, comes later.
func (h *host) icon(L *lua.LState) (int, error) {
	name := L.CheckString(1)
	go func() {
		iconing.Lock()
		dir, err := os.UserCacheDir()
		if err == nil {
			dir = filepath.Join(dir, "p9ui-icons")
			err = os.MkdirAll(dir, 0o700)
		}
		if err != nil {
			dir = os.TempDir()
		}
		file := icon.Find(name, "", dir)
		iconing.Unlock()
		h.what <- [2]string{"icon", name + "\n" + file}
	}()
	return 0, nil
}
