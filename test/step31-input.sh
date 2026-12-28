#!/bin/sh
# Step-31 test, headless: scrolling, swipes, the settings of mice and
# touchpads; volume and brightness keys and what p9ui :osd shows; the primary
# selection, drag and drop and a locked pointer in Wayland programs. The devices themselves
# (kms.c, libinput) are for tty2. The sound server and the backlight are pretend.
#   ./dev.sh ./build.sh && ./dev.sh test/step31-input.sh
# P9WL_ASAN=1 tests a p9wl built with the address sanitizer.
cd "$(dirname "$0")/.." || exit 1
. ./cc.sh
T=$(mktemp -d "${TMPDIR:-/tmp}/p9wm.XXXXXX")
mkdir -p "$T/ns" "$T/srv" "$T/cfg" "$T/run" "$T/bin"; chmod 700 "$T/run"
unset WAYLAND_DISPLAY DISPLAY
export T NAMESPACE=$T/ns P9SRV=$T/srv XDG_CONFIG_HOME=$T/cfg XDG_RUNTIME_DIR=$T/run XDG_CACHE_HOME=$T/cache
for f in bin/p9*; do ln -s "$PWD/$f" "$T/bin/"; done
if [ -n "$P9WL_ASAN" ]; then
	rm "$T/bin/p9wl"
	P9WL_CFLAGS="-fsanitize=address,undefined -fno-omit-frame-pointer" gui/p9wl/build.sh "$T/bin/p9wl" || exit 1
	export ASAN_OPTIONS=detect_leaks=0
fi
export PATH="$T/bin:$PATH"
P= K=
trap 'kill $K $P 2>/dev/null; rm -rf "$T"' EXIT
pass=0 fail=0
t() { eval "$1"; }
waitfor() { for i in $(seq 60); do eval "$1" >/dev/null 2>&1 && return 0; sleep 0.05; done; return 1; }
check() { d=$1; shift; if out=$("$@" 2>&1); then pass=$((pass+1)); echo "PASS $d"; else fail=$((fail+1)); echo "FAIL $d: $out"; fi; }
px() { p9msg -r screen | python3 -c "
import sys; d = sys.stdin.buffer.read(); w = int(d[36:48]); o = 60 + 4*($2*w + $1); print('%02x%02x%02x' % (d[o+2], d[o+1], d[o]))"; }
is() { waitfor "[ \"\$(px $1 $2)\" = $3 ]" || { px $1 $2; return 1; }; }
status() { waitfor "p9msg -r status | grep -qF '$1'"; }
said() { waitfor "grep -qx '$2' $T/$1" || { tail -5 "$T/$1"; return 1; }; }
never() { ! grep -q "$2" "$T/$1"; }
clear_() { for i in a b; do : >"$T/$i"; done; }
command -v python3 >/dev/null || { echo "SKIP: no python3"; exit 0; }

# a sound server and a backlight: a number in a file each
cat >"$T/bin/wpctl" <<'E'
#!/bin/sh
echo "wpctl $*" >>$T/ran
[ -e $T/nosound ] && { echo "Could not connect to PipeWire" >&2; exit 1; }
v=$(cat $T/vol)
case "$1 $4 $5" in
"set-volume"*+) v=$((v+5)); [ $v -gt 100 ] && v=100;; "set-volume"*-) v=$((v-5));;
esac
case "$1 $3" in "set-mute toggle") [ -e $T/muted ] && rm $T/muted || : >$T/muted;; "set-mute 0") rm -f $T/muted;; esac
echo $v >$T/vol
[ $1 = get-volume ] && printf 'Volume: %d.%02d%s\n' $((v/100)) $((v%100)) "$([ -e $T/muted ] && echo ' [MUTED]')"
exit 0
E
cat >"$T/bin/brightnessctl" <<'E'
#!/bin/sh
echo "brightnessctl $*" >>$T/ran
echo "pretend,backlight,120,47%,255"
E
chmod +x "$T/bin/wpctl" "$T/bin/brightnessctl"
echo 50 >"$T/vol"

