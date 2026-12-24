#!/bin/sh
# Step-4 (p9wm stage 2) test, headless: the Lua policy and /wm/event.
#   ./dev.sh ./build.sh && ./dev.sh test/step4-policy.sh
# Runs p9wm four times: no policy, warren (the default), a broken and a user
# init.lua (bindings, hooks, reload, a broken reload).
cd "$(dirname "$0")/.." || exit 1
T=$(mktemp -d "${TMPDIR:-/tmp}/p9wm.XXXXXX")
mkdir -p "$T/ns" "$T/srv" "$T/cfg/p9wm"
export NAMESPACE=$T/ns P9SRV=$T/srv XDG_CONFIG_HOME=$T/cfg
P= E=
trap 'kill $P $E 2>/dev/null; rm -rf "$T"' EXIT

W="9p -a unix!$T/srv/wsys"
c() { echo "$*" | $W write ctl; }
key() { c rune "$@"; }		# key RUNE MODS
field() { $W read win/$1/ctl | awk -v f=$2 '{print $f}'; }
rect() { $W read win/$1/ctl | awk '{print $1, $2, $3, $4}'; }
waitfor() { for i in $(seq 50); do eval "$1" >/dev/null 2>&1 && return 0; sleep 0.1; done; return 1; }
pass=0 fail=0
t() { eval "$1"; }
check() { d=$1; shift; if out=$("$@" 2>&1); then pass=$((pass+1)); echo "PASS $d"; else fail=$((fail+1)); echo "FAIL $d: $out"; fi; }

start() {	# start [p9wm flags]
	rm -f "$T/srv/wsys"
	bin/p9wm -b headless -size 800x600 -term 'sleep 600' "$@" 2>"$T/log" & P=$!
	waitfor '[ -S "$T/srv/wsys" ]'
	$W read event >"$T/ev" 2>/dev/null & E=$!
	sleep 0.2
}
stop() { c quit; wait $P 2>/dev/null; kill $E 2>/dev/null; wait $E 2>/dev/null; P= E=; }
SUPER=8 SHIFT=1

# ---- no policy ----
start -init none
check "no policy: logged"            t "grep -q 'no policy' $T/log"
c new
check "no policy: new is centred"    t "[ \"\$(rect 1)\" = '76 56 724 544' ]"
c new -r 10 10 300 300
c mouse 400 300 4; c mouse 400 300 0	# button 3 into window 1: selects it
check "no policy: click focuses"     t "[ \$(field 1 5) = current ]"
c mouse 790 590 4; c mouse 790 590 0	# background: nothing to do
check "no policy: no menu"           t "[ \$(field 1 5) = current ] && ! grep -q lua $T/log"
check "event: new, focus, label"     t "grep -qx 'new 1' $T/ev && grep -qx 'focus 1' $T/ev && grep -qx 'new 2' $T/ev"
echo label two | $W write win/2/label
c wctl 2 hide 2>/dev/null; echo hide | $W write win/2/ctl
echo 'move 20 20' | $W write win/2/ctl
check "event: label, hide, geom"     waitfor "grep -qx 'label 2 label two' $T/ev && grep -qx 'hide 2' $T/ev && grep -qx 'geom 2 20 20 310 310' $T/ev"
stop

