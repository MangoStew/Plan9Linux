//go:build cgo

package wm

/*
#include <stdint.h>
#include <stdlib.h>
*/
import "C"

import (
	"image"
	"unsafe"

	"plan9linux/gui/photo"
)

// p9photo is for win.c: photo.Records of h rows of pix, to be freed; -1: no.
//
//export p9photo
func p9photo(pix unsafe.Pointer, stride, h, x0, y0, x1, y1, quality C.int, out *unsafe.Pointer) C.long {
	b, err := photo.Records(unsafe.Slice((*byte)(pix), int(stride)*int(h)), int(stride),
		image.Rect(int(x0), int(y0), int(x1), int(y1)), int(quality))
	if err != nil {
		return -1
	}
	*out = C.CBytes(b)
	return C.long(len(b))
}
