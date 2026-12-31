package media

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"plan9linux/9p/client9p"
	"plan9linux/9p/proto"
	"plan9linux/9p/srv9p"
)

type conf struct {
	device       string // "": not a camera
	w, h         int
	fps, quality int
}

// source calls emit with JPEG pictures until ctx ends.
type source func(ctx context.Context, c conf, emit func([]byte)) error

// video is one source for any number of readers: a camera can be opened
// only once.
type video struct {
	name string
	src  source
	warm int // pictures to pass over at the start: a camera adjusts itself

	mu   sync.Mutex
	conf conf
	subs map[*sub]bool
	stop context.CancelFunc // nil: not running
}

type sub struct {
	c   chan []byte // closed at the end
	err error
}

func newVideo(name string, src source, warm int, c conf) *video {
	return &video{name: name, src: src, warm: warm, conf: c, subs: map[*sub]bool{}}
}

func (v *video) dir() srv9p.Node {
	return srv9p.NewDir(v.name, 0555,
		&srv9p.TextFile{Name: "ctl", Perm: 0600, Get: v.status, Put: v.ctl},
		&srv9p.OpenFile{Name: "frame", Perm: 0400, New: v.openFrame},
		&srv9p.OpenFile{Name: "stream", Perm: 0400, New: func(context.Context, uint8) (srv9p.Handle, error) {
			return &reader{v: v, s: v.join(), prefix: true}, nil
		}},
		&srv9p.OpenFile{Name: "mjpeg", Perm: 0400, New: func(context.Context, uint8) (srv9p.Handle, error) {
			return &reader{v: v, s: v.join()}, nil
		}},
	)
}

func (v *video) status() (string, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	s := ""
	if v.conf.device != "" {
		s = fmt.Sprintf("device %s\nres %dx%d\n", v.conf.device, v.conf.w, v.conf.h)
	}
	return s + fmt.Sprintf("fps %d\nquality %d\n", v.conf.fps, v.conf.quality), nil
}

var videoDev = regexp.MustCompile(`^/dev/video[0-9]+$`)

// set is one ctl message.
func (c *conf) set(m string) error {
	f := strings.Fields(m)
	if len(f) != 2 {
		return errors.New("bad ctl message")
	}
	num := func(s string, lo, hi int) (int, bool) {
		n, err := strconv.Atoi(s)
		return n, err == nil && n >= lo && n <= hi
	}
	ok := false
	switch f[0] {
	case "fps":
		var n int
		if n, ok = num(f[1], 1, 120); ok {
			c.fps = n
		}
	case "quality":
		var n int
		if n, ok = num(f[1], 1, 100); ok {
			c.quality = n
		}
	case "res":
		a, b, _ := strings.Cut(f[1], "x")
		w, ok1 := num(a, 16, 7680)
		h, ok2 := num(b, 16, 4320)
		if ok = ok1 && ok2 && c.device != ""; ok {
			c.w, c.h = w, h
		}
	case "device":
		if ok = c.device != "" && videoDev.MatchString(f[1]); ok {
			c.device = f[1]
		}
	}
	if !ok {
		return errors.New("bad ctl message")
	}
	return nil
}

func (v *video) ctl(m string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	c := v.conf
	for line := range strings.Lines(m) {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if err := c.set(line); err != nil {
			return err
		}
	}
	if c != v.conf {
		v.conf = c
		if v.stop != nil { // run starts again with the new values
			v.stop()
		}
	}
	return nil
}

func (v *video) join() *sub {
	s := &sub{c: make(chan []byte, 2)}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.subs[s] = true
	if len(v.subs) == 1 && v.stop == nil {
		ctx, stop := context.WithCancel(context.Background())
		v.stop = stop
		go v.run(ctx)
	}
	return s
}

func (v *video) leave(s *sub) {
	v.mu.Lock()
	defer v.mu.Unlock()
	delete(v.subs, s)
	if len(v.subs) == 0 && v.stop != nil {
		v.stop()
	}
}

func (v *video) run(ctx context.Context) {
	for {
		v.mu.Lock()
		c := v.conf
		v.mu.Unlock()
		skip := v.warm
		err := v.src(ctx, c, func(b []byte) {
			if skip--; skip >= 0 {
				return
			}
			v.mu.Lock()
			defer v.mu.Unlock()
			for s := range v.subs {
				select {
				case s.c <- b:
				default: // it is slow: it misses this one
				}
			}
		})
		v.mu.Lock()
		if ctx.Err() == nil || len(v.subs) == 0 { // failed, or nobody is left
			if err == nil {
				err = errors.New("no more pictures")
			}
			for s := range v.subs {
				s.err = err
				close(s.c)
				delete(v.subs, s)
			}
			v.stop()
			v.stop = nil
			v.mu.Unlock()
			return
		}
		ctx, v.stop = context.WithCancel(context.Background())
		v.mu.Unlock()
	}
}

