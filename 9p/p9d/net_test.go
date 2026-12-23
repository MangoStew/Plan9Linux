package main

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"plan9linux/9p/client9p"
	"plan9linux/9p/internal/dp9ik"
	"plan9linux/9p/internal/tlspsk"
	"plan9linux/9p/proto"
	"plan9linux/9p/srv9p"
)

func write(t *testing.T, f, s string) {
	t.Helper()
	if err := os.WriteFile(f, []byte(s), 0600); err != nil {
		t.Fatal(err)
	}
}

// server exports from a fresh directory; exports may use @ for its data.
func server(t *testing.T, exports string) (addr, data string) {
	t.Helper()
	conf, srv := t.TempDir(), t.TempDir()
	data = t.TempDir()
	write(t, conf+"/keys", "key proto=dp9ik dom=home user=glenda !password=bunny\n")
	write(t, conf+"/exports", strings.ReplaceAll(exports, "@", data))
	write(t, data+"/hello", "hi\n")
	os.Mkdir(data+"/sub", 0700)
	write(t, data+"/sub/deep", "deep\n")
	outside := filepath.Join(t.TempDir(), "secret")
	write(t, outside, "secret\n")
	os.Symlink(outside, data+"/out")
	os.Symlink("hello", data+"/in")
	l, err := srv9p.Listen("unix!" + srv + "/box")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go (&srv9p.Server{Attach: func(u, spec string) (srv9p.Node, error) {
		return srv9p.NewDir("/", 0555, &srv9p.TextFile{Name: "who", Perm: 0666,
			Get: func() (string, error) { return u + ":" + spec, nil },
			Put: func(string) error { return nil }}), nil
	}}).Serve(l)
	dev := srv9p.NewDir("/", 0555, &srv9p.TextFile{Name: "cs", Perm: 0444, Get: func() (string, error) { return "cs", nil }})
	n := &network{conf: conf, srv: srv, devices: map[string]srv9p.Node{"net": dev}}
	nl, err := n.listen("tcp!127.0.0.1!0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { nl.Close() })
	go n.serve(nl)
	return strings.Replace(nl.Addr().String(), ":", "!", 1), data
}

// serverRes exports only res, as /res.
func serverRes(t *testing.T, exports string, res srv9p.Node) (addr string) {
	t.Helper()
	conf := t.TempDir()
	write(t, conf+"/keys", "key proto=dp9ik dom=home user=glenda !password=bunny\n")
	write(t, conf+"/exports", exports)
	n := &network{conf: conf, devices: map[string]srv9p.Node{"res": res}}
	l, err := n.listen("tcp!127.0.0.1!0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go n.serve(l)
	return strings.Replace(l.Addr().String(), ":", "!", 1)
}

func client(t *testing.T, pw string) *network {
	conf := t.TempDir()
	write(t, conf+"/keys", "key proto=dp9ik dom=home user=glenda !password="+pw+"\n")
	return &network{conf: conf}
}

func attach(t *testing.T, addr, tree, spec string) (*client9p.Fid, error) {
	t.Helper()
	c, err := client(t, "bunny").dial(addr, "", tree)
	if err != nil {
		t.Fatal(err)
	}
	c.SetDeadline(time.Now().Add(10 * time.Second))
	c9, err := client9p.Dial(c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c9.Close() })
	return c9.Attach("whoever", spec)
}

func read(root *client9p.Fid, path string) string {
	f, err := root.OpenPath(context.Background(), path, proto.OREAD)
	if err != nil {
		return "error: " + err.Error()
	}
	defer f.Clunk()
	b, err := f.ReadAll(context.Background())
	if err != nil {
		return "error: " + err.Error()
	}
	return string(b)
}

func TestImport(t *testing.T) {
	addr, data := server(t, "# comment\n@ rw glenda\n/net ro *\n/srv/box rw glenda\n")
	root, err := attach(t, addr, data, "")
	if err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]string{"hello": "hi\n", "sub/deep": "deep\n", "in": "hi\n"} {
		if got := read(root, p); got != want {
			t.Errorf("%s: %q", p, got)
		}
	}
	for _, p := range []string{"out", "../x", "sub/../../x", "nothing"} {
		if got := read(root, p); !strings.HasPrefix(got, "error: ") {
			t.Errorf("%s: got %q", p, got)
		}
	}
	d, _ := root.Walk("")
	if err := d.Create("new", 0600, proto.OWRITE); err != nil {
		t.Fatal(err)
	}
	d.WriteAt(context.Background(), []byte("written"), 0)
	d.Clunk()
	if b, _ := os.ReadFile(data + "/new"); string(b) != "written" {
		t.Errorf("create: %q", b)
	}
	f, _ := root.Walk("new")
	nd := proto.NullDir()
	nd.Name = "newer"
	if err := f.Wstat(nd); err != nil {
		t.Error("rename:", err)
	}
	if err := f.Remove(); err != nil {
		t.Error("remove:", err)
	}
	if _, err := os.Stat(data + "/newer"); err == nil {
		t.Error("not removed")
	}
	// below an exported tree, a device, a service with a spec
	if r, err := attach(t, addr, data+"/sub", ""); err != nil || read(r, "deep") != "deep\n" {
		t.Error("subtree:", err)
	}
	if r, err := attach(t, addr, "/net", ""); err != nil || read(r, "cs") != "cs" {
		t.Error("/net:", err)
	}
	if r, err := attach(t, addr, "/srv/box", "new"); err != nil || read(r, "who") != "glenda:new" {
		t.Error("/srv/box:", err)
	}
}

