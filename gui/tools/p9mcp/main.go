// Command p9mcp lets an AI assistant see and drive p9wm: an MCP server on
// stdin and stdout (JSON-RPC, one message a line). Its tools start a private
// headless p9wm, or attach to a running one, and then use the /wm files
// like any other program. .mcp.json at the top of the tree registers it.
package main

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"plan9linux/9p/client9p"
	"plan9linux/9p/proto"
	"plan9linux/9p/usage"
	"plan9linux/gui/wmsrv"
)

type request struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

type obj = map[string]any

type args struct {
	Size, Term, Init, Srv, Text, Keys, Path, Command string
	Wayland                                          *bool
	Ns                                               bool
	X, Y, X2, Y2                                     *int
	Buttons, Mods, Wait, Window                      int
	Action                                           string
}

type tool struct {
	name, desc string
	props      obj
	required   []string
	run        func(*args) ([]obj, error)
}

func str(d string) obj { return obj{"type": "string", "description": d} }
func num(d string) obj { return obj{"type": "integer", "description": d} }
func flg(d string) obj { return obj{"type": "boolean", "description": d} }

var tools = []tool{
	{"start", "Start a private headless p9wm (warren policy) and attach to it, replacing one started before.", obj{
		"size":    str("screen size, default 1024x768"),
		"wayland": flg("run the Wayland bridge too (kitty); default true"),
		"ns":      flg("run programs in namespaces with /wm (needs p9mountd, and a p9d it trusts: $P9D, default the one beside p9mcp)"),
		"term":    str("command for new Plan 9 windows, default 9term"),
		"init":    str("policy file instead of the built-in warren"),
	}, nil, start},
	{"attach", "Attach to a p9wm that is already running, such as the user's own session. Input then goes to that screen.", obj{
		"srv": str("its srv directory (p9wm -srv), default $P9SRV or $XDG_RUNTIME_DIR/p9/srv"),
	}, nil, attach},
	{"screenshot", "The screen as an image, or one window: smaller, and whatever covers it.", obj{
		"window": num("the window's id (see windows); default all of the screen"),
		"wait":   num("milliseconds to wait first, for programs to draw"),
	}, nil, screenshot},
	{"key", "Press keys, one after another: \"super-return\", \"ctrl-c\", \"super-shift-2 a esc\".", obj{
		"keys": str("keys separated by spaces; modifiers shift ctrl alt super"),
	}, []string{"keys"}, key},
	{"type", "Type text; a newline is Return.", obj{"text": str("the text")}, []string{"text"}, typeText},
	{"mouse", "Move the mouse, click, or drag from x y to x2 y2.", obj{
		"x": num("x"), "y": num("y"), "x2": num("drag: end x"), "y2": num("drag: end y"),
		"action":  obj{"type": "string", "enum": []string{"move", "click", "drag"}, "description": "default move"},
		"buttons": num("1 left, 2 middle, 4 right, 8 wheel up, 16 wheel down; default 1 for click and drag"),
		"mods":    num("modifiers held: 1 shift, 2 ctrl, 4 alt, 8 super; add them up"),
	}, []string{"x", "y"}, mouse},
	{"windows", "List monitors and windows: id, rectangle, state, label.", obj{}, nil, windows},
	{"ctl", "Write a message to /wm/ctl (new, outputs NAME WxH ..., reload, unfocus) or, with path, to another file such as win/3/ctl.", obj{
		"command": str("the message"), "path": str("file, default ctl"),
	}, []string{"command"}, ctl},
	{"read", "Read a file of p9wm's tree: ctl, outputs, snarf, win/N/ctl, win/N/label.", obj{
		"path": str("the file"),
	}, []string{"path"}, readTool},
	{"log", "The end of the log of the p9wm that start ran, programs' errors included.", obj{}, nil, showLog},
	{"stop", "Quit the p9wm that start ran; from an attached one, just detach.", obj{}, nil, stop},
}

func text(s string) []obj { return []obj{{"type": "text", "text": s}} }

const help = `usage: p9mcp

An MCP server on standard input and output, for an AI assistant to see and
drive p9wm. The assistant starts it: .mcp.json registers it.
`

func main() {
	log.SetFlags(0)
	log.SetPrefix("p9mcp: ")
	usage.Parse(help)
	defer stop(nil)
	in := bufio.NewReader(os.Stdin)
	enc := json.NewEncoder(os.Stdout)
	for {
		line, err := in.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			var r request
			if e := json.Unmarshal(line, &r); e != nil {
				enc.Encode(obj{"jsonrpc": "2.0", "id": nil, "error": obj{"code": -32700, "message": e.Error()}})
			} else if len(r.ID) > 0 { // the rest are notifications
				res, code, e := handle(&r)
				if e != nil {
					enc.Encode(obj{"jsonrpc": "2.0", "id": r.ID, "error": obj{"code": code, "message": e.Error()}})
				} else {
					enc.Encode(obj{"jsonrpc": "2.0", "id": r.ID, "result": res})
				}
			}
		}
		if err != nil {
			return
		}
	}
}

