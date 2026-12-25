// Command vnet [cmd ...]: run cmd, or a shell, with its TCP connections and name
// lookups made by the /net of this namespace, which may be another machine's
// (import). For programs that know nothing of /net. A prototype.
//
// cmd gets a network namespace of its own, where every address is routed to
// lo, and nftables redirects each TCP connection to us. So it is the kernel
// that speaks TCP with cmd; we ask it where the connection was to go, dial
// that by /net's files and pass the bytes. DNS is a small server of ours on
// 127.0.0.1, which asks /net/dns. Three processes:
//
//	vnet        waits for cmd
//	  net       owns the namespace (in a user namespace of its own, for the
//	            rights to set it up): the redirection, DNS
//	  in        joins it, hides what would answer lookups from here, is cmd
//
// Missing: UDP but for DNS (so QUIC: programs fall back on TCP), IPv6, ICMP. A
// connection seems made before the far one is: if that fails it is reset.
// Unix sockets are not the network: a program can still ask another one here
// (a browser that runs already, say) to connect for it.
package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

const (
	vnetEnv    = "P9VNET"
	vnetPort   = 7
	vnetAddr   = "10.9.0.2"   // cmd's own, for programs that look whether there is a network
	nsLog      = "/.p9ns/log" // rfork makes it
	capNetBind = 10
	capNetAdm  = 12
	capSysAdm  = 21
)

func main() {
	run := vnetCmd
	if st := os.Getenv(vnetEnv); st != "" {
		run = func(args []string) error { return vnetStage(st, args) }
	}
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "vnet:", err)
		os.Exit(1)
	}
}

func vnetCmd(args []string) error {
	if _, err := os.Stat(nsLog); err != nil {
		return errors.New("not in an rfork namespace")
	}
	if _, err := os.Stat("/net/tcp/clone"); err != nil {
		return errors.New("no /net here: import or mount one first")
	}
	if len(args) == 0 {
		if args = []string{os.Getenv("SHELL")}; args[0] == "" {
			args[0] = "sh"
		}
	}
	uid, gid := os.Getuid(), os.Getgid()
	h := exec.Command("/proc/self/exe")
	h.Env = append(os.Environ(), vnetEnv+"=net")
	h.Stderr = os.Stderr
	h.SysProcAttr = &syscall.SysProcAttr{
		Cloneflags:  syscall.CLONE_NEWUSER | syscall.CLONE_NEWNET,
		UidMappings: []syscall.SysProcIDMap{{ContainerID: uid, HostID: uid, Size: 1}},
		GidMappings: []syscall.SysProcIDMap{{ContainerID: gid, HostID: gid, Size: 1}},
		AmbientCaps: []uintptr{capNetAdm, capNetBind},
		Setpgid:     true, // a ctrl-C is cmd's
	}
	stay, err := h.StdinPipe() // it ends with us
	if err != nil {
		return err
	}
	defer stay.Close()
	ready, err := h.StdoutPipe()
	if err != nil {
		return err
	}
	if err := h.Start(); err != nil {
		return err
	}
	if _, err := io.ReadFull(ready, make([]byte, 1)); err != nil {
		h.Wait()
		return errors.New("no network namespace")
	}

	runtime.LockOSThread() // never unlocked: this thread is in the other namespace
	nsf, err := os.Open(fmt.Sprintf("/proc/%d/ns/net", h.Process.Pid))
	if err != nil {
		return err
	}
	if _, _, e := syscall.RawSyscall(sysSetns, nsf.Fd(), syscall.CLONE_NEWNET, 0); e != 0 {
		return fmt.Errorf("setns: %w", e)
	}
	nsf.Close()
	cmd := exec.Command("/proc/self/exe", args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.Env = append(os.Environ(), vnetEnv+"=in")
	cmd.SysProcAttr = &syscall.SysProcAttr{Cloneflags: syscall.CLONE_NEWNS, AmbientCaps: []uintptr{capSysAdm}}
	signal.Ignore(syscall.SIGINT, syscall.SIGQUIT)
	if err := cmd.Start(); err != nil {
		return err
	}
	err = cmd.Wait()
	if ee, ok := err.(*exec.ExitError); ok {
		stay.Close()
		os.Exit(ee.ExitCode())
	}
	return err
}

const sysSetns = 308 // x86_64

// vnetStage is what the other two processes do.
func vnetStage(stage string, args []string) error {
	os.Unsetenv(vnetEnv)
	if stage == "in" {
		return vnetIn(args)
	}
	return vnetNet()
}

func vnetIn(args []string) error {
	signal.Reset()
	if err := syscall.Mount("", "/", "", syscall.MS_REC|syscall.MS_PRIVATE, ""); err != nil {
		return err
	}
	// daemons that libc asks first, and that would look names up from here
	for _, d := range []string{"/var/run/nscd", "/run/nscd", "/run/systemd/resolve"} {
		if fi, err := os.Stat(d); err == nil && fi.IsDir() {
			if err := syscall.Mount("none", d, "tmpfs", 0, "mode=0755"); err != nil {
				return fmt.Errorf("%s: %w", d, err)
			}
		}
	}
	f, err := os.CreateTemp("", "p9resolv.")
	if err != nil {
		return err
	}
	f.WriteString("nameserver 127.0.0.1\n")
	f.Chmod(0444)
	f.Close()
	err = syscall.Mount(f.Name(), "/etc/resolv.conf", "", syscall.MS_BIND, "")
	os.Remove(f.Name())
	if err != nil {
		return fmt.Errorf("/etc/resolv.conf: %w", err)
	}
	path, err := exec.LookPath(args[0])
	if err != nil {
		return err
	}
	return syscall.Exec(path, args, os.Environ())
}

func vnetNet() error {
	if err := vnetSetup(); err != nil {
		return err
	}
	l, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", vnetPort))
	if err != nil {
		return err
	}
	u, err := net.ListenPacket("udp4", "127.0.0.1:53")
	if err != nil {
		return err
	}
	go vnetDNS(u)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				time.Sleep(100 * time.Millisecond)
				continue
			}
			go vnetCall(c.(*net.TCPConn))
		}
	}()
	os.Stdout.Write([]byte{1})
	io.Copy(io.Discard, os.Stdin) // until vnet goes
	return nil
}

