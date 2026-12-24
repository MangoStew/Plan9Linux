package main

import (
	"reflect"
	"testing"
)

func TestDesktop(t *testing.T) {
	env := func(k string) string {
		return map[string]string{"LANG": "pt_BR.UTF-8", "XDG_CURRENT_DESKTOP": "p9wm"}[k]
	}
	s := "[Desktop Entry]\nType=Application\nName=Files\nName[pt]=Arquivos\nExec=\"/a b/files\" --new %U --x=%% \"q \\\\\"r\"\nTerminal=true\nKeywords=folder;disk;\n[Desktop Action x]\nName=No\nExec=no\n"
	it, ok := desktop(s, "/f.desktop", env)
	if !ok || it.name != "Arquivos" || !it.terminal || !reflect.DeepEqual(it.argv, []string{"/a b/files", "--new", "--x=%", `q "r`}) {
		t.Errorf("%v %+v", ok, it)
	}
	for _, more := range []string{"NoDisplay=true", "Hidden=true", "OnlyShowIn=GNOME;", "NotShowIn=p9wm;", "TryExec=/no/such"} {
		if _, ok := desktop("[Desktop Entry]\nType=Application\nName=a\nExec=a\n"+more+"\n", "", env); ok {
			t.Error("shown in spite of " + more)
		}
	}
}

func TestSearch(t *testing.T) {
	items := []item{
		{name: "Firefox", also: []string{"Browser"}, argv: []string{"firefox"}},
		{name: "GNU Image Manipulation Program", also: []string{"gimp"}},
		{name: "Files"},
		{name: "ffmpeg", command: true},
		{name: "profile", command: true},
		{name: "LibreOffice"},
	}
	for _, c := range []struct{ q, first string }{
		{"fire", "Firefox"}, {"ffx", "Firefox"}, {"browser", "Firefox"}, {"gimp", "GNU Image Manipulation Program"},
		{"gimp ", "GNU Image Manipulation Program"}, {"file", "Files"}, {"FF", "ffmpeg"}, {"lo", "LibreOffice"},
		{"manip image", "GNU Image Manipulation Program"},
	} {
		if m := search(items, c.q); len(m) == 0 || m[0].item.name != c.first {
			t.Errorf("%q: %+v, want %s", c.q, m, c.first)
		}
	}
	if m := search(items, "ffx"); !reflect.DeepEqual(m[0].at, []int{0, 4, 6}) {
		t.Errorf("ffx at %v", m[0].at)
	}
	more := append([]item{{name: "tee", command: true}, {name: "Kitty", also: []string{"Terminal"}}}, items...)
	for q, first := range map[string]string{"te": "Kitty", "tee": "tee"} {
		if m := search(more, q); m[0].item.name != first {
			t.Errorf("%s: %s, want %s", q, m[0].item.name, first)
		}
	}
	if m := search(items, "zzz"); len(m) != 0 {
		t.Errorf("zzz: %v", m)
	}
	if m := search(items, ""); len(m) != len(items) || m[0].item != &items[0] {
		t.Error("nothing typed: all, as they were")
	}
	items[4].used = 30
	if m := search(items, "file"); m[0].item.name != "Files" {
		t.Errorf("used often, but it only has it inside: %v", m[0].item.name)
	}
}

func TestUsage(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir()+"/new")
	for range 2 {
		if err := readUsage().add("a b.desktop"); err != nil {
			t.Fatal(err)
		}
	}
	if u := readUsage(); u["a b.desktop"] != 2 {
		t.Error(u)
	}
}