func TestRefused(t *testing.T) {
	addr, data := server(t, "@/sub ro glenda\n/srv/box ro glenda\n/srv/p9d rw glenda\n/net rw bootes\n")
	for _, tree := range []string{"/", "/etc", data, data + "/sub/../..", data + "/subway", "/net", "/srv", "/srv/p9d"} {
		if _, err := attach(t, addr, tree, ""); err == nil {
			t.Errorf("%s: allowed", tree)
		}
	}
	root, err := attach(t, addr, data+"/sub", "")
	if err != nil || read(root, "deep") != "deep\n" {
		t.Fatal(err)
	}
	if _, err := root.OpenPath(context.Background(), "deep", proto.OWRITE); err == nil {
		t.Error("ro: opened for writing")
	}
	if _, err := root.OpenPath(context.Background(), "deep", proto.OREAD|proto.OTRUNC); err == nil {
		t.Error("ro: truncated")
	}
	if _, err := root.OpenPath(context.Background(), "deep", proto.OREAD|proto.ORCLOSE); err == nil {
		t.Error("ro: remove on close")
	}
	d, _ := root.Walk("")
	if d.Create("x", 0600, proto.OWRITE) == nil {
		t.Error("ro: created")
	}
	f, _ := root.Walk("deep")
	nd := proto.NullDir()
	nd.Name = "y"
	if f.Wstat(nd) == nil {
		t.Error("ro: renamed")
	}
	if f.Remove() == nil {
		t.Error("ro: removed")
	}
	box, err := attach(t, addr, "/srv/box", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := box.OpenPath(context.Background(), "who", proto.OWRITE); err == nil {
		t.Error("ro service: opened for writing")
	}
	if _, err := client(t, "rabbit").dial(addr, "", "/net"); err == nil {
		t.Error("wrong password")
	}
}

// A rule may name a part of a device or service; .. doesn't lead out of it.
func TestPart(t *testing.T) {
	addr, _ := server(t, "/net/cs ro glenda\n/srv/box/who ro glenda\n")
	for tree, want := range map[string]string{"/net/cs": "cs", "/srv/box/who": "glenda:"} {
		r, err := attach(t, addr, tree, "")
		if err != nil {
			t.Fatal(err)
		}
		if got := read(r, ""); got != want {
			t.Errorf("%s: %q", tree, got)
		}
	}
	for _, tree := range []string{"/net", "/srv/box", "/net/cs/.."} {
		if _, err := attach(t, addr, tree, ""); err == nil {
			t.Errorf("%s: allowed", tree)
		}
	}
	addr, data := server(t, "@/sub ro glenda\n")
	r, err := attach(t, addr, data+"/sub", "")
	if err != nil {
		t.Fatal(err)
	}
	if got := read(r, "../hello"); got == "hi\n" {
		t.Error(".. led out of the tree")
	}
}

func TestBadExports(t *testing.T) { // a file with a mistake allows nothing
	addr, data := server(t, "@ rw glenda\n/net rx glenda\n")
	if _, err := attach(t, addr, data, ""); err == nil {
		t.Error("allowed")
	}
}

// Another script than rimport's is not run, and gets no answer.
func TestScript(t *testing.T) {
	addr, _ := server(t, "/ rw glenda\n")
	keys, _ := dp9ik.ReadKeys(client(t, "bunny").conf + "/keys")
	for _, s := range []string{"rc -i\n", "tree=/\nexec /bin/exportfs -r $tree\nrm x\n", "tree=/ x\nexec /bin/exportfs -r $tree\n"} {
		c, err := net.Dial("tcp", strings.Replace(addr, "!", ":", 1))
		if err != nil {
			t.Fatal(err)
		}
		c.SetDeadline(time.Now().Add(5 * time.Second))
		ses, err := dp9ik.Client(c, keys, "")
		if err != nil {
			t.Fatal(err)
		}
		tc, err := tlspsk.Client(c, ses.Secret)
		if err != nil {
			t.Fatal(err)
		}
		io.WriteString(tc, "     "+string(rune('0'+len(s)/10))+string(rune('0'+len(s)%10))+"\n"+s)
		if b, _ := io.ReadAll(tc); len(b) != 0 {
			t.Errorf("%q: answered %q", s, b)
		}
		c.Close()
	}
	for in, want := range map[string]string{"tree=/net\nexec /bin/exportfs -r $tree\n": "/net", "tree='/a ''b'''\nexec /bin/exportfs -r $tree\n": "/a 'b'"} {
		if got, err := exportTree(in); got != want {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
}
