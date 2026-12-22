//go:build cgo

package wm

// The KMS backend (kms.c): libseat, atomic KMS, libinput.

/*
#cgo pkg-config: libdrm libseat libinput libudev xkbcommon
#include "wm.h"
*/
import "C"

import "errors"

// ProbeKMS prints the outputs the kms backend would use, and tries the GPU
// buffers for them. Nothing is shown: no modeset, no seat.
func ProbeKMS() error {
	if C.wm_kmsprobe() != 0 {
		return errors.New("no usable KMS output")
	}
	return nil
}
