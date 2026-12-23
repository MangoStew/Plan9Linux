package srv9p

import (
	"net"
	"testing"

	"plan9linux/9p/proto"
)

func dialTest(t *testing.T) func(*proto.Fcall) *proto.Fcall {
	a, b := net.Pipe()
	t.Cleanup(func() { a.Close() })
	root := NewDir("/", 0555, &TextFile{Name: "f", Perm: 0444, Get: func() (string, error) { return "text", nil }})
	s := &Server{Attach: func(_, _ string) (Node, error) { return root, nil }}
	go s.ServeConn(b)
	return func(f *proto.Fcall) *proto.Fcall {
		t.Helper()
		m, err := proto.Marshal(f)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := a.Write(m); err != nil {
			t.Fatal(err)
		}
		r, err := proto.ReadMsg(a, 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
}

// An offset past int64 used to reach handles as a negative one, and panic.
func TestHugeOffset(t *testing.T) {
	rpc := dialTest(t)
	rpc(&proto.Fcall{Type: proto.Tversion, Tag: proto.NoTag, Msize: 8192, Version: proto.Version})
	rpc(&proto.Fcall{Type: proto.Tattach, Fid: 1, Afid: proto.NoFid})
	rpc(&proto.Fcall{Type: proto.Twalk, Fid: 1, Newfid: 2, Wname: []string{"f"}})
	rpc(&proto.Fcall{Type: proto.Topen, Fid: 2})
	if r := rpc(&proto.Fcall{Type: proto.Tread, Fid: 2, Offset: 1 << 63, Count: 100}); r.Type != proto.Rerror {
		t.Errorf("read at 1<<63: %v, want an error", r)
	}
	if r := rpc(&proto.Fcall{Type: proto.Tread, Fid: 2, Count: 100}); string(r.Data) != "text" {
		t.Errorf("read at 0 after it: %v", r)
	}
}

// An msize below IOHdrSz used to make iounit wrap around to 4 GB.
func TestSmallMsize(t *testing.T) {
	rpc := dialTest(t)
	if r := rpc(&proto.Fcall{Type: proto.Tversion, Tag: proto.NoTag, Msize: 23, Version: proto.Version}); r.Type != proto.Rerror {
		t.Errorf("msize 23: %v, want an error", r)
	}
	if r := rpc(&proto.Fcall{Type: proto.Tversion, Tag: proto.NoTag, Msize: 8192, Version: proto.Version}); r.Type != proto.Rversion || r.Msize != 8192 {
		t.Errorf("msize 8192: %v", r)
	}
}
