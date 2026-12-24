#!/bin/sh
# Step-6 test, headless: several monitors (faked with `ctl outputs`), warren's
# per-monitor workspaces and layouts, unplugging and plugging back.
#   ./dev.sh ./build.sh && ./dev.sh test/step6-outputs.sh
cd "$(dirname "$0")/.." || exit 1
T=$(mktemp -d "${TMPDIR:-/tmp}/p9wm.XXXXXX")
mkdir -p "$T/ns" "$T/srv" "$T/cfg"
export NAMESPACE=$T/ns P9SRV=$T/srv XDG_CONFIG_HOME=$T/cfg
P= E=
trap 'kill $P $E 2>/dev/null; rm -rf "$T"' EXIT
W="9p -a unix!$T/srv/wsys"
c() { echo "$*" | $W write ctl; }
key() { c rune "$@"; }
field() { $W read win/$1/ctl | awk -v f=$2 '{print $f}'; }
rect() { $W read win/$1/ctl | awk '{print $1, $2, $3, $4}'; }
cur() { $W read ctl | awk '{print $5}'; }
waitfor() { for i in $(seq 50); do eval "$1" >/dev/null 2>&1 && return 0; sleep 0.1; done; return 1; }
pass=0 fail=0
t() { eval "$1"; }
check() { d=$1; shift; if out=$("$@" 2>&1); then pass=$((pass+1)); echo "PASS $d"; else fail=$((fail+1)); echo "FAIL $d: $out"; for i in $($W ls win); do echo "  $i: $($W read win/$i/ctl)"; done; fi; }
start() {
	rm -f "$T/srv/wsys"
	bin/p9wm -b headless -size 800x600 -term 'sleep 600' "$@" 2>"$T/log" & P=$!
	waitfor '[ -S "$T/srv/wsys" ]'
	$W read event >"$T/ev" 2>/dev/null & E=$!
	sleep 0.2
}
stop() { c quit; wait $P 2>/dev/null; kill $E 2>/dev/null; wait $E 2>/dev/null; P= E=; }
SUPER=8 SHIFT=1

# ---- the core, no policy ----
start -init none
check "one output at the start"    t "[ \"\$($W read outputs)\" = 'screen 0 0 800 600 1' ]"
c outputs A 800x600 B 1000x700
check "two: screen is both"        t "$W read ctl | grep -q '^ *0 *0 *1800 *700 '"
check "two: listed"                t "[ \"\$($W read outputs | tr '\n' ' ')\" = 'A 0 0 800 600 1 B 800 0 1800 700 0 ' ]"
check "events"                     waitfor "grep -qx 'output del screen 800x600 0 0' $T/ev && grep -qx 'output add A 800x600 0 0' $T/ev && grep -qx 'output add B 1000x700 800 0' $T/ev"
c mouse 1300 300 0
c new
check "new opens on the pointer's" t "[ \"\$(rect 1)\" = '976 106 1624 594' ]"
c new -r 700 100 900 300
c outputs A 800x600
check "unplug: window rescued"     t "[ \"\$(rect 1)\" = '76 56 724 544' ]"
check "unplug: visible one stays"  t "[ \"\$(rect 2)\" = '700 100 900 300' ]"
check "unplug: event"              waitfor "grep -qx 'output del B 1000x700 800 0' $T/ev"
c outputs A 640x480
check "change: event"              waitfor "grep -qx 'output change A 640x480 0 0' $T/ev"
check "bad sizes refused"          t "! c outputs A 10x10 && ! c outputs A 800 && ! c outputs A"
c outputs A 800x600 B 1000x700
c dump $T/f.ppm
check "frame has the new size"     t "[ \"\$(head -c 11 $T/f.ppm | sed -n 2p)\" = '1800 700' ]"
stop

# ---- monitors put in places by init.lua ----
cat >"$T/arr.lua" <<'L'
wm.arrange{ B = { 0, 0 }, A = { 100, 700 } }
wm.bind("super-a", function() wm.arrange{ A = { 0, 0 }, B = { 0, 0 } } end)
L
start -init "$T/arr.lua"
c outputs A 800x600 B 1000x700 C 640x480
check "arrange: B above A, C beside" t "[ \"\$($W read outputs | cut -d' ' -f1-5 | tr '\n' ' ')\" = 'A 100 700 900 1300 B 0 0 1000 700 C 1000 0 1640 480 ' ]"
key 0x61 $SUPER
check "arrange: again, two in one place" waitfor "[ \"\$($W read outputs | cut -d' ' -f1-5 | tr '\n' ' ')\" = 'A 0 0 800 600 B 0 0 1000 700 C 1000 0 1640 480 ' ]"
check "arrange: no lua errors"     t "! grep 'lua:' $T/log"
stop

