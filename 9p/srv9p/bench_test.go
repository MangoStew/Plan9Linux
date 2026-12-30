package srv9p

import (
	"context"
	"net"
	"path/filepath"
	"testing"

	"plan9linux/9p/proto"
)

type zeros struct{}

func (zeros) Read(_ context.Context, p []byte, _ int64) (int, error)  { return len(p), nil }
func (zeros) Write(_ context.Context, p []byte, _ int64) (int, error) { return len(p), nil }
func (zeros) Close() error                                            { return nil }

// BenchmarkRead: a short answer to a large read, as cat has of an event file,
// and a full one, over a Unix socket.
func BenchmarkRead(b *testing.B) {
	root := NewDir("/", 0555,
		&TextFile{Name: "short", Perm: 0444, Get: func() (string, error) { return "focus 3\n", nil }},
		&OpenFile{Name: "full", Perm: 0444, New: func(context.Context, uint8) (Handle, error) { return zeros{}, nil }})
	s := &Server{Attach: func(_, _ string) (Node, error) { return root, nil }}
	for _, name := range []string{"short", "full"} {
		b.Run(name, func(b *testing.B) {
			l, err := net.Listen("unix", filepath.Join(b.TempDir(), "s"))
			if err != nil {
				b.Fatal(err)
			}
			defer l.Close()
			go s.Serve(l)
			c, err := net.Dial("unix", l.Addr().String())
			if err != nil {
				b.Fatal(err)
			}
			defer c.Close()
			buf := make([]byte, 1<<18)
			rpc := func(f *proto.Fcall) int {
				m, _ := proto.Marshal(f)
				if _, err := c.Write(m); err != nil {
					b.Fatal(err)
				}
				n := 0
				for n < 4 || n < int(uint32(buf[0])|uint32(buf[1])<<8|uint32(buf[2])<<16) {
					k, err := c.Read(buf[n:])
					if err != nil {
						b.Fatal(err)
					}
					n += k
				}
				if buf[4] == proto.Rerror {
					b.Fatal(string(buf[9:n]))
				}
				return n
			}
			const msize = 128*1024 + proto.IOHdrSz
			rpc(&proto.Fcall{Type: proto.Tversion, Tag: proto.NoTag, Msize: msize, Version: proto.Version})
			rpc(&proto.Fcall{Type: proto.Tattach, Fid: 1, Afid: proto.NoFid})
			rpc(&proto.Fcall{Type: proto.Twalk, Fid: 1, Newfid: 2, Wname: []string{name}})
			rpc(&proto.Fcall{Type: proto.Topen, Fid: 2})
			b.ReportAllocs()
			for b.Loop() {
				b.SetBytes(int64(rpc(&proto.Fcall{Type: proto.Tread, Fid: 2, Count: 128 * 1024})))
			}
		})
	}
}