# ---- warren: the default, no init.lua ----
# gap 8 and edge 8: a window alone is 12 from each side, neighbours 8 apart
start
check "warren: the built-in default"  t "grep -q 'policy warren (built in)' $T/log"
stop
echo "local w = require 'warren'; w.bar, w.wallpaper, w.lock, w.gap, w.edge = false, false, false, 8, 8; w.keys(); w.start()" >"$T/plain.lua"
start -init "$T/plain.lua"
c new; c new; c new
check "warren: dwindle"               waitfor "[ \"\$(rect 1)\" = '12 12 396 588' ] && [ \"\$(rect 2)\" = '404 12 788 296' ] && [ \"\$(rect 3)\" = '404 304 788 588' ]"
check "warren: new window has focus"  t "[ \$(field 3 5) = current ]"
key 0x6B $SUPER				# super-k
check "warren: super-k focuses previous" waitfor "[ \$(field 2 5) = current ]"
key 0x0A $((SUPER|SHIFT))		# super-shift-return: to the front
check "warren: zoom to the front"     waitfor "[ \"\$(rect 2)\" = '12 12 396 588' ]"
key 0x6C $SUPER				# super-l: split .55
check "warren: super-l widens the first" waitfor "[ \"\$(rect 2)\" = '12 12 435 588' ]"
key 0x6D $SUPER				# super-m: monocle
check "warren: monocle"               waitfor "[ \"\$(rect 1)\" = '12 12 788 588' ] && [ \"\$(rect 3)\" = '12 12 788 588' ]"
key 0x74 $SUPER				# super-t: dwindle
key 0x32 $((SUPER|SHIFT))		# super-shift-2: window 2 to workspace 2
check "warren: send hides the window" waitfor "[ \$(field 2 6) = hidden ] && [ \"\$(rect 1)\" = '12 12 435 588' ]"
key 0x32 $SUPER				# super-2
check "warren: view workspace 2"      waitfor "[ \$(field 2 6) = visible ] && [ \$(field 1 6) = hidden ] && [ \"\$(rect 2)\" = '12 12 788 588' ]"
key 0x63 $((SUPER|SHIFT))		# super-shift-c: close the focused
check "warren: close"                 waitfor "[ \$($W ls win | wc -l) = 2 ]"
key 0x31 $SUPER				# super-1
check "warren: view workspace 1"      waitfor "[ \$(field 1 6) = visible ] && [ \$(field 3 6) = visible ]"
A=1 B=3					# A on the left
c mouse 100 100 1 $SUPER; c mouse 150 160 1 $SUPER
check "warren: a dragged window follows" waitfor "[ \"\$(rect $A)\" = '62 72 485 648' ]"
c mouse 150 160 0
check "warren: super-button1 moves"   waitfor "[ \"\$(rect $A)\" = '62 72 485 648' ]"
check "warren: moved window floats"   t "[ \"\$(rect $B)\" = '12 12 788 588' ] && [ \$(field $A 5) = current ]"
c mouse 450 590 4 $SUPER; c mouse 350 490 4; c mouse 350 490 0	# super released early
check "warren: super-button3 resizes" waitfor "[ \"\$(rect $A)\" = '62 72 385 548' ]"
c mouse 700 300 1; c mouse 700 300 0
check "warren: a click focuses the tiled" waitfor "[ \$(field $B 5) = current ]"
c mouse 300 300 1; c mouse 300 300 0	# where they overlap
check "warren: float stays on top"    waitfor "[ \$(field $A 5) = current ]"
c mouse 100 100 2 $SUPER; c mouse 100 100 0
check "warren: super-button2 tiles"   waitfor "[ \"\$(rect $A)\" = '12 12 435 588' ] && [ \"\$(rect $B)\" = '443 12 788 588' ]"
echo current | $W write win/$A/ctl
key 0x20 $((SUPER|SHIFT))
check "warren: super-shift-space floats" waitfor "[ \"\$(rect $B)\" = '12 12 788 588' ]"
key 0x20 $((SUPER|SHIFT))
waitfor "[ \"\$(rect $B)\" = '443 12 788 588' ]"
c mouse 100 100 1; c mouse 150 160 1; c mouse 150 160 0
check "warren: plain drag does not move" t "[ \"\$(rect $A)\" = '12 12 435 588' ]"
check "warren: plain keys pass"       t "key 0x6A 0 && [ \$($W ls win | wc -l) = 2 ]"
key 0x65 $SUPER				# super-e: fullscreen, borders outside
check "warren: super-e is fullscreen" waitfor "[ \"\$(rect $A)\" = '-2 -2 802 602' ]"
check "warren: the other has the tiling" waitfor "[ \"\$(rect $B)\" = '12 12 788 588' ] && grep -qx 'full $A 1' $T/ev"
c mouse 600 300 1; c mouse 600 300 0	# where the other one is
check "warren: fullscreen is on top"  t "sleep 0.3; [ \$(field $A 5) = current ]"
key 0x32 $((SUPER|SHIFT)); key 0x31 $SUPER	# to workspace 2; view 1
check "warren: fullscreen on its workspace only" waitfor "[ \$(field $A 6) = hidden ] && [ \$(field $B 6) = visible ]"
key 0x32 $SUPER
check "warren: still fullscreen there" waitfor "[ \"\$(rect $A)\" = '-2 -2 802 602' ] && [ \$(field $A 6) = visible ]"
key 0x65 $SUPER
check "warren: super-e again tiles"   waitfor "[ \"\$(rect $A)\" = '12 12 788 588' ] && grep -qx 'full $A 0' $T/ev"
stop

