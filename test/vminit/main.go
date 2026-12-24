// Command vminit is /init in the VM of test/step34-view.sh: it loads the
// modules in /mod, mounts the host's /gnu/store and the test's files, and
// runs the test's script there as root.
package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"unsafe"
)

func must(what string, err error) {
	if err != nil {
		fmt.Println("vminit:", what, err)
		syscall.Reboot(syscall.LINUX_REBOOT_CMD_POWER_OFF)
	}
}

func mount(src, dst, typ, opt string, flags uintptr) {
	os.MkdirAll(dst, 0755)
	must("mount "+dst, syscall.Mount(src, dst, typ, flags, opt))
}

func main() {
	mods, _ := filepath.Glob("/mod/*.ko") // named in the order to load them
	for _, m := range mods {
		f, err := os.Open(m)
		must(m, err)
		_, _, e := syscall.Syscall(313, f.Fd(), uintptr(unsafe.Pointer(&[]byte{0}[0])), 0) // finit_module
		if e != 0 && e != syscall.EEXIST {
			must(m, e)
		}
		f.Close()
	}
	const v9 = "trans=virtio,version=9p2000.L,msize=262144,cache=loose"
	mount("root", "/new", "tmpfs", "mode=755", 0)
	mount("store", "/new/gnu/store", "9p", v9, syscall.MS_RDONLY)
	mount("t", "/new/t", "9p", v9, syscall.MS_RDONLY)
	mount("proc", "/new/proc", "proc", "", 0)
	mount("sys", "/new/sys", "sysfs", "", 0)
	mount("dev", "/new/dev", "devtmpfs", "", 0)
	mount("pts", "/new/dev/pts", "devpts", "", 0)
	mount("run", "/new/run", "tmpfs", "mode=755", 0)
	mount("tmp", "/new/tmp", "tmpfs", "mode=1777", 0)
	must("chdir", os.Chdir("/new"))
	must("move", syscall.Mount(".", "/", "", syscall.MS_MOVE, ""))
	must("chroot", syscall.Chroot("."))
	os.Chdir("/")
	c := exec.Command("/t/bash", "/t/inside.sh")
	c.Stdout, c.Stderr = os.Stdout, os.Stdout
	fmt.Println("vminit: script ended:", c.Run())
	syscall.Sync()
	syscall.Reboot(syscall.LINUX_REBOOT_CMD_POWER_OFF)
}
