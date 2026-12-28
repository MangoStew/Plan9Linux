#!/bin/sh
# Step-15 test, headless: the warren window manager, and the effects
# (wm.style). The effects need a GPU that p9wm can use, or llvmpipe.
#   ./dev.sh ./build.sh && ./dev.sh test/step15-warren.sh
cd "$(dirname "$0")/.." || exit 1
command -v python3 >/dev/null || { echo "SKIP: no python3"; exit 0; }
T=$(mktemp -d "${TMPDIR:-/tmp}/p9wm.XXXXXX")
export T PATH="$PWD/bin:$PATH"
unset DISPLAY WAYLAND_DISPLAY P9WM_SESSION
export XDG_CONFIG_HOME=$T/conf
P=
trap 'kill $P 2>/dev/null; rm -rf "$T"' EXIT
pass=0 fail=0
t() { eval "$1"; }
waitfor() { for i in $(seq 40); do eval "$1" >/dev/null 2>&1 && return 0; sleep 0.05; done; return 1; }
check() { d=$1; shift; if out=$("$@" 2>&1); then pass=$((pass+1)); echo "PASS $d"; else fail=$((fail+1)); echo "FAIL $d: $out"; fi; }
at() { p9msg -r win/$1/ctl | awk '{print $1, $2, $3, $4}'; }
is() { waitfor "[ \"\$(at $1)\" = '$2' ]"; }
hidden() { p9msg -r win/$1/ctl | grep -q hidden; }
status() { waitfor "p9msg -r status | grep -qF '$1'"; }
start() {	# start GPU INIT
	mkdir -p "$T/$1/ns" "$T/$1/srv"
	export NAMESPACE=$T/$1/ns P9SRV=$T/$1/srv
	p9wm -b headless -gpu $1 -size 800x600 -init "$2" -term "sleep 600" 2>"$T/$1/log" & P=$!
	waitfor 'p9msg -r status | grep -q monitor'
}
stop() { p9msg quit; wait $P; P=; }

