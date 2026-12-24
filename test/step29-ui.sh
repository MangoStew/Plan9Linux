#!/bin/sh
# Step-29 test, headless: p9ui, /wm/ui.
#   ./dev.sh ./build.sh && ./dev.sh test/step29-ui.sh
cd "$(dirname "$0")/.." || exit 1
command -v python3 >/dev/null || { echo "SKIP: no python3"; exit 0; }
T=$(mktemp -d "${TMPDIR:-/tmp}/p9wm.XXXXXX")
mkdir -p "$T/ns" "$T/srv" "$T/bin"
export T NAMESPACE=$T/ns P9SRV=$T/srv XDG_CACHE_HOME=$T/cache XDG_CONFIG_HOME=$T/cfg
export PATH="$T/bin:$PWD/bin:$PATH"
unset DISPLAY WAYLAND_DISPLAY
P= C= U=
trap 'kill $C $U $P 2>/dev/null; rm -rf "$T"' EXIT
pass=0 fail=0
t() { eval "$1"; }
waitfor() { for i in $(seq 60); do eval "$1" >/dev/null 2>&1 && return 0; sleep 0.05; done; return 1; }
check() { d=$1; shift; if out=$("$@" 2>&1); then pass=$((pass+1)); echo "PASS $d"; else fail=$((fail+1)); echo "FAIL $d: $out"; fi; }
W="9p -a unix!$T/srv/wsys"
all() { $W ls ui | grep '^[0-9]'; }
px() { p9msg -r screen | python3 -c "
import sys; d = sys.stdin.buffer.read(); w = int(d[36:48]); o = 60 + 4*($2*w + $1); print('%02x%02x%02x' % (d[o+2], d[o+1], d[o]))"; }
is() { waitfor "[ \"\$(px $1 $2)\" = $3 ]" || { px $1 $2; return 1; }; }
mouse() { p9msg mouse $1 $2 0; p9msg mouse $1 $2 1; p9msg mouse $1 $2 0; }
said() { waitfor "grep -qx '$1' $T/ev" || { cat "$T/ev"; return 1; }; }
gone() { waitfor '[ -z "$(all)" ]'; }

printf '#!/bin/sh\necho loginctl "$@" >>"$T/ran"\n' >"$T/bin/loginctl"; chmod +x "$T/bin/loginctl"
cat >"$T/init.lua" <<'E'
local w = require "warren"
w.bar, w.wallpaper, w.lock = false, false, false
w.commands.hi = function() wm.tell("a hi") end
w.keys() w.start()
E
p9wm -b headless -gpu off -size 800x600 -init "$T/init.lua" -term "sleep 600" 2>"$T/log" & P=$!
waitfor 'p9msg -r status | grep -q monitor'
bare=$(px 400 300)

# the files, by themselves
p9ui 2>"$T/ui.log" & U=$!
waitfor '$W ls ui'
check "a second server doesn't take over" t 'p9ui 2>&1 | grep -q "already running"'
check "no ui for a window's programs" t '! 9p -a "unix!$T/srv/wsyswin" -A none ls ui'
# clone, held open by a program that writes its lines
cat >"$T/hold.py" <<'E'
import os, socket, struct, sys
s = socket.socket(socket.AF_UNIX); s.connect(os.environ["T"] + "/srv/wsys")
def rpc(t, b):
    s.sendall(struct.pack("<IBH", 7 + len(b), t, 0xffff if t == 100 else 1) + b)
    d = b""
    while len(d) < 4 or len(d) < struct.unpack("<I", d[:4])[0]: d += s.recv(65536)
    return d[4], d[7:]
S = lambda x: struct.pack("<H", len(x)) + x.encode()
rpc(100, struct.pack("<I", 8192) + S("9P2000"))
rpc(104, struct.pack("<II", 1, 0xffffffff) + S(os.environ.get("USER", "none")) + S(""))
rpc(110, struct.pack("<IIH", 1, 2, 2) + S("ui") + S("clone"))
rpc(112, struct.pack("<IB", 2, 2))
print(rpc(116, struct.pack("<IQI", 2, 0, 100))[1][4:].decode().strip(), flush=True)
for l in sys.stdin:
    l = l.encode(); r = rpc(118, struct.pack("<IQI", 2, 0, len(l)) + l); print("error" if r[0] == 107 else "ok", flush=True)
E
mkfifo "$T/in"; python3 "$T/hold.py" <"$T/in" >"$T/held" & C=$!
exec 3>"$T/in"
waitfor '[ -s "$T/held" ]'; n=$(head -1 "$T/held")
check "clone gives its number"  t '[ "$(all)" = "$n" ]'
echo "size 200 100" >&3; waitfor 'grep -q ok "$T/held"'
check "ctl"                     t 'p9msg -r ui/$n/ctl | grep -qx "size 200 100"'
check "a setting there isn't"   t '! p9msg -w ui/$n/ctl colour red && ! p9msg -w ui/$n/ctl run rio'
check "not there until drawn"   is 400 300 $bare
p9msg -f ui/$n/event >"$T/ev" &
draw() { printf "$1" | $W write ui/$n/draw; }
draw 'rect 0 0 200 100 color ff0000\nrect 50 0 50 100 color 00ff00\nclick 0 0 200 100 all\nclick 50 0 50 100 green\n'
check "a picture"               is 310 300 ff0000
check "in its order"            is 370 300 00ff00
check "the first event is the size" t 'said "size 200 100" && [ "$(head -1 "$T/ev")" = "size 200 100" ]'
check "draw can be read"        t '[ "$(p9msg -r ui/$n/draw | tail -1)" = "click 50 0 50 100 green" ]'
check "a bad line is an error"  t '! draw "rect 0 0 9 9\\nblob 1\\n" && ! draw "rect 0 0 9\\n"'
check "and the picture stays"   is 370 300 00ff00
mouse 370 300
check "enter"                   said "enter green"
check "click, the topmost"      said "click green 70 50 1"
mouse 310 260
check "leave, and the other"    t 'said "leave green" && said "click all 10 10 1"'
p9msg mouse 310 260 8; check "wheel" said "wheel all up"
p9msg mouse 310 260 0; p9msg mouse 310 260 1; p9msg mouse 330 260 1; p9msg mouse 330 260 0
check "drag"                    said "drag all 30 10 1"
echo "keyboard exclusive" >&3; sleep 0.2
p9msg key l; p9msg key l; p9msg rune 0xF00E; p9msg rune 24; p9msg key " "
check "keys"                    t 'said "key space" && [ "$(grep -c "^key l$" "$T/ev")" = 2 ] && said "key up" && said "key ctrl-x"'
mouse 10 10; check "away"       said away
p9msg -w ui/$n/ctl size 400 100
check "another size: an event, and drawn again" t 'said "size 400 100" && is 210 300 ff0000'
python3 - "$T/i.png" <<'E'
import struct, sys, zlib
c = lambda t, d: struct.pack(">I", len(d)) + t + d + struct.pack(">I", zlib.crc32(t + d))
open(sys.argv[1], "wb").write(b"\x89PNG\r\n\x1a\n" + c(b"IHDR", struct.pack(">IIBBBBB", 2, 2, 8, 2, 0, 0, 0)) + c(b"IDAT", zlib.compress(b"\0" + b"\0\0\xff" * 2 + b"\0" + b"\0\0\xff" * 2)) + c(b"IEND", b""))
E
draw "image 0 0 400 100 $T/i.png\nshow\n"
check "an image"                is 400 300 0000ff
check "one that isn't there"    t '! draw "image 0 0 9 9 /none.png\\nshow\\n"'
kill $C; exec 3>&-
check "it goes with its program" t 'gone && is 400 300 $bare'

# scripts
cat >"$T/a.lua" <<'E'
local n, p = 0, panel{ size = {200, 100}, keyboard = true }
function p.draw(c) c:rect(0, 0, p.w, p.h, { color = n < 3 and "ff0000" or "00ff00", click = "it" }) end
local id; id = every(20, function() n = n + 1 p:redraw() if n == 3 then cancel(id) end end)
function p.key(k)
	if k == "x" then error("no x") end
	print("key " .. k, arg[1], theme.accent)
	if k == "q" then quit() end
	if k == "s" then p:set{ size = {100, 100} } end
end
function p.click(name, x, y, b) print("click", name, x, y, b) end
wm.on(function(l) if l == "tell a hi" then print(wm.read("ui/" .. p.id .. "/ctl"):match("size %d+ %d+")) end end)
E
p9ui "$T/a.lua" one theme.accent=123456 >"$T/ev" 2>"$T/err" &
check "a script; a timer"       is 310 300 00ff00
p9msg key a
check "its keys, arguments, theme" said "key a	one	123456"
mouse 310 260; check "its clicks" said "click	it	10	10	1"
p9msg key s; check "its settings" is 310 300 $bare
p9msg do hi; check "p9wm's events, and its files" said "size 100 100"
p9msg key q; check "quit"       gone
p9ui "$T/a.lua" >"$T/ev" 2>"$T/err" & is 310 300 00ff00
p9msg key x
check "an error ends it, and is told" t 'gone && grep -q "a.lua:5: no x" "$T/err"'
p9msg -w scale $(p9msg -r scale | awk '{print $1, 2}')
p9ui "$T/a.lua" >"$T/ev" 2>"$T/err" &
check "scale 2: twice as large" t 'is 210 210 00ff00 && is 590 390 00ff00'
mouse 220 220; check "but the same to the script" said "click	it	10	10	1"
p9msg key q; gone; p9msg -w scale $(p9msg -r scale | awk '{print $1, 1}')
echo 'local p = panel{ size = {9, 9} } function p.draw(c) c:rect(1, 2, 3) end' >"$T/b.lua"
check "so does a bad drawing"   t '! p9ui "$T/b.lua" 2>"$T/err" && gone && [ -s "$T/err" ]'

# windows
wins() { $W ls win; }
none() { waitfor '[ -z "$(wins)" ]'; }
cat >"$T/w.lua" <<'E'
local p = window{ title = arg[1], size = arg[2] and { 200, 100 }, color = "000080" }
function p.draw(c) c:rect(0, 0, 50, 50, { color = p.over and "00ff00" or "ff0000", click = "it" }) end
function p.enter() p:redraw() end
p.leave = p.enter
function p.focus(on) print("focus", on, p.focused) p:redraw() end
function p.click(name, x, y, b) print("click", name, x, y, b) end
function p.closed() print "closed" end
function p.key(k)
	print("key " .. k, p.w, p.h)
	if k == "c" then p:close() end
	if k == "t" then p:set{ title = "New  name" } end
	if k == "f" then p:set{ full = true } end
	if k == "s" then p:set{ size = { 200, 100 } } end
	if k == "b" then p:set{ size = { 0, 100 } } end
	if k == "w" then window{ title = "second" } end
end
E
at() { p9msg -r win/$w/ctl | awk "{print \$$1}"; }
(p9ui "$T/w.lua" one >"$T/ev" 2>"$T/err"; echo $? >"$T/status") & Q=$!
check "a window: tiled, its color" t 'is 400 300 000080 && [ "$(wins | wc -l)" = 1 ]'
w=$(wins); x=$(at 1) y=$(at 2)
check "its label"               t '[ "$(p9msg -r win/$w/label)" = one ]'
check "it has the keyboard"     said "focus	true	true"
check "what is drawn"           is $((x+10)) $((y+10)) ff0000
p9msg mouse $((x+12)) $((y+12)) 0; check "the pointer in it" is $((x+10)) $((y+10)) 00ff00
p9msg mouse 1 1 0; check "and out of the window" is $((x+10)) $((y+10)) ff0000
mouse $((x+12)) $((y+12)); check "a click" waitfor 'grep -q "^click	it	1[0-9]	1[0-9]	1$" "$T/ev"'
p9msg mouse 1 1 0
p9msg key t; check "another title" waitfor '[ "$(p9msg -r win/$w/label)" = "New  name" ]'
p9msg key s; check "a size: it floats, in the middle" t 'is 305 255 ff0000 && is 495 345 000080 && is 290 300 $bare'
p9msg key x; check "and knows it" said "key x	200	100"
p9msg key f; check "full"       t 'is 799 599 000080 && is 0 599 000080'
cat >"$T/o.lua" <<'E'
local p = window{ title = "o" }
function p.draw(c)
	c:text(5, 5, "x", { aling = "center" })
end
E
check "a misspelt option is told, with its line" t '! p9ui "$T/o.lua" 2>"$T/oerr" && grep -q "o.lua:3: text has no \"aling\"" "$T/oerr"'
p9msg key w; check "a second one" waitfor '[ "$(wins | wc -l)" = 2 ]'
check "and the first hasn't the keyboard" said "focus	false	false"
for i in $(wins); do [ $i = $w ] || p9msg -w win/$i/ctl delete; done
check "closed, the script goes on" t 'waitfor "[ \"\$(wins)\" = $w ]" && kill -0 $Q'
p9msg -w win/$w/ctl delete
check "the last one, by the user: it ends well" t 'none && waitfor "grep -qx 0 $T/status" && said closed && [ ! -s "$T/err" ]'
p9ui "$T/w.lua" two float >"$T/ev" 2>"$T/err" & Q=$!
check "a size at once"          t 'is 305 255 ff0000 && is 495 345 000080 && is 290 300 $bare'
p9msg key c; check "p:close()"  t 'none && waitfor "! kill -0 $Q" && said closed'
cat >"$T/every.lua" <<'E'
local p = window{ title = "every" }
function p.key(k) if k == "c" then p:close() end end
every(100, function() io.write "tick\n" io.stdout:flush() end)
E
p9ui "$T/every.lua" >"$T/ev" & Q=$!
waitfor '[ -n "$(wins)" ]'; p9msg -w win/$(wins)/ctl delete
check "closed by the user, a timer doesn't keep it" t 'none && waitfor "! kill -0 $Q"'
p9ui "$T/every.lua" >"$T/ev" & Q=$!
waitfor '[ -n "$(wins)" ]'; sleep 0.2; p9msg key c; none; : >"$T/ev"
check "closed by itself, it does" t 'waitfor "grep -q tick $T/ev" && kill -0 $Q'
kill $Q
p9ui "$T/w.lua" two >"$T/ev" 2>"$T/err" & Q=$!
waitfor '[ -n "$(wins)" ]'; w=$(wins); is 400 300 000080
check "no panel's settings"     t '! p9msg -w ui/$w/ctl layer top && ! p9msg -w ui/$w/ctl size 5'
p9msg key b; check "a bad size ends it" t 'none && waitfor "grep -q \"size W H\" $T/err"'
for i in 1 2 3 4 5 6; do p9ui "$T/w.lua" $i >/dev/null 2>>"$T/errs" & done
waitfor '[ "$(wins | wc -l)" = 6 ]'; sleep 0.3
for i in $(wins); do p9msg -w win/$i/ctl delete; done
check "six closed at once: no errors" t 'none && gone && sleep 0.3 && [ ! -s "$T/errs" ] || { cat "$T/errs"; false; }'
p9msg -w scale $(p9msg -r scale | awk '{print $1, 2}')
p9ui "$T/w.lua" two float >"$T/ev" 2>"$T/err" &
check "scale 2: twice as large"  t 'is 210 210 ff0000 && is 590 390 000080 && is 190 300 $bare'
for i in $(wins); do p9msg -w win/$i/ctl delete; done; none
p9msg -w scale $(p9msg -r scale | awk '{print $1, 1}')
p9ui gui/examples/calc.lua 2>"$T/err" & waitfor '[ -n "$(wins)" ]'; w=$(wins); waitfor 'p9msg -r ui/$w/draw | grep -q rect'
p9msg key '12*(3+4)'; p9msg rune 0x0A
check "the calculator: 84"      waitfor 'p9msg -r ui/$w/draw | grep -q "^text.*\"84\""'
p9msg -w win/$w/ctl delete; none

# the power menu, which starts the server too
pw() { p9msg rune 0x50 9; is 124 300 336b78; }
kill $U; waitfor '! $W ls ui'
check "super-shift-p, without a server" pw
p9msg rune 0xF012; p9msg rune 0xF012; check "right, right" is 348 300 336b78
p9msg rune 0x0A; check "return: suspend" t 'gone && waitfor "grep -qx \"loginctl suspend\" $T/ran"'
rm "$T/ran"; pw; a=$(all); p9msg rune 0x50 9
check "again: one, not two"     waitfor '[ "$(all | wc -l)" = 1 ] && [ "$(all)" != "$a" ]'
is 124 300 336b78; p9msg rune 0x1B; check "escape: nothing" t 'gone && [ ! -e "$T/ran" ]'
pw; mouse 624 300; check "a click: shut down" t 'gone && waitfor "grep -qx \"loginctl poweroff\" $T/ran"'
printf '#!/bin/sh\necho no such luck >&2; exit 1\n' >"$T/bin/loginctl"
pw; p9msg key r; check "it failed: a panel says so" t 'waitfor "p9msg -r ui/\$(all)/draw | grep -q \"no such luck\"" && p9msg rune 0x1B && gone'
pw; mouse 10 10; check "a click elsewhere" gone
check "no lua errors"           t "! grep -i 'lua:\|on [a-z]*: \|key: \|panic' $T/log $T/ui.log"
p9msg quit; wait $P; check "the server goes with p9wm" waitfor '! 9p -a "unix!$T/srv/wm/ui" ls'
echo "$pass passed, $fail failed"
[ $fail = 0 ]
