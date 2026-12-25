// Command p9check tries an init.lua: it starts a p9wm that nobody sees, does
// what it is told, and says what windows there are, and what went wrong.
package main

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"plan9linux/gui/wmsrv"
)

const help = `usage: p9check [-init FILE] [STEP ...]

Try ~/.config/p9wm/init.lua, or FILE, on a private p9wm of 1200 by 800 pixels.
The running desktop isn't touched. Steps, in order:

  new           a window (again: another); new:NAME gives it that title
  key:super-t   press a key: shift- ctrl- alt- super- and a character,
                return, space, tab, esc or an arrow (left right up down)
  click:X,Y     button 1 there
  do:"view 2"   what p9msg do does
  close         the current window
  shot:FILE     the screen, as a PNG, to look at

After each it prints the windows whose place or state is new. Then the errors in
the log. Exit status 1 if there are any.

  p9check new new new key:super-space shot:/tmp/a.png
`

var keys = map[string]rune{"return": 10, "tab": 9, "space": 32, "esc": 27, "up": 0xF00E, "down": 0x80, "left": 0xF011, "right": 0xF012}
var mods = map[string]int{"shift": 1, "ctrl": 2, "alt": 4, "super": 8}

func die(f string, a ...any) {
	fmt.Fprintf(os.Stderr, "p9check: "+f+"\n", a...)
	panic(1)
}

func key(wm *wmsrv.WM, s string) error {
	m := 0
	for {
		a, b, ok := strings.Cut(s, "-")
		if !ok || mods[a] == 0 || b == "" {
			break
		}
		m, s = m|mods[a], b
	}
	r, ok := keys[s]
	if !ok {
		if len([]rune(s)) != 1 {
			return fmt.Errorf("no key %q", s)
		}
		r = []rune(s)[0]
	}
	return wm.Ctl(fmt.Sprintf("rune 0x%X %d", r, m))
}

func ids(wm *wmsrv.WM) []string {
	l := []string{}
	for i := 1; i < 200; i++ {
		if _, err := wm.Read(fmt.Sprintf("win/%d/ctl", i)); err == nil {
			l = append(l, strconv.Itoa(i))
		}
	}
	return l
}

func show(wm *wmsrv.WM, was map[string]string) {
	now := map[string]string{}
	for _, id := range ids(wm) {
		c, _ := wm.Read("win/" + id + "/ctl")
		t, _ := wm.Read("win/" + id + "/label")
		f := strings.Fields(c)
		if len(f) < 6 {
			continue
		}
		n := make([]int, 4)
		for i := range n {
			n[i], _ = strconv.Atoi(f[i])
		}
		now[id] = fmt.Sprintf("%q x=%d y=%d w=%d h=%d %s %s", t, n[0], n[1], n[2]-n[0], n[3]-n[1], f[4], f[5])
		if now[id] != was[id] {
			fmt.Printf("  window %s %s\n", id, now[id])
		}
	}
	for id := range was {
		if now[id] == "" {
			fmt.Printf("  window %s is gone\n", id)
		}
		delete(was, id)
	}
	for id, s := range now {
		was[id] = s
	}
}

func shot(wm *wmsrv.WM, dir, file string) error {
	if err := wm.Ctl("dump " + dir + "/s.ppm"); err != nil {
		return err
	}
	b, err := os.ReadFile(dir + "/s.ppm")
	if err != nil {
		return err
	}
	var w, h, m int
	if _, err := fmt.Fscanf(bytes.NewReader(b), "P6\n%d %d\n%d\n", &w, &h, &m); err != nil {
		return err
	}
	b = b[len(b)-3*w*h:]
	im := image.NewNRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < w*h; i++ {
		copy(im.Pix[4*i:], b[3*i:3*i+3])
		im.Pix[4*i+3] = 255
	}
	f, err := os.Create(file)
	if err != nil {
		return err
	}
	defer f.Close()
	return png.Encode(f, im)
}