cat >"$T/plain.lua" <<'X'
warren = require "warren"
warren.gap, warren.edge, warren.bar, warren.wallpaper, warren.lock = 10, 5, false, false, false
function warren.commands.focusing() warren.follow = not warren.follow end
warren.keys() warren.start()
X
start off "$T/plain.lua"
p9msg do terminal; p9msg do terminal; p9msg do terminal
check "dwindle"                  t "is 1 '10 10 395 590' && is 2 '405 10 790 295' && is 3 '405 305 790 590'"
p9msg do layout master; p9msg rune 0x6c 8	# super-l
check "master, a larger share"   t "is 1 '10 10 434 590' && is 2 '444 10 790 295'"
p9msg do layout monocle;	check "monocle" t "is 1 '10 10 790 590' && is 3 '10 10 790 590'"
p9msg do layout dwindle; p9msg rune 0x68 8
p9msg rune 0xF011 8;	check "focus to the left"  status '"window":1,'
p9msg rune 0xF012 9;	check "swap to the right"  is 2 '10 10 395 590'
p9msg rune 0xF011 9;	check "and back"           is 1 '10 10 395 590'
p9msg do view 2; p9msg do view 1
check "a workspace keeps its focus" t "status '\"workspace\":1,' && status '\"window\":1,'"
p9msg do send 4
check "send away"                t "waitfor 'hidden 1' && status '\"windows\":[2,0,0,1,0,0,0,0,0]' && is 2 '10 10 395 590'"
p9msg do view 4
check "view"                     t "status '\"workspace\":4,' && ! hidden 1 && hidden 2 && hidden 3 && is 1 '10 10 790 590'"
p9msg reload
check "a reload forgets nothing" t "status '\"workspace\":4,' && status '\"windows\":[2,0,0,1,0,0,0,0,0]' && hidden 2 && ! hidden 1"
p9msg do scratchpad;	check "scratchpad" t "waitfor 'p9msg -r win/4/ctl' && is 4 '152 72 648 432' && is 1 '10 10 790 590'"
p9msg do scratchpad;	check "scratchpad away" waitfor 'hidden 4'
p9msg do view 1; p9msg do scratchpad
check "scratchpad on another workspace" t "waitfor '! hidden 4' && waitfor '! hidden 2'"
p9msg do view 99; p9msg do view x; p9msg do view 1.5; p9msg do nonsense '"' "'"; p9msg do close
check "nonsense does no harm"    t "waitfor '! p9msg -r win/4/label' && status '\"workspace\":1,'"
drag() { p9msg mouse $2 100 0; p9msg mouse $2 100 1; p9msg -w win/$1/ctl drag move; p9msg mouse $3 120 1; p9msg mouse $3 120 0; }
drag 2 100 500; check "one moved by its program changes places" t "is 2 '405 10 790 590' && is 3 '10 10 395 590'"
drag 2 500 100; check "and back"           is 2 '10 10 395 590'
p9msg do focusing; p9msg mouse 500 100 0; check "warren.follow" status '"window":3,'
p9msg mouse 100 100 0; check "both ways" status '"window":2,'
p9msg do focusing; p9msg mouse 500 100 0; sleep 0.1; check "without it, no" status '"window":2,'
p9msg mouse 100 100 0; p9msg mouse 100 100 1 8; p9msg mouse 150 120 1 8; p9msg mouse 150 120 0
check "super-drag floats"        t "is 2 '60 30 445 610' && is 3 '10 10 790 590'"
p9msg outputs A 800x600 B 800x600; p9msg do monitor B; p9msg do terminal
check "monitors have workspaces of their own" t "is 5 '810 10 1590 590' && status '\"B\":{\"workspace\":1,\"layout\":\"dwindle\",\"windows\":[1,'"
p9msg do view 3
check "and change alone"         t "waitfor 'hidden 5' && ! hidden 3"
p9msg style nonsense 1 2>/dev/null; check "bad styles are refused in Lua" t "echo 'wm.style{nonsense=1, radius=\"x\", border=-5}' >>$T/plain.lua && p9msg reload && grep -q 'bad style' $T/off/log && p9msg -r status"
stop

# the look: its own, and what init.lua says of it, before or after
px() {	# px X Y: RRGGBB on the screen
	p9msg -r screen | python3 -c '
import sys
d = sys.stdin.buffer.read(); f = d[:60].split(); x, y = int(sys.argv[1]), int(sys.argv[2])
o = 60 + (y*int(f[3]) + x)*4; print("%02x%02x%02x" % (d[o+2], d[o+1], d[o]))' $1 $2
}
cat >"$T/look.lua" <<'X'
warren = require "warren"
warren.gap, warren.edge, warren.bar, warren.wallpaper, warren.lock = 10, 5, false, false, false
warren.keys() warren.start()
X
start off "$T/look.lua"
p9msg do terminal; p9msg do terminal; is 2 '405 10 790 590'
check "the look: background, focus, the other" waitfor '[ $(px 2 2) = 1b1916 ] && [ $(px 406 300) = 336b78 ] && [ $(px 11 300) = 3d372f ]'
stop
{ echo 'wm.style{ background="102030" }'; sed 's/^warren.keys/warren.colors.accent = "aa5555" wm.style{ inactive="405060" } &/' "$T/look.lua"; } >"$T/look2.lua"
start off "$T/look2.lua"
p9msg do terminal; p9msg do terminal; is 2 '405 10 790 590'
check "init.lua's goes before it" waitfor '[ $(px 2 2) = 102030 ] && [ $(px 406 300) = aa5555 ] && [ $(px 11 300) = 405060 ]'
stop

# the effects: whatever happens, the screen is what drawing it all anew gives
cat >"$T/fx.lua" <<'X'
wm.style{ border=3, active={"ffcc44","cc6600"}, inactive="444444b0", background="203040", radius=14,
	shadow={24,"000000a0",3,8}, opacity={1,0.7}, blur=3, anim=200, live=true, alpha=true }
