package media

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"image/jpeg"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"plan9linux/9p/proto"
	"plan9linux/9p/srv9p"
)

func TestLevels(t *testing.T) {
	l, r, err := levels("Volume: front-left: 10049 /  15% / -48.86 dB,   front-right: 13107 /  20% / -41.9 dB\n        balance 0.00\n")
	if l != 15 || r != 20 || err != nil {
		t.Error(l, r, err)
	}
	if l, r, err = levels("Volume: mono: 10049 /  15% / -48.86 dB\n"); l != 15 || r != 15 || err != nil {
		t.Error(l, r, err)
	}
	if _, _, err = levels("nothing\n"); err == nil {
		t.Error("no error")
	}
}

func TestConf(t *testing.T) {
	c := conf{device: "/dev/video0"}
	for m, ok := range map[string]bool{"fps 30": true, "fps 0": false, "res 640x480": true, "res 640": false,
		"device /dev/video1": true, "device /dev/sda": false, "device /dev/video0/../sda": false, "quality 101": false, "x": false} {
		if err := c.set(m); (err == nil) != ok {
			t.Errorf("%s: %v", m, err)
		}
	}
}

func TestParts(t *testing.T) {
	var got []string
	in := "--ffmpeg\r\nContent-type: image/jpeg\r\nContent-length: 3\r\n\r\na\r\n\r\n--ffmpeg\r\nContent-type: image/jpeg\r\nContent-length: 2\r\n\r\nbc\r\n"
	parts(strings.NewReader(in), func(b []byte) { got = append(got, string(b)) })
	if fmt.Sprintf("%q", got) != `["a\r\n" "bc"]` {
		t.Errorf("%q", got)
	}
}

func TestImage(t *testing.T) {
	b := []byte(fmt.Sprintf("%11s %11d %11d %11d %11d ", "x8r8g8b8", 0, 0, 1, 1))
	m, err := plan9Image(append(b, 1, 2, 3, 0))
	if err != nil {
		t.Fatal(err)
	}
	if r, g, bl, _ := m.At(0, 0).RGBA(); r>>8 != 3 || g>>8 != 2 || bl>>8 != 1 {
		t.Error(r, g, bl)
	}
	var out bytes.Buffer
	if jpeg.Encode(&out, m, nil) != nil {
		t.Error("jpeg")
	}
}

// The source runs only while someone reads, starts again after ctl, and
// its error reaches the reader.
func TestVideo(t *testing.T) {
	runs := make(chan int, 10)
	ends := make(chan bool, 10)
	v := newVideo("cam", func(ctx context.Context, c conf, emit func([]byte)) error {
		runs <- c.fps
		defer func() { ends <- true }()
		if c.fps == 9 {
			return fmt.Errorf("broken")
		}
		for i := 0; ctx.Err() == nil; i++ {
			emit([]byte(fmt.Sprintf("%d:%d", c.fps, i)))
			time.Sleep(time.Millisecond)
		}
		return nil
	}, 2, conf{fps: 5, quality: 80})
	h, err := v.openFrame(context.Background(), proto.OREAD)
	b := make([]byte, 100)
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := h.Read(nil, b, 0); string(b[:n]) != "5:2" {
		t.Errorf("%q", b[:n])
	}
	<-runs
	<-ends // off again
	r := &reader{v: v, s: v.join(), prefix: true}
	if n, err := r.Read(context.Background(), b, 0); n < 7 || binary.LittleEndian.Uint32(b) != uint32(n-4) || err != nil {
		t.Errorf("%q %v", b[:n], err)
	}
	if f := <-runs; f != 5 {
		t.Error(f)
	}
	if err := v.ctl("fps 9\n"); err != nil {
		t.Error(err)
	}
	if f := <-runs; f != 9 {
		t.Error(f)
	}
	for i := 0; ; i++ {
		n, err := r.Read(context.Background(), b, 0)
		if err != nil || i > 10 {
			t.Fatal(n, err)
		}
		if n == 4 && binary.LittleEndian.Uint32(b) == 0 {
			break
		}
	}
	r.Close()
	if _, err := v.openFrame(context.Background(), proto.OREAD); err == nil || err.Error() != "broken" {
		t.Error(err)
	}
}

func TestAudio(t *testing.T) {
	d := t.TempDir()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip(err)
	}
	os.WriteFile(d+"/pw-cat", []byte("#!"+sh+"\ncase $1 in -p) cat >"+d+"/out;; -r) echo recorded; sleep 5;; esac\n"), 0755)
	t.Setenv("PATH", d+":"+os.Getenv("PATH"))
	n, _ := New(d).(srv9p.Dir).Walk("audio")
	h, err := n.(srv9p.Opener).Open(context.Background(), proto.ORDWR)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := h.Write(context.Background(), []byte("sound"), 0); n != 5 || err != nil {
		t.Error(n, err)
	}
	b := make([]byte, 100)
	if n, err := h.Read(context.Background(), b, 0); string(b[:n]) != "recorded\n" || err != nil {
		t.Errorf("%q %v", b[:n], err)
	}
	ctx, stop := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer stop()
	if _, err := h.Read(ctx, b, 0); err != context.DeadlineExceeded {
		t.Error(err)
	}
	h.Close()
	for range 100 {
		if b, _ := os.ReadFile(d + "/out"); string(b) == "sound" {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Error("not played")
}
