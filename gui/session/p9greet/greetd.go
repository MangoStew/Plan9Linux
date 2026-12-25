package main

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"strings"
)

// greetd is our end of greetd's socket (greetd-ipc(7)): a request, and what it
// says to it, both JSON.
type greetd struct {
	conn  io.ReadWriter
	event func(line string) // for login/event
	asked bool              // it waits for an answer
	ready bool              // they are who they say
}

type request struct {
	Type     string   `json:"type"`
	Username string   `json:"username,omitempty"`
	Response *string  `json:"response,omitempty"`
	Cmd      []string `json:"cmd,omitempty"`
	Env      []string `json:"env,omitempty"`
}

type response struct {
	Type        string `json:"type"`
	ErrorType   string `json:"error_type"`
	Description string `json:"description"`
	MessageType string `json:"auth_message_type"`
	Message     string `json:"auth_message"`
}

func (g *greetd) say(what, text string) {
	text = strings.Map(func(r rune) rune {
		if r < ' ' {
			return ' '
		}
		return r
	}, text)
	g.event(strings.TrimSpace(what + " " + text))
}

// ask sends one request and waits for what it says to it.
func (g *greetd) ask(q request) (r response, err error) {
	b, err := json.Marshal(q)
	if err != nil {
		return r, err
	}
	if _, err := g.conn.Write(append(binary.NativeEndian.AppendUint32(nil, uint32(len(b))), b...)); err != nil {
		return r, err
	}
	var n [4]byte
	if _, err := io.ReadFull(g.conn, n[:]); err != nil {
		return r, err
	}
	l := binary.NativeEndian.Uint32(n[:])
	if l > 1<<20 {
		return r, errors.New("too long an answer")
	}
	b = make([]byte, l)
	if _, err := io.ReadFull(g.conn, b); err != nil {
		return r, err
	}
	return r, json.Unmarshal(b, &r)
}

// step sends a request of a login, and passes on what follows from it, until
// there is a question, or it is over. After an error it must be cancelled:
// greetd 0.10 says that it does so itself, but then refuses the next login.
func (g *greetd) step(q request) error {
	g.asked, g.ready = false, false
	for {
		r, err := g.ask(q)
		if err != nil {
			return err
		}
		switch r.Type {
		case "success":
			g.ready = true
			g.say("ready", "")
			return nil
		case "error":
			log.Printf("greetd: %s: %s", r.ErrorType, r.Description)
			if r.ErrorType != "auth_error" { // else it is PAM's name for a wrong password
				g.say("error", r.Description)
			}
			err := g.cancel()
			g.say("denied", "")
			return err
		case "auth_message":
			switch r.MessageType {
			case "secret", "visible":
				g.asked = true
				g.say(map[string]string{"secret": "ask", "visible": "show"}[r.MessageType], r.Message)
				return nil
			case "info":
				g.say("say", r.Message)
			case "error":
				g.say("error", r.Message)
			default:
				return fmt.Errorf("a message of type %q", r.MessageType)
			}
			q = request{Type: "post_auth_message_response"} // seen
		default:
			return fmt.Errorf("an answer of type %q", r.Type)
		}
	}
}

func (g *greetd) cancel() error {
	g.asked, g.ready = false, false
	_, err := g.ask(request{Type: "cancel_session"})
	return err
}

// serve does what login/ctl was told, a line each, until there is a session.
func (g *greetd) serve(lines <-chan string) error {
	for l := range lines {
		verb, rest, _ := strings.Cut(l, " ")
		var err error
		switch verb {
		case "user":
			if g.asked || g.ready {
				err = g.cancel()
			}
			if err == nil {
				err = g.step(request{Type: "create_session", Username: rest})
			}
		case "answer":
			if g.asked { // else it came too late
				err = g.step(request{Type: "post_auth_message_response", Response: &rest})
			}
		case "cancel":
			if g.asked || g.ready {
				err = g.cancel()
				g.say("denied", "")
			}
		case "start":
			if !g.ready {
				continue
			}
			g.ready = false
			var a response
			a, err = g.ask(request{Type: "start_session", Cmd: sessionCmd(rest), Env: sessionEnv()})
			if err == nil && a.Type == "success" {
				g.say("started", "")
				return nil
			}
			if err == nil {
				g.say("error", a.Description)
				err = g.cancel()
				g.say("denied", "")
			}
		case "poweroff", "reboot", "suspend":
			power(verb)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// sessionCmd is cmd, a line for sh, as greetd wants it: greetd puts spaces
// between the words, "exec" before them, and has sh read that.
func sessionCmd(cmd string) []string { return []string{"/bin/sh", "-c", quoted(cmd)} }

// sessionEnv is how things are on this machine: a session gets nothing of the
// greeter's environment by itself. P9LOGIN tells p9run that the password was
// just asked for, so that it doesn't start locked.
func sessionEnv() []string {
	env := []string{"P9LOGIN=1"}
	for _, k := range []string{"LIBSEAT_BACKEND", "P9WM_GPU", "XKB_DEFAULT_LAYOUT", "XKB_DEFAULT_VARIANT",
		"XKB_DEFAULT_OPTIONS", "XKB_DEFAULT_MODEL", "XKB_DEFAULT_RULES"} {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	return env
}

// power, where nobody here is root: by logind, else sudo, as in p9ui's power.lua.
func power(verb string) {
	plain := "sudo -n " + verb
	if verb == "suspend" {
		plain = "echo mem | sudo -n tee /sys/power/state >/dev/null"
	}
	if out, err := exec.Command("sh", "-c", "if command -v loginctl >/dev/null; then loginctl "+verb+"; else "+plain+"; fi").CombinedOutput(); err != nil {
		log.Printf("%s didn't work: %v: %s", verb, err, out)
	}
}
