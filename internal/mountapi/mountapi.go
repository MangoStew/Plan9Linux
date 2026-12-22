// Package mountapi wraps the Linux "new mount API" (fsopen/fsconfig/fsmount/
// move_mount, Linux >= 5.2) and pidfd syscalls, stdlib only (x86_64 numbers).
package mountapi

import (
	"fmt"
	"strings"
	"syscall"
	"unsafe"
)

const (
	sysOpenTree  = 428
	sysMoveMount = 429
	sysFsopen    = 430
	sysFsconfig  = 431
	sysFsmount   = 432
	sysPidfdOpen = 434
	sysSetns     = 308

	FSOPEN_CLOEXEC = 0x1

	FSCONFIG_SET_STRING = 1
	FSCONFIG_CMD_CREATE = 6

	FSMOUNT_CLOEXEC = 0x1

	MOUNT_ATTR_NOSUID = 0x2
	MOUNT_ATTR_NODEV  = 0x4

	MOVE_MOUNT_F_EMPTY_PATH = 0x4

	AT_FDCWD = -0x64
)

func cstr(s string) *byte {
	b, _ := syscall.BytePtrFromString(s)
	return b
}

func Fsopen(fstype string) (int, error) {
	fd, _, e := syscall.Syscall(sysFsopen, uintptr(unsafe.Pointer(cstr(fstype))), FSOPEN_CLOEXEC, 0)
	if e != 0 {
		return -1, fmt.Errorf("fsopen %s: %w", fstype, e)
	}
	return int(fd), nil
}

// FsLog drains the filesystem context's error log (kernel messages that
// explain a failed fsconfig, e.g. "e 9p: ...").
func FsLog(fsfd int) string {
	var out []string
	buf := make([]byte, 512)
	for {
		n, err := syscall.Read(fsfd, buf)
		if n <= 0 || err != nil {
			break
		}
		out = append(out, strings.TrimSpace(string(buf[:n])))
	}
	return strings.Join(out, "; ")
}

func FsconfigString(fsfd int, key, val string) error {
	_, _, e := syscall.Syscall6(sysFsconfig, uintptr(fsfd), FSCONFIG_SET_STRING,
		uintptr(unsafe.Pointer(cstr(key))), uintptr(unsafe.Pointer(cstr(val))), 0, 0)
	if e != 0 {
		return fmt.Errorf("fsconfig %s=%s: %w [%s]", key, val, e, FsLog(fsfd))
	}
	return nil
}

func FsconfigCreate(fsfd int) error {
	_, _, e := syscall.Syscall6(sysFsconfig, uintptr(fsfd), FSCONFIG_CMD_CREATE, 0, 0, 0, 0)
	if e != 0 {
		return fmt.Errorf("fsconfig create: %w [%s]", e, FsLog(fsfd))
	}
	return nil
}

func Fsmount(fsfd int, attrs uintptr) (int, error) {
	fd, _, e := syscall.Syscall(sysFsmount, uintptr(fsfd), FSMOUNT_CLOEXEC, attrs)
	if e != 0 {
		return -1, fmt.Errorf("fsmount: %w [%s]", e, FsLog(fsfd))
	}
	return int(fd), nil
}

// MoveMount attaches the detached mount mfd at target (resolved in the
// calling thread's mount namespace).
func MoveMount(mfd int, target string) error {
	cwd := AT_FDCWD // variable: a negative constant can't convert to uintptr
	_, _, e := syscall.Syscall6(sysMoveMount, uintptr(mfd), uintptr(unsafe.Pointer(cstr(""))),
		uintptr(cwd), uintptr(unsafe.Pointer(cstr(target))),
		MOVE_MOUNT_F_EMPTY_PATH, 0)
	if e != 0 {
		return fmt.Errorf("move_mount -> %s: %w", target, e)
	}
	return nil
}

func PidfdOpen(pid int) (int, error) {
	fd, _, e := syscall.Syscall(sysPidfdOpen, uintptr(pid), 0, 0)
	if e != 0 {
		return -1, fmt.Errorf("pidfd_open %d: %w", pid, e)
	}
	return int(fd), nil
}

func Setns(fd int, nstype uintptr) error {
	_, _, e := syscall.Syscall(sysSetns, uintptr(fd), nstype, 0)
	if e != 0 {
		return fmt.Errorf("setns: %w", e)
	}
	return nil
}