# ---- an init.lua that fails, as one that wants a module that isn't there ----
echo 'require("nosuch").keys()' >"$T/cfg/p9wm/init.lua"
start
check "a broken init.lua: warren"     t "grep -q 'using the built-in warren' $T/log"
c new
check "and it works"                 waitfor "rect 1 | grep -qx '14 [0-9]* 786 586'"	# with a bar or not
stop

# ---- a user config: a module beside it, hooks, bindings, reload ----
cp test/gestures.lua "$T/cfg/p9wm/"
cat >"$T/cfg/p9wm/init.lua" <<L
require "gestures"
local f = io.open("$T/hook", "a")
wm.on("new", function(id) f:write("new ", id, "\n"); f:flush() end)
wm.bind("super-n", function() wm.new(100, 100, 300, 300) end)
wm.onplace(function(dx, dy) return 0, 0, dx, dy end)
L
start
c new
check "user: place hook"             t "[ \"\$(rect 1)\" = '0 0 648 488' ]"
check "user: event hook"             waitfor "grep -qx 'new 1' $T/hook"
key 0x6E $SUPER
check "user: binding makes a window" waitfor "[ \"\$(rect 2)\" = '100 100 300 300' ]"
c mouse 700 100 4; c mouse 700 100 0	# its menu: New
c mouse 660 300 4; c mouse 780 420 4; c mouse 780 420 0
check "user: menu New sweeps"    waitfor "[ \"\$(rect 3)\" = '660 300 780 420' ]"
echo 'this is not lua (' >"$T/cfg/p9wm/init.lua"
check "reload: error reported"       t "c reload 2>&1 | grep -q 'init.lua:1: syntax error'"
key 0x6E $SUPER
check "reload: old policy kept"      waitfor "[ \$($W ls win | wc -l) = 4 ]"
cat >"$T/cfg/p9wm/init.lua" <<'L'
require "gestures"
wm.bind("super-n", function() wm.new(200, 200, 400, 400) end)
wm.bind("ctl-shift-button2", function(b) wm.log("bound " .. b.where .. " " .. b.mods) end)
L
check "reload: new config"           t "c reload"
key 0x6E $SUPER
check "reload: new binding"          waitfor "$W ls win | wc -l | grep -qx 5 && grep -q '200 200 400 400' <<X
\$(for i in \$($W ls win); do rect \$i; done)
X"
c mouse 798 2 2 3; c mouse 798 2 0
check "user: ctl-shift-button2"      waitfor "grep -q 'bound .* 3' $T/log"
check "no lua errors"                t "! grep 'lua:' $T/log"
stop

echo "$pass passed, $fail failed"
[ $fail = 0 ] || { echo "--- p9wm log"; cat "$T/log"; }
[ $fail = 0 ]