func (v *video) openFrame(ctx context.Context, _ uint8) (srv9p.Handle, error) {
	s := v.join()
	defer v.leave(s)
	select {
	case b, ok := <-s.c:
		if !ok {
			return nil, s.err
		}
		return &picture{b}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(15 * time.Second):
		return nil, errors.New("no picture came")
	}
}

type picture struct{ b []byte }

func (p *picture) Read(_ context.Context, b []byte, off int64) (int, error) {
	if off >= int64(len(p.b)) {
		return 0, nil
	}
	return copy(b, p.b[off:]), nil
}
func (*picture) Write(context.Context, []byte, int64) (int, error) { return 0, srv9p.ErrPerm }
func (*picture) Close() error                                      { return nil }

type reader struct {
	v      *video
	s      *sub
	prefix bool
	mu     sync.Mutex
	rest   []byte
	ended  bool
}

func (*reader) IsStream() {}

func (r *reader) Read(ctx context.Context, b []byte, _ int64) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.rest) == 0 && !r.ended {
		select {
		case p, ok := <-r.s.c:
			if !ok {
				r.ended = true
				if !r.prefix {
					return 0, r.s.err
				}
			}
			if r.prefix {
				r.rest = binary.LittleEndian.AppendUint32(nil, uint32(len(p)))
			}
			r.rest = append(r.rest, p...)
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
	n := copy(b, r.rest)
	r.rest = r.rest[n:]
	return n, nil
}

func (*reader) Write(context.Context, []byte, int64) (int, error) { return 0, srv9p.ErrPerm }
func (r *reader) Close() error                                    { r.v.leave(r.s); return nil }

// ---- camera ----

func camera(ctx context.Context, c conf, emit func([]byte)) error {
	// a camera's own JPEGs, passed on as they are
	err := ffmpeg(ctx, emit, "-f", "v4l2", "-input_format", "mjpeg", "-video_size", fmt.Sprintf("%dx%d", c.w, c.h),
		"-framerate", strconv.Itoa(c.fps), "-i", c.device, "-c:v", "copy")
	if ctx.Err() != nil {
		return err
	}
	q := 2 + (100-c.quality)*29/100 // ffmpeg's go from 2, the best, to 31
	return ffmpeg(ctx, emit, "-f", "v4l2", "-video_size", fmt.Sprintf("%dx%d", c.w, c.h),
		"-framerate", strconv.Itoa(c.fps), "-i", c.device, "-c:v", "mjpeg", "-q:v", strconv.Itoa(q))
}

// ffmpeg runs it; an error is one before the first picture, or its death.
func ffmpeg(ctx context.Context, emit func([]byte), in ...string) error {
	args := append([]string{"-nostdin", "-hide_banner", "-loglevel", "error"}, in...)
	cmd := exec.CommandContext(ctx, "ffmpeg", append(args, "-f", "mpjpeg", "-")...)
	var msg head
	cmd.Stderr = &msg
	cmd.WaitDelay = time.Second
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	err = parts(out, emit)
	cmd.Process.Kill()
	cmd.Wait()
	if first, _, _ := strings.Cut(strings.TrimSpace(string(msg)), "\n"); first != "" {
		if i := strings.Index(first, "] "); strings.HasPrefix(first, "[") && i > 0 {
			first = first[i+2:]
		}
		return errors.New(first)
	}
	return err
}

// head keeps the start of what is written: a camera with a loose cable has
// ffmpeg complain for as long as it runs.
type head []byte

func (h *head) Write(p []byte) (int, error) {
	*h = append(*h, p[:min(len(p), 4096-len(*h))]...)
	return len(p), nil
}

// parts reads ffmpeg's multipart stream.
func parts(r io.Reader, emit func([]byte)) error {
	br := bufio.NewReaderSize(r, 1<<16)
	n := -1
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return err
		}
		line = strings.TrimSpace(line)
		if k, v, ok := strings.Cut(line, ":"); ok && strings.EqualFold(k, "Content-length") {
			if n, err = strconv.Atoi(strings.TrimSpace(v)); err != nil || n <= 0 || n > 64<<20 {
				return errors.New("bad picture length")
			}
		}
		if line != "" || n < 0 {
			continue
		}
		b := make([]byte, n)
		if _, err := io.ReadFull(br, b); err != nil {
			return err
		}
		emit(b)
		n = -1
	}
}

