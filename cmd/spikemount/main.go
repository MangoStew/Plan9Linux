// Command spikemount is the step-0 prototype of p9mountd: a root helper
// that creates v9fs mounts for unprivileged users inside their own
// namespaces, and the client that asks for them.
//
//	spikemount serve  [-s sock]                       (as root)
//	spikemount client [-s sock] -m a|b -9 9psock -t /abs/target   (inside rfork)
//
// Method a: the helper builds a detached mount (fsopen/fsmount) and passes
// the mount fd back; the client attaches it with move_mount in its own
// namespace. Method b: the helper enters the caller's mount namespace
// (setns via pidfd, on a thread with unshared fs state) and attaches it
// there itself.
//
// Wire format, client -> helper: "method\x00target" plus one SCM_RIGHTS fd
// (the connected 9P socket). Reply: "ok" or "err <text>", plus the mount
// fd for method a.
package main

import (
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"unsafe"

	"plan9linux/internal/mountapi"
	"plan9linux/srv9p"
)

const defaultSock = "/run/p9mountd-spike.sock"

// Pin the main goroutine to the main thread so no other goroutine ever runs
// on it. Method b leaves its thread inside the caller's mount namespace;
// Go terminates such a thread when its goroutine exits, but it cannot
// terminate the main thread, and /proc/self/ns/* reflects the main thread.
// (Found by the spike: without this, the helper's own namespace changed.)
func init() { runtime.LockOSThread() }

// The helper's own namespaces, recorded before anything can change them.
var initialNS = map[string]string{}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: spikemount serve|client [flags]")
		os.Exit(2)
	}
	fs := flag.NewFlagSet(os.Args[1], flag.ExitOnError)
	sock := fs.String("s", defaultSock, "helper socket")
	switch os.Args[1] {
	case "serve":
		fs.Parse(os.Args[2:])
		serve(*sock)
	case "client":
		method := fs.String("m", "a", "a: fd passing + move_mount by client; b: helper does setns")
		p9 := fs.String("9", "", "unix socket of the 9P server to mount")
		target := fs.String("t", "", "absolute mount point")
		fs.Parse(os.Args[2:])
		if err := client(*sock, *method, *p9, *target); err != nil {
			fmt.Fprintln(os.Stderr, "spikemount:", err)
			os.Exit(1)
		}
	default:
		fmt.Fprintln(os.Stderr, "usage: spikemount serve|client [flags]")
		os.Exit(2)
	}
}

// ---------------- helper (root) ----------------

func serve(sock string) {
	if os.Geteuid() != 0 {
		log.Fatal("serve must run as root")
	}
	for _, ns := range []string{"mnt", "user"} {
		id, err := nsID("self", ns)
		if err != nil {
			log.Fatal(err)
		}
		initialNS[ns] = id
	}
	os.Remove(sock)
	l, err := net.Listen("unix", sock)
	if err != nil {
		log.Fatal(err)
	}
	os.Chmod(sock, 0666) // spike: any user; p9mountd would use a group
	log.Printf("p9mountd spike listening on %s", sock)
	for {
		c, err := l.Accept()
		if err != nil {
			log.Fatal(err)
		}
		go func() {
			defer c.Close()
			uc := c.(*net.UnixConn)
			mfd, err := handle(uc)
			reply := "ok"
			var oob []byte
			if err != nil {
				reply = "err " + err.Error()
				log.Printf("refused: %v", err)
			} else if mfd >= 0 {
				oob = syscall.UnixRights(mfd)
			}
			uc.WriteMsgUnix([]byte(reply), oob, nil)
			if mfd >= 0 {
				syscall.Close(mfd)
			}
		}()
	}
}

func peerCred(c syscall.Conn) (*syscall.Ucred, error) {
	raw, err := c.SyscallConn()
	if err != nil {
		return nil, err
	}
	var cred *syscall.Ucred
	var cerr error
	raw.Control(func(fd uintptr) {
		cred, cerr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	})
	return cred, cerr
}

func nsID(pid, ns string) (string, error) { return os.Readlink("/proc/" + pid + "/ns/" + ns) }