func handle(r *request) (any, int, error) {
	switch r.Method {
	case "initialize":
		var p struct{ ProtocolVersion string }
		json.Unmarshal(r.Params, &p)
		if p.ProtocolVersion == "" {
			p.ProtocolVersion = "2025-06-18"
		}
		return obj{"protocolVersion": p.ProtocolVersion, "capabilities": obj{"tools": obj{}},
			"serverInfo": obj{"name": "p9wm", "version": "0.1"}}, 0, nil
	case "ping":
		return obj{}, 0, nil
	case "tools/list":
		l := []obj{}
		for _, t := range tools {
			s := obj{"type": "object", "properties": t.props}
			if t.required != nil {
				s["required"] = t.required
			}
			l = append(l, obj{"name": t.name, "description": t.desc, "inputSchema": s})
		}
		return obj{"tools": l}, 0, nil
	case "tools/call":
		var p struct {
			Name      string
			Arguments json.RawMessage
		}
		if err := json.Unmarshal(r.Params, &p); err != nil {
			return nil, -32602, err
		}
		for _, t := range tools {
			if t.name != p.Name {
				continue
			}
			a := &args{}
			if len(p.Arguments) > 0 {
				if err := json.Unmarshal(p.Arguments, a); err != nil {
					return nil, -32602, err
				}
			}
			c, err := t.run(a)
			if err != nil {
				return obj{"content": text(err.Error()), "isError": true}, 0, nil
			}
			return obj{"content": c}, 0, nil
		}
		return nil, -32602, fmt.Errorf("no tool %q", p.Name)
	}
	return nil, -32601, fmt.Errorf("no method %q", r.Method)
}

// ---- the session ----

var (
	desk *wmsrv.WM
	proc *exec.Cmd // ours, if start made it
	nsd  *exec.Cmd // its p9d, with ns
	dead chan struct{}
	dir  string // its files, and the screenshots'
)

func dial(srv string) (err error) {
	desk, err = wmsrv.DialAt(srv)
	return err
}