cat >"$T/init.lua" <<'E'
warren = require "warren"
warren.gap, warren.edge, warren.bar, warren.wallpaper, warren.lock = 0, 0, false, false, false
wm.style{ border = 0, radius = 0, anim = 0 }
wm.input{ touchpad = { natural = true, speed = 0.25 }, mouse = { scroll = 2 } }
warren.keys() warren.start()
wm.bind("super-swipe4-up", function() wm.log("super four up") end)
wm.bind("play", function() wm.log("played") end)
E
xdg=$($PKG_CONFIG --variable=pkgdatadir wayland-protocols)
for i in "xdg $xdg/stable/xdg-shell/xdg-shell.xml" "primary $xdg/unstable/primary-selection/primary-selection-unstable-v1.xml" \
	"cons $xdg/unstable/pointer-constraints/pointer-constraints-unstable-v1.xml" "rel $xdg/unstable/relative-pointer/relative-pointer-unstable-v1.xml"; do
	set -- $i
	wayland-scanner client-header $2 $T/$1.h; wayland-scanner private-code $2 $T/$1.c
done
$CC -O1 -w -I$T -o $T/bin/inputtest test/inputtest.c $T/xdg.c $T/primary.c $T/cons.c $T/rel.c $($PKG_CONFIG --cflags --libs wayland-client) || exit 1

p9wm -b headless -gpu off -size 800x600 -wl -init "$T/init.lua" -term "sleep 600" 2>"$T/log" & P=$!
waitfor 'p9msg -r status | grep -q monitor'; waitfor 'grep -q "Wayland display" $T/log'
export WAYLAND_DISPLAY=$(sed -n 's/.*Wayland display \(wayland-[0-9]*\).*/\1/p' $T/log | tail -1)

# settings
check "wm.input"                 t 'p9msg -r input | grep -qx "touchpad natural 1" && p9msg -r input | grep -qx "touchpad speed 0.25" && p9msg -r input | grep -qx "mouse scroll 2"'
check "tapping is on by itself"  t 'p9msg -r input | grep -qx "touchpad tap 1"'
p9msg -w input "mouse scroll 1
mouse natural 1"
check "/wm/input"                t 'p9msg -r input | grep -qx "mouse scroll 1" && p9msg -r input | grep -qx "mouse natural 1"'
check "nonsense is refused, all of it" t '! p9msg -w input "mouse natural 0 mouse speed 3" && ! p9msg -w input "mouse tap 1" && ! p9msg -w input "cat natural 1" && ! p9msg -w input "mouse speed nan" && p9msg -r input | grep -qx "mouse natural 1"'

# swipes
p9msg swipe 3 -130 10;	check "three fingers left: the next workspace" status '"workspace":2,'
p9msg swipe 3 -119 0;	sleep 0.1; check "too short"   status '"workspace":2,'
p9msg swipe 3 20 200;	sleep 0.1; check "down is nothing here" status '"workspace":2,'
p9msg swipe 4 -300 0;	sleep 0.1; check "nor are four fingers" status '"workspace":2,'
p9msg swipe 3 200 0;	check "right: back"            status '"workspace":1,'
p9msg swipe 3 200 0;	sleep 0.1; check "none before the first" status '"workspace":1,'
p9msg swipe 4 0 -200 8;	check "modifiers, four, up"    waitfor 'grep -q "super four up" $T/log'

# scrolling: a Plan 9 window has a wheel, a Wayland one all of it
p9msg new 9term sleep 600
waitfor '[ -n "$(p9msg -r win/1/label)" ]'
cat >"$T/mouse.py" <<'E'
import os, socket, struct
s = socket.socket(socket.AF_UNIX); s.connect(os.environ["T"] + "/srv/wsys")
def rpc(t, b):
    s.sendall(struct.pack("<IBH", 7 + len(b), t, 0xffff if t == 100 else 1) + b)
    d = b""
    while len(d) < 4 or len(d) < struct.unpack("<I", d[:4])[0]: d += s.recv(65536)
    return d[4], d[7:]
S = lambda x: struct.pack("<H", len(x)) + x.encode()
rpc(100, struct.pack("<I", 8192) + S("9P2000"))
rpc(104, struct.pack("<II", 1, 0xffffffff) + S(os.environ.get("USER", "none")) + S(""))
rpc(110, struct.pack("<IIH", 1, 2, 3) + S("win") + S("1") + S("mouse"))
print(rpc(112, struct.pack("<IB", 2, 0))[0], flush=True)
while True:
    t, d = rpc(116, struct.pack("<IQI", 2, 0, 49))
    if t == 107 or len(d) < 5: break
    print("b", d[4:].split()[3].decode(), flush=True)