// nsOwnerUID returns the uid that created the user namespace (NS_GET_OWNER_UID).
func nsOwnerUID(path string) (uint32, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	var uid uint32
	const nsGetOwnerUID = 0xb704
	_, _, e := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), nsGetOwnerUID, uintptr(unsafe.Pointer(&uid)))
	if e != 0 {
		return 0, e
	}
	return uid, nil
}

func pidfdAlive(pidfd int) bool {
	const sysPidfdSendSignal = 424
	_, _, e := syscall.Syscall6(sysPidfdSendSignal, uintptr(pidfd), 0, 0, 0, 0, 0)
	return e == 0
}

// handle enforces the policy and performs the mount. It returns a mount fd
// to pass back (method a) or -1 (method b).
func handle(uc *net.UnixConn) (int, error) {
	cred, err := peerCred(uc)
	if err != nil {
		return -1, err
	}
	buf, oob := make([]byte, 4096), make([]byte, syscall.CmsgSpace(4*4))
	n, oobn, _, _, err := uc.ReadMsgUnix(buf, oob)
	if err != nil {
		return -1, err
	}
	var fds []int
	if msgs, err := syscall.ParseSocketControlMessage(oob[:oobn]); err == nil && len(msgs) == 1 {
		fds, _ = syscall.ParseUnixRights(&msgs[0])
	}
	defer func() {
		for _, fd := range fds {
			syscall.Close(fd)
		}
	}()
	if len(fds) != 1 {
		return -1, errors.New("expected exactly one fd (the 9P connection)")
	}
	p9fd := fds[0]
	method, target, _ := strings.Cut(string(buf[:n]), "\x00")
	log.Printf("request from pid %d uid %d: method %s target %q", cred.Pid, cred.Uid, method, target)

	// --- policy: who is asking? ---
	if cred.Uid == 0 {
		return -1, errors.New("root does not need this helper")
	}
	pidfd, err := mountapi.PidfdOpen(int(cred.Pid)) // pin the process first
	if err != nil {
		return -1, err
	}
	defer syscall.Close(pidfd)
	pid := strconv.Itoa(int(cred.Pid))
	for _, ns := range []string{"mnt", "user"} {
		theirs, err := nsID(pid, ns)
		if err != nil {
			return -1, fmt.Errorf("reading %s namespace: %v", ns, err)
		}
		if theirs == initialNS[ns] {
			return -1, fmt.Errorf("caller is in the initial %s namespace; run it under rfork", ns)
		}
	}
	owner, err := nsOwnerUID("/proc/" + pid + "/ns/user")
	if err != nil {
		return -1, fmt.Errorf("NS_GET_OWNER_UID: %v", err)
	}
	if owner != cred.Uid {
		return -1, fmt.Errorf("caller's user namespace is owned by uid %d, not %d", owner, cred.Uid)
	}
	if !pidfdAlive(pidfd) { // /proc reads above referred to the pinned process
		return -1, errors.New("caller exited")
	}

	// --- policy: what is being mounted? ---
	var st syscall.Stat_t
	if err := syscall.Fstat(p9fd, &st); err != nil || st.Mode&syscall.S_IFMT != syscall.S_IFSOCK {
		return -1, errors.New("9P fd is not a socket")
	}
	srvCred, err := syscall.GetsockoptUcred(p9fd, syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	if err != nil {
		return -1, fmt.Errorf("9P socket has no peer credentials (not a unix socket?): %v", err)
	}
	if srvCred.Uid != cred.Uid {
		return -1, fmt.Errorf("9P server runs as uid %d, caller is uid %d", srvCred.Uid, cred.Uid)
	}
	exe, _ := os.Readlink(fmt.Sprintf("/proc/%d/exe", srvCred.Pid))
	log.Printf("9P server: pid %d %s (p9mountd will require this to be p9d)", srvCred.Pid, exe)

	if method == "b" && !filepath.IsAbs(target) {
		return -1, errors.New("target must be absolute")
	}

	mfd, err := makeMount(p9fd, cred)
	if err != nil {
		return -1, err
	}
	switch method {
	case "a":
		return mfd, nil
	case "b":
		defer syscall.Close(mfd)
		return -1, attachInNamespace(pidfd, mfd, target)
	}
	syscall.Close(mfd)
	return -1, fmt.Errorf("unknown method %q", method)
}

func makeMount(p9fd int, cred *syscall.Ucred) (int, error) {
	fsfd, err := mountapi.Fsopen("9p")
	if err != nil {
		return -1, err
	}
	defer syscall.Close(fsfd)
	uname := strconv.Itoa(int(cred.Uid))
	if u, err := user.LookupId(uname); err == nil {
		uname = u.Username
	}
	fd := strconv.Itoa(p9fd)
	for _, kv := range [][2]string{
		{"trans", "fd"}, {"rfdno", fd}, {"wfdno", fd},
		{"version", "9p2000"}, {"uname", uname}, {"aname", srv9p.KernelAname},
		{"dfltuid", strconv.Itoa(int(cred.Uid))}, {"dfltgid", strconv.Itoa(int(cred.Gid))},
	} {
		if err := mountapi.FsconfigString(fsfd, kv[0], kv[1]); err != nil {
			return -1, err
		}
	}
	if err := mountapi.FsconfigCreate(fsfd); err != nil {
		return -1, err
	}
	return mountapi.Fsmount(fsfd, mountapi.MOUNT_ATTR_NOSUID|mountapi.MOUNT_ATTR_NODEV)
}

// attachInNamespace runs on a dedicated OS thread: unshare(CLONE_FS) lets
// this one thread setns into another mount namespace (Go threads share fs
// state otherwise, which makes setns(CLONE_NEWNS) fail with EINVAL). The
// thread is left locked so Go discards it afterwards.
func attachInNamespace(pidfd, mfd int, target string) error {
	errc := make(chan error, 1)
	go func() {
		runtime.LockOSThread() // never unlocked: thread dies with goroutine
		if err := syscall.Unshare(syscall.CLONE_FS); err != nil {
			errc <- fmt.Errorf("unshare(CLONE_FS): %w", err)
			return
		}
		if err := mountapi.Setns(pidfd, syscall.CLONE_NEWNS); err != nil {
			errc <- err
			return
		}
		errc <- mountapi.MoveMount(mfd, target)
	}()
	return <-errc
}

// ---------------- client ----------------

func client(sock, method, p9, target string) error {
	if p9 == "" || target == "" {
		return errors.New("need -9 socket and -t target")
	}
	target, err := filepath.Abs(target)
	if err != nil {
		return err
	}
	p9c, err := net.Dial("unix", p9)
	if err != nil {
		return err
	}
	f, err := p9c.(*net.UnixConn).File() // dup'd fd to hand over
	p9c.Close()
	if err != nil {
		return err
	}
	defer f.Close()

	hc, err := net.Dial("unix", sock)
	if err != nil {
		return fmt.Errorf("helper: %w", err)
	}
	defer hc.Close()
	uc := hc.(*net.UnixConn)
	if _, _, err := uc.WriteMsgUnix([]byte(method+"\x00"+target), syscall.UnixRights(int(f.Fd())), nil); err != nil {
		return err
	}
	buf, oob := make([]byte, 4096), make([]byte, syscall.CmsgSpace(4))
	n, oobn, _, _, err := uc.ReadMsgUnix(buf, oob)
	if err != nil {
		return err
	}
	if reply := string(buf[:n]); reply != "ok" {
		return errors.New(strings.TrimPrefix(reply, "err "))
	}
	if method != "a" {
		return nil
	}
	msgs, err := syscall.ParseSocketControlMessage(oob[:oobn])
	if err != nil || len(msgs) != 1 {
		return errors.New("helper sent no mount fd")
	}
	fds, err := syscall.ParseUnixRights(&msgs[0])
	if err != nil || len(fds) != 1 {
		return errors.New("helper sent no mount fd")
	}
	defer syscall.Close(fds[0])
	return mountapi.MoveMount(fds[0], target)
}
