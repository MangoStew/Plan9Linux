package ipnet

import (
	"context"
	"encoding/binary"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"plan9linux/9p/client9p"
	"plan9linux/9p/proto"
	"plan9linux/9p/srv9p"
)

func mount(t *testing.T) *client9p.Fid { return mountAs(t, "") }

func mountAs(t *testing.T, aname string) *client9p.Fid {
	t.Helper()
	n := New("/net")
	s := &srv9p.Server{Attach: func(_, _ string) (srv9p.Node, error) { return n.Root(), nil }}
	a, b := net.Pipe()
	go s.ServeConn(a)
	c, err := client9p.Dial(b)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	root, err := c.Attach("glenda", aname)
	if err != nil {
		t.Fatal(err)
	}
	return root
}

var bg = context.Background()

func open(t *testing.T, root *client9p.Fid, path string, mode uint8) *client9p.Fid {
	t.Helper()
	f, err := root.OpenPath(bg, path, mode)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	return f
}

func read(t *testing.T, f *client9p.Fid) string {
	t.Helper()
	b, err := f.ReadAll(bg)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func readOnce(t *testing.T, f *client9p.Fid) string {
	t.Helper()
	buf := make([]byte, 8192)
	n, err := f.ReadAt(bg, buf, 0)
	if err != nil {
		t.Fatal(err)
	}
	return string(buf[:n])
}

func write(t *testing.T, f *client9p.Fid, s string) {
	t.Helper()
	if _, err := f.WriteAt(bg, []byte(s), 0); err != nil {
		t.Fatalf("write %q: %v", s, err)
	}
}

func cat(t *testing.T, root *client9p.Fid, path string) string {
	t.Helper()
	f := open(t, root, path, proto.OREAD)
	defer f.Clunk()
	return read(t, f)
}

// The classic Plan 9 sequence: announce, listen, dial, talk both ways.
func TestTCPDialListen(t *testing.T) {
	root := mount(t)

	actl := open(t, root, "tcp/clone", proto.ORDWR)
	an := read(t, actl)
	write(t, actl, "announce 127.0.0.1!0")
	local := strings.TrimSpace(cat(t, root, "tcp/"+an+"/local"))
	if !strings.HasPrefix(local, "127.0.0.1!") {
		t.Fatalf("local %q", local)
	}
	if st := cat(t, root, "tcp/"+an+"/status"); !strings.HasPrefix(st, "Listen") {
		t.Fatalf("status %q", st)
	}

	type res struct {
		ctl *client9p.Fid
		err error
	}
	lc := make(chan res)
	go func() {
		f, err := root.OpenPath(bg, "tcp/"+an+"/listen", proto.ORDWR) // blocks
		lc <- res{f, err}
	}()

	dctl := open(t, root, "tcp/clone", proto.ORDWR)
	dn := read(t, dctl)
	write(t, dctl, "connect "+local)
	ddata := open(t, root, "tcp/"+dn+"/data", proto.ORDWR)

	r := <-lc
	if r.err != nil {
		t.Fatal(r.err)
	}
	ln := read(t, r.ctl) // the listen fd is the new conversation's ctl
	if ln == an || ln == dn {
		t.Fatalf("listen returned conversation %s", ln)
	}
	ldata := open(t, root, "tcp/"+ln+"/data", proto.ORDWR)

	write(t, ddata, "ping")
	if got := readOnce(t, ldata); got != "ping" {
		t.Fatalf("server read %q", got)
	}
	write(t, ldata, "pong")
	if got := readOnce(t, ddata); got != "pong" {
		t.Fatalf("client read %q", got)
	}
	if rem := cat(t, root, "tcp/"+ln+"/remote"); !strings.HasPrefix(rem, "127.0.0.1!") {
		t.Fatalf("remote %q", rem)
	}
	if st := cat(t, root, "tcp/"+dn+"/status"); !strings.HasPrefix(st, "Established") {
		t.Fatalf("status %q", st)
	}

	// Closing ctl+data hangs up: the other side reads EOF (zero bytes).
	dctl.Clunk()
	ddata.Clunk()
	if got := readOnce(t, ldata); got != "" {
		t.Fatalf("after hangup read %q", got)
	}
	if st := cat(t, root, "tcp/"+dn+"/status"); !strings.HasPrefix(st, "Closed") {
		t.Fatalf("status after close %q", st)
	}
	// A freed conversation is reused by the next clone.
	again := open(t, root, "tcp/clone", proto.ORDWR)
	if n := read(t, again); n != dn {
		t.Fatalf("clone gave %s, want reused %s", n, dn)
	}
}

// Ctrl-C on a process blocked in listen becomes Tflush; it must unblock and
// leave the server usable.
func TestFlushBlockedListen(t *testing.T) {
	root := mount(t)
	ctl := open(t, root, "tcp/clone", proto.ORDWR)
	n := read(t, ctl)
	write(t, ctl, "announce 127.0.0.1!0")
	l, err := root.Walk("tcp/" + n + "/listen")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(bg, 100*time.Millisecond)
	defer cancel()
	if err := l.Open(ctx, proto.ORDWR); err != context.DeadlineExceeded {
		t.Fatalf("listen open: %v", err)
	}
	if got := cat(t, root, "tcp/"+n+"/status"); !strings.HasPrefix(got, "Listen") {
		t.Fatalf("after flush: %q", got)
	}
}

func TestUDPHeaders(t *testing.T) {
	root := mount(t)
	sctl := open(t, root, "udp/clone", proto.ORDWR)
	sn := read(t, sctl)
	write(t, sctl, "headers")
	write(t, sctl, "announce 127.0.0.1!0")
	local := strings.TrimSpace(cat(t, root, "udp/"+sn+"/local"))
	sdata := open(t, root, "udp/"+sn+"/data", proto.ORDWR)

	cctl := open(t, root, "udp/clone", proto.ORDWR)
	cn := read(t, cctl)
	write(t, cctl, "connect "+local)
	cdata := open(t, root, "udp/"+cn+"/data", proto.ORDWR)
	write(t, cdata, "hello")

	pkt := readOnce(t, sdata)
	if len(pkt) != udpHdrSize+5 || pkt[udpHdrSize:] != "hello" {
		t.Fatalf("datagram %q", pkt)
	}
	hdr := []byte(pkt[:udpHdrSize])
	if !net.IP(hdr[:16]).Equal(net.IPv4(127, 0, 0, 1)) {
		t.Fatalf("raddr %v", net.IP(hdr[:16]))
	}
	clocal := strings.TrimSpace(cat(t, root, "udp/"+cn+"/local"))
	if port := binary.BigEndian.Uint16(hdr[48:]); !strings.HasSuffix(clocal, "!"+strconv.Itoa(int(port))) {
		t.Fatalf("rport %d, client local %s", port, clocal)
	}
	write(t, sdata, string(hdr)+"reply") // reply using the received header
	if got := readOnce(t, cdata); got != "reply" {
		t.Fatalf("client got %q", got)
	}
}

func TestCS(t *testing.T) {
	root := mount(t)
	cs := open(t, root, "cs", proto.ORDWR)
	for q, want := range map[string]string{
		"tcp!127.0.0.1!http": "/net/tcp/clone 127.0.0.1!80\n",
		"tcp!*!9fs":          "/net/tcp/clone 564\n",
		"udp!10.0.0.1!53":    "/net/udp/clone 10.0.0.1!53\n",
		"tcp!::1!rcpu":       "/net/tcp/clone ::1!17019\n",
	} {
		write(t, cs, q)
		if got := readOnce(t, cs); got != want {
			t.Errorf("cs %s: got %q want %q", q, got, want)
		}
		if extra := readOnce(t, cs); extra != "" {
			t.Errorf("cs %s: extra answer %q", q, extra)
		}
	}
	write(t, cs, "net!127.0.0.1!53")
	if a, b := readOnce(t, cs), readOnce(t, cs); !strings.Contains(a, "/tcp/") || !strings.Contains(b, "/udp/") {
		t.Errorf("net! gave %q %q", a, b)
	}
	if _, err := cs.WriteAt(bg, []byte("bogus"), 0); err == nil || err.Error() != "cs: can't translate address" {
		t.Errorf("bad query error: %v", err)
	}
}

func TestErrors(t *testing.T) {
	root := mount(t)
	// find a closed port
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()

	ctl := open(t, root, "tcp/clone", proto.ORDWR)
	n := read(t, ctl)
	_, err := ctl.WriteAt(bg, []byte("connect 127.0.0.1!"+strconv.Itoa(port)), 0)
	if err == nil || err.Error() != "connection refused" {
		t.Fatalf("connect to closed port: %v", err)
	}
	if e := cat(t, root, "tcp/"+n+"/err"); e != "connection refused" {
		t.Fatalf("err file %q", e)
	}
	for _, bad := range []string{"frobnicate", "connect example.com!80", "connect 1.2.3.4!notaport"} {
		if _, err := ctl.WriteAt(bg, []byte(bad), 0); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if _, err := root.Walk("tcp/99"); err == nil {
		t.Error("walk to unallocated conversation succeeded")
	}
}

func TestListing(t *testing.T) {
	root := mount(t)
	open(t, root, "tcp/clone", proto.ORDWR) // conversation 0 stays open
	d := open(t, root, "tcp/0", proto.OREAD)
	b, err := d.ReadAll(bg)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for len(b) > 0 {
		sz := int(binary.LittleEndian.Uint16(b)) + 2
		st, err := proto.UnmarshalDir(b[:sz])
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, st.Name)
		b = b[sz:]
	}
	if got := strings.Join(names, " "); got != "ctl data err listen local remote status" {
		t.Fatalf("tcp/0: %s", got)
	}
}

// Linux v9fs turns read(fd, buf, 10) into Tread(off,10), and after a short
// reply of n bytes, Tread(off+n, 10-n) until it gets 0. For kernel mounts
// the server must end that loop so the program sees its short read.
func TestKernelShortReads(t *testing.T) {
	for _, kernel := range []bool{true, false} {
		aname := ""
		if kernel {
			aname = srv9p.KernelAname
		}
		root := mountAs(t, aname)
		ctl := open(t, root, "tcp/clone", proto.ORDWR)
		n := read(t, ctl)
		write(t, ctl, "announce 127.0.0.1!0")
		local := strings.TrimSpace(cat(t, root, "tcp/"+n+"/local"))
		hostport := strings.Replace(local, "!", ":", 1)
		peer, err := net.Dial("tcp", hostport)
		if err != nil {
			t.Fatal(err)
		}
		defer peer.Close()
		lc := open(t, root, "tcp/"+n+"/listen", proto.ORDWR)
		data := open(t, root, "tcp/"+read(t, lc)+"/data", proto.ORDWR)

		peer.Write([]byte("abc"))
		buf := make([]byte, 10)
		if got, err := data.ReadAt(bg, buf, 0); err != nil || got != 3 {
			t.Fatalf("kernel=%v first read: %d %v", kernel, got, err)
		}
		// the kernel's continuation request
		ctx, cancel := context.WithTimeout(bg, 200*time.Millisecond)
		got, err := data.ReadAt(ctx, buf[:7], 3)
		cancel()
		if kernel && (err != nil || got != 0) {
			t.Fatalf("kernel continuation: %d %v, want immediate 0", got, err)
		}
		if !kernel && err != context.DeadlineExceeded {
			t.Fatalf("plain client continuation: %d %v, want it to block", got, err)
		}
		// the program's next read(): must block for data, not report EOF
		go func() { time.Sleep(50 * time.Millisecond); peer.Write([]byte("defg")) }()
		if got, err := data.ReadAt(bg, buf, 3); err != nil || string(buf[:got]) != "defg" {
			t.Fatalf("kernel=%v next read: %q %v", kernel, buf[:got], err)
		}
	}
}
