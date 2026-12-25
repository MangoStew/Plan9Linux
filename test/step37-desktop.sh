#!/bin/sh
# Step-37 test, headless: what a desktop made of scripts needs. Modifiers and
# hover in p9ui, clip, bad images, title bars, drag and drop, the widgets; and
# in the policy timers, dragend, enter, borders of a window's own.
#   ./dev.sh ./build.sh && ./dev.sh test/step37-desktop.sh
# P9WM_GPU=on: draw by GPU, and compare with the CPU.
cd "$(dirname "$0")/.." || exit 1
command -v python3 >/dev/null || { echo "SKIP: no python3"; exit 0; }
T=$(mktemp -d "${TMPDIR:-/tmp}/p9wm.XXXXXX")
mkdir -p "$T/ns" "$T/srv"
export T NAMESPACE=$T/ns P9SRV=$T/srv XDG_CACHE_HOME=$T/cache XDG_CONFIG_HOME=$T/cfg
export PATH="$PWD/bin:$PATH"
unset DISPLAY WAYLAND_DISPLAY
P= Q= D= S= B= F=
trap 'kill $Q $D $S $B $F $P 2>/dev/null; rm -rf "$T"' EXIT
pass=0 fail=0
t() { eval "$1"; }
waitfor() { for i in $(seq 60); do eval "$1" >/dev/null 2>&1 && return 0; sleep 0.05; done; return 1; }
check() { d=$1; shift; if out=$("$@" 2>&1); then pass=$((pass+1)); echo "PASS $d"; else fail=$((fail+1)); echo "FAIL $d: $out"; fi; }
W="9p -a unix!$T/srv/wsys"
px() { p9msg -r screen | python3 -c "
import sys; d = sys.stdin.buffer.read(); w = int(d[36:48]); o = 60 + 4*($2*w + $1); print('%02x%02x%02x' % (d[o+2], d[o+1], d[o]))"; }
is() { waitfor "[ \"\$(px $1 $2)\" = $3 ]" || { px $1 $2; return 1; }; }
m() { p9msg mouse "$@"; }
click() { m $1 $2 0 $3; m $1 $2 1 $3; m $1 $2 0 $3; }
said() { waitfor "grep -qx '$1' $T/ev" || { tail -20 "$T/ev"; return 1; }; }
told() { waitfor "grep -qx '$1' $T/pol" || { tail -20 "$T/pol"; return 1; }; }
unsaid() { sleep 0.2; ! grep -x "$1" "$T/ev"; }
cur() { p9msg -r status | awk '/^window/ && /current/'; }
ctl() { p9msg -r win/$1/ctl | awk '{print $1, $2, $3, $4}'; }
same() { [ "${P9WM_GPU:-off}" != on ] || waitfor 'p9msg gpucheck' || p9msg gpucheck; }

cat >"$T/init.lua" <<'E'
local f = io.open(os.getenv("T") .. "/pol", "a")
f:setvbuf("line")
local function say(...) f:write(table.concat({...}, " "), "\n") end
local at = { a = {100, 100, 400, 300}, b = {450, 100, 750, 300} }
wm.style{ border = 4, active = "ff0000", inactive = "00ff00", blur = 0, shadow = 0, radius = 0, alpha = false, anim = 0 }
wm.on("new", function(id) wm.resize(id, 0, 0, 200, 200) end)
wm.on("label", function(id, l)
	local r = at[l]
	if r then wm.resize(id, r[1], r[2], r[3], r[4]) wm.focus(id) end
end)
for _, n in ipairs{ "dragend", "enter" } do
	wm.on(n, function(...) say(n, ...) end)
end
wm.onbutton(function(b)
	say("button", b.where)
	if b.where == "border" then wm.edge(b.id) return true end
	if b.where == "title" and b.buttons == wm.B3 then return true end
	if b.where == "window" then wm.focus(b.id) end
end)
say "loaded"
local n = 0
local id; id = wm.every(30, function() n = n + 1 say("tick", n) if n == 3 then wm.cancel(id) end end)
wm.after(200, function() say("after", n) end)
wm.after(20, function() error "in a timer" end)
local no = wm.after(50, function() say "cancelled" end)
wm.cancel(no)
E
p9wm -b headless -gpu ${P9WM_GPU:-off} -size 800x600 -init "$T/init.lua" -term "sleep 600" 2>"$T/log" & P=$!
waitfor 'p9msg -r status | grep -q monitor'

# the policy's timers
check "wm.every, until wm.cancel" t 'told "after 3" && [ "$(grep -c ^tick "$T/pol")" = 3 ]'
check "wm.cancel before its time" t '! grep -q cancelled "$T/pol"'
check "an error in one is logged, the others go on" t 'grep -q "timer: .*in a timer" "$T/log"'
p9msg reload
check "after a reload they run anew" waitfor '[ "$(grep -c "^after 3" "$T/pol")" = 2 ]'

python3 - "$T/i.png" "$T/cut.png" <<'E'
import struct, sys, zlib
c = lambda t, d: struct.pack(">I", len(d)) + t + d + struct.pack(">I", zlib.crc32(t + d))
f = b"\x89PNG\r\n\x1a\n" + c(b"IHDR", struct.pack(">IIBBBBB", 2, 2, 8, 2, 0, 0, 0)) + c(b"IDAT", zlib.compress(b"\0" + b"\0\0\xff" * 2 + b"\0" + b"\0\0\xff" * 2)) + c(b"IEND", b"")
open(sys.argv[1], "wb").write(f); open(sys.argv[2], "wb").write(f[:45])
E
cat >"$T/a.lua" <<'E'
local function has(m) local s = "" for _, k in ipairs{ "shift", "ctrl", "alt", "super" } do if m[k] then s = s .. " " .. k end end return s end
local a, b = window{ title = "a", color = "000080" }, nil
b = window{ title = "b", color = "008000" }
local T, bar = os.getenv("T"), nil
local wins = { a = a, b = b }
for n, p in pairs(wins) do
	function p.key(k, m)
		print(n .. " key " .. k .. has(m))
		if k == "t" then
			bar = panel{ window = a.id, size = { 0, 30 } }
			function bar.draw(c)
				c:rect(0, 0, bar.w, bar.h, { color = "ffff00", click = "bar" })
				c:rect(bar.w - 20, 0, 20, 30, { color = "ff00ff", click = "x" })
			end
			function bar.press(name, x, y, b) print("bar press", name, x, y, b) end
			function bar.drag(name) print("bar drag " .. name) if name == "bar" then bar:movewindow() end end
			function bar.click(name, x, y, b, m) print("bar click " .. name .. has(m)) end
			function bar.closed() print "bar closed" end
			print("bar " .. bar.id)
		elseif k == "T" then bar:set{ size = { 0, 10 } }
		elseif k == "u" then bar:close()
		elseif k == "q" then quit() end
	end
	function p.click(name, x, y, b, m) print(("%s click %s %d%s"):format(n, name, b, has(m))) end
	function p.wheel(name, way, m) print(("%s wheel %s %s%s"):format(n, name, way, has(m))) end
	function p.enter(name) print(n .. " enter " .. name) p:redraw() end
	function p.leave(name) print(n .. " leave " .. name) p:redraw() end
	function p.focus(on) print(n .. " focus " .. tostring(on)) end
	function p.drag(name, x, y, b)
		if name == "give" and not p.gave then
			p.gave = true
			p:carry{ type = "files", data = { "/tmp/a \"b\"", "/c\\d" }, label = "two files" }
		elseif name == "in" then print(n .. " drag " .. (x > p.w and "beyond" or "inside")) end
	end
	function p.release(name) p.gave = nil print(n .. " release " .. name) end
	function p.dropped(id) p.gave = nil print(n .. " dropped " .. (id == 0 and "nowhere" or id == a.id and "a" or "b")) end
	function p.dragover(name, x, y, kind, m) print(n .. " dragover " .. name .. " " .. kind .. has(m)) end
	function p.dragout() print(n .. " dragout") end
	function p.drop(name, x, y, kind, data, m) print(n .. " drop " .. name .. " " .. kind .. " " .. #data .. " " .. table.concat(data, "|") .. has(m)) end
	function p.bad(file, err) print(n .. " bad " .. file:match("[^/]*$") .. (err ~= "" and " why" or "")) end
	function p.draw(c)
		c:rect(10, 50, 40, 40, { color = p.over == "in" and "ffffff" or "808080", click = "in" })
		c:rect(60, 50, 40, 40, { color = "00ffff", click = "give" })
		c:clip(120, 50, 40, 40)
		assert(c:image(110, 40, 100, 100, T .. "/i.png", { click = "clipped" }))
		c:unclip()
		local ok, err = c:image(0, 0, 9, 9, T .. "/none.png")
		if n == "a" then print("image", ok, err ~= nil) end
		c:image(170, 50, 9, 9, T .. "/cut.png")
		c:rect(180, 50, 20, 20, { color = "ff8000" })
	end
end
print("sizes", imagesize(T .. "/i.png"))
print("no size", imagesize("/etc/passwd"))
E
p9ui "$T/a.lua" >>"$T/ev" 2>"$T/err" & Q=$!
waitfor '[ "$($W ls win | wc -l)" = 2 ]' || { echo "FAIL no windows, so nothing else:"; cat "$T/err" "$T/ev" "$T/log"; exit 1; }
A=$($W ls win | sort -n | sed -n 1p) B=$($W ls win | sort -n | sed -n 2p)
check "two windows"             t 'is 390 290 000080 && is 740 290 008000 && [ "$(ctl $A)" = "100 100 400 300" ]'

# images and clip. The inside of a begins at 104 104
check "imagesize"               t 'said "sizes	2	2" && waitfor "grep -q \"^no size	nil	\" $T/ev"'
check "an image that isn't there: nil and why" said "image	nil	true"
check "one that is cut short: p.bad" said "a bad cut.png why"
check "the rest is drawn"       is 290 160 ff8000
check "clip: inside"            is 230 160 0000ff
check "clip: outside"           t 'is 220 160 000080 && is 230 200 000080'
click 230 160; check "a click inside it" said "a click clipped 1"
click 220 160; check "and beside it"     said "a click - 1"

# modifiers. b is last, so it is current until a click
click 120 160 1; check "shift-click"      said "a click in 1 shift"
click 120 160 6; check "ctrl-alt-click"   said "a click in 1 ctrl alt"
p9msg scroll 0 15 0 2; check "ctrl-wheel" said "a wheel in down ctrl"
p9msg rune 0xF011 1; check "shift-left"   said "a key left shift"
p9msg rune 0xF012 3; check "shift-ctrl-right" said "a key right shift ctrl"
p9msg rune 0x68 2; check "ctrl-h"         said "a key ctrl-h ctrl"
p9msg rune 0x08; check "backspace"        said "a key backspace"
p9msg rune 0x61 4; check "alt-a"          said "a key a alt"
p9msg rune 0x61; check "a, and nothing"   said "a key a"

# hover without the focus
m 500 500 0; sleep 0.1; : >"$T/ev"; : >"$T/pol"
m 470 160 0
check "hover, though another window is current" t 'said "b enter in" && is 470 160 ffffff'
check "the policy hears: enter" told "enter $B"
p9msg scroll 0 -15 0 1; check "and the wheel" said "b wheel in up shift"
m 500 500 0; check "leave"      t 'said "b leave in" && is 470 160 808080 && told "enter 0"'
check "nobody's focus changed"  t '! grep -q focus "$T/ev"'
p9msg -w win/$B/ctl focus; check "ctl focus" said "b focus true"
m 120 160 0; m 120 160 1; m 700 160 1; m 700 160 0
check "a drag goes on outside"  t 'said "a drag beyond" && said "a release in"'

# drag and drop
: >"$T/ev"
m 170 160 0; m 170 160 1; m 175 160 1; m 300 400 1; sleep 0.1
check "what is dragged has a label" t 'waitfor "[ \"\$(px 316 412)\" != 777777 ]" && [ "$(px 312 412)" = 777777 ]'
m 470 160 1; m 471 160 1
check "dragover"                said "b dragover in files"
m 480 160 1 1; check "with modifiers" said "b dragover in files shift"
m 480 160 0 2
check "drop"                    said 'b drop in files 2 /tmp/a "b"|/c.d ctrl'
check "the giver hears"         said "a dropped b"
check "no click, no release"    t 'unsaid "a release.*" && unsaid "a click.*"'
check "and the label is gone"   t 'is 512 175 008000 && is 316 412 777777'
: >"$T/ev"
m 170 160 0; m 170 160 1; m 175 160 1; m 470 160 1; sleep 0.1; m 300 450 1; m 300 450 0
check "let go over nothing"     t 'said "b dragout" && said "a dropped nowhere" && unsaid "b drop.*"'
: >"$T/ev"
m 170 160 0; m 170 160 1; m 175 160 1; m 176 160 1; m 120 160 1; m 120 160 0
check "onto itself"             said 'a drop in files 2 /tmp/a "b"|/c.d'
click 120 160; check "and then clicks as before" said "a click in 1"

# a title bar. a is at 100 100 400 300, border 4: inside from 104 104
p9msg key t; said "bar [0-9]*" >/dev/null
check "a title bar"             t 'is 110 110 ffff00 && is 390 110 ff00ff && is 110 133 ffff00 && is 110 135 000080'
check "the border goes round"   t 'is 101 110 ff0000 && is 110 102 ff0000'
check "the content is below it" t 'is 120 190 ffffff || is 120 190 808080'
check "drawn the same"          same
click 120 190 ; check "clicks are where they should be" said "a click in 1"
: >"$T/ev"; click 380 110 1; check "a click in it" said "bar click x shift"
: >"$T/ev"; m 120 110 0; m 120 110 4; m 120 110 0; check "the policy may take one" t 'unsaid "bar press.*" && told "button title"'
: >"$T/pol"
click 460 250; m 120 110 0; m 120 110 1; m 130 115 1; m 180 165 1; m 180 165 0
check "a press focuses its window" said "a focus true"
check "bar:movewindow"          t 'waitfor "[ \"\$(ctl $A)\" = \"150 150 450 350\" ]" || ctl $A'
check "it goes along"           t 'is 160 160 ffff00 && is 160 185 000080'
check "dragend"                 told "dragend $A move 180 165"
check "no click after it"       unsaid "bar click bar.*"
p9msg -w win/$A/ctl move 100 100
m 398 298 0; m 398 298 1; m 418 318 1; m 418 318 0
check "wm.edge, and its end"    t 'told "dragend $A size 418 318" && is 417 110 ff0000 && is 405 110 ff00ff'
check "and still the same"      same
p9msg -w win/$A/ctl resize 100 100 400 300
click 200 290; p9msg key T; check "another height" t 'is 110 110 ffff00 && is 110 116 000080'
p9msg -w win/$A/ctl hide; check "hidden with it" t 'is 110 110 000000 || [ "$(px 110 110)" != ffff00 ]'
p9msg -w win/$A/ctl unhide; check "and there again" is 110 110 ffff00
p9msg -w win/$A/ctl full 1; check "not when it is full" t 'is 5 5 000080 && is 400 5 000080'
p9msg -w win/$A/ctl full 0; check "then it is" is 110 110 ffff00
p9msg -w win/$B/ctl resize 50 50 250 250; p9msg -w win/$B/ctl current
check "under another window"    is 110 110 008000
p9msg -w win/$B/ctl resize 450 100 750 300; p9msg -w win/$A/ctl current
check "only one"                t '! printf "window $A\nsize 0 9\n" | $W write panel/clone'
p9msg key u; check "closed: the content has it all" t 'is 110 110 000080 && said "bar closed"'
p9msg key t; is 110 110 ffff00 >/dev/null
p9msg -w win/$A/ctl delete; check "it goes with its window" t 'waitfor "[ \"\$(grep -c \"bar closed\" $T/ev)\" = 2 ]" && [ "$(px 110 110)" != ffff00 ]'
p9msg -w win/$B/ctl current; p9msg key q; waitfor '! kill -0 $Q'
check "no errors"               t '[ ! -s "$T/err" ] || { cat "$T/err"; false; }'

# a border of its own, and room for a title
cat >>"$T/init.lua" <<'E'
wm.on("label", function(id, l)
	if l == "thin" then
		assert(wm.look(id, { border = 1, active = "0000ff", inactive = {"00ffff", "00ffff"} }))
		assert(wm.title(id, 20))
	elseif l == "plain" then assert(wm.look(id, { border = false, active = false })) wm.title(id, 0)
	elseif l == "wrong" then local ok, err = wm.look(id, { colour = "red" }) say("look", tostring(ok), err and "why" or "") end
end)
E
p9msg reload
cat >"$T/w.lua" <<'E'
local p = window{ title = "a", color = "000080" }
function p.key(k) if k == "q" then quit() end p:set{ title = ({ t = "thin", p = "plain", w = "wrong" })[k] } end
E
p9ui "$T/w.lua" 2>"$T/err" & Q=$!
check "a window"                is 110 110 000080
p9msg key t; check "wm.look: thin and blue" t 'is 100 200 0000ff && is 101 200 000080'
check "wm.title: room, in its colour" t 'is 110 110 0000ff && is 110 120 0000ff && is 110 122 000080'
check "drawn the same"          same
p9msg unfocus; check "not current" t 'is 100 200 00ffff && is 110 110 00ffff'
p9msg -w win/$($W ls win)/ctl current
p9msg key p; check "as before"  t 'is 102 200 ff0000 && is 110 110 000080'
p9msg key w; check "an unknown one is an error" told "look nil why"
p9msg key q; waitfor '! kill -0 $Q'

# the widgets
: >"$T/ev"
cat >"$T/u.lua" <<'E'
local ui = require "widgets"
local e, f, s, on, v = ui.entry("one two"), ui.entry(""), {}, false, 0.5
local names = {}
for i = 1, 20 do names[i] = "row " .. i end
local function marked() local t = {} for i = 1, 20 do if s.marked and s.marked[i] then t[#t + 1] = i end end return table.concat(t, " ") end
local p
p = ui.window{ title = "a", draw = function(u)
	u:button(10, 10, 60, 24, "Go", function() print "go" end, { primary = true })
	u:check(80, 22, "Check", on, function(x) on = x print("check", x) end)
	u:entry(10, 40, 120, 26, e, { enter = function(t) print("enter " .. t) end })
	u:entry(140, 40, 120, 26, f)
	u:rows(10, 72, 120, 102, s, { n = 20, row = 20, many = true, draw = function(i, x, y, w, h) u:text(x + 4, y + h / 2, names[i]) end,
		open = function(i) print("open " .. i) end, pick = function() print("marked " .. marked()) end,
		carry = function(i) return { type = "row", data = i, label = names[i] } end,
		drop = function(i, kind, data) print("drop", i, kind, data[1]) end })
	u:slider(140, 90, 120, v, function(x, last) v = x if last then print(("slider %.1f"):format(x)) end end)
	u:combo(140, 110, 120, 24, "b", { "a", "b", "c" }, function(x) print("combo " .. x) end)
	u:button(140, 140, 60, 24, "Ask", function() ui.ask{ title = "Sure?", text = "Two\nlines", entry = "x", buttons = { { "No" }, { "Yes", function(t) print("yes " .. t) end, primary = true } } } end)
end, key = function(k, m)
	if k == "f1" then print("text " .. e.text .. "|" .. f.text) return true end
	if (k == "up" or k == "down") and ui.rowkey(s, 20, k, m) then print("marked " .. marked() .. " top " .. s.show) return true end
end, escape = function() quit() end }
E
p9ui "$T/u.lua" >>"$T/ev" 2>"$T/err" & Q=$!
waitfor '[ "$($W ls win)" ]'; w=$($W ls win); waitfor 'p9msg -r ui/$w/draw | grep -q Check'; sleep 0.2
text() { p9msg rune 0xF001; said "text $1"; }
click 130 125; check "a button"  said go
click 190 126; check "a check"   said "check	true"
click 114 155 ; p9msg rune 0xF018 1; p9msg key X
check "text: a click, shift-end, a letter" text "X|"
p9msg key "ab cd"; p9msg rune 0xF011 3; p9msg rune 0x08
check "ctrl-shift-left marks a word" text "Xab |"
p9msg rune 9; p9msg key z; p9msg rune 9 1; p9msg key y
check "tab, and shift-tab back" text "y|z"
p9msg rune 0x0A; check "return" said "enter y"
click 130 186; check "a row"     said "marked 1"
click 130 226 2; check "ctrl adds one" said "marked 1 3"
click 130 246 1; check "shift: all between" said "marked 3 4"
p9msg rune 0xF800 1; check "and with shift-down" said "marked 3 4 5 top 5"
m 130 206 0; m 130 206 1; m 140 210 1; m 140 226 1; m 140 226 0
check "a row dragged to another" said "drop	3	row	2"
click 284 194; check "a slider"  said "slider 0.3"
click 254 226; waitfor '[ "$($W ls panel | grep -c "^[0-9]")" = 1 ]'
p9msg rune 0xF800; p9msg rune 0x0A; check "a menu, by keys" said "combo a"
click 264 256; check "a question" waitfor '[ "$($W ls win | wc -l)" = 2 ]'
sleep 0.2; p9msg key hm; p9msg rune 0x0A; check "its answer" said "yes hm"
waitfor '[ "$($W ls win | wc -l)" = 1 ]'; p9msg -w win/$w/ctl current; p9msg rune 0x1B
check "and it ends well"        t 'waitfor "! kill -0 $Q" && { [ ! -s "$T/err" ] || { cat "$T/err"; false; }; }'

# the tray: D-Bus programs' icons, in the bar
if command -v dbus-daemon >/dev/null && go test -c -o "$T/fake" ./gui/session/p9session; then
	: >"$T/pol"; : >"$T/ev"
	export DBUS_SESSION_BUS_ADDRESS="unix:path=$T/bus"
	dbus-daemon --session --nofork --address="$DBUS_SESSION_BUS_ADDRESS" 2>"$T/bus.log" & D=$!
	p9session -only tray 2>"$T/tray.log" & S=$!
	waitfor '$W ls tray'
	p9ui :bar -tray -size 0x32 -bg 101010 -tell none 2>"$T/bar.err" & B=$!
	check "a bar"                 is 400 10 101010
	P9_FAKE_ITEM=1 "$T/fake" -test.run TestBeFake >>"$T/ev" 2>&1 & F=$!
	check "an icon in it"         is 767 16 00ff00
	m 767 16 0; m 767 16 1; m 767 16 0; check "a click goes to its program" said "Activate.767 16."
	m 767 16 4; m 767 16 0; check "button 3: its menu" waitfor '[ "$($W ls panel | grep -c "^[0-9]")" = 2 ]'
	sleep 0.1; p9msg rune 0xF800; p9msg rune 0x0A; check "what is chosen there" said "5 clicked"
	kill $F; check "it goes with its program" is 767 16 101010
	kill $B $D $S
else
	echo "SKIP: no dbus-daemon, or no go"
fi

check "no lua errors"           t "! grep 'lua:\|on [a-z]*: \|panic' $T/log | grep -v 'in a timer'"
echo "$pass passed, $fail failed"
[ $fail = 0 ]
