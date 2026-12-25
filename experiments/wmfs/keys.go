package main

import (
	"fmt"
	"hash/fnv"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// A Key is a press and release: of a character, or of a key with a name.
type Key struct {
	Mods uint32 // held meanwhile
	Char rune   // 0: Code
	Code uint32 // XKB's, 8 more than the kernel's
}

const (
	modShift = 1 << 0
	modCtrl  = 1 << 2
	modAlt   = 1 << 3
	modSuper = 1 << 6
)

var modNames = map[string]uint32{"shift": modShift, "ctrl": modCtrl, "ctl": modCtrl, "control": modCtrl,
	"alt": modAlt, "super": modSuper, "win": modSuper, "meta": modSuper}

type named struct {
	code uint32
	sym  string
}

var keyNames = map[string]named{
	"return": {36, "Return"}, "enter": {36, "Return"}, "tab": {23, "Tab"}, "esc": {9, "Escape"}, "escape": {9, "Escape"},
	"backspace": {22, "BackSpace"}, "delete": {119, "Delete"}, "insert": {118, "Insert"}, "space": {65, "space"},
	"home": {110, "Home"}, "end": {115, "End"}, "pageup": {112, "Prior"}, "pagedown": {117, "Next"},
	"up": {111, "Up"}, "down": {116, "Down"}, "left": {113, "Left"}, "right": {114, "Right"},
	"menu": {135, "Menu"}, "print": {107, "Print"}, "minus": {20, "minus"},
	"f1": {67, "F1"}, "f2": {68, "F2"}, "f3": {69, "F3"}, "f4": {70, "F4"}, "f5": {71, "F5"}, "f6": {72, "F6"},
	"f7": {73, "F7"}, "f8": {74, "F8"}, "f9": {75, "F9"}, "f10": {76, "F10"}, "f11": {95, "F11"}, "f12": {96, "F12"},
}

// us is where a US keyboard has its characters: from a code on, pairs without
// and with shift. Programs that look at codes, not characters, get those they
// know; and the user's keyboard, if a key of it comes first, has most of them
// in the same place.
var us = map[uint32]string{
	10: "1!2@3#4$5%6^7&8*9(0)-_=+", 24: "qQwWeErRtTyYuUiIoOpP[{]}", 38: "aAsSdDfFgGhHjJkKlL;:'\"`~",
	51: `\|zZxXcCvVbBnNmM,<.>/?`, 65: "  ",
}

// Other characters get the codes from here on, where keyboards have little.
const (
	firstMore = 200
	maxMore   = 55
)

type spot struct{ code, mods uint32 }

var usSpots = func() map[rune]spot {
	m := map[rune]spot{'\n': {36, 0}, '\t': {23, 0}}
	for code, s := range us {
		for i, r := range s {
			if _, ok := m[r]; !ok {
				m[r] = spot{code + uint32(i/2), uint32(i%2) * modShift}
			}
		}
	}
	return m
}()

// typed is the keys for a text. A line break is Return.
func typed(s string) ([]Key, error) {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	var k []Key
	for i, r := range s {
		switch {
		case r == utf8.RuneError:
			return nil, fmt.Errorf("byte %d is not UTF-8", i)
		case r == '\r':
			r = '\n'
		case r == '\b' || r == 0x7f:
			k = append(k, Key{Code: 22})
			continue
		case r == 0x1b:
			k = append(k, Key{Code: 9})
			continue
		case unicode.IsControl(r) && r != '\n' && r != '\t':
			return nil, fmt.Errorf("no key types the character %U: write ctrl-c and the like to keys", r)
		}
		k = append(k, Key{Char: r})
	}
	return k, nil
}

// parseKeys reads key names: ctrl-l return shift-f5 a
func parseKeys(s string) ([]Key, error) {
	var keys []Key
	for _, w := range strings.Fields(s) {
		var k Key
		rest := w
		for {
			m, after, ok := strings.Cut(rest, "-")
			if !ok || after == "" || modNames[strings.ToLower(m)] == 0 {
				break
			}
			k.Mods |= modNames[strings.ToLower(m)]
			rest = after
		}
		if n, ok := keyNames[strings.ToLower(rest)]; ok {
			k.Code = n.code
		} else if r, n := utf8.DecodeRuneInString(rest); n == len(rest) && r != utf8.RuneError {
			k.Char = r
		} else {
			return nil, fmt.Errorf("unknown key %q: a character, or return tab esc backspace delete insert space home end pageup pagedown up down left right menu print f1 to f12; before it ctrl- shift- alt- super-. To type words, write them to type", w)
		}
		keys = append(keys, k)
	}
	if len(keys) == 0 {
		return nil, fmt.Errorf("no key named: ctrl-l return, for example")
	}
	return keys, nil
}

// more adds the characters of k that us hasn't to have, and says if they fit.
func more(have []rune, k Key) ([]rune, bool) {
	if k.Char == 0 || usSpots[k.Char].code != 0 || slices.Contains(have, k.Char) {
		return have, true
	}
	if len(have) == maxMore {
		return have, false
	}
	return append(have, k.Char), true
}

// split cuts keys into parts of at most n, with no more characters each than a
// keymap has room for.
func split(keys []Key, n int) [][]Key {
	var parts [][]Key
	from := 0
	var have []rune
	for i, k := range keys {
		h, ok := more(have, k)
		if !ok || i-from == n {
			parts = append(parts, keys[from:i])
			from = i
			h, _ = more(nil, k)
		}
		have = h
	}
	return append(parts, keys[from:])
}

// where is the code and the modifiers for a key, with a keymap(extra).
func where(k Key, extra []rune) (code, mods uint32) {
	if k.Char == 0 {
		return k.Code, k.Mods
	}
	if s, ok := usSpots[k.Char]; ok {
		return s.code, s.mods | k.Mods
	}
	return firstMore + uint32(slices.Index(extra, k.Char)), k.Mods
}

func keysym(r rune) uint32 {
	if r >= 0x20 && r <= 0xff {
		return uint32(r)
	}
	return 0x01000000 | uint32(r)
}

// keymapName is what the compositor calls keymap(extra).
func keymapName(extra []rune) string {
	h := fnv.New32a()
	h.Write([]byte(string(extra)))
	return fmt.Sprintf("wmfs %08x", h.Sum32())
}

// keymap is a US keyboard with extra characters on keys of their own.
func keymap(extra []rune) string {
	syms := map[uint32]string{50: "Shift_L", 37: "Control_L", 64: "Alt_L", 133: "Super_L"}
	for _, n := range keyNames {
		syms[n.code] = n.sym
	}
	for code, s := range us {
		r := []rune(s)
		for i := 0; i < len(r); i += 2 {
			syms[code+uint32(i/2)] = fmt.Sprintf("0x%x, 0x%x", keysym(r[i]), keysym(r[i+1]))
		}
	}
	for i := range uint32(3) { // for terminal.go
		syms[191+i] = fmt.Sprintf("XF86Launch%d", 7+i)
	}
	for i, r := range extra {
		syms[firstMore+uint32(i)] = fmt.Sprintf("0x%x", keysym(r))
	}
	var codes []uint32
	for c := range syms {
		codes = append(codes, c)
	}
	slices.Sort(codes)
	var a, b strings.Builder
	for _, c := range codes {
		fmt.Fprintf(&a, "<K%d> = %d;\n", c, c)
		fmt.Fprintf(&b, "key <K%d> { [ %s ] };\n", c, syms[c])
	}
	return `xkb_keymap {
xkb_keycodes "wmfs" { minimum = 8; maximum = 255;
` + a.String() + `};
xkb_types "wmfs" { include "complete" };
xkb_compatibility "wmfs" { include "complete" };
xkb_symbols "wmfs" {
name[Group1] = "` + keymapName(extra) + `";
` + b.String() + `modifier_map Shift { <K50> };
modifier_map Control { <K37> };
modifier_map Mod1 { <K64> };
modifier_map Mod4 { <K133> };
};
};
`
}
