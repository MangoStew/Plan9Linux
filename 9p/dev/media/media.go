// Package media is sound, camera and screen as files:
//
//	audio      write: play; read: record. Plan 9's audio(3): 16-bit
//	           little-endian stereo, 44100 Hz unless volume's speed says else
//	audiostat  "bufsize N buffered N", 32 bytes
//	volume     "audio left right" (0-100), "mic left right", "speed hz",
//	           "delay samples"; written the same way
//	cam/, screen/
//	    ctl    "fps 30", "quality 80"; cam also "res 1280x720" and
//	           "device /dev/video0"
//	    frame  one JPEG picture, taken when the file is opened
//	    stream every picture: its length (4 bytes, little-endian), then the
//	           JPEG; length 0 is the end
//	    mjpeg  the same without the lengths, for ffmpeg, mpv, ...
//
// The work is done by programs: PipeWire's pw-cat (or pacat) and pactl,
// ffmpeg, and for a screen that isn't p9wm's, grim. They run only while a
// file is in use: nobody reading, the camera is off.
package media

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"plan9linux/9p/srv9p"
)

// New is the directory; srv is where p9wm posts itself.
func New(srv string) srv9p.Node {
	a := &audio{speed: 44100, delay: 4410, playing: map[*player]bool{}}
	return srv9p.NewDir("dev", 0555,
		&srv9p.OpenFile{Name: "audio", Perm: 0600, New: a.open, Len: a.buffered},
		&srv9p.TextFile{Name: "audiostat", Perm: 0400, Get: func() (string, error) {
			return fmt.Sprintf("%-31s\n", fmt.Sprintf("bufsize %d buffered %d", bufSize, a.buffered())), nil
		}},
		&srv9p.TextFile{Name: "volume", Perm: 0600, Get: a.volume, Put: a.setVolume},
		newVideo("cam", camera, 8, conf{device: "/dev/video0", w: 1280, h: 720, fps: 30, quality: 80}).dir(),
		newVideo("screen", func(ctx context.Context, c conf, emit func([]byte)) error {
			return screen(ctx, srv, c, emit)
		}, 0, conf{fps: 10, quality: 80}).dir(),
	)
}

// ---- audio ----

const bufSize = 4096

type audio struct {
	mu           sync.Mutex
	speed, delay int
	playing      map[*player]bool
}

type player struct {
	a    *audio
	mu   sync.Mutex // starting
	in   *os.File   // to the playing program
	out  *os.File   // from the recording one
	cmds []*exec.Cmd
}

func (a *audio) open(context.Context, uint8) (srv9p.Handle, error) {
	if _, err := a.program(true); err != nil {
		return nil, err
	}
	return &player{a: a}, nil
}

func (a *audio) program(play bool) (*exec.Cmd, error) {
	a.mu.Lock()
	rate, delay := strconv.Itoa(a.speed), a.delay
	ms := strconv.Itoa(max(1, a.delay*1000/a.speed))
	a.mu.Unlock()
	if p, err := exec.LookPath("pw-cat"); err == nil {
		dir := "-r"
		if play {
			dir = "-p"
		}
		return exec.Command(p, dir, "--raw", "--rate", rate, "--channels", "2", "--format", "s16",
			"--latency", strconv.Itoa(delay), "-"), nil
	}
	p, err := exec.LookPath("pacat")
	if err != nil {
		return nil, errors.New("no sound: neither pw-cat nor pacat")
	}
	dir := "--record"
	if play {
		dir = "--playback"
	}
	return exec.Command(p, dir, "--raw", "--rate="+rate, "--channels=2", "--format=s16le", "--latency-msec="+ms), nil
}

func (p *player) start(play bool) (*os.File, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	f := &p.out
	if play {
		f = &p.in
	}
	if *f != nil {
		return *f, nil
	}
	c, err := p.a.program(play)
	if err != nil {
		return nil, err
	}
	r, w, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	ours, theirs := r, w
	if play {
		ours, theirs = w, r
		c.Stdin = r
	} else {
		c.Stdout = w
	}
	setPipe(ours)
	err = c.Start()
	theirs.Close()
	if err != nil {
		ours.Close()
		return nil, err
	}
	*f = ours
	p.cmds = append(p.cmds, c)
	if play {
		p.a.mu.Lock()
		p.a.playing[p] = true
		p.a.mu.Unlock()
	}
	return ours, nil
}

// setPipe makes a pipe small: what is in it is heard late.
func setPipe(f *os.File) {
	const setSize = 1031 // F_SETPIPE_SZ
	if c, err := f.SyscallConn(); err == nil {
		c.Control(func(fd uintptr) { syscall.Syscall(syscall.SYS_FCNTL, fd, setSize, 4*bufSize) })
	}
}