dofile(os.getenv("T") .. "/plain.lua")
X
# warren as it comes, in an empty home, as p9run starts it
echo 'local w = require "warren" w.keys() w.start()' >"$T/w.lua"
python3 - "$T" <<'X'
import struct, sys, zlib
ch = lambda t, d: struct.pack(">I", len(d)) + t + d + struct.pack(">I", zlib.crc32(t + d))
for n, c in ("red", b"\xff\0\0"), ("blue wall", b"\0\0\xff"):
    open(f"{sys.argv[1]}/{n}.png", "wb").write(b"\x89PNG\r\n\x1a\n" + ch(b"IHDR", struct.pack(">IIBBBBB", 8, 8, 8, 2, 0, 0, 0))
        + ch(b"IDAT", zlib.compress((b"\0" + c*8)*8)) + ch(b"IEND", b""))
X
px() { p9msg -r screen | python3 -c 'import sys; d = sys.stdin.buffer.read(); o = 60 + 4*(int(sys.argv[2])*800 + int(sys.argv[1])); print(d[o:o+3][::-1].hex())' $1 $2; }
sessions() { pgrep -f '^p9session$' | while read -r p; do tr '\0' '\n' <"/proc/$p/environ" | grep -qxF "P9SRV=$P9SRV" && echo $p; done | wc -l; }
mkdir -p "$T/home/.config/theme"; cp "$T/red.png" "$T/home/.config/theme/wallpaper"
(export HOME=$T/home P9WM_SESSION=$T/off/srv; unset XDG_CONFIG_HOME; start off "$T/w.lua"; echo $P >"$T/pid"; wait $P) &
export NAMESPACE=$T/off/ns P9SRV=$T/off/srv
check "the theme's wallpaper"    waitfor '[ "$(px 3 300)" = ff0000 ]'
check "its bar"                  waitfor '[ "$(px 18 20)" = 336b78 ]'
check "its services"             waitfor 'p9msg -r session/state && p9msg -r settings/colors && p9msg -r notify/log'
p9msg -w settings/wallpaper "$T/blue wall.png"; p9msg -w settings/colors accent=00cc00
check "another wallpaper"        waitfor '[ "$(px 3 300)" = 0000ff ]'
check "another colour"           waitfor '[ "$(px 18 20)" = 00cc00 ]'
p9msg do reload; sleep 0.6
check "both kept in a reload"    waitfor '[ "$(px 3 300)" = 0000ff ] && [ "$(px 18 20)" = 00cc00 ]'
check "the services: still one"  t '[ $(sessions) = 1 ]'
p9msg do terminal
check "the border too"           waitfor '[ "$(px 8 300)" = 00cc00 ]'
p9msg -w settings/colors reset
check "reset: warren's again"    waitfor '[ "$(px 18 20)" = 336b78 ] && [ "$(px 8 300)" = 336b78 ]'
check "no lua errors in it"      t '! grep -i "lua:" $T/off/log'
p9msg quit; wait
mkdir "$T/home2"
(export HOME=$T/home2; unset XDG_CONFIG_HOME; start off "$T/w.lua"; echo $P >"$T/pid"; wait $P) &
sleep 0.5
check "with no theme: warren's"  waitfor '[ "$(px 18 20)" = 336b78 ]'
check "no session but p9run's, notifications" t '[ $(sessions) = 0 ] && waitfor "p9msg -r notify/log" && ! p9msg -r session/state'
check "and its pines"            waitfor 'c=$(px 3 300) && [ -n "$c" ] && [ $c != 1b1916 ] && [ $c != 000000 ]'
p9msg quit; wait

