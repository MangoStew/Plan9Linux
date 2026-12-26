package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"log"
	"os"
	"regexp"
	"strings"
	"time"

	"plan9linux/gui/wmsrv"
)

// What scripts and agents would else do with several messages and sleeps.
var tasks = map[string]func(*wmsrv.WM, []string){"run": run, "wait": wait, "shot": shot}

const (
	poll    = 25 * time.Millisecond
	late    = 124 // as timeout(1)
	started = 10 * time.Second
	settle  = 300 * time.Millisecond
)

// until calls f until it is true or d is over. It asks less often in time.
func until(d time.Duration, f func() bool) bool {
	end, p := time.Now().Add(d), poll
	for !f() {
		if time.Now().After(end) {
			return false
		}
		time.Sleep(p)
		p = min(p*5/4, 10*poll)
	}
	return true
}

// taskFlags are those of a task, and what comes after them, least words or more.
func taskFlags(name string, def float64, args []string, least int, more func(*flag.FlagSet)) (time.Duration, []string) {
	fs := flag.NewFlagSet(name, flag.ExitOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, topics[name+"h"]) }
	t := fs.Float64("t", def, "")
	if more != nil {
		more(fs)
	}
	fs.Parse(args)
	if fs.NArg() < least {
		fs.Usage()
		os.Exit(2)
	}
	return time.Duration(*t * float64(time.Second)), fs.Args()
}

func run(w *wmsrv.WM, args []string) {
	id, leave := "", false
	d, args := taskFlags("run", 30, args, 1, func(fs *flag.FlagSet) {
		fs.StringVar(&id, "in", "", "")
		fs.BoolVar(&leave, "b", false, "")
	})
	cmd := strings.TrimRight(strings.Join(args, " "), "\n")
	if id == "" {
		id = terminal(w)
	}
	file := "win/" + id + "/"
	var c wmsrv.Command
	var err error
	if !until(started, func() bool { c, err = last(w, id); return err == nil && c.Prompt }) {
		if err != nil {
			log.Fatalf("window %s: %v; nothing typed (p9msg run -h)", id, err)
		}
		log.Fatalf("window %s: still busy with %q; nothing typed", id, c.Cmd)
	}
	// The shell is at its prompt before Return and still just after it. So the
	// command counts as begun when it was seen to run, or when the line typed
	// is no longer the last one.
	before := c.Cmd
	ends := func() bool {
		s, _ := w.Read(file + "text")
		return strings.HasSuffix(strings.TrimRight(s, " \n"), strings.TrimRight(cmd, " "))
	}
	if err := w.Write(file+"paste", cmd); err != nil {
		log.Fatal(err)
	}
	shown := until(time.Second, ends)
	if err := w.Write(file+"type", "\n"); err != nil {
		log.Fatal(err)
	}
	typed, begun := time.Now(), false
	over := func() bool {
		if c, err = last(w, id); err != nil {
			return true // the window is gone: exit
		}
		begun = begun || !c.Prompt || c.Cmd != before || shown && !ends() || !shown && time.Since(typed) > time.Second
		if begun && c.Prompt {
			c, err = last(w, id) // what it had was perhaps from before
			return err != nil || c.Prompt
		}
		return false
	}
	if leave { // a command that can't be run ends at once: say so
		if !until(started, func() bool { return over() || begun }) {
			log.Fatalf("window %s: the command didn't start", id)
		}
		if !until(settle, over) {
			fmt.Println(id)
			return
		}
	}
	done := until(d, over)
	fmt.Fprintf(os.Stderr, "[window %s]\n", id)
	if err != nil {
		log.Fatalf("window %s: %v", id, err)
	}
	if c.Cut {
		log.Print("a long output: the terminal has lost its beginning")
	}
	fmt.Print(c.Output)
	if !done {
		log.Printf("still running after %v; p9msg -r win/%s/cmd", d, id)
		os.Exit(late)
	}
	os.Exit(c.Status)
}

func last(w *wmsrv.WM, id string) (c wmsrv.Command, err error) {
	s, err := w.Read("win/" + id + "/cmd")
	if err == nil {
		err = json.Unmarshal([]byte(s), &c)
	}
	return c, err
}

// terminal has the window manager open one, and is its window.
func terminal(w *wmsrv.WM) string {
	old := map[string]bool{}
	names, err := dir(w, "win")
	if err != nil {
		log.Fatal(err)
	}
	for _, n := range names {
		old[n] = true
	}
	if err := w.Ctl("do terminal"); err != nil {
		log.Fatal(err)
	}
	id := ""
	if !until(started, func() bool {
		names, _ := dir(w, "win")
		for _, n := range names {
			if !old[n] {
				id = n
			}
		}
		return id != ""
	}) {
		log.Fatal("no new terminal came")
	}
	return id
}