# ---- warren, without gaps to keep the numbers simple ----
cat >"$T/warren.lua" <<'L'
local warren = require "warren"
warren.gap, warren.edge, warren.split, warren.bar, warren.wallpaper, warren.lock = 0, 0, 0.55, false, false, false
warren.keys()
warren.start()
L
start -init "$T/warren.lua"
c outputs A 800x600 B 1000x800
c new; c new
check "warren: tiles on A only"       waitfor "[ \"\$(rect 1)\" = '0 0 440 600' ] && [ \"\$(rect 2)\" = '440 0 800 600' ]"
key 0x2E $SUPER				# super-.: focus B
check "warren: empty monitor, no focus" waitfor "[ \$(cur) = 0 ]"
c new
check "warren: new window on B"       waitfor "[ \"\$(rect 3)\" = '800 0 1800 800' ] && [ \$(cur) = 3 ]"
check "warren: A unchanged"           t "[ \"\$(rect 1)\" = '0 0 440 600' ]"
key 0x32 $SUPER				# super-2 on B
check "warren: workspaces are per monitor"  waitfor "[ \$(field 3 6) = hidden ] && [ \$(field 1 6) = visible ] && [ \$(cur) = 0 ]"
key 0x31 $SUPER
check "warren: back to workspace 1"         waitfor "[ \$(field 3 6) = visible ] && [ \$(cur) = 3 ]"
key 0x2C $SUPER				# super-,: focus A
check "warren: focus back on A"       waitfor "[ \$(cur) = 2 ] || [ \$(cur) = 1 ]"
key 0x6D $SUPER				# monocle on A
check "warren: layouts are per monitor" waitfor "[ \"\$(rect 1)\" = '0 0 800 600' ] && [ \"\$(rect 3)\" = '800 0 1800 800' ]"
key 0x74 $SUPER
c mouse 100 100 1; c mouse 100 100 0	# focus the one on the left, 1
check "warren: click selects"         waitfor "[ \$(cur) = 1 ]"
key 0x2E $((SUPER|SHIFT))		# send it to B
check "warren: window sent to B"      waitfor "[ \"\$(rect 2)\" = '0 0 800 600' ] && [ \"\$(rect 1)\" = '800 0 1350 800' ] && [ \"\$(rect 3)\" = '1350 0 1800 800' ]"
check "warren: focus stays on A"      waitfor "[ \$(cur) = 2 ]"
# drag 2 to B: floats, belongs to B
c mouse 100 100 1 $SUPER; c mouse 1100 200 1 $SUPER; c mouse 1100 200 0
check "warren: dragged across"        waitfor "[ \"\$(rect 2)\" = '1000 100 1800 700' ] && [ \$(cur) = 2 ]"
key 0x20 $((SUPER|SHIFT))		# tile it: on B now
check "warren: tiled where dropped"   waitfor "[ \$(field 1 1) -ge 800 ] && [ \$(field 2 1) -ge 800 ] && [ \$(field 3 1) -ge 800 ]"
c mouse 100 100 1; c mouse 100 100 0	# click A's background
c new
check "warren: background click selects A" waitfor "[ \"\$(rect 4)\" = '0 0 800 600' ]"
B1=$(rect 1) B2=$(rect 2) B3=$(rect 3)
c outputs A 800x600
check "warren: unplug B: all on A"    waitfor "for i in 1 2 3 4; do [ \$(field \$i 3) -le 800 ] && [ \$(field \$i 6) = visible ] || exit 1; done"
c outputs A 800x600 B 1000x800
check "warren: plugged back: restored" waitfor "[ \"\$(rect 1)|\$(rect 2)|\$(rect 3)|\$(rect 4)\" = '$B1|$B2|$B3|0 0 800 600' ]"
key 0x2E $SUPER; waitfor '[ $(cur) != 4 ]'
c outputs A 800x600			# unplug the selected one
c new
check "warren: selected one unplugged" waitfor "[ \$(field 5 3) -le 800 ] && [ \$(cur) = 5 ]"
check "no lua errors"              t "! grep -i 'lua:\|on output\|on geom\|key:' $T/log"
stop
echo "$pass passed, $fail failed"
[ $fail = 0 ] || { echo "--- p9wm log"; cat "$T/log"; }
[ $fail = 0 ]
