//go:build cgo

package main

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// A window's text belongs to the terminal in it. 9term gives out its own on
// a socket (its " and "" commands use it), and what a program would write to
// Plan 9's /dev/cons goes to the terminal's tty. So these work in the windows
// p9wm started a program in, and with text only in a 9term, or a kitty that
// listens where kittyText looks.

var errNoText = errors.New("window has no text")

type process struct{ pid, tty, start int }

func stat(pid string) (process, error) {
	b, err := os.ReadFile("/proc/" + pid + "/stat")
	// pid (name) state ppid pgrp session tty ... starttime is the 22nd; the
	// name may have anything in it
	f := strings.Fields(string(b[strings.LastIndexByte(string(b), ')')+1:]))
	if err != nil || len(f) < 20 {
		return process{}, errNoText
	}
	var p process
	p.pid, _ = strconv.Atoi(pid)
	p.tty, _ = strconv.Atoi(f[4])
	p.start, _ = strconv.Atoi(f[19])
	return p, nil
}

// programs are those of window id, the oldest first. They are known by their
// environment, which start gave the first of them: 9term leaves its parent.
func programs(id int) ([]process, error) {
	ents, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	mine := fmt.Sprintf("\x00wsysid=%s/%d\x00", *drawname, id)
	srv := "\x00P9SRV=" + os.Getenv("P9SRV") + "\x00"
	var l []process
	for _, e := range ents {
		if _, err := strconv.Atoi(e.Name()); err != nil {
			continue
		}
		b, err := os.ReadFile("/proc/" + e.Name() + "/environ")
		env := "\x00" + string(b)
		if err != nil || !strings.Contains(env, mine) || !strings.Contains(env, srv) {
			continue
		}
		if p, err := stat(e.Name()); err == nil {
			l = append(l, p)
		}
	}
	slices.SortFunc(l, func(a, b process) int { return cmp.Or(a.start-b.start, a.pid-b.pid) })
	return l, nil
}

func windowText(id int) (string, error) {
	l, err := programs(id)
	if err != nil {
		return "", err
	}
	for _, p := range l {
		name := fmt.Sprintf("/tmp/9term-text.%d", p.pid)
		fi, err := os.Lstat(name)
		if err != nil || fi.Mode()&os.ModeSocket == 0 || int(fi.Sys().(*syscall.Stat_t).Uid) != os.Getuid() {
			continue
		}
		c, err := net.Dial("unix", name)
		if err != nil {
			continue
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(5 * time.Second))
		b, err := io.ReadAll(io.LimitReader(c, 64<<20))
		return string(b), err
	}
	return kittyText(id)
}

// windowTTY opens the terminal in window id for writing.
func windowTTY(id int) (*os.File, error) {
	l, err := programs(id)
	if err != nil {
		return nil, err
	}
	own, _ := stat(strconv.Itoa(os.Getpid())) // p9wm may run in one itself
	for _, p := range l {
		major, minor := p.tty>>8&0xfff, p.tty&0xff|p.tty>>12&0xfff00
		if p.tty == own.tty || major < 136 || major > 143 { // not a pseudo-terminal
			continue
		}
		name := filepath.Join("/dev/pts", strconv.Itoa((major-136)<<20|minor))
		return os.OpenFile(name, os.O_WRONLY|syscall.O_NOCTTY|syscall.O_NONBLOCK, 0)
	}
	return nil, errNoText
}

// writeCons is a write to window id's cons.
func writeCons(id int, p []byte) error {
	f, err := windowTTY(id)
	if err != nil {
		return err
	}
	defer f.Close()
	f.SetWriteDeadline(time.Now().Add(2 * time.Second)) // ^S
	_, err = f.Write(p)
	return err
}