func wait(w *wmsrv.WM, args []string) {
	d, args := taskFlags("wait", 10, args, 2, nil)
	re, err := regexp.Compile("(?m)^.*(?:" + strings.Join(args[1:], " ") + ").*$")
	if err != nil {
		log.Fatal(err)
	}
	// follow is for these: a read would wait for ever, whatever SECONDS is
	if f := args[0]; f == "event" || f == "lockstate" || strings.HasSuffix(f, "/event") {
		log.Fatalf("%s never ends: p9msg -f %s", f, f)
	}
	s, line := "", ""
	if !until(d, func() bool {
		s, err = w.Read(args[0])
		if err != nil {
			return false // the window comes later
		}
		line = re.FindString(s)
		return re.MatchString(s)
	}) {
		if err != nil {
			log.Fatal(err)
		}
		fmt.Print(s)
		log.Printf("%s: no such line after %v", args[0], d)
		os.Exit(late)
	}
	fmt.Println(line)
}

func shot(w *wmsrv.WM, args []string) {
	var id, part string
	still := false
	limit, args := taskFlags("shot", 8, args, 1, func(fs *flag.FlagSet) {
		fs.BoolVar(&still, "s", false, "")
		fs.StringVar(&id, "in", "", "")
		fs.StringVar(&part, "r", "", "")
	})
	name, kind := "screen", ".jpg"
	switch {
	case len(args) > 1:
		log.Fatalf("one file, not %q", args)
	case strings.HasSuffix(args[0], ".png"):
		kind = ".png"
	case !strings.HasSuffix(args[0], ".jpg") && !strings.HasSuffix(args[0], ".jpeg"):
		log.Fatalf("%s: neither .jpg nor .png", args[0])
	}
	if id != "" {
		name = "win/" + id + "/window"
	}
	if still {
		settled(limit, func() (string, error) { return w.Read(name + ".jpg") })
	}
	s, err := w.Read(name + kind)
	if err == nil && part != "" {
		s, err = crop(s, part)
	}
	if err == nil {
		err = os.WriteFile(args[0], []byte(s), 0600)
	}
	if err != nil {
		log.Fatal(err)
	}
}

// settled waits until pictures no longer change much: a page has loaded. What
// was just clicked or typed needs a moment to show at all, so not before 1 s;
// and a film never settles, so not after limit.
func settled(limit time.Duration, take func() (string, error)) {
	const need = 600 * time.Millisecond
	begun := time.Now()
	var last image.Image
	since := begun
	for time.Since(begun) < limit {
		s, err := take()
		if err != nil {
			return // the picture itself will say why
		}
		im, _, err := image.Decode(strings.NewReader(s))
		if err != nil {
			return
		}
		if last == nil || !alike(last, im) {
			last, since = im, time.Now()
		}
		if time.Since(since) >= need && time.Since(begun) >= time.Second {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	log.Printf("still changing after %v; this is how it is now", limit)
}

// alike: a cursor or a clock may differ, a thousandth of the picture.
func alike(a, b image.Image) bool {
	r := a.Bounds()
	if r != b.Bounds() {
		return false
	}
	n, bad := 0, 0
	for y := r.Min.Y; y < r.Max.Y; y += 3 {
		for x := r.Min.X; x < r.Max.X; x += 3 {
			r0, g0, b0, _ := a.At(x, y).RGBA()
			r1, g1, b1, _ := b.At(x, y).RGBA()
			d := func(p, q uint32) bool { return max(p, q)-min(p, q) > 0x1800 }
			n++
			if d(r0, r1) || d(g0, g1) || d(b0, b1) {
				bad++
			}
		}
	}
	return bad*1000 <= n
}

// crop is the part X0,Y0,X1,Y1 of a JPEG or PNG, as the same kind.
func crop(pic, part string) (string, error) {
	var r image.Rectangle
	if n, _ := fmt.Sscanf(part, "%d,%d,%d,%d", &r.Min.X, &r.Min.Y, &r.Max.X, &r.Max.Y); n != 4 {
		return "", fmt.Errorf("-r %s: not X0,Y0,X1,Y1", part)
	}
	im, kind, err := image.Decode(strings.NewReader(pic))
	if err != nil {
		return "", err
	}
	if r = r.Intersect(im.Bounds()); r.Min.X >= r.Max.X || r.Min.Y >= r.Max.Y {
		return "", fmt.Errorf("-r %s: outside the picture, which is %v", part, im.Bounds().Max)
	}
	im = im.(interface {
		SubImage(image.Rectangle) image.Image
	}).SubImage(r)
	var b strings.Builder
	if kind == "png" {
		err = png.Encode(&b, im)
	} else {
		err = jpeg.Encode(&b, im, &jpeg.Options{Quality: 90})
	}
	return b.String(), err
}
