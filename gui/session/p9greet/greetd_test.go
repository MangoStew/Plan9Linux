package main

import (
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"os/exec"
	"reflect"
	"strings"
	"testing"
)

// fakeGreetd answers each request with the next of answers, and returns them.
func fakeGreetd(t *testing.T, c net.Conn, answers []string) <-chan []map[string]any {
	done := make(chan []map[string]any, 1)
	go func() {
		var got []map[string]any
		defer func() { c.Close(); done <- got }()
		for {
			var n uint32
			if binary.Read(c, binary.NativeEndian, &n) != nil {
				return
			}
			b := make([]byte, n)
			io.ReadFull(c, b)
			var m map[string]any
			if err := json.Unmarshal(b, &m); err != nil {
				t.Errorf("%q: %v", b, err)
			}
			got = append(got, m)
			if len(answers) == 0 {
				t.Errorf("a request too many: %s", b)
				return
			}
			binary.Write(c, binary.NativeEndian, uint32(len(answers[0])))
			io.WriteString(c, answers[0])
			answers = answers[1:]
		}
	}()
	return done
}

func TestGreetd(t *testing.T) {
	t.Setenv("XKB_DEFAULT_LAYOUT", "de")
	const ask = `{"type":"auth_message","auth_message_type":"secret","auth_message":"Password: "}`
	const ok = `{"type":"success"}`
	conn, far := net.Pipe()
	reqs := fakeGreetd(t, far, []string{
		ask, `{"type":"error","error_type":"auth_error","description":"AUTH_ERR"}`, ok,
		ask, ok, // cancelled
		`{"type":"auth_message","auth_message_type":"info","auth_message":"two\nlines"}`, ask, ok, ok,
	})
	lines, said := make(chan string), make(chan string, 9)
	ended := make(chan error, 1)
	go func() {
		ended <- (&greetd{conn: conn, event: func(l string) { said <- l }}).serve(lines)
		conn.Close()
	}()
	for _, s := range []struct {
		line string
		want []string
	}{
		{"start exec no", nil}, // before a login: nothing
		{"answer early", nil},
		{"user glenda", []string{"ask Password:"}},
		{"answer wrong", []string{"denied"}},
		{"user glenda", []string{"ask Password:"}},
		{"cancel", []string{"denied"}},
		{"user glenda", []string{"say two lines", "ask Password:"}},
		{"answer  p w ", []string{"ready"}},
		{"start exec 'a b' c", []string{"started"}},
	} {
		lines <- s.line
		for _, want := range s.want {
			if got := <-said; got != want {
				t.Fatalf("%q: it said %q, want %q", s.line, got, want)
			}
		}
	}
	if err := <-ended; err != nil {
		t.Error(err)
	}
	got := <-reqs
	want := []string{"create_session", "post_auth_message_response", "cancel_session", "create_session", "cancel_session",
		"create_session", "post_auth_message_response", "post_auth_message_response", "start_session"}
	var types []string
	for _, m := range got {
		types = append(types, m["type"].(string))
	}
	if !reflect.DeepEqual(types, want) {
		t.Fatalf("asked %q, want %q", types, want)
	}
	if got[6]["response"] != nil || got[7]["response"] != " p w " {
		t.Errorf("answers %v, %v", got[6], got[7])
	}
	if e := strings.Join(strs(got[8]["env"]), " "); !strings.Contains(e, "XKB_DEFAULT_LAYOUT=de") || !strings.Contains(e, "P9LOGIN=1") {
		t.Errorf("env %v", e)
	}
}

func strs(v any) (l []string) {
	for _, s := range v.([]any) {
		l = append(l, s.(string))
	}
	return l
}

// An empty answer is one; "seen" has none.
func TestEmptyAnswer(t *testing.T) {
	empty := ""
	b, _ := json.Marshal(request{Type: "x", Response: &empty})
	if string(b) != `{"type":"x","response":""}` {
		t.Errorf("%s", b)
	}
}

// What greetd makes of the command, in greetd/src/session/worker.rs.
func TestCommand(t *testing.T) {
	cmd := sessionCmd(`exec printf '%s|' 'a b' "it's"`)
	cmd[0] = "sh" // a package is built where there is no /bin/sh
	out, err := exec.Command("sh", "-c", "exec "+strings.Join(cmd, " ")).Output()
	if err != nil || string(out) != "a b|it's|" {
		t.Errorf("got %q, %v", out, err)
	}
}
