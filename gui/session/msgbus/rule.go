package msgbus

import (
	"errors"
	"strconv"
	"strings"

	"github.com/godbus/dbus/v5"
)

// rule is a match rule: which signals a program wants.
type rule struct {
	typ                                      dbus.Type // 0: any
	sender, iface, member, path, under, dest string
	args                                     []argRule
}

type argRule struct {
	n    int
	how  byte // 0: the same; 'p': argNpath; 'n': arg0namespace
	text string
}

const maxArgs = 64

var errRule = errors.New("a bad match rule")

func parseRule(s string) (r rule, err error) {
	for s = strings.TrimSpace(s); s != ""; s = strings.TrimLeft(s, ", ") {
		k, rest, ok := strings.Cut(s, "=")
		if !ok {
			return r, errRule
		}
		var v strings.Builder
		quoted, i := false, 0
		for ; i < len(rest) && (quoted || rest[i] != ','); i++ {
			switch {
			case rest[i] == '\'':
				quoted = !quoted
			case !quoted && rest[i] == '\\' && i+1 < len(rest) && rest[i+1] == '\'':
				i++
				v.WriteByte('\'')
			default:
				v.WriteByte(rest[i])
			}
		}
		if quoted {
			return r, errRule
		}
		s = rest[i:]
		switch k, v := strings.TrimSpace(k), v.String(); k {
		case "type":
			r.typ = map[string]dbus.Type{"signal": dbus.TypeSignal, "method_call": dbus.TypeMethodCall, "method_return": dbus.TypeMethodReply, "error": dbus.TypeError}[v]
			if r.typ == 0 {
				return r, errRule
			}
		case "sender":
			r.sender = v
		case "interface":
			r.iface = v
		case "member":
			r.member = v
		case "path":
			r.path = v
		case "path_namespace":
			r.under = strings.TrimSuffix(v, "/")
		case "destination":
			r.dest = v
		case "eavesdrop": // nobody does, but by BecomeMonitor
		default:
			n, ok := strings.CutPrefix(k, "arg")
			a := argRule{text: v}
			if p, is := strings.CutSuffix(n, "path"); is {
				n, a.how = p, 'p'
			} else if n == "0namespace" {
				n, a.how = "0", 'n'
			}
			a.n, err = strconv.Atoi(n)
			if !ok || err != nil || a.n < 0 || a.n >= maxArgs || len(r.args) >= maxArgs {
				return r, errRule
			}
			r.args = append(r.args, a)
		}
	}
	return r, nil
}

// fits: owns says whether who sent m has a name.
func (r *rule) fits(m *message, owns func(name string) bool) bool {
	is := func(want, s string) bool { return want == "" || want == s }
	path := m.field[fPath]
	if r.typ != 0 && r.typ != m.typ || !is(r.iface, m.field[fInterface]) || !is(r.member, m.field[fMember]) || !is(r.path, path) ||
		!is(r.dest, m.field[fDestination]) || r.under != "" && !within(path, r.under, '/') ||
		!is(r.sender, m.field[fSender]) && !owns(r.sender) {
		return false
	}
	for _, a := range r.args {
		args := m.arguments()
		if a.n >= len(args) {
			return false
		}
		s, ok := args[a.n].(string)
		if p, is := args[a.n].(dbus.ObjectPath); is && a.how == 'p' {
			s, ok = string(p), true
		}
		switch {
		case !ok:
			return false
		case a.how == 'n' && !within(s, a.text, '.'),
			a.how == 0 && s != a.text,
			// either is a directory that the other is in
			a.how == 'p' && s != a.text && !(strings.HasSuffix(a.text, "/") && strings.HasPrefix(s, a.text)) && !(strings.HasSuffix(s, "/") && strings.HasPrefix(a.text, s)):
			return false
		}
	}
	return true
}

// within: "a/b" is within "a", and so is "a".
func within(s, in string, sep byte) bool {
	return strings.HasPrefix(s, in) && (len(s) == len(in) || s[len(in)] == sep)
}