# the init.lua made for who has none: under p9run only, once, with the modifier
# they had; and warren's room round windows and the bar
check "init.lua has warren's keys and settings" t 'o=$(lua test/initlua.lua 2>&1); echo "$o"; [ -z "$o" ]'
n=0
bare() {	# bare HOME SESSION [MOD]: p9wm without -init; a log each, as the last one's bar may still be ending
	n=$((n+1)) log=$T/off/log$n
	(export HOME=$1 P9WM_SESSION=$2 P9WM_MOD=$3; unset XDG_CONFIG_HOME
	exec p9wm -b headless -gpu off -size 800x600 -term "sleep 600" 2>"$log") & P=$!
	waitfor 'p9msg -r status | grep -q monitor'
}
current() { waitfor "[ \"\$(p9msg -r win/\$(p9msg -r status | grep -o '\"window\":[0-9]*' | tr -dc 0-9)/ctl | awk '{print \$1, \$2, \$3, \$4}')\" = '$1' ]"; }
I=$T/home3/.config/p9wm/init.lua
mkdir "$T/home3"
bare "$T/home3" ""; p9msg do terminal
check "not for a test's p9wm"    t '[ ! -e "$I" ]'
check "the room round a window"  current '7 46 793 593'
stop
bare "$T/home3" "$P9SRV" alt
check "made under p9run"         t 'grep -q "^local mod = \"alt\"" "$I" && grep -q "policy $I" $log && [ "$(ls -A "${I%/*}" | grep -c init)" = 1 ]'
p9msg do terminal
check "it is the policy"         current '7 46 793 593'
check "the bar as far from the edges" waitfor '[ "$(px 400 5)" != "$(px 400 9)" ] && [ "$(px 4 23)" != "$(px 9 23)" ]'
check "and no lua errors"        t '! grep -i "lua:" $log'
stop
cat >"$I" <<X
warren = require "warren"
warren.wallpaper, warren.lock, warren.osd = false, false, false
warren.colors.bg = "ffffff" wm.style{ background = "000000", border = 0, shadow = 0, radius = 0, blur = 0 }
warren.autostart = { "sh -c 'echo ran >>$T/ran'", function() wm.new() end }
warren.bar = { left = { "layout", function(m) return "on " .. m end, "nosuch" }, right = { "bat", "workspaces" } }
warren.keys() warren.start()
X
cp "$I" "$T/theirs"
bare "$T/home3" "$P9SRV"
check "theirs is left alone"     cmp "$I" "$T/theirs"
check "autostart"                t "waitfor '[ -s $T/ran ]' && current '7 46 793 593'"
row() { for y in $(seq $1 $2); do [ "$(px 60 $y)" = 000000 ] && printf . || printf X; done; }
check "bar: 7 above, 32 high, 7 below" waitfor '[ "$(row 0 47)" = .......XXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXX.......XX ]'
check "square, as the windows"   t '[ "$(px 7 7)" != 000000 ] && [ "$(px 792 7)" != 000000 ] && [ "$(px 6 7)" = 000000 ]'
(timeout 2 p9msg -f event >"$T/ev" & sleep 0.3; p9msg do bar; wait)
check "what is in the bar"       grep -qF 'tell bar %{S:screen}%{l}%{l}%{A:on screen layout}%{F948a7b}dwindle%{F-}%{A}%{O:14}on screen%{O:7}%{M:nosuch}%{c}%{r}%{M:bat}%{O:7}%{A:on screen view 1}' "$T/ev"
p9msg do gap 24
check "another gap: the bar too" t "current '24 80 776 576' && waitfor '[ \"\$(row 21 26)\" = ...XXX ]'"
p9msg reload; sleep 0.5
p9msg do gap 7; p9msg do terminal
check "as much between windows"  t "current '403 46 793 593' && p9msg do view 2 && p9msg do view 1 && p9msg rune 0xF011 8 && current '7 46 396 593'"
check "no autostart in a reload" t "[ \$(wc -l <$T/ran) = 1 ] && status '\"windows\":[2,'"
stop

