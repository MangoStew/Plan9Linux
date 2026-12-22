//go:build cgo && nested

package main

import "os"

func defaultBackend() string {
	if os.Getenv("WAYLAND_DISPLAY") != "" {
		return "nested"
	}
	return "headless"
}
