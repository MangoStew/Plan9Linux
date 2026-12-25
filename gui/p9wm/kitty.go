//go:build cgo

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"plan9linux/gui/wmsrv"
)

// The text of a kitty's window, by kitty's remote control. It listens on
// $P9SRV/kitty-ANYTHING if it was started with
//
//	--listen-on unix:$P9SRV/kitty-ANYTHING -o allow_remote_control=socket-only
//
// as warren does. A kitty with our patch says which windows of p9wm its are.

type kittyWindow struct {
	ID       int    `json:"id"`
	Active   bool   `json:"is_active"`
	AtPrompt bool   `json:"at_prompt"`
	Cmdline  string `json:"last_reported_cmdline"`
	Status   int    `json:"last_cmd_exit_status"`
}

var (
	kittyMu   sync.Mutex
	lastKitty struct { // whom findKitty found last: to list all windows takes kitty longer
		id, window int
		sock       string
	}
)

// findKitty is the socket and the kitty window that p9wm's window id shows.
func findKitty(id int) (sock string, w kittyWindow, err error) {
	kittyMu.Lock()
	last := lastKitty
	kittyMu.Unlock()
	if last.id == id {
		if sock, w, err = askKitties(id, []string{last.sock}, map[string]any{"match": fmt.Sprintf("id:%d", last.window)}); err == nil {
			return sock, w, nil
		}
	}
	socks, _ := filepath.Glob(filepath.Join(os.Getenv("P9SRV"), "kitty-*"))
	if sock, w, err = askKitties(id, socks, nil); err == nil {
		kittyMu.Lock()
		lastKitty.id, lastKitty.window, lastKitty.sock = id, w.ID, sock
		kittyMu.Unlock()
	}
	return sock, w, err
}

func askKitties(id int, socks []string, which map[string]any) (sock string, w kittyWindow, err error) {
	for _, sock := range socks {
		var all []struct {
			ID   int `json:"platform_window_id"`
			Tabs []struct {
				Active  bool          `json:"is_active"`
				Windows []kittyWindow `json:"windows"`
			} `json:"tabs"`
		}
		s, err := kittyAsk(sock, "ls", which)
		if err != nil || json.Unmarshal([]byte(s), &all) != nil {
			continue
		}
		for _, o := range all {
			for _, t := range o.Tabs {
				for _, w := range t.Windows {
					if o.ID == id && t.Active && w.Active {
						return sock, w, nil
					}
				}
			}
		}
	}
	return "", w, errNoText
}

func getText(sock string, w kittyWindow, extent string) (string, error) {
	s, err := kittyAsk(sock, "get-text", map[string]any{"match": fmt.Sprintf("id:%d", w.ID), "extent": extent})
	if s = strings.TrimRight(s, "\n"); s != "" {
		s += "\n" // not the empty rows below
	}
	return s, err
}

func kittyText(id int) (string, error) {
	sock, w, err := findKitty(id)
	if err != nil {
		return "", err
	}
	return getText(sock, w, "all")
}

// lastCommand is win/N/cmd: the last command of the shell in window id, as
// kitty's shell integration has it.
func lastCommand(id int) (string, error) {
	sock, w, err := findKitty(id)
	if err != nil {
		return "", err
	}
	out, err := getText(sock, w, "last_cmd_output")
	if err != nil {
		return "", err
	}
	all, err := getText(sock, w, "all")
	if err != nil {
		return "", err
	}
	out = wmsrv.LastOutput(all, w.Cmdline, out, w.AtPrompt)
	b, err := json.Marshal(wmsrv.Command{Prompt: w.AtPrompt, Status: w.Status, Cmd: w.Cmdline, Output: out})
	return string(b) + "\n", err
}

func kittyAsk(sock, cmd string, payload map[string]any) (string, error) {
	c, err := net.DialTimeout("unix", sock, time.Second)
	if err != nil {
		return "", err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	m := map[string]any{"cmd": cmd, "version": []int{0, 26, 0}}
	if payload != nil {
		m["payload"] = payload
	}
	b, _ := json.Marshal(m)
	if _, err := fmt.Fprintf(c, "\x1bP@kitty-cmd%s\x1b\\", b); err != nil {
		return "", err
	}
	var s []byte
	for buf := make([]byte, 64<<10); !bytes.HasSuffix(s, []byte("\x1b\\")); {
		n, err := c.Read(buf)
		if s = append(s, buf[:n]...); err != nil {
			return "", err
		}
	}
	var a struct {
		OK    bool   `json:"ok"`
		Data  string `json:"data"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(bytes.TrimSuffix(bytes.TrimPrefix(s, []byte("\x1bP@kitty-cmd")), []byte("\x1b\\")), &a); err != nil {
		return "", err
	}
	if !a.OK {
		return "", errors.New("kitty: " + a.Error)
	}
	return a.Data, nil
}
