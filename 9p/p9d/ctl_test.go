package main

import (
	"context"
	"encoding/binary"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"syscall"
	"testing"
	"time"

	"plan9linux/9p/client9p"
	"plan9linux/9p/proto"
	"plan9linux/9p/srv9p"
)

// A union built from directory fds (as the bind tool sends them), read
// back over its 9P connection.
func TestUnionFromFds(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(a, "both"), []byte("from a"), 0644)
	os.WriteFile(filepath.Join(a, "x"), nil, 0644)
	os.WriteFile(filepath.Join(b, "both"), []byte("from b"), 0644)
	os.WriteFile(filepath.Join(b, "z"), nil, 0644)

	var fds []int
	for _, d := range []string{a, b} {
		fd, err := syscall.Open(d, 0x200000|syscall.O_DIRECTORY|syscall.O_CLOEXEC, 0) // O_PATH
		if err != nil {
			t.Fatal(err)
		}
		fds = append(fds, fd)
	}
	zero, one := 0, 1
	u := &unions{m: map[int][]member{}}
	id, sock, err := u.create(&ctlReq{Op: "union", Members: []memberReq{
		{Path: "/a", Fd: &zero}, {Path: "/b", Fd: &one, Create: true}}}, fds)
	for _, fd := range fds {
		syscall.Close(fd) // p9d keeps its own dups
	}
	if err != nil {
		t.Fatal(err)
	}

	rep, _ := u.handle(&ctlReq{Op: "describe", ID: id}, nil)
	if len(rep.Members) != 2 || rep.Members[1].Path != "/b" || !rep.Members[1].Create {
		t.Fatalf("describe: %+v", rep)
	}
	// derive a new union from the old one's members, in reverse order
	id2, sock2, err := u.create(&ctlReq{Op: "union", Members: []memberReq{
		{Path: "/b", From: &[2]int{id, 1}}, {Path: "/a", From: &[2]int{id, 0}}}}, nil)
	if err != nil {
		t.Fatal(err)
	}

	read := func(sock int, path string) (string, []string) {
		sf := os.NewFile(uintptr(sock), "u")
		c, err := net.FileConn(sf)
		sf.Close()
		if err != nil {
			t.Fatal(err)
		}
		cl, err := client9p.Dial(c)
		if err != nil {
			t.Fatal(err)
		}
		root, err := cl.Attach("me", "")
		if err != nil {
			t.Fatal(err)
		}
		f, err := root.OpenPath(context.Background(), path, proto.OREAD)
		if err != nil {
			t.Fatal(err)
		}
		data, _ := f.ReadAll(context.Background())
		d, _ := root.OpenPath(context.Background(), "", proto.OREAD)
		raw, _ := d.ReadAll(context.Background())
		var names []string
		for len(raw) > 0 {
			n := int(binary.LittleEndian.Uint16(raw)) + 2
			st, _ := proto.UnmarshalDir(raw[:n])
			names = append(names, st.Name)
			raw = raw[n:]
		}
		sort.Strings(names)
		cl.Close()
		return string(data), names
	}
	// Let finalizers run before using the unions: a smoke check for fds
	// closed twice (fd reuse order decides whether it bites; the
	// end-to-end script test/step2-ns.sh is what caught the real bug).
	runtime.GC()
	runtime.GC()
	time.Sleep(20 * time.Millisecond) // finalizers run asynchronously
	if data, names := read(sock, "both"); data != "from a" || len(names) != 3 {
		t.Fatalf("union %d: both=%q names=%v", id, data, names)
	}
	if data, _ := read(sock2, "both"); data != "from b" {
		t.Fatalf("derived union %d: both=%q", id2, data)
	}
}

// "serve": another server's socket, relayed over a socketpair whose peer
// is this process (what p9mountd checks).
func TestServeRelay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "svc")
	l, err := srv9p.Listen("unix!" + path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	s := &srv9p.Server{Attach: func(_, spec string) (srv9p.Node, error) {
		return srv9p.NewDir("/", 0555, &srv9p.TextFile{Name: "spec", Perm: 0444,
			Get: func() (string, error) { return spec, nil }}), nil
	}}
	go s.Serve(l)
	c, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	cf, err := c.(*net.UnixConn).File()
	c.Close()
	if err != nil {
		t.Fatal(err)
	}
	u := &unions{m: map[int][]member{}}
	rep, out := u.handle(&ctlReq{Op: "serve"}, []int{int(cf.Fd())})
	cf.Close() // the relay keeps its own dup
	if rep.Err != "" || len(out) != 1 {
		t.Fatalf("serve: %+v %v", rep, out)
	}
	if cred, err := syscall.GetsockoptUcred(out[0], syscall.SOL_SOCKET, syscall.SO_PEERCRED); err != nil || int(cred.Pid) != os.Getpid() {
		t.Fatalf("peer %+v, %v", cred, err)
	}
	of := os.NewFile(uintptr(out[0]), "relay")
	rc, err := net.FileConn(of)
	of.Close()
	if err != nil {
		t.Fatal(err)
	}
	cl, err := client9p.Dial(rc)
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()
	root, err := cl.Attach("me", srv9p.KernelAname+"!3") // as the kernel does
	if err != nil {
		t.Fatal(err)
	}
	f, err := root.OpenPath(context.Background(), "spec", proto.OREAD)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := f.ReadAll(context.Background()); string(b) != "3" {
		t.Fatalf("spec = %q", b)
	}
	if rep, _ := u.handle(&ctlReq{Op: "serve"}, nil); rep.Err == "" {
		t.Fatal("serve without an fd accepted")
	}
}