// ---- screen ----

func screen(ctx context.Context, srv string, c conf, emit func([]byte)) error {
	grab, done, err := p9wmScreen(srv, c)
	if err != nil {
		if grab, err = grimScreen(c); err != nil {
			return err
		}
		done = func() {}
	}
	defer done()
	tick := time.NewTicker(time.Second / time.Duration(c.fps))
	defer tick.Stop()
	var last []byte
	var sent time.Time
	for {
		b, err := grab(ctx)
		if err != nil {
			return err
		}
		// nothing new: once a second does, for who has just come
		if !bytes.Equal(b, last) || time.Since(sent) >= time.Second {
			emit(b)
			last, sent = b, time.Now()
		}
		select {
		case <-tick.C:
		case <-ctx.Done():
			return nil
		}
	}
}

type grabber func(context.Context) ([]byte, error)

func p9wmScreen(srv string, c conf) (grabber, func(), error) {
	nc, err := net.Dial("unix", filepath.Join(srv, "wsys"))
	if err != nil {
		return nil, nil, err
	}
	nc.SetDeadline(time.Now().Add(5 * time.Second))
	conn, err := client9p.Dial(nc)
	if err != nil {
		nc.Close()
		return nil, nil, err
	}
	root, err := conn.Attach(srv9p.Owner, "")
	if err != nil {
		conn.Close()
		return nil, nil, err
	}
	nc.SetDeadline(time.Time{})
	var last, pic []byte // the screen as it was, and the JPEG of that
	return func(ctx context.Context) ([]byte, error) {
		f, err := root.OpenPath(ctx, "screen", proto.OREAD)
		if err != nil {
			return nil, err
		}
		defer f.Clunk()
		var raw []byte
		b := make([]byte, 1<<16)
		for {
			n, err := f.ReadAt(ctx, b, int64(len(raw)))
			if err != nil {
				return nil, err
			}
			if n == 0 {
				break
			}
			raw = append(raw, b[:n]...)
		}
		if pic != nil && bytes.Equal(raw, last) {
			return pic, nil
		}
		m, err := plan9Image(raw)
		if err != nil {
			return nil, err
		}
		var out bytes.Buffer
		if err := jpeg.Encode(&out, m, &jpeg.Options{Quality: c.quality}); err != nil {
			return nil, err
		}
		last, pic = raw, out.Bytes()
		return pic, nil
	}, func() { conn.Close() }, nil
}

// plan9Image reads an image(6), uncompressed, x8r8g8b8 or a8r8g8b8.
func plan9Image(b []byte) (image.Image, error) {
	bad := errors.New("bad image")
	if len(b) < 60 {
		return nil, bad
	}
	f := strings.Fields(string(b[:60]))
	if len(f) != 5 || f[0] != "x8r8g8b8" && f[0] != "a8r8g8b8" {
		return nil, bad
	}
	var r [4]int
	for i := range r {
		var err error
		if r[i], err = strconv.Atoi(f[1+i]); err != nil {
			return nil, bad
		}
	}
	w, h := r[2]-r[0], r[3]-r[1]
	b = b[60:]
	if w <= 0 || h <= 0 || w > 1<<15 || h > 1<<15 || len(b) < 4*w*h {
		return nil, bad
	}
	m := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < 4*w*h; i += 4 {
		m.Pix[i], m.Pix[i+1], m.Pix[i+2], m.Pix[i+3] = b[i+2], b[i+1], b[i], 255
	}
	return m, nil
}

func grimScreen(c conf) (grabber, error) {
	p, err := exec.LookPath("grim")
	if err != nil || os.Getenv("WAYLAND_DISPLAY") == "" {
		return nil, errors.New("no screen: p9wm isn't running, and no grim or WAYLAND_DISPLAY")
	}
	return func(ctx context.Context) ([]byte, error) {
		b, err := exec.CommandContext(ctx, p, "-t", "jpeg", "-q", strconv.Itoa(c.quality), "-").Output()
		if err != nil {
			return nil, fmt.Errorf("grim: %w", err)
		}
		return b, nil
	}, nil
}
