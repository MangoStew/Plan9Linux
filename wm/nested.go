//go:build cgo && nested

package wm

// The nested Wayland backend (nested.c, xdg-shell-protocol.c).
// build.sh generates the xdg-shell files with wayland-scanner.

/*
#cgo pkg-config: wayland-client xkbcommon
*/
import "C"