func step(wm *wmsrv.WM, dir, s string) error {
	do, arg, _ := strings.Cut(s, ":")
	switch do {
	case "new":
		had := strings.Join(ids(wm), " ") + " "
		if err := wm.Ctl("new sleep 600"); err != nil {
			return err
		}
		if arg == "" {
			return nil
		}
		for _, id := range ids(wm) {
			if !strings.Contains(" "+had, " "+id+" ") {
				return wm.Write("win/"+id+"/label", arg)
			}
		}
	case "key":
		return key(wm, arg)
	case "click":
		var x, y int
		if n, _ := fmt.Sscanf(arg, "%d,%d", &x, &y); n != 2 {
			return fmt.Errorf("click:X,Y")
		}
		for _, b := range []int{0, 1, 0} {
			if err := wm.Ctl(fmt.Sprintf("mouse %d %d %d", x, y, b)); err != nil {
				return err
			}
			time.Sleep(50 * time.Millisecond)
		}
	case "do":
		return wm.Ctl("do " + arg)
	case "close":
		c, err := wm.Read("ctl")
		if f := strings.Fields(c); err == nil && len(f) > 4 && f[4] != "0" {
			return wm.Write("win/"+f[4]+"/ctl", "delete")
		}
		return fmt.Errorf("no current window")
	case "shot":
		return shot(wm, dir, arg)
	default:
		return fmt.Errorf("no such step: p9check -h")
	}
	return nil
}

func main() {
	a := os.Args[1:]
	home, _ := os.UserHomeDir()
	file := filepath.Join(home, ".config/p9wm/init.lua")
	if len(a) > 0 && (a[0] == "-h" || a[0] == "--help") {
		fmt.Print(help)
		return
	}
	if len(a) > 1 && a[0] == "-init" {
		file, a = a[1], a[2:]
	}
	os.Exit(run(file, a))
}

func run(file string, steps []string) (status int) {
	if _, err := os.Stat(file); err != nil {
		fmt.Fprintln(os.Stderr, "p9check:", err)
		return 1
	}
	dir, err := os.MkdirTemp("", "p9check")
	if err != nil {
		fmt.Fprintln(os.Stderr, "p9check:", err)
		return 1
	}
	defer os.RemoveAll(dir)
	for _, d := range []string{"ns", "srv", "run"} {
		os.Mkdir(dir+"/"+d, 0700)
	}
	log, _ := os.Create(dir + "/log")
	c := exec.Command("p9wm", "-b", "headless", "-gpu=off", "-size", "1200x800", "-term", "sleep 600", "-init", file)
	c.Stdout, c.Stderr, c.SysProcAttr = log, log, &syscall.SysProcAttr{Setpgid: true}
	c.Env = append(os.Environ(), "NAMESPACE="+dir+"/ns", "P9SRV="+dir+"/srv", "XDG_RUNTIME_DIR="+dir+"/run")
	if err := c.Start(); err != nil {
		fmt.Fprintln(os.Stderr, "p9check:", err)
		return 1
	}
	defer func() {
		if recover() != nil {
			status = 1
		}
		syscall.Kill(-c.Process.Pid, syscall.SIGKILL)
		c.Wait()
		b, _ := os.ReadFile(dir + "/log")
		bad := ""
		for _, l := range strings.Split(string(b), "\n") {
			if !strings.HasPrefix(l, "p9wm: policy ") && (strings.Contains(l, ".lua") || strings.Contains(l, "lua:") || strings.Contains(l, "warren:")) {
				bad += "  " + l + "\n"
			}
		}
		if bad != "" {
			fmt.Print("ERRORS\n" + bad)
			status = 1
		} else if status == 0 {
			fmt.Println("no errors")
		}
	}()
	var wm *wmsrv.WM
	for i := 0; ; i++ {
		if wm, err = wmsrv.DialAt(dir + "/srv"); err == nil {
			break
		}
		if i == 60 {
			b, _ := os.ReadFile(dir + "/log")
			die("p9wm didn't start: %v\n%s", err, b)
		}
		time.Sleep(50 * time.Millisecond)
	}
	time.Sleep(700 * time.Millisecond) // the bar and panels
	was := map[string]string{}
	for _, s := range steps {
		fmt.Println(s)
		if err := step(wm, dir, s); err != nil {
			die("%s: %v", s, err)
		}
		time.Sleep(350 * time.Millisecond)
		show(wm, was)
	}
	return
}
