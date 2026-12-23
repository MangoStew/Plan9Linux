package panel

import (
	"syscall"
	"unsafe"
)

func memfdCreate(nr uintptr, name []byte, flags uintptr) (uintptr, error) {
	fd, _, e := syscall.Syscall(nr, uintptr(unsafe.Pointer(&name[0])), flags, 0)
	if e != 0 {
		return 0, e
	}
	return fd, nil
}
