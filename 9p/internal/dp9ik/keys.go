package dp9ik

import (
	"bufio"
	"crypto/pbkdf2"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"

	"plan9linux/9p/internal/ed448pak"
)

// Key is a user's key in an authentication domain.
type Key struct {
	Dom, User string
	Auth      string // authentication server; "": none, see Client
	hash      *ed448pak.Hash
}

func NewKey(dom, user, password string) (*Key, error) {
	aes, err := pbkdf2.Key(sha1.New, password, []byte("Plan 9 key derivation"), 9001, 16)
	if err != nil {
		return nil, err
	}
	return newKey(dom, user, aes)
}

func newKey(dom, user string, aes []byte) (*Key, error) {
	if dom == "" || len(dom) >= domLen || user == "" || len(user) >= nameLen ||
		strings.ContainsAny(dom+user, " \t\n\x00@") {
		return nil, errors.New("bad user or domain name")
	}
	return &Key{Dom: dom, User: user, hash: ed448pak.NewHash(aes, user)}, nil
}

// ReadKeys reads a file of factotum(4) keys; others than dp9ik are skipped:
//
//	key proto=dp9ik dom=home user=glenda !password='open sesame'
//
// !hex= (the 16-byte key) may stand for !password=. Ours is auth=HOST: the
// domain's authentication server. The file must be the user's alone.
func ReadKeys(path string) ([]*Key, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if fi.Mode().Perm()&077 != 0 {
		return nil, fmt.Errorf("%s: others can read it (chmod 600)", path)
	}
	var keys []*Key
	sc := bufio.NewScanner(f)
	for n := 1; sc.Scan(); n++ {
		w, err := fields(sc.Text())
		if err != nil {
			return nil, fmt.Errorf("%s:%d: %v", path, n, err)
		}
		if len(w) == 0 || strings.HasPrefix(w[0], "#") {
			continue
		}
		if w[0] != "key" {
			return nil, fmt.Errorf("%s:%d: not a key", path, n)
		}
		at := map[string]string{}
		for _, x := range w[1:] {
			k, v, _ := strings.Cut(x, "=")
			at[k] = v
		}
		if at["proto"] != "dp9ik" {
			continue
		}
		var k *Key
		if h, ok := at["!hex"]; ok {
			aes, herr := hex.DecodeString(h)
			if herr != nil || len(aes) != 16 {
				return nil, fmt.Errorf("%s:%d: !hex wants 32 digits", path, n)
			}
			k, err = newKey(at["dom"], at["user"], aes)
		} else if p := at["!password"]; p != "" {
			k, err = NewKey(at["dom"], at["user"], p)
		} else {
			err = errors.New("no !password")
		}
		if err != nil {
			return nil, fmt.Errorf("%s:%d: %v", path, n, err)
		}
		k.Auth = at["auth"]
		keys = append(keys, k)
	}
	return keys, sc.Err()
}

// fields splits a line at blanks, but for what is in quotes, as in rc.
func fields(s string) ([]string, error) {
	var out []string
	var w strings.Builder
	in, quoted := false, false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\'' && quoted && i+1 < len(s) && s[i+1] == '\'':
			w.WriteByte(c)
			i++
		case c == '\'':
			quoted = !quoted
			in = true
		case (c == ' ' || c == '\t') && !quoted:
			if in {
				out = append(out, w.String())
				w.Reset()
			}
			in = false
		default:
			w.WriteByte(c)
			in = true
		}
	}
	if quoted {
		return nil, errors.New("unclosed quote")
	}
	if in {
		out = append(out, w.String())
	}
	return out, nil
}

// Fields is the splitter, for other files of this kind.
func Fields(s string) ([]string, error) { return fields(s) }
