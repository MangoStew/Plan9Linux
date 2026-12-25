// Command p9mountd creates Linux 9p (v9fs) mounts for unprivileged users
// inside their own namespaces. It runs as root; the kernel refuses 9p
// mounts in user namespaces, and this daemon is the narrow exception.
//
// Request (fdmsg): {"label": "...", "spec": "..."} plus one fd, a unix
// socket connected to a p9d server. Reply: {} plus a detached mount fd
// (fsmount) that the caller attaches with move_mount; or {"err": "..."}.
// The daemon never enters a caller's namespace (see doc/RESULTS.org).
//
// Policy (every condition must hold):
//   - the caller is not root; it is in a mount and user namespace other than
//     the daemon's own (recorded at startup), and its user namespace was
//     created by the caller's uid (NS_GET_OWNER_UID); the caller is pinned
//     with a pidfd while this is checked. Or it is p9view, setuid root, in a
//     mount namespace that it made (9p/p9view/p9view.c): it mounts on /wm only;
//   - the fd is a unix socket whose peer runs as the caller's uid and
//     executes a trusted p9d binary: by default named p9d, owned by root,
//     not writable by group/other, in root-owned directories that are not
//     group/other writable unless sticky (e.g. /gnu/store); or one of the
//     paths given with -p9d (development);
//   - the mount is nosuid,nodev, version=9p2000, aname "v9fs[!spec]" (which
//     tells the server it is talking to the kernel).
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
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"plan9linux/9p/internal/fdmsg"
	"plan9linux/9p/internal/mountapi"
	"plan9linux/9p/srv9p"
	"plan9linux/9p/usage"
)

func init() { runtime.LockOSThread() } // keep the main thread's namespaces untouched

type request struct {
	Label string `json:"label"`
	Spec  string `json:"spec"`
}

var (
	initialNS = map[string]string{}
	allowExe  []string // -p9d paths, re-checked per request so rebuilds work
	safeText  = regexp.MustCompile(`^[A-Za-z0-9._/!:+=@-]*$`)
)

const help = `usage: p9mountd [flags]

Make 9P mounts for users, in namespaces of their own (p9 rfork). It runs as
root, as a service.
`

func main() {
	sock := flag.String("s", "/run/p9mountd.sock", "socket path")
	group := flag.String("group", "", "group allowed to use the socket (default: everyone)")
	p9d := flag.String("p9d", "", "comma-separated p9d paths to trust instead of the strict ownership rule (development only)")
	share := flag.Bool("share", false, "first make all mounts shared, as systemd does: else one made in a window (sudo mount) is seen only there")
	usage.Parse(help)
	if os.Geteuid() != 0 {
		log.Fatal("p9mountd must run as root")
	}
	for _, ns := range []string{"mnt", "user"} {
		id, err := os.Readlink("/proc/self/ns/" + ns)
		if err != nil {
			log.Fatal(err)
		}
		initialNS[ns] = id
	}
	if *p9d != "" {
		for _, p := range strings.Split(*p9d, ",") {
			if _, err := os.Stat(p); err != nil {
				log.Fatalf("-p9d %s: %v", p, err)
			}
			allowExe = append(allowExe, p)
			log.Printf("WARNING: trusting whatever binary is at %s as p9d (development mode)", p)
		}
	}

	if *share {
		if err := syscall.Mount("", "/", "", syscall.MS_REC|syscall.MS_SHARED, ""); err != nil {
			log.Printf("-share: %v", err)
		}
	}

	os.Remove(*sock)
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: *sock, Net: "unix"})
	if err != nil {
		log.Fatal(err)
	}
	mode := os.FileMode(0666)
	if *group != "" {
		g, err := user.LookupGroup(*group)
		if err != nil {
			log.Fatal(err)
		}
		gid, _ := strconv.Atoi(g.Gid)
		if err := os.Chown(*sock, 0, gid); err != nil {
			log.Fatal(err)
		}
		mode = 0660
	}
	if err := os.Chmod(*sock, mode); err != nil {
		log.Fatal(err)
	}
	log.Printf("listening on %s (mode %o)", *sock, mode)
	for {
		c, err := l.AcceptUnix()
		if err != nil {
			if !srv9p.AcceptAgain(err) {
				log.Fatal(err)
			}
			continue
		}
		go serve(c)
	}
}

func serve(c *net.UnixConn) {
	defer c.Close()
	var req request
	c.SetReadDeadline(time.Now().Add(5 * time.Second)) // nobody may hold fds of ours for nothing
	fds, err := fdmsg.Recv(c, &req)
	if err != nil {
		log.Printf("bad request: %v", err)
		return
	}
	defer fdmsg.Close(fds)
	mfd, err := handle(c, &req, fds)
	if err != nil {
		log.Printf("refused: %v", err)
		fdmsg.Send(c, fdmsg.Reply{Err: err.Error()})
		return
	}
	defer syscall.Close(mfd)
	fdmsg.Send(c, fdmsg.Reply{}, mfd)
}

func handle(c *net.UnixConn, req *request, fds []int) (int, error) {
	cred, err := fdmsg.PeerCred(c)
	if err != nil {
		return -1, err
	}
	if len(fds) != 1 {
		return -1, errors.New("expected exactly one fd (the 9P connection)")
	}
	if len(req.Label) > 128 || len(req.Spec) > 128 || !safeText.MatchString(req.Label) || !safeText.MatchString(req.Spec) {
		return -1, errors.New("label/spec: at most 128 characters of [A-Za-z0-9._/!:+=@-]")
	}
	if err := checkCaller(cred); err != nil {
		return -1, err
	}
	srv, err := checkServer(fds[0], cred.Uid)
	if err != nil {
		return -1, err
	}
	mfd, err := makeMount(fds[0], cred, req)
	if err != nil {
		return -1, err
	}
	log.Printf("pid %d uid %d: mount %q spec %q from %s", cred.Pid, cred.Uid, req.Label, req.Spec, srv)
	return mfd, nil
}