// ---- connections ----

// origDst is where a redirected connection was to go, as /net has it.
func origDst(c *net.TCPConn) (string, error) {
	r, err := c.SyscallConn()
	if err != nil {
		return "", err
	}
	var a [16]byte // sockaddr_in
	size := uint32(len(a))
	var e syscall.Errno
	r.Control(func(fd uintptr) {
		const soOriginalDst = 80
		_, _, e = syscall.Syscall6(syscall.SYS_GETSOCKOPT, fd, syscall.IPPROTO_IP, soOriginalDst,
			uintptr(unsafe.Pointer(&a)), uintptr(unsafe.Pointer(&size)), 0)
	})
	if e != 0 {
		return "", e
	}
	return fmt.Sprintf("%s!%d", net.IP(a[4:8]), binary.BigEndian.Uint16(a[2:])), nil
}

// call is a connection by the files of /net. Its data is open twice: Linux
// doesn't read and write one open file at the same time.
type call struct{ ctl, r, w *os.File }

func (k *call) close() {
	for _, f := range []*os.File{k.r, k.w, k.ctl} {
		if f != nil {
			f.Close()
		}
	}
}

func netDial(addr string) (*call, error) {
	ctl, err := os.OpenFile("/net/tcp/clone", os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	k := &call{ctl: ctl}
	b := make([]byte, 32)
	n, err := ctl.Read(b)
	if err == nil {
		_, err = ctl.WriteString("connect " + addr)
	}
	data := "/net/tcp/" + strings.TrimSpace(string(b[:n])) + "/data"
	if err == nil {
		k.w, err = os.OpenFile(data, os.O_WRONLY, 0)
	}
	if err == nil {
		k.r, err = os.OpenFile(data, os.O_RDONLY, 0)
	}
	if err != nil {
		k.close()
		return nil, err
	}
	return k, nil
}

func vnetCall(c *net.TCPConn) {
	defer c.Close()
	addr, err := origDst(c)
	if err != nil {
		return
	}
	k, err := netDial(addr)
	if err != nil {
		c.SetLinger(0) // a reset: the nearest to "refused" there is by now
		return
	}
	defer k.close()
	down := make(chan bool)
	go func() {
		pass(c, farRead{k.r})
		c.CloseWrite()
		close(down)
	}()
	pass(k.w, c)
	// cmd is done writing. /net can't say so to the far end; what still
	// comes is passed on for a while, as cmd may only have closed that half
	select {
	case <-down:
	case <-time.After(30 * time.Second):
	}
	k.ctl.WriteString("hangup") // ends the read
	<-down
}

// farRead reads a data file far beyond any end the kernel may think it has.
// Before Linux 7.3.7 a read below that end stays in the kernel when the answer
// is small, and a large write moves the end (srv9p/v9fs.go; from 7.3.7 on p9d
// sees to it). Where a stream is read doesn't matter to /net.
type farRead struct{ f *os.File }

func (r farRead) Read(p []byte) (int, error) {
	for {
		n, err := syscall.Pread(int(r.f.Fd()), p, 1<<40)
		if err != syscall.EINTR {
			return max(n, 0), err
		}
	}
}

// pass copies in large blocks: they are what /net reads ahead for.
func pass(to io.Writer, from io.Reader) {
	b := make([]byte, 128<<10)
	for {
		n, err := from.Read(b)
		if n > 0 {
			if _, err := to.Write(b[:n]); err != nil {
				return
			}
		}
		if err != nil || n == 0 {
			return
		}
	}
}

// ---- names ----

func vnetDNS(u net.PacketConn) {
	for {
		b := make([]byte, 1500)
		n, from, err := u.ReadFrom(b)
		if err != nil {
			time.Sleep(100 * time.Millisecond)
			continue
		}
		go func() {
			if a := dnsAnswer(b[:n], netLookup); a != nil {
				u.WriteTo(a, from)
			}
		}()
	}
}

// netLookup is name's IPv4 addresses by /net/dns.
func netLookup(name string) ([]net.IP, error) {
	f, err := os.OpenFile("/net/dns", os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if _, err := f.WriteString(name + " ip"); err != nil {
		return nil, err
	}
	var ips []net.IP
	b := make([]byte, 1024)
	for len(ips) < 16 {
		n, err := f.Read(b)
		if n == 0 || err != nil {
			break
		}
		if w := strings.Fields(string(b[:n])); len(w) == 3 {
			if ip := net.ParseIP(w[2]).To4(); ip != nil {
				ips = append(ips, ip)
			}
		}
	}
	return ips, nil
}

// dnsAnswer answers the question q, nil if it isn't one. Only IPv4 addresses
// are to be had; of other types there are none, which is no error.
func dnsAnswer(q []byte, lookup func(string) ([]net.IP, error)) []byte {
	if len(q) < 12 || q[2]&0xf8 != 0 || binary.BigEndian.Uint16(q[4:]) != 1 {
		return nil
	}
	i, labels := 12, []string{}
	for {
		if i >= len(q) || q[i] > 63 || i+1+int(q[i]) > len(q) {
			return nil
		}
		n := int(q[i])
		if i++; n == 0 {
			break
		}
		l := string(q[i : i+n])
		if strings.ContainsFunc(l, func(r rune) bool { return r <= ' ' || r == '.' || r > '~' }) {
			return nil
		}
		labels, i = append(labels, l), i+n
	}
	if i+4 > len(q) {
		return nil
	}
	typ, end := binary.BigEndian.Uint16(q[i:]), i+4
	var ips []net.IP
	code := byte(0)
	if typ == 1 {
		var err error
		if ips, err = lookup(strings.Join(labels, ".")); err != nil {
			code = 2 // SERVFAIL
			if errors.Is(err, os.ErrNotExist) {
				code = 3 // no such name
			}
		}
	}
	a := bytes.Clone(q[:end])
	a[2], a[3] = 0x80|q[2]&1, 0x80|code // an answer; recursion is available
	binary.BigEndian.PutUint16(a[6:], uint16(len(ips)))
	clear(a[8:12])
	for _, ip := range ips {
		a = append(a, 0xc0, 12, 0, 1, 0, 1, 0, 0, 0, 60, 0, 4) // the name above, A, IN, 60 s
		a = append(a, ip.To4()...)
	}
	return a
}

// ---- the namespace ----

func vnetSetup() error {
	s, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_DGRAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer syscall.Close(s)
	ioctl := func(what string, req uintptr, arg []byte) error {
		if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, uintptr(s), req, uintptr(unsafe.Pointer(&arg[0]))); e != 0 {
			return fmt.Errorf("%s: %w", what, e)
		}
		return nil
	}
	ifreq := func(name string, v []byte) []byte {
		b := make([]byte, 40)
		copy(b[:15], name)
		copy(b[16:], v)
		return b
	}
	in := func(ip string) []byte { // sockaddr_in
		b := make([]byte, 16)
		binary.NativeEndian.PutUint16(b, syscall.AF_INET)
		copy(b[4:], net.ParseIP(ip).To4())
		return b
	}
	up := binary.NativeEndian.AppendUint16(nil, syscall.IFF_UP|syscall.IFF_RUNNING)
	if err := ioctl("lo up", syscall.SIOCSIFFLAGS, ifreq("lo", up)); err != nil {
		return err
	}
	if err := ioctl("address", syscall.SIOCSIFADDR, ifreq("lo:1", in(vnetAddr))); err != nil {
		return err
	}
	dev := []byte("lo\x00")
	rt := struct { // struct rtentry
		_               uint64
		dst, gate, mask [16]byte
		flags           uint16
		_               [22]byte
		metric          int16
		dev             *byte
		mtu, window     uint64
		irtt            uint16
	}{flags: 1 /* RTF_UP */, dev: &dev[0]}
	copy(rt.dst[:], in("0.0.0.0"))
	copy(rt.mask[:], in("0.0.0.0"))
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, uintptr(s), syscall.SIOCADDRT, uintptr(unsafe.Pointer(&rt))); e != 0 {
		return fmt.Errorf("route: %w", e)
	}
	runtime.KeepAlive(dev)
	if err := vnetRedirect(vnetPort); err != nil {
		return fmt.Errorf("nftables: %w", err)
	}
	return nil
}

