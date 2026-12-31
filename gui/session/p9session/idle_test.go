package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDue(t *testing.T) {
	m := time.Minute
	for _, c := range []struct {
		t                    times
		locked, awake, mains bool
		want                 [nsteps]time.Duration
		lockedAt             time.Duration
	}{
		{times{lock: 10 * m, off: 11 * m}, false, false, true, [nsteps]time.Duration{10*m - 30*time.Second, 10 * m, 11 * m, 0}, 0},
		{times{lock: 10 * m, off: 11 * m}, true, false, true, [nsteps]time.Duration{0, 0, m, 0}, 0},
		{times{lock: 10 * m, off: 15 * m}, true, false, true, [nsteps]time.Duration{0, 0, 11 * m, 0}, 10 * m},
		{times{off: m}, false, false, true, [nsteps]time.Duration{45 * time.Second, 0, m, 0}, 0},
		{times{lock: 10 * m, off: 11 * m, suspend: 20 * m, battery: true}, false, false, true, [nsteps]time.Duration{10*m - 30*time.Second, 10 * m, 11 * m, 0}, 0},
		{times{suspend: 20 * m, battery: true}, false, false, false, [nsteps]time.Duration{0, 0, 0, 20 * m}, 0},
		{times{lock: 10 * m, off: 11 * m, suspend: 20 * m}, false, true, false, [nsteps]time.Duration{}, 0},
		{times{lock: 10 * m, off: 11 * m, suspend: 20 * m}, true, true, false, [nsteps]time.Duration{0, 0, m, 0}, 0},
		{times{}, true, false, false, [nsteps]time.Duration{}, 0},
	} {
		if got := c.t.due(c.locked, c.lockedAt, c.awake, c.mains); got != c.want {
			t.Errorf("%+v locked %v awake %v mains %v: %v, not %v", c.t, c.locked, c.awake, c.mains, got, c.want)
		}
	}
}

func TestLight(t *testing.T) {
	sysfs = t.TempDir()
	defer func() { sysfs = "/sys" }()
	d := filepath.Join(sysfs, "class/backlight/panel")
	os.MkdirAll(d, 0755)
	put := func(s string) { os.WriteFile(d+"/brightness", []byte(s), 0644) }
	is := func(want string) {
		t.Helper()
		if got := readLine(d + "/brightness"); got != want {
			t.Error(got, "not", want)
		}
	}
	put("200\n")
	var l light
	l.dim()
	is("200") // not ours
	l.on = true
	l.dim()
	l.dim()
	is("60")
	l.restore()
	is("200")
	l.dim()
	put("100") // by somebody's key
	l.restore()
	is("100")
}