func queued(f *os.File) (n int32) {
	const fionread = 0x541b
	if c, err := f.SyscallConn(); err == nil {
		c.Control(func(fd uintptr) { syscall.Syscall(syscall.SYS_IOCTL, fd, fionread, uintptr(unsafe.Pointer(&n))) })
	}
	return n
}

func (a *audio) buffered() (n uint64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for p := range a.playing {
		n += uint64(max(0, queued(p.in)))
	}
	return n
}

// during runs fn, a read or write of f, and stops it if ctx ends.
func during(ctx context.Context, f *os.File, fn func() (int, error)) (int, error) {
	var n int
	err := srv9p.Interruptible(ctx, f.SetDeadline, func() (err error) {
		n, err = fn()
		return err
	})
	if n > 0 {
		return n, nil
	}
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	return n, err
}

func (*player) IsStream() {}

func (p *player) Read(ctx context.Context, b []byte, _ int64) (int, error) {
	f, err := p.start(false)
	if err != nil {
		return 0, err
	}
	n, err := during(ctx, f, func() (int, error) { return f.Read(b) })
	if err == io.EOF {
		err = errors.New("recording ended")
	}
	return n, err
}

func (p *player) Write(ctx context.Context, b []byte, _ int64) (int, error) {
	f, err := p.start(true)
	if err != nil {
		return 0, err
	}
	return during(ctx, f, func() (int, error) { return f.Write(b) })
}

func (p *player) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.a.mu.Lock()
	delete(p.a.playing, p)
	p.a.mu.Unlock()
	if p.in != nil {
		p.in.Close() // it plays what it has, then ends
	}
	if p.out != nil {
		p.out.Close()
	}
	for _, c := range p.cmds {
		if c.Stdin == nil { // recording
			c.Process.Signal(syscall.SIGTERM)
		}
		go c.Wait()
	}
	return nil
}

func pactl(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, "pactl", args...)
	c.Env = append(os.Environ(), "LC_ALL=C")
	b, err := c.Output()
	if err != nil {
		return "", fmt.Errorf("pactl %s: %w", args[0], err)
	}
	return string(b), nil
}

// levels finds left and right in "front-left: 10049 / 15% / -48.86 dB, ...";
// a mono port has one.
func levels(s string) (l, r int, err error) {
	var v []int
	line, _, _ := strings.Cut(s, "\n")
	for _, w := range strings.Fields(line) {
		if n, ok := strings.CutSuffix(w, "%"); ok {
			if i, err := strconv.Atoi(n); err == nil {
				v = append(v, i)
			}
		}
	}
	switch len(v) {
	case 0:
		return 0, 0, errors.New("no volume")
	case 1:
		return v[0], v[0], nil
	}
	return v[0], v[1], nil
}

var ports = []struct{ name, get, set, dev string }{
	{"audio", "get-sink-volume", "set-sink-volume", "@DEFAULT_SINK@"},
	{"mic", "get-source-volume", "set-source-volume", "@DEFAULT_SOURCE@"},
}

func (a *audio) volume() (string, error) {
	var b strings.Builder
	for _, p := range ports {
		s, err := pactl(p.get, p.dev)
		if err != nil {
			continue // no such port
		}
		if l, r, err := levels(s); err == nil {
			fmt.Fprintf(&b, "%s %d %d\n", p.name, l, r)
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	fmt.Fprintf(&b, "speed %d\ndelay %d\n", a.speed, a.delay)
	return b.String(), nil
}

func (a *audio) setVolume(m string) error {
	for line := range strings.Lines(m) {
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		var v []int
		for _, w := range f[1:] {
			n, err := strconv.Atoi(w)
			if err != nil || n < 0 {
				return errors.New("bad volume control")
			}
			v = append(v, n)
		}
		if err := a.set(f[0], v); err != nil {
			return err
		}
	}
	return nil
}

func (a *audio) set(name string, v []int) error {
	bad := errors.New("bad volume control")
	if len(v) == 0 || len(v) > 2 {
		return bad
	}
	for _, p := range ports {
		if p.name != name {
			continue
		}
		args := []string{p.set, p.dev}
		if len(v) == 2 && v[0] == v[1] {
			v = v[:1] // a mono port takes one value only
		}
		for _, n := range v {
			args = append(args, strconv.Itoa(min(n, 100))+"%")
		}
		_, err := pactl(args...)
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	switch {
	case name == "speed" && v[0] >= 4000 && v[0] <= 192000:
		a.speed = v[0]
	case name == "delay" && v[0] >= 64 && v[0] <= 192000:
		a.delay = v[0]
	default:
		return bad
	}
	return nil
}
