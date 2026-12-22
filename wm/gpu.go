//go:build cgo

package wm

// Compositing on the GPU (gpu.c): GBM, EGL and GLES 3, all from Mesa.

/*
#cgo pkg-config: gbm egl glesv2 libdrm
*/
import "C"