E
python3 "$T/mouse.py" >"$T/m" & K=$!
waitfor '[ -s "$T/m" ]'; sleep 0.2
p9msg mouse 400 300 0
p9msg scroll 0 -15;	check "a Plan 9 window: up is button 4"  said m "b 8"
p9msg scroll 0 6 1; p9msg scroll 0 6 1; sleep 0.1; check "less than a notch waits" never m "b 16"
p9msg scroll 0 6 1;	check "and adds up: button 5"  said m "b 16"
kill $K; K=
echo delete | 9p -a "unix!$T/srv/wsys" write win/1/ctl; waitfor '! p9msg -r win/1/label'

inputtest a drag >"$T/a" 2>&1 &
waitfor 'p9msg -r win/2/label'; is 400 300 008000
p9msg mouse 400 300 0; said a enter
p9msg scroll 0 15;	check "a Wayland one: a notch"   said a "scroll 0 15 source 0 notches 0 1"
p9msg scroll -7.5 0;	check "half a one, sideways"     said a "scroll -7.5 0 source 0 notches 0 0"
p9msg scroll -7.5 0;	check "the other half"           said a "scroll -7.5 0 source 0 notches -1 0"
p9msg scroll 2.5 -3.25 1; check "fingers"                said a "scroll 2.5 -3.25 source 1 notches 0 0"
p9msg scroll 0 0 1;	check "off the touchpad: a stop" said a "scroll 0 0 source 1 notches 0 0 stop"
p9msg mouse 400 300 8;	check "buttons 4 and 5 still do" said a "scroll 0 -15 source 0 notches 0 -1"

# drag and drop: a on the left, b on the right
p9msg mouse 400 300 0
inputtest b >"$T/b" 2>&1 & B=$!
waitfor 'p9msg -r win/3/label'; waitfor '[ "$(p9msg -r win/2/ctl | cut -d" " -f1-4 | tr -s " ")" != "" ]'; sleep 0.4
p9msg mouse 100 300 0; clear_; p9msg mouse 100 300 1; p9msg mouse 100 300 0; sleep 0.2	# focus
clear_
p9msg mouse 100 300 1
check "the drag begins, on itself" said a "drag enters at 100 300 with ours"
check "the pointer leaves"       said a "leave"
check "its picture"              is 110 310 ff0000
p9msg mouse 200 200 1
check "it moves"                 said a "drag at 200 200"
check "the picture too"          t 'is 210 210 ff0000 && is 110 310 008000'
p9msg mouse 500 100 1
check "to the other window"      t 'said a "drag leaves" && said b "drag enters at 100 100 with ours"'
check "they agree what to do"    t 'said b "action 2" && said a "drag action 2"'
p9msg mouse 510 100 1; p9msg mouse 510 100 0
check "dropped"                  said b "dropped from a"
check "a is told"                t 'said a "drag dropped" && said a "drag finished" && never a cancelled'
check "no picture any more"      is 520 110 008000
check "no buttons for b"         never b button
clear_; p9msg mouse 100 300 0; check "and the mouse is back" said a enter
clear_; p9msg mouse 100 300 0; p9msg mouse 100 300 1; p9msg mouse 100 300 0; sleep 0.2; clear_
p9msg mouse 100 300 1; said a "drag enters at 100 300 with ours"
p9msg new -r 420 20 700 200 "sleep 600"; sleep 0.3
p9msg swipe 3 -300 0; check "no swipes meanwhile"  status '"workspace":1,'
n=$(p9msg -r win/4/ctl 2>/dev/null | awk '{print int(($1+$3)/2), int(($2+$4)/2)}')
p9msg mouse $n 1; p9msg mouse $n 0
check "on a Plan 9 window: called off" said a "drag cancelled"
echo delete | 9p -a "unix!$T/srv/wsys" write win/4/ctl; sleep 0.3
kill $B; waitfor '! p9msg -r win/3/label'

