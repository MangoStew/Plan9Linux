#!/bin/sh
# Step-3 (p9wm stage 1) end-to-end test, headless: the /wm files, the
# menu and gestures (test/gestures.lua) driven by injected mouse events, plan9port clients (9term, acme)
# through devdraw, window takeover, and cleanup.
#   ./dev.sh ./build.sh && ./dev.sh test/step3-p9wm.sh
# Needs no display. Screen dumps (PPM) stay in $KEEP if set.
cd "$(dirname "$0")/.." || exit 1
T=$(mktemp -d "${TMPDIR:-/tmp}/p9wm.XXXXXX")
mkdir -p "$T/ns" "$T/srv"
export NAMESPACE=$T/ns P9SRV=$T/srv XDG_CONFIG_HOME=$T/cfg
mkdir -p $T/cfg/p9wm && cp test/gestures.lua $T/cfg/p9wm/init.lua
bin/p9wm -b headless -size 800x600 -term 9term 2>"$T/log" & P=$!
trap 'kill $P 2>/dev/null; pkill -f "acme -l $T" 2>/dev/null; [ -n "$KEEP" ] && cp "$T"/*.ppm "$KEEP"/ 2>/dev/null; rm -rf "$T"' EXIT
for i in 1 2 3 4 5 6 7 8 9 10; do [ -S "$T/srv/wsys" ] && break; sleep 0.2; done

W="9p -a unix!$T/srv/wsys"
c() { echo "$*" | $W write ctl; }
wc_() { n=$1; shift; echo "$*" | $W write win/$n/ctl; }
wins() { $W ls win | sort -n | tr '\n' ' '; }
field() { $W read win/$1/ctl | awk -v f=$2 '{print $f}'; }
# pixel X Y of the last dump, as rrggbb
pix() { c dump "$T/s.ppm" && od -An -tx1 -v -j $(( $(head -3 "$T/s.ppm" | wc -c) + 3*($2*800+$1) )) -N3 "$T/s.ppm" | tr -d ' \n'; }
waitfor() { for i in $(seq 50); do eval "$1" >/dev/null 2>&1 && return 0; sleep 0.1; done; return 1; }

pass=0 fail=0
t() { eval "$1"; }
check() { d=$1; shift; if out=$("$@" 2>&1); then pass=$((pass+1)); echo "PASS $d"; else fail=$((fail+1)); echo "FAIL $d: $out"; fi; }

check "the policy is ours"           t "grep -q 'policy $T/cfg/p9wm/init.lua' $T/log"
check "ctl reads the screen"     t "$W read ctl | grep -q '^ *0 *0 *800 *600 '"
check "background is rio grey"   t "[ \$(pix 5 5) = 777777 ] || false"
c new -r 50 50 450 350
check "new: window 1 with 9term" waitfor '[ "$($W read win/1/label)" != "" ]'
check "9term draws (white body)" t "[ \$(c dump $T/x.ppm; pix 250 250) = ffffff ]"
check "current border colour"    t "[ \$(pix 51 200) = 55aaaa ]"
check "wctl move"                t "wc_ 1 move 100 100 && [ \$(field 1 1) = 100 ] && [ \$(field 1 4) = 400 ]"
check "wctl resize"              t "wc_ 1 resize 60 60 500 400 && [ \$(field 1 3) = 500 ]"
check "9term redraws after resize" t "sleep 0.5; [ \$(pix 480 380) = ffffff ]"
check "typing reaches 9term"     t "c key 'echo p9wm-typed > $T/typed'; c rune 10; sleep 0.7; grep -q p9wm-typed $T/typed"
check "wctl hide/unhide"         t "wc_ 1 hide && [ \$(field 1 6) = hidden ] && [ \$(pix 200 200) = 777777 ] && wc_ 1 unhide && [ \$(field 1 6) = visible ]"
check "snarf file round trip"    t "echo -n snarfed | $W write snarf && [ \"\$($W read snarf)\" = snarfed ]"
check "bad wctl is an error"     t "! wc_ 1 frobnicate"

