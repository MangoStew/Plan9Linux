package main

import (
	"os"
	"path/filepath"
	"testing"

	lua "github.com/yuin/gopher-lua"

	scripts "plan9linux/gui/lua"
)

// menuState is menu.lua without a screen: with desktop files and commands of
// ours, and Lua's try(keys...), which opens it anew, types, and gives what ran.
func menuState(t *testing.T, apps map[string]string, commands ...string) *lua.LState {
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("no /bin/sh, which Lua's io.popen runs: in Guix's build sandbox")
	}
	d := t.TempDir()
	for _, k := range []string{"LC_ALL", "LC_MESSAGES"} {
		t.Setenv(k, "")
	}
	t.Setenv("LANG", "pt_BR.UTF-8")
	t.Setenv("XDG_CURRENT_DESKTOP", "p9wm")
	t.Setenv("XDG_DATA_HOME", d+"/data")
	t.Setenv("XDG_DATA_DIRS", d+"/none:"+d+"/more")
	t.Setenv("XDG_CACHE_HOME", d+"/new/cache")
	t.Setenv("OURS", d+"/bin")
	put := func(f, s string) {
		os.MkdirAll(filepath.Dir(f), 0o755)
		if err := os.WriteFile(f, []byte(s), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for n, s := range apps {
		put(d+"/"+n, s)
	}
	for _, n := range append(commands, ".hidden") {
		put(d+"/bin/"+n, "")
	}
	src, err := scripts.UI.ReadFile("menu.lua")
	if err != nil {
		t.Fatal(err)
	}
	L := lua.NewState()
	t.Cleanup(L.Close)
	L.SetGlobal("source", lua.LString(src))
	if err := L.DoString(`
	theme = { bg = "000000", fg = "ffffff", dim = "888888", border = "111111", accent = "336b78", ink = "eeeeee" }
	function textwidth(s) return 8 * #s end
	wm = { on = function() end, read = function(f) return f == "outputs" and "A 0 0 800 600 1\n" or "A 1\n" end }
	function panel(t) p = { w = t.size[1], h = t.size[2], redraw = function() end } return p end
	function after(_, fn) fn() end
	function spawn(c) ran = c end
	function quit() error("over", 0) end
	os.exit = function(n) status = n error("over", 0) end
	local popen = io.popen	-- only the search for commands sees our PATH
	io.popen = function(c, m) return popen(c:gsub("%$PATH", "$OURS"), m) end
	-- the texts of the row that is chosen, and of the others
	function look()
		local c, rows, y = {}, {}, nil
		function c:rect() end function c:image() end function c:circle() end function c:click() end
		function c:text(x, at, s, o)
			if at > 60 then
				if at ~= y then rows[#rows + 1], y = {}, at end
				table.insert(rows[#rows], { s, o.color })
			end
		end
		p.draw(c)
		return rows
	end
	function open(...)
		ran, status = nil, nil
		_G.arg = { [0] = ":menu", ... } -- arg alone is this function's own
		assert(loadstring(source, "menu.lua"))()
	end
	function typ(s) for c in s:gmatch(".") do p.key(c == " " and "space" or c) end end
	function key(k)
		local ok, e = pcall(p.key, k)
		assert(ok or e == "over", e)
		return ran
	end
	function try(q) open() typ(q) look() return key("return") end
	function is(got, want) if got ~= want then error(("got %q, want %q"):format(tostring(got), tostring(want)), 2) end end
	`); err != nil {
		t.Fatal(err)
	}
	return L
}

func do(t *testing.T, L *lua.LState, s string) {
	t.Helper()
	if err := L.DoString(s); err != nil {
		t.Error(err)
	}
}

func app(s string) string { return "[Desktop Entry]\nType=Application\n" + s + "\n" }

func TestMenuDesktop(t *testing.T) {
	apps := map[string]string{
		"data/applications/f.desktop": app("Name=Files\nName[pt]=Arquivos\nExec=\"/a b/files\" --new %U --x=%% \"q \\\\\"r\" it's\nPath=/a b\nTerminal=true\nKeywords=folder;disk;\n[Desktop Action x]\nName=No\nExec=no"),
		// the first directory wins, also to hide
		"data/applications/kde/h.desktop":  app("Name=Hid\nExec=hid\nHidden=true"),
		"more/applications/kde-h.desktop":  app("Name=Hid\nExec=hid"),
		"more/applications/here.desktop":   app("Name=Hereonly\nExec=here -%c %k\nOnlyShowIn=GNOME;p9wm;\nTryExec=ls9"),
		"more/applications/broken.desktop": "Name=broken",
	}
	for i, more := range []string{"NoDisplay=true", "Hidden=true", "OnlyShowIn=GNOME;", "NotShowIn=p9wm;", "TryExec=/no/such", "TryExec=nosuch"} {
		apps["data/applications/"+string(rune('a'+i))+"x.desktop"] = app("Name=Unwanted\nExec=unwanted\n" + more)
	}
	L := menuState(t, apps, "ls9")
	do(t, L, `open("-terminal", "term -x 'a b'") typ("arq") look()
		is(key("return"), "cd '/a b'; exec term -x 'a b' '/a b/files' '--new' '--x=%' 'q \"r' 'it'\\''s'")`)
	do(t, L, `is(try("disk"):match("a b/files") and 1, 1)`)
	do(t, L, `is(try("hereonly"):match("^exec 'here' '%-Hereonly' '/.*/here.desktop'$") and 1, 1)`)
	do(t, L, `is(try("unwanted"), "unwanted") is(try("hid"), "hid")`) // nothing: what was typed
	do(t, L, `open() look() is(#look(), 3)`)                          // two and a command
}

func TestMenuSearch(t *testing.T) {
	L := menuState(t, map[string]string{
		"data/applications/a.desktop": app("Name=Firefox\nGenericName=Browser\nExec=firefox"),
		"data/applications/b.desktop": app("Name=GNU Image Manipulation Program\nExec=gimp"),
		"data/applications/c.desktop": app("Name=Files\nExec=nautilus"),
		"data/applications/d.desktop": app("Name=LibreOffice\nExec=soffice"),
		"data/applications/e.desktop": app("Name=Kitty\nKeywords=Terminal;\nExec=kitty"),
		"data/applications/f.desktop": app("Name=Ação Ótima\nExec=acao"),
	}, "ffmpeg", "profile", "tee", "Zed")
	// first: what ran before comes first from then on
	do(t, L, `open() look() local l = look() is(l[1][1][1], "Ação Ótima") is(l[2][1][1], "Files") is(l[7][1][1], "ffmpeg") is(#l, 10)`)
	do(t, L, `open() look() for i = 1, 3 do p.key("down") end p.key("up") p.key("end") p.key("home") p.key("tab") is(key("return"), "exec 'nautilus'")`)
	do(t, L, `for q, want in pairs{ fire = "firefox", ffx = "firefox", browser = "firefox", gimp = "gimp", ["gimp "] = "gimp",
		file = "nautilus", FF = "ffmpeg", lo = "soffice", ["manip image"] = "gimp", te = "kitty", tee = "tee",
		["ação"] = "acao", ["çã"] = "acao", ["aót"] = "acao" } do
		local got = try(q)
		if got ~= "exec '" .. want .. "'" then error(q .. ": " .. got) end
	end`)
	do(t, L, `open() look() typ("ffx")
		local s = ""
		for _, x in ipairs(look()[1]) do s = s .. x[1] .. "|" end
		is(s, "F|ire|f|o|x|Browser|")`)
	do(t, L, `open() look() typ("zzz") is(#look(), 0) p.key("ctrl-u") is(#look(), 10)
		typ("tee x") p.key("ctrl-w") p.key("backspace") p.key("backspace") is(key("ctrl-t"), "te")`)
	do(t, L, `open() typ("tee") is(ran, nil) look() is(key("return"), "exec 'tee'")`) // typed before it was there
}

func TestMenuUsage(t *testing.T) {
	L := menuState(t, map[string]string{"data/applications/a b.desktop": app("Name=Files\nExec=files")}, "profile", "tee")
	do(t, L, `try("files") try("files") for i = 1, 30 do try("profile") end`)
	b, _ := os.ReadFile(os.Getenv("XDG_CACHE_HOME") + "/p9menu")
	if s := string(b); s != "2 a b.desktop\n30 profile\n" && s != "30 profile\n2 a b.desktop\n" {
		t.Errorf("%q", s)
	}
	do(t, L, `open() look() is(look()[1][1][1], "profile")`)
	do(t, L, `is(try("file"), "exec 'files'")`) // used often, but it only has it inside
}

// Sums, emoji and files.
func TestMenuMore(t *testing.T) {
	L := menuState(t, map[string]string{
		"data/applications/a.desktop": app("Name=Sums 2+2\nExec=sums\nIcon=x"),
	}, "ls", "7z")
	home := t.TempDir()
	t.Setenv("HOME", home)
	L.SetField(L.GetField(L.GetGlobal("package"), "preload"), "emoji", L.NewFunction(func(L *lua.LState) int {
		if err := L.DoString(scripts.Emoji); err != nil {
			L.RaiseError("%s", err)
		}
		return 1
	}))
	do(t, L, `copied = nil
		wm.write = function(f, s) is(f, "snarf") copied = s end
		function copy(q) copied = nil try(q) return copied end`)
	do(t, L, `for q, want in pairs{ ["2*(3+4)"] = "14", ["1/4"] = "0.25", ["2^10 ="] = "1024", ["=5"] = false, ["sqrt(2)*sqrt(2)"] = "2",
		["10 % 4"] = "2", ["1e3+1"] = "1001", ["max(1,7)-1"] = "6", ["2*pi"] = "6.28318530718", ["log(1000)"] = "3", ["round(2.5)"] = "3",
		["1/0"] = false, ["2+"] = false, ["7z"] = false, ["os.exit(1)"] = false, ["print(1)"] = false, ["1+x"] = false, ["2--3"] = false } do
		local got = copy(q)
		if (got or false) ~= want then error(q .. ": " .. tostring(got)) end
	end`)
	do(t, L, `open() look() typ("2+2") local l = look() is(l[1][1][1], "= 4") is(#l, 2) p.key("down") is(key("return"), "exec 'sums'")`)
	do(t, L, `is(copy(":penguin"), "🐧") is(copy(":heart blue"), "💙") is(copy(":lambda"), "λ")`)
	do(t, L, `spawn = function(c) if c:find("find .", 1, true) then os.execute(c) else ran = c end end
		os.execute("cd && mkdir -p 'My docs' .hidden && : >'My docs/The report.pdf' && : >.hidden/report && : >\"My docs/it's\"")
		is(try("/report"), "cd && exec xdg-open './My docs/The report.pdf'") is(try("/docs it's"), [[cd && exec xdg-open './My docs/it'\''s']])
		open() look() typ("/hidden") is(#look(), 0)`)
}