# programs that end, or won't
inputtest b mark >"$T/b" 2>&1 & B=$!
waitfor 'p9msg -r win/5/label'; sleep 0.4
p9msg mouse 100 300 0; p9msg mouse 100 300 1; p9msg mouse 100 300 0; sleep 0.2; clear_
p9msg mouse 100 300 1; said a "drag enters at 100 300 with ours"
p9msg mouse 600 300 1; said b "drag enters at 200 300 with ours"; p9msg mouse 600 300 0
check "one that doesn't want it" t 'said a "drag cancelled" && said b "drag leaves" && never b dropped'
clear_; p9msg mouse 100 300 0; p9msg mouse 100 300 1; said a "drag enters at 100 300 with ours"
p9msg mouse 600 300 1; said b "drag enters at 200 300 with ours"; kill $B; waitfor '! p9msg -r win/5/label'
p9msg mouse 600 310 1; p9msg mouse 600 310 0
check "the other one died"       waitfor 'grep -qE "drag (cancelled|dropped)" $T/a'

# the primary selection
inputtest b mark >"$T/b" 2>&1 & B=$!
waitfor 'p9msg -r win/6/label'; sleep 0.4
p9msg mouse 600 300 0; p9msg mouse 600 300 1; p9msg mouse 600 300 0
check "b marks"                  said b "primary there"
clear_
p9msg mouse 100 300 0; p9msg mouse 100 300 2; p9msg mouse 100 300 0
check "button 2 pastes, at the first click" said a "pasted mark b"
p9msg mouse 600 300 0; p9msg mouse 600 300 1; p9msg mouse 600 300 0
check "marked again"             said b "mark cancelled"
p9msg mouse 100 300 0; p9msg mouse 100 300 2; p9msg mouse 100 300 0; sleep 0.2; clear_
kill $B
check "it goes with its program" said a "primary none"
p9msg mouse 400 300 0; p9msg mouse 400 300 2; p9msg mouse 400 300 0
check "nothing to paste"         said a "nothing to paste"
inputtest b gone >"$T/b" 2>&1 &
waitfor 'p9msg -r win/7/label'; sleep 0.4
p9msg mouse 600 300 0; p9msg mouse 600 300 1; waitfor '! p9msg -r win/7/label'; p9msg mouse 610 300 1; p9msg mouse 610 300 0
p9msg mouse 600 300 0; p9msg scroll 0 30
check "the one that drags died: the mouse goes on" said a "scroll 0 30 source 0 notches 0 2"

# a program holds the pointer: a is at the left, b at the right
at() { waitfor "p9msg -r pointer | awk '{print \$4, \$5}' | grep -qx '$1 $2'" || { p9msg -r pointer; return 1; }; }
cur() { echo current | 9p -a "unix!$T/srv/wsys" write win/$1/ctl; }
inputtest b lock >"$T/b" 2>&1 & B=$!
waitfor 'p9msg -r win/8/label'; sleep 0.4
p9msg mouse 590 300 0; p9msg mouse 600 300 0
check "how far the mouse went"   said b "moved 10 0"
check "and where, as one event"  waitfor 'tail -3 $T/b | tr "\n" , | grep -qx "moved 10 0,at 200 300,frame,"'
clear_; p9msg mouse 600 300 1; p9msg mouse 600 300 0
check "a click says no place again" t 'said b "button 0 up" && never b "^at"'
check "a lock"                   said b locked
check "buttons go on"            said b "button 0 up"
clear_; p9msg mouse 650 330 0
check "locked: it still says how far" said b "moved 50 30"
check "and the pointer stays"    t 'at 600 300 && never b "^at"'
p9msg mouse 100 300 0; check "even over there" t 'said b "moved -550 -30" && at 600 300 && never a enter'
cur 2;	check "another window current: free" said b unlocked
p9msg mouse 110 300 0; check "it moves" t 'at 110 300 && said a enter'
clear_; cur 8; p9msg mouse 600 300 0
check "back: locked again"       said b locked
p9msg mouse 600 300 1
check "let go, where the program says" at 410 20
p9msg mouse 600 300 0
clear_; p9msg mouse 500 100 0;	check "and free" t 'said b "at 100 100" && at 500 100'
p9msg mouse 500 100 1; p9msg mouse 500 100 0; said b locked; kill $B; waitfor '! p9msg -r win/8/label'
p9msg mouse 300 310 0; check "a program that dies lets go" at 300 310
inputtest b confine >"$T/b" 2>&1 & B=$!
waitfor 'p9msg -r win/9/label'; sleep 0.4
p9msg mouse 600 300 0; p9msg mouse 600 300 1; p9msg mouse 600 300 0; sleep 0.2
check "outside its box: not yet" never b confined
p9msg mouse 500 100 0; check "in it: confined" said b confined
p9msg mouse 790 20 0; check "it stays in there" t 'said b "at 149 50" && at 549 50'
p9msg mouse 549 50 1; p9msg mouse 549 50 0; p9msg mouse 790 590 0; check "until let go" at 790 590
kill $B; waitfor '! p9msg -r win/9/label'

