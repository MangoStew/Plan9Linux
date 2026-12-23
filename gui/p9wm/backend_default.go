//go:build cgo && !nested

package main

func defaultBackend() string { return "headless" }