# the menu: button 3 on the background; New is under the cursor first time
c mouse 700 500 0; c mouse 700 500 4
check "menu shown"               t "[ \$(pix 700 500) != 777777 ]"
c mouse 700 500 0                        # release on New: now sweep
c mouse 520 100 0; c mouse 520 100 4; c redraw
# a 1x1 sweep outline over a full redraw crashed p9wm on KMS (negative fills)
check "tiny sweep outline, full redraw" t "[ \$(pix 520 100) = ff0000 ]"
c mouse 780 400 4
check "sweep shows red outline"  t "[ \$(pix 521 200) = ff0000 ]"
c mouse 780 400 0
check "New: window 2 with 9term" waitfor '[ "$(wins)" = "1 2 " ] && [ "$($W read win/2/label)" != "" ]'
check "New window is swept rect" t "[ \$(field 2 1) = 520 ] && [ \$(field 2 4) = 400 ]"
check "window 1 not current"     t "[ \$(field 1 5) = notcurrent ] && [ \$(pix 61 200) = 9eeeee ]"

menu() { # pick menu item $1 (0 New, 1 Resize, 2 Move, 3 Delete, 4 Hide)
	c mouse 790 500 0; c mouse 790 500 4
	# items are 15px apart; the menu opens with the last choice under the cursor
	c mouse 790 $((500 + ($1 - $2) * 15)) 4; c mouse 790 $((500 + ($1 - $2) * 15)) 0
}
menu 2 0; c mouse 300 200 0; c mouse 300 200 4; c mouse 320 230 4; c mouse 320 230 0
check "menu Move drags window 1" t "[ \$(field 1 1) = 80 ] && [ \$(field 1 2) = 90 ]"
menu 1 2; c mouse 200 200 4; c mouse 200 200 0; c mouse 10 10 0; c mouse 10 10 4; c mouse 300 250 4; c mouse 300 250 0
check "menu Resize sweeps window 1" t "[ \$(field 1 1) = 10 ] && [ \$(field 1 3) = 300 ] && [ \$(field 1 4) = 250 ]"
c mouse 12 100 0; c mouse 12 100 1; c mouse 30 100 1; c mouse 30 100 0
check "border drag resizes left edge" t "[ \$(field 1 1) = 28 ] && [ \$(field 1 3) = 300 ]"
menu 4 1; c mouse 600 300 4; c mouse 600 300 0
check "menu Hide window 2"       t "[ \$(field 2 6) = hidden ]"
c mouse 790 500 0; c mouse 790 500 4
c mouse 790 515 4; c mouse 790 515 0   # item 5, the hidden window, is one below Hide
check "menu unhides window 2"    t "[ \$(field 2 6) = visible ]"
menu 3 0;   # no hidden windows now, so the menu reopens at New
 c mouse 600 300 4; c mouse 600 300 0
check "menu Delete window 2"     waitfor '[ "$(wins)" = "1 " ]'

# takeover: acme run inside window 1's 9term gets that window, as under rio
c mouse 100 150 1; c mouse 100 150 0
c key "acme -l $T/none"; c rune 10
check "acme takes over window 1" waitfor '[ "$($W read win/1/label)" = acme ] && [ "$(wins)" = "1 " ]'
check "acme draws (tag colour)"  t "sleep 0.5; [ \$(pix 200 20) = eaffff ]"
pkill -f "acme -l $T/none"
check "9term gets window 1 back" t "sleep 0.7; [ \"\$(wins)\" = '1 ' ] && [ \$(pix 200 200) = ffffff ]"

# a window goes away when its program exits
c new -r 400 300 700 550 9term true
check "window closes when its client exits" waitfor '[ "$(wins)" = "1 " ]'
c new -r 400 300 700 550 9term
waitfor '[ "$($W read win/3/label 2>/dev/null)" != "" ] || [ "$($W read win/4/label 2>/dev/null)" != "" ]'
n=$(wins | awk '{print $NF}')
pid=$(pgrep -n -x 9term)
wc_ $n delete
check "wctl delete ends the program" waitfor "! kill -0 $pid"

# a client that never reads its replies must not stall p9wm
if command -v python3 >/dev/null; then
	python3 test/stuckclient.py "$T/ns/p9wm" 3 & S=$!
	sleep 1
	check "stuck client doesn't stall p9wm" t "timeout 2 $W read ctl >/dev/null"
	check "stuck client is hung up"  waitfor 'grep -q "not reading" $T/log'
	kill $S 2>/dev/null
else
	echo "SKIP stuck client (no python3)"
fi

c quit
check "quit stops p9wm"          waitfor "! kill -0 $P"
echo "$pass passed, $fail failed"
[ $fail = 0 ] || { echo "--- p9wm log"; cat "$T/log"; }
exit $fail