# keys, and what shows
level() { waitfor "p9msg -r ui/\$(9p -a 'unix!$T/srv/wsys' ls ui | grep '^[0-9]' | tail -1)/draw | grep -qF '$1'"; }
none() { waitfor '[ -z "$(9p -a "unix!$T/srv/wsys" ls ui | grep "^[0-9]")" ]'; }
p9msg rune 0xF024
check "volume up"                t 'level "55%" && grep -q "set-volume -l 1 @DEFAULT_AUDIO_SINK@ 5%+" $T/ran'
p9msg rune 0xF023; p9msg rune 0xF023
check "down, twice"              level '45%'
p9msg rune 0xF025
check "mute"                     t 'waitfor "[ -e $T/muted ]" && level "line "'
p9msg rune 0xF024
check "up: heard again"          t 'level "50%" && [ ! -e $T/muted ]'
p9msg rune 0xF027
check "brightness"               t 'level "47%" && grep -qx "brightnessctl -m -n -c backlight set 5%+" $T/ran'
check "it goes away"             none
: >"$T/nosound"; p9msg rune 0xF024
check "without a sound server it says so" level 'no sound server'; rm "$T/nosound"
none; p9msg rune 0xF022
check "wm.bind(\"play\")"        waitfor 'grep -q played $T/log'
p9msg do volume down; check "p9msg do volume down" level '45%'; none

waitfor 'p9msg -r notify/log'; bare=$(px 640 30)
p9msg -w notify/send "make is done
and all of its many tests have passed, which took so long that this text has to go on in another line"
check "a notification shows"     t 'level "make is done" && waitfor "[ \$(px 640 30) != $bare ]"'
check "in lines that fit"        t 'level "\"and all of its many" && [ $(p9msg -r ui/$(9p -a "unix!$T/srv/wsys" ls ui | grep "^[0-9]" | tail -1)/draw | grep -c ^text) -ge 3 ]'
p9msg -w notify/urgent "disk full"
check "an urgent one, on top"    t 'level "disk full" && level "make is done"'
p9msg mouse 640 30 0; p9msg mouse 640 30 1; p9msg mouse 640 30 0
check "a click dismisses it"     t 'waitfor "! p9msg -w notify/ctl dismiss 2" && waitfor "! p9msg -r ui/\$(9p -a unix!$T/srv/wsys ls ui | grep ^[0-9] | tail -1)/draw | grep -q \"disk full\""'
check "the other goes by itself" t 'for i in 1 2 3; do none && break; done; none'
p9msg reload; sleep 0.5; p9msg -w notify/send "after a reload"
check "one of each after a reload" t 'level "after a reload" && [ $(9p -a "unix!$T/srv/wsys" ls ui | grep -c "^[0-9]") = 1 ]'

check "no complaints"            t '! grep -E "AddressSanitizer|runtime error|lua:|bad message|p9wl: from|protocol error|p9ui: " $T/log'
p9msg quit; wait $P; P=
check "all gone with it"         waitfor '! pgrep -f "$T/(ns|srv)" && [ ! -e $T/srv/wm/notify ]'
echo "$pass passed, $fail failed"
[ $fail = 0 ] || { grep -v ^warn "$T/log" | tail -20; for i in a b; do tail -n 5 "$T/$i"; done; }
[ $fail = 0 ]
