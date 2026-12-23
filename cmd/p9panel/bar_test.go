package main

import (
	"reflect"
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	at := time.Date(2026, 12, 3, 7, 5, 9, 0, time.UTC)
	l := "a%{F#ff0000}b%{F-}%{A:view 1}%{A3:menu}c%{A}d%{A}%{c}100%%%{r}%{S:B}no%{S:A}yes%{S}%{D:%a %e %H:%M:%S}%{"
	ps, ticks := parse(l, "A", at)
	var got []string
	for _, p := range ps {
		s := string(p.at) + " " + p.text
		for _, a := range p.clicks {
			s += "|" + a.text
		}
		got = append(got, s)
	}
	want := []string{"l a", "l b", "l c|view 1|menu", "l d|view 1", "c 100%", "r yes", "r Thu  3 07:05:09%{"}
	if !reflect.DeepEqual(got, want) || ticks != time.Second {
		t.Errorf("%q %v, want %q", got, ticks, want)
	}
	if ps[1].fg.R != 0xff || ps[1].fg.G != 0 || ps[2].fg != ps[0].fg {
		t.Error("colours")
	}
	ps, _ = parse("%{A:view 2}%{G:line}%{G:ring}%{A}%{G:cube}%{S:B}%{G:dot}", "A", at)
	if len(ps) != 2 || ps[0].shape != "line" || ps[1].shape != "ring" || ps[1].clicks[0].text != "view 2" {
		t.Errorf("shapes: %+v", ps)
	}
	if _, ticks := parse("no date", "A", at); ticks != 0 {
		t.Error("ticks without a date")
	}
}