func attr(typ uint16, data ...[]byte) []byte {
	b := make([]byte, 4)
	for _, d := range data {
		b = append(b, d...)
	}
	binary.NativeEndian.PutUint16(b, uint16(len(b)))
	binary.NativeEndian.PutUint16(b[2:], typ)
	for len(b)%4 != 0 {
		b = append(b, 0)
	}
	return b
}
func nest(typ uint16, data ...[]byte) []byte { return attr(typ|syscall.NLA_F_NESTED, data...) }
func be32(v uint32) []byte                   { return binary.BigEndian.AppendUint32(nil, v) }
func cstr(s string) []byte                   { return append([]byte(s), 0) }

// vnetRedirect is
//
//	nft 'table ip p9 { chain out { type nat hook output priority -100;
//		meta l4proto tcp @nh,128,8 != 127 redirect to :port; } }'
func vnetRedirect(port uint16) error {
	expr := func(name string, data ...[]byte) []byte {
		return nest(1, attr(1, cstr(name)), nest(2, data...))
	}
	reg := func(typ uint16) []byte { return attr(typ, be32(1)) }
	value := func(typ uint16, v ...byte) []byte { return nest(typ, attr(1, v)) }
	table, chain := cstr("p9"), cstr("out")
	msgs := []struct {
		typ, flags uint16
		fam        byte
		res        uint16
		body       []byte
	}{
		{0x10, 0, 0, 10, nil}, // the batch begins
		{10<<8 | 0, syscall.NLM_F_CREATE | syscall.NLM_F_ACK, 2, 0, attr(1, table)},
		{10<<8 | 3, syscall.NLM_F_CREATE | syscall.NLM_F_ACK, 2, 0, bytes.Join([][]byte{attr(1, table), attr(3, chain),
			nest(4, attr(1, be32(3)), attr(2, be32(0xffffffff-99))), attr(7, cstr("nat"))}, nil)},
		{10<<8 | 6, syscall.NLM_F_CREATE | syscall.NLM_F_APPEND | syscall.NLM_F_ACK, 2, 0, bytes.Join([][]byte{
			attr(1, table), attr(2, chain), nest(4,
				expr("meta", reg(1), attr(2, be32(16))),
				expr("cmp", reg(1), attr(2, be32(0)), value(3, syscall.IPPROTO_TCP)),
				expr("payload", reg(1), attr(2, be32(1)), attr(3, be32(16)), attr(4, be32(1))),
				expr("cmp", reg(1), attr(2, be32(1)), value(3, 127)),
				expr("immediate", reg(1), value(2, byte(port>>8), byte(port))),
				expr("redir", reg(1)))}, nil)},
		{0x11, 0, 0, 10, nil},
	}
	var out []byte
	acks := 0
	for i, m := range msgs {
		b := make([]byte, 20, 20+len(m.body))
		binary.NativeEndian.PutUint32(b, uint32(20+len(m.body)))
		binary.NativeEndian.PutUint16(b[4:], m.typ)
		binary.NativeEndian.PutUint16(b[6:], syscall.NLM_F_REQUEST|m.flags)
		binary.NativeEndian.PutUint32(b[8:], uint32(i+1))
		b[16] = m.fam
		binary.BigEndian.PutUint16(b[18:], m.res)
		out = append(append(out, b...), m.body...)
		if m.flags&syscall.NLM_F_ACK != 0 {
			acks++
		}
	}
	s, err := syscall.Socket(syscall.AF_NETLINK, syscall.SOCK_RAW|syscall.SOCK_CLOEXEC, syscall.NETLINK_NETFILTER)
	if err != nil {
		return err
	}
	defer syscall.Close(s)
	syscall.SetsockoptTimeval(s, syscall.SOL_SOCKET, syscall.SO_RCVTIMEO, &syscall.Timeval{Sec: 5})
	if err := syscall.Sendto(s, out, 0, &syscall.SockaddrNetlink{Family: syscall.AF_NETLINK}); err != nil {
		return err
	}
	for b := make([]byte, 65536); acks > 0; {
		n, _, err := syscall.Recvfrom(s, b, 0)
		if err != nil {
			return err
		}
		ms, err := syscall.ParseNetlinkMessage(b[:n])
		if err != nil {
			return err
		}
		for _, m := range ms {
			if m.Header.Type != syscall.NLMSG_ERROR || len(m.Data) < 4 {
				continue
			}
			if e := int32(binary.NativeEndian.Uint32(m.Data)); e != 0 {
				return fmt.Errorf("message %d: %w", m.Header.Seq, syscall.Errno(-e))
			}
			acks--
		}
	}
	return nil
}