sed -i '/nonsense/d' "$T/plain.lua"
start on "$T/fx.lua"
cat >"$T/fx.py" <<'X'
import os, subprocess, sys, time
bad = 0
def msg(*a): return subprocess.run(["p9msg", *a], capture_output=True, check=True).stdout
def shot(): return msg("-r", "screen")
def px(d, x, y): o = 60 + 4*(y*800 + x); return d[o+2], d[o+1], d[o]
def check(name, ok, more=""):
    global bad; bad += not ok; print("PASS" if ok else "FAIL", name, "" if ok else more)
def settled(name):
    time.sleep(.32); a = shot(); msg("redraw"); time.sleep(.05); b = shot()
    n = sum(a[i:i+3] != b[i:i+3] for i in range(60, len(a), 4)) if a != b else 0
    worst = max((abs(p-q) for p, q in zip(a[60:], b[60:])), default=0) if n else 0
    check("no stale pixels: " + name, worst <= 1, f"{n} pixels, by up to {worst}")
    return b
near = lambda p, q, d=12: all(abs(a-b) <= d for a, b in zip(p, q))
msg("do", "terminal"); a = shot(); b = settled("open")
check("it fades in", a != b)
check("round corners show the background", not near(px(b, 11, 11), (0xff, 0xcc, 0x44), 60))
check("the border goes from one colour to the other", px(b, 60, 11)[2] > px(b, 780, 588)[2] + 20 and px(b, 60, 11)[0] > 200, (px(b, 60, 11), px(b, 780, 588)))
check("a shadow round it", sum(px(b, 4, 300)) < 0x20+0x30+0x40 - 15, px(b, 4, 300))
msg("do", "terminal"); b = settled("second window")
check("the other one is see-through", not near(px(b, 200, 300), px(b, 600, 300)), (px(b, 200, 300), px(b, 600, 300)))
msg("do", "terminal"); settled("third window")
msg("do", "layout", "float"); msg("mouse", "600 100 0"); msg("mouse", "600 100 1 8")
for i in range(12): msg("mouse", f"{600 - 25*i} {100 + 14*i} 1 8")
w = msg("-r", "win/2/ctl").split()[:2]; check("a live drag moves the window", w != [b"405", b"10"], w)
msg("mouse", "325 254 0"); settled("live drag")
msg("mouse", "400 300 0"); msg("mouse", "400 300 4 8")
for i in range(8): msg("mouse", f"{400 + 9*i} {300 + 7*i} 4 8"); time.sleep(.02)
msg("mouse", "463 349 0"); settled("live resize")
msg("do", "view", "2"); time.sleep(.06); a = shot(); b = settled("workspace change")
check("it slides", a != b); check("nothing left behind", near(px(b, 400, 300), (0x20, 0x30, 0x40), 1), px(b, 400, 300))
msg("do", "view", "1"); settled("and back")
msg("do", "full"); b = settled("fullscreen"); check("fullscreen is square", px(b, 0, 0) == (255, 255, 255), px(b, 0, 0))
msg("do", "full"); settled("and back from it")
msg("new", "9term"); time.sleep(.8); settled("a program"); msg("do", "close"); time.sleep(.04); a = shot(); b = settled("close"); check("it fades out", a != b)
for i in range(6): msg("do", "terminal"); msg("do", "close" if i % 2 else "layout")
settled("in a hurry")
pid = sys.argv[1]
ticks = lambda: sum(map(int, open(f"/proc/{pid}/stat").read().rsplit(")", 1)[1].split()[11:13]))
a = ticks(); time.sleep(1.5); n = ticks() - a; check("still when nothing moves", n <= 2, f"{n} ticks")
sys.exit(bad != 0)
X
if grep -q 'drawing on the GPU' "$T/on/log"; then
	python3 "$T/fx.py" $P >"$T/fx.out" 2>&1; r=$?
	cat "$T/fx.out"; pass=$((pass + $(grep -c ^PASS "$T/fx.out")))
	[ $r = 0 ] || fail=$((fail + 1))
	stop
else
	echo "SKIP effects: $(cat "$T/on/log")"
fi
echo "$pass passed, $fail failed"
[ $fail = 0 ] || tail -n 5 "$T"/*/log
[ $fail = 0 ]
