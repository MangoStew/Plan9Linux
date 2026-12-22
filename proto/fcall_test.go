package proto

import (
	"bytes"
	"reflect"
	"testing"
)

func TestRoundTrip(t *testing.T) {
	stat := MarshalDir(Dir{Qid: Qid{QTDIR, 1, 42}, Mode: DMDIR | 0755, Name: "net", Uid: "glenda", Gid: "glenda", Muid: "glenda"})
	msgs := []*Fcall{
		{Type: Tversion, Tag: NoTag, Msize: 8192, Version: Version},
		{Type: Tattach, Tag: 1, Fid: 0, Afid: NoFid, Uname: "glenda", Aname: ""},
		{Type: Rattach, Tag: 1, Qid: Qid{QTDIR, 0, 1}},
		{Type: Twalk, Tag: 2, Fid: 0, Newfid: 1, Wname: []string{"net", "tcp", "clone"}},
		{Type: Rwalk, Tag: 2, Wqid: []Qid{{QTDIR, 0, 2}, {QTDIR, 0, 3}, {0, 0, 4}}},
		{Type: Topen, Tag: 3, Fid: 1, Mode: ORDWR},
		{Type: Ropen, Tag: 3, Qid: Qid{0, 0, 4}, Iounit: 8168},
		{Type: Tread, Tag: 4, Fid: 1, Offset: 0, Count: 100},
		{Type: Rread, Tag: 4, Data: []byte("0")},
		{Type: Twrite, Tag: 5, Fid: 1, Data: []byte("connect 1.2.3.4!80")},
		{Type: Rwrite, Tag: 5, Count: 18},
		{Type: Tcreate, Tag: 6, Fid: 1, Name: "x", Perm: 0644, Mode: OWRITE},
		{Type: Rstat, Tag: 7, Stat: stat},
		{Type: Twstat, Tag: 8, Fid: 1, Stat: stat},
		{Type: Tflush, Tag: 9, Oldtag: 4},
		{Type: Rerror, Tag: 10, Ename: "file does not exist"},
		{Type: Rclunk, Tag: 11},
	}
	for _, m := range msgs {
		b, err := Marshal(m)
		if err != nil {
			t.Fatalf("%v: %v", m, err)
		}
		got, err := ReadMsg(bytes.NewReader(b), 1<<20)
		if err != nil {
			t.Fatalf("%v: %v", m, err)
		}
		if !reflect.DeepEqual(got, m) {
			t.Errorf("round trip:\n have %#v\n want %#v", got, m)
		}
	}
	d, err := UnmarshalDir(stat)
	if err != nil || d.Name != "net" || d.Mode != DMDIR|0755 {
		t.Errorf("dir: %+v %v", d, err)
	}
}

func TestRejectsTruncated(t *testing.T) {
	b, _ := Marshal(&Fcall{Type: Twalk, Tag: 1, Wname: []string{"a"}})
	b = b[:len(b)-1]
	b[0]-- // keep size field consistent so the body itself is short
	if _, err := Unmarshal(b); err == nil {
		t.Fatal("truncated walk accepted")
	}
}