func checkCaller(cred *syscall.Ucred) error {
	if cred.Uid == 0 {
		return errors.New("root does not need p9mountd")
	}
	pidfd, err := mountapi.PidfdOpen(int(cred.Pid)) // pin before reading /proc
	if err != nil {
		return err
	}
	defer syscall.Close(pidfd)
	pid := strconv.Itoa(int(cred.Pid))
	view := false
	for _, ns := range []string{"mnt", "user"} {
		id, err := os.Readlink("/proc/" + pid + "/ns/" + ns)
		if err != nil {
			return fmt.Errorf("reading %s namespace: %v", ns, err)
		}
		if ns == "user" && id == initialNS[ns] && isView(pid) {
			view = true
			continue
		}
		if id == initialNS[ns] {
			return fmt.Errorf("caller is in the initial %s namespace; run it under rfork", ns)
		}
	}
	owner, err := nsOwnerUID("/proc/" + pid + "/ns/user")
	if err != nil {
		return fmt.Errorf("NS_GET_OWNER_UID: %v", err)
	}
	if owner != cred.Uid && !view {
		return fmt.Errorf("caller's user namespace is owned by uid %d, not %d", owner, cred.Uid)
	}
	const sysPidfdSendSignal = 424
	if _, _, e := syscall.Syscall6(sysPidfdSendSignal, uintptr(pidfd), 0, 0, 0, 0, 0); e != 0 {
		return errors.New("caller exited")
	}
	return nil
}

// isView: pid is setuid root, as p9view is until it has its mount: its saved
// uid, the third, is 0. A user's own process can't have that.
func isView(pid string) bool {
	b, _ := os.ReadFile("/proc/" + pid + "/status")
	for _, l := range strings.Split(string(b), "\n") {
		if f := strings.Fields(l); len(f) == 5 && f[0] == "Uid:" {
			return f[3] == "0"
		}
	}
	return false
}

func nsOwnerUID(path string) (uint32, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	var uid uint32
	const nsGetOwnerUID = 0xb704
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), nsGetOwnerUID, uintptr(unsafe.Pointer(&uid))); e != 0 {
		return 0, e
	}
	return uid, nil
}

// checkServer verifies the 9P socket's peer and returns its executable path.
func checkServer(fd int, uid uint32) (string, error) {
	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil || st.Mode&syscall.S_IFMT != syscall.S_IFSOCK {
		return "", errors.New("9P fd is not a socket")
	}
	peer, err := syscall.GetsockoptUcred(fd, syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	if err != nil {
		return "", fmt.Errorf("9P socket has no peer credentials: %v", err)
	}
	if peer.Uid != uid {
		return "", fmt.Errorf("9P server runs as uid %d, caller is uid %d", peer.Uid, uid)
	}
	exePath := fmt.Sprintf("/proc/%d/exe", peer.Pid)
	exe, err := os.Open(exePath) // the executable itself, even if renamed
	if err != nil {
		return "", err
	}
	defer exe.Close()
	var est syscall.Stat_t
	if err := syscall.Fstat(int(exe.Fd()), &est); err != nil {
		return "", err
	}
	name, _ := os.Readlink(exePath)
	if len(allowExe) > 0 {
		for _, p := range allowExe {
			var a syscall.Stat_t
			if syscall.Stat(p, &a) == nil && a.Dev == est.Dev && a.Ino == est.Ino {
				return name, nil
			}
		}
		return "", fmt.Errorf("9P server %s is not a trusted p9d", name)
	}
	if filepath.Base(name) != "p9d" {
		return "", fmt.Errorf("9P server %s is not p9d", name)
	}
	if est.Uid != 0 || est.Mode&0o022 != 0 {
		return "", fmt.Errorf("p9d binary %s must be owned by root and not group/other writable", name)
	}
	for dir := filepath.Dir(name); ; dir = filepath.Dir(dir) {
		var dst syscall.Stat_t
		if err := syscall.Stat(dir, &dst); err != nil {
			return "", err
		}
		sticky := dst.Mode&syscall.S_ISVTX != 0
		if dst.Uid != 0 || (dst.Mode&0o022 != 0 && !sticky) {
			return "", fmt.Errorf("directory %s of p9d must be root-owned and not writable by others", dir)
		}
		if dir == "/" {
			break
		}
	}
	return name, nil
}

func makeMount(p9fd int, cred *syscall.Ucred, req *request) (int, error) {
	fsfd, err := mountapi.Fsopen("9p")
	if err != nil {
		return -1, err
	}
	defer syscall.Close(fsfd)
	uname := strconv.Itoa(int(cred.Uid))
	if u, err := user.LookupId(uname); err == nil {
		uname = u.Username
	}
	aname := srv9p.KernelAname
	if req.Spec != "" {
		aname += "!" + req.Spec
	}
	label := req.Label
	if label == "" {
		label = "p9"
	}
	fd := strconv.Itoa(p9fd)
	for _, kv := range [][2]string{
		{"source", label},
		{"trans", "fd"}, {"rfdno", fd}, {"wfdno", fd},
		{"version", "9p2000"}, {"uname", uname}, {"aname", aname},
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