func start(a *args) ([]obj, error) {
	stop(nil)
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	bin := filepath.Dir(exe)
	if dir, err = os.MkdirTemp("", "p9mcp"); err != nil {
		return nil, err
	}
	for _, d := range []string{"ns", "srv", "run", "cfg"} {
		os.Mkdir(filepath.Join(dir, d), 0700)
	}
	if a.Size == "" {
		a.Size = "1024x768"
	}
	argv := []string{"-b", "headless", "-size", a.Size}
	if a.Wayland == nil || *a.Wayland {
		argv = append(argv, "-wl")
	}
	if a.Ns {
		argv = append(argv, "-ns")
	}
	if a.Term != "" {
		argv = append(argv, "-term", a.Term)
	}
	if a.Init != "" {
		argv = append(argv, "-init", a.Init)
	}
	lf, err := os.Create(filepath.Join(dir, "log"))
	if err != nil {
		return nil, err
	}
	defer lf.Close()
	c := exec.Command(filepath.Join(bin, "p9wm"), argv...)
	c.Stdout, c.Stderr = lf, lf
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	c.Env = append(os.Environ(), "NAMESPACE="+dir+"/ns", "P9SRV="+dir+"/srv",
		"XDG_RUNTIME_DIR="+dir+"/run", "PATH="+bin+":"+bin+"/9:"+os.Getenv("PATH"))
	if a.Init == "" { // the built-in policy, not the user's
		c.Env = append(c.Env, "XDG_CONFIG_HOME="+dir+"/cfg")
	}
	if a.Ns { // p9wm's programs mount /wm through it
		d := exec.Command(cmp.Or(os.Getenv("P9D"), filepath.Join(bin, "p9d")), "-srv", dir+"/srv")
		d.Stdout, d.Stderr, d.Env = lf, lf, c.Env
		if err := d.Start(); err != nil {
			stop(nil)
			return nil, err
		}
		nsd = d
		for i := 0; i < 40; i++ {
			if _, err := os.Stat(dir + "/srv/p9d"); err == nil {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	if err := c.Start(); err != nil {
		stop(nil)
		return nil, err
	}
	proc, dead = c, make(chan struct{})
	go func(d chan struct{}) { c.Wait(); close(d) }(dead)
	for i := 0; i < 100; i++ {
		if err = dial(dir + "/srv"); err == nil {
			return text("p9wm " + strings.Join(argv, " ") + " is running; its files are in " + dir), nil
		}
		select {
		case <-dead:
			i = 100
		case <-time.After(50 * time.Millisecond):
		}
	}
	l := tail()
	stop(nil)
	return nil, fmt.Errorf("p9wm didn't start: %v\n%s", err, l)
}

func attach(a *args) ([]obj, error) {
	stop(nil)
	srv := a.Srv
	if srv == "" {
		srv = wmsrv.SrvDir()
	}
	if err := dial(srv); err != nil {
		return nil, err
	}
	var err error
	if dir, err = os.MkdirTemp("", "p9mcp"); err != nil {
		return nil, err
	}
	return text("attached to " + srv + "/wsys"), nil
}

func stop(*args) ([]obj, error) {
	if proc != nil {
		if desk != nil {
			write("ctl", "quit")
		}
		select {
		case <-dead:
		case <-time.After(3 * time.Second):
			syscall.Kill(-proc.Process.Pid, syscall.SIGKILL)
			<-dead
		}
	}
	if desk != nil {
		desk.Close()
	}
	if nsd != nil {
		nsd.Process.Kill()
		nsd.Wait()
	}
	if dir != "" {
		os.RemoveAll(dir)
	}
	proc, nsd, desk, dir = nil, nil, nil, ""
	return text("stopped"), nil
}

var errNone = errors.New("no p9wm: use start or attach first")

func open(path string, mode uint8) (*client9p.Fid, context.Context, context.CancelFunc, error) {
	if desk == nil {
		return nil, nil, nil, errNone
	}
	if path == "event" || strings.HasSuffix(path, "/event") {
		return nil, nil, nil, errors.New("event blocks; use windows")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	f, err := desk.Root.OpenPath(ctx, path, mode)
	if err != nil {
		cancel()
		return nil, nil, nil, fmt.Errorf("%s: %w", path, err)
	}
	return f, ctx, cancel, nil
}

func read(path string) (string, error) {
	f, ctx, cancel, err := open(path, proto.OREAD)
	if err != nil {
		return "", err
	}
	defer cancel()
	defer f.Clunk()
	b, err := f.ReadAll(ctx)
	return string(b), err
}

func write(path, s string) error {
	f, ctx, cancel, err := open(path, proto.OWRITE)
	if err != nil {
		return err
	}
	defer cancel()
	_, err = f.WriteAt(ctx, []byte(s), 0)
	if e := f.Clunk(); err == nil {
		err = e // text files act on the close
	}
	return err
}

// ---- tools ----

func screenshot(a *args) ([]obj, error) {
	if desk == nil {
		return nil, errNone
	}
	time.Sleep(time.Duration(min(a.Wait, 20000)) * time.Millisecond)
	if a.Window != 0 {
		s, err := read(fmt.Sprintf("win/%d/window.png", a.Window))
		if err != nil {
			return nil, err
		}
		return []obj{{"type": "image", "mimeType": "image/png", "data": base64.StdEncoding.EncodeToString([]byte(s))}}, nil
	}
	p := filepath.Join(dir, "shot.ppm")
	if err := write("ctl", "dump "+p); err != nil {
		return nil, err
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	im, err := ppm(b)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := png.Encode(&out, im); err != nil {
		return nil, err
	}
	return []obj{{"type": "image", "mimeType": "image/png",
		"data": base64.StdEncoding.EncodeToString(out.Bytes())}}, nil
}

func ppm(b []byte) (image.Image, error) {
	var w, h, m int
	r := bytes.NewReader(b)
	if _, err := fmt.Fscanf(r, "P6\n%d %d\n%d\n", &w, &h, &m); err != nil {
		return nil, err
	}
	pix, _ := io.ReadAll(r)
	if len(pix) < 3*w*h {
		return nil, errors.New("short dump")
	}
	im := image.NewNRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < w*h; i++ {
		copy(im.Pix[4*i:], pix[3*i:3*i+3])
		im.Pix[4*i+3] = 255
	}
	return im, nil
}

var keynames = map[string]rune{
	"return": 10, "enter": 10, "tab": 9, "space": 32, "esc": 27, "escape": 27,
	"backspace": 8, "delete": 127, "up": 0xF00E, "down": 0x80, "left": 0xF011,
	"right": 0xF012, "home": 0xF00D, "end": 0xF018, "pgup": 0xF00F, "pgdown": 0xF013,
}

var modbits = map[string]int{"shift": 1, "ctrl": 2, "ctl": 2, "alt": 4, "super": 8}

func parseKey(s string) (rune, int, error) {
	mods := 0
	for {
		m, rest, ok := strings.Cut(s, "-")
		b := modbits[strings.ToLower(m)]
		if !ok || b == 0 || rest == "" {
			break
		}
		mods |= b
		s = rest
	}
	if r, ok := keynames[strings.ToLower(s)]; ok {
		return r, mods, nil
	}
	var n int
	if c, _ := fmt.Sscanf(strings.ToLower(s), "f%d", &n); c == 1 && n >= 1 && n <= 12 {
		return rune(0xF000 + n), mods, nil
	}
	if utf8.RuneCountInString(s) != 1 {
		return 0, 0, fmt.Errorf("unknown key %q", s)
	}
	r, _ := utf8.DecodeRuneInString(s)
	return r, mods, nil
}

func key(a *args) ([]obj, error) {
	for _, k := range strings.Fields(a.Keys) {
		r, m, err := parseKey(k)
		if err != nil {
			return nil, err
		}
		if err := write("ctl", fmt.Sprintf("rune 0x%X %d", r, m)); err != nil {
			return nil, err
		}
	}
	return text("ok"), nil
}

func typeText(a *args) ([]obj, error) {
	for i, l := range strings.Split(a.Text, "\n") {
		if i > 0 {
			if err := write("ctl", "rune 0xA"); err != nil {
				return nil, err
			}
		}
		if l != "" {
			if err := write("ctl", "key "+l); err != nil {
				return nil, err
			}
		}
	}
	return text("ok"), nil
}

func mouse(a *args) ([]obj, error) {
	if a.X == nil || a.Y == nil {
		return nil, errors.New("x and y are needed")
	}
	b := a.Buttons
	if b == 0 {
		b = 1
	}
	type ev struct{ x, y, b int }
	x, y := *a.X, *a.Y
	evs := []ev{{x, y, 0}}
	switch a.Action {
	case "", "move":
		evs[0].b = a.Buttons
	case "click":
		evs = append(evs, ev{x, y, b}, ev{x, y, 0})
	case "drag":
		if a.X2 == nil || a.Y2 == nil {
			return nil, errors.New("drag needs x2 and y2")
		}
		evs = append(evs, ev{x, y, b})
		for i := 1; i <= 8; i++ {
			evs = append(evs, ev{x + (*a.X2-x)*i/8, y + (*a.Y2-y)*i/8, b})
		}
		evs = append(evs, ev{*a.X2, *a.Y2, 0})
	default:
		return nil, fmt.Errorf("unknown action %q", a.Action)
	}
	for _, e := range evs {
		if err := write("ctl", fmt.Sprintf("mouse %d %d %d %d", e.x, e.y, e.b, a.Mods)); err != nil {
			return nil, err
		}
		time.Sleep(10 * time.Millisecond)
	}
	return text("ok"), nil
}

func windows(*args) ([]obj, error) {
	o, err := read("outputs")
	if err != nil {
		return nil, err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "monitors (name minx miny maxx maxy pointer):\n%swindows:\n", o)
	f, ctx, cancel, err := open("win", proto.OREAD)
	if err != nil {
		return nil, err
	}
	defer cancel()
	defer f.Clunk()
	raw, err := f.ReadAll(ctx)
	if err != nil {
		return nil, err
	}
	for len(raw) >= 2 {
		n := 2 + int(binary.LittleEndian.Uint16(raw))
		if n > len(raw) {
			return nil, errors.New("bad directory entry")
		}
		d, err := proto.UnmarshalDir(raw[:n])
		if err != nil {
			return nil, err
		}
		raw = raw[n:]
		c, _ := read("win/" + d.Name + "/ctl")
		l, _ := read("win/" + d.Name + "/label")
		fmt.Fprintf(&b, "%s: %s %q\n", d.Name, strings.Join(strings.Fields(c), " "), strings.TrimSpace(l))
	}
	return text(b.String()), nil
}

func ctl(a *args) ([]obj, error) {
	p := a.Path
	if p == "" {
		p = "ctl"
	}
	if err := write(p, a.Command); err != nil {
		return nil, err
	}
	return text("ok"), nil
}

func readTool(a *args) ([]obj, error) {
	s, err := read(a.Path)
	if err != nil {
		return nil, err
	}
	return text(s), nil
}

func tail() string {
	b, _ := os.ReadFile(filepath.Join(dir, "log"))
	if len(b) > 8000 {
		b = b[len(b)-8000:]
	}
	return string(b)
}

func showLog(*args) ([]obj, error) {
	if proc == nil {
		return nil, errors.New("only for a p9wm that start ran")
	}
	return text(tail()), nil
}
