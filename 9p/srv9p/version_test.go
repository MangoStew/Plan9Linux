package srv9p

import (
	"net"
	"testing"

	"plan9linux/9p/proto"
)

// Others see plain 9P2000: only who asks for ours by name gets it.
func TestVersions(t *testing.T) {
	for v, want := range map[string]string{"9P2000": "9P2000", "9P2000.u": "9P2000", "9P2000.L": "9P2000",
		proto.VersionS: proto.VersionS, "8P": "unknown"} {
		a, b := net.Pipe()
		go (&Server{}).ServeConn(a)
		m, _ := proto.Marshal(&proto.Fcall{Type: proto.Tversion, Tag: proto.NoTag, Msize: 8192, Version: v})
		b.Write(m)
		if r, err := proto.ReadMsg(b, 8192); err != nil || r.Version != want {
			t.Errorf("%s: %v %v", v, r, err)
		}
		b.Close()
	}
}
