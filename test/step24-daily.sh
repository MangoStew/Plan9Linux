#!/bin/sh
# Step-24 test, headless: monitors' scales (/wm/scale), and locking when idle
# (/wm/idle, p9session).
#   ./dev.sh ./build.sh && ./dev.sh test/step24-daily.sh
cd "$(dirname "$0")/.." || exit 1
. ./cc.sh
T=$(mktemp -d "${TMPDIR:-/tmp}/p9wm.XXXXXX")
export PATH="$PWD/bin:$PATH" NAMESPACE=$T/ns P9SRV=$T/srv XDG_CONFIG_HOME=$T/config XDG_RUNTIME_DIR=$T/run
export DBUS_SYSTEM_BUS_ADDRESS=unix:path=$T/nobus	# not the real logind
unset DISPLAY WAYLAND_DISPLAY
mkdir -p "$T/ns" "$T/srv" "$T/config/p9wm/session" "$T/bin"; mkdir -m 700 "$T/run"
P= Q= G= B=
trap 'kill $P $Q $G $B 2>/dev/null; rm -rf "$T"' EXIT
pass=0 fail=0
t() { eval "$1"; }
waitfor() { for i in $(seq 80); do eval "$1" >/dev/null 2>&1 && return 0; sleep 0.05; done; return 1; }
check() { d=$1; shift; if out=$("$@" 2>&1); then pass=$((pass+1)); echo "PASS $d"; else fail=$((fail+1)); echo "FAIL $d: $out"; fi; }
c() { p9msg "$@"; }
SW=1900
px() { p9msg dump "$T/s.ppm" && od -An -tx1 -j$((16 + 3*(SW*$2 + $1))) -N3 "$T/s.ppm" | tr -d ' \n'; }
at() { [ "$(px $1 $2)" = $3 ] || { echo "$(px $1 $2) at $1 $2, not $3"; return 1; }; }
wins() { 9p -a unix!$T/srv/wsys ls win | wc -w; }

wp=$($PKG_CONFIG --variable=pkgdatadir wayland-protocols)
wlr=$($PKG_CONFIG --variable=pkgdatadir wlr-protocols)
for i in "xdg $wp/stable/xdg-shell/xdg-shell.xml" "viewporter $wp/stable/viewporter/viewporter.xml" \
	"layer $wlr/unstable/wlr-layer-shell-unstable-v1.xml" "frac $wp/staging/fractional-scale/fractional-scale-v1.xml" \
	"inhibit $wp/unstable/idle-inhibit/idle-inhibit-unstable-v1.xml" "xdgout $wp/unstable/xdg-output/xdg-output-unstable-v1.xml"; do
	set -- $i
	wayland-scanner client-header $2 $T/$1.h && wayland-scanner private-code $2 $T/$1.c || exit 1
done
$CC -O1 -w -I$T -o $T/bin/scaletest test/scaletest.c $T/*.c $($PKG_CONFIG --cflags --libs wayland-client) -lm || exit 1
export PATH="$T/bin:$PATH"

printf '#!/bin/sh\nread p; [ "$p" = open ]\n' >$T/auth; chmod +x $T/auth
echo 'wm.scale{ B=1.5 }  wm.style{ border=4, background="102030" }' >$T/init.lua
start() {
	cat $T/log >>$T/all 2>/dev/null; rm -f $T/log $T/srv/wsys
	p9wm -b headless -gpu $1 -size 1000x700 -wl -auth $T/auth -init $T/init.lua 2>$T/log & P=$!
	waitfor "grep -q 'Wayland display' $T/log"; export WAYLAND_DISPLAY=$(sed -n 's/.*Wayland display //p' $T/log | tail -n 1)
	c outputs A 1000x700 B 900x600
	waitfor "[ \"\$(p9msg -r scale | tr '\n' ' ')\" = 'A 1 B 1.5 ' ]"
}
# a window of the test's, with its content at x y, w by h
win() {
	N0=$(wins); scaletest $1 >$T/$1.log 2>&1 <$T/in & G=$!
	waitfor "[ \$(wins) -gt $N0 ]"; N=$(9p -a unix!$T/srv/wsys ls win | tr ' ' '\n' | sort -n | tail -n 1)
	c -w win/$N/ctl "resize $(($2-4)) $(($3-4)) $(($2+$4+4)) $(($3+$5+4))"
}
end() { kill $G; wait $G 2>/dev/null; waitfor "[ \$(wins) = $N0 ]"; }
mkfifo $T/in; exec 3<>$T/in

scales() {
	start $1
	check "$1: set from init.lua, by name" t "[ \"\$(c -r scale | tr '\n' ' ')\" = 'A 1 B 1.5 ' ]"
	win frac 1100 100 300 150
	check "$1: monitors as programs see them" t "grep -qx 'output A 0 0 1000 700 1' $T/frac.log && grep -qx 'output B 1000 0 600 400 2' $T/frac.log"
	check "$1: 1.5: told so, and its size" waitfor "grep -qx 'scale 180' $T/frac.log && [ \"\$(grep size $T/frac.log | tail -n 1)\" = 'size 200 100' ]"
	check "$1: on the right monitor" waitfor "[ \"\$(grep '^on' $T/frac.log | tail -n 1)\" = 'on B' ]"
	check "$1: its pixels are the screen's" waitfor "at 1100 240 000000 && at 1101 240 ffffff && at 1398 240 000000 && at 1399 240 ffffff"
	check "$1: a subsurface in its place" waitfor "at 1114 120 000000 && at 1115 115 00ff00 && at 1144 144 00ff00 && at 1145 130 ffffff"
	c mouse 1201 201 0
	check "$1: the mouse, between its pixels" waitfor "grep -q '^motion 67.33[0-9]* 67.33' $T/frac.log"
	c -w win/$N/ctl "move 96 96"
	check "$1: to the other monitor: 1" waitfor "[ \"\$(grep '^scale' $T/frac.log | tail -n 1)\" = 'scale 120' ] && [ \"\$(grep size $T/frac.log | tail -n 1)\" = 'size 300 150' ] && at 110 110 00ff00 && at 130 130 000000 && at 399 240 ffffff"
	c -w scale 'A 2'
	check "$1: set by the file: 2" waitfor "[ \"\$(grep size $T/frac.log | tail -n 1)\" = 'size 150 75' ] && at 119 119 000000 || at 119 119 ffffff && at 120 120 00ff00 && at 159 159 00ff00"
	c -w win/$N/ctl "resize 96 96 401 251"	# 297x147: not a multiple
	check "$1: an odd size leaves no gap" waitfor "[ \"\$(grep size $T/frac.log | tail -n 1)\" = 'size 149 74' ] && at 100 240 000000 && at 101 240 ffffff && at 396 240 000000"
	end
	win int 1100 100 300 150
	check "$1: whole scales: 2, made smaller" waitfor "[ \"\$(grep size $T/int.log | tail -n 1)\" = 'size 200 100' ] && at 1100 100 ff0000 && at 1399 249 ff0000 && at 1405 200 102030"
	end
	win none 100 100 300 150
	check "$1: a program without scales is enlarged" waitfor "[ \"\$(grep size $T/none.log | tail -n 1)\" = 'size 150 75' ] && at 399 249 ff0000 && at 121 121 00ff00 && at 158 158 00ff00 && at 162 162 ff0000"
	end
	c mouse 1500 300 0; c unfocus
	scaletest bar >$T/bar.log 2>&1 & B=$!
	check "$1: a bar, to both edges" waitfor "grep -qx 'size 600 30' $T/bar.log && at 1000 0 0000ff && at 1899 44 0000ff && at 1500 45 102030 && at 999 10 102030"
	c -w scale 'B 1.75'
	check "$1: another scale: it follows" waitfor "[ \"\$(grep size $T/bar.log | tail -n 1)\" = 'size 514 30' ] && at 1899 52 0000ff && at 1500 53 102030"
	kill $B; B=
	check "$1: refused" t "! c -w scale 'A 0' && ! c -w scale 'A x' && ! c -w scale 'A' && ! c -w scale 'A 9' && [ \"\$(c -r scale | tr '\n' ' ')\" = 'A 2 B 1.75 ' ]"
}
scales off
# Plan 9: the display's dpi
ink() { p9msg dump $T/s.ppm; tail -c +17 $T/s.ppm | head -c $((3*SW*120)) | od -An -v -tx1 -w$((3*SW)) | cut -c$((3*3*30+1))-$((3*3*400)) | tr -s ' ' '\n' | grep -c '^00$'; }
c -w scale 'A 1'; c new -r 0 0 500 200 9term rc -c "'echo hello hello; sleep 60'"
waitfor '[ "$(ink)" -gt 300 ]'; sleep 0.2; one=$(ink); c -w scale 'A 2'; sleep 1; two=$(ink)
check "9term: letters twice as large" t "echo $one $two; [ $two -gt $((3*one)) ]"
c quit; wait $P; P=
if ls /dev/dri/renderD* >/dev/null 2>&1; then scales on; check "on: as the CPU draws it" waitfor 'p9msg gpucheck'; c quit; wait $P; P=; else echo "SKIP: no GPU"; fi

# idle
start off
idle() { p9msg -r idle; }
sleep 1.1; ms=$(idle | cut -d' ' -f1)
check "idle counts"             t "echo $ms; [ $ms -ge 1000 ] && [ \"\$(idle | cut -d' ' -f2)\" = 0 ]"
c mouse 5 5 0;  check "the mouse is input" t '[ $(idle | cut -d" " -f1) -lt 500 ]'
sleep 0.6; c rune 0x61; check "so is a key" t '[ $(idle | cut -d" " -f1) -lt 500 ]'
echo 0.02 >$T/config/p9wm/session/idle	# 1.2 s
win awake 100 100 300 150
p9session 2>$T/s.log & Q=$!
waitfor 'p9msg -r session/state'
check "session: the minutes"    t '[ "$(p9msg -r session/idle)" = 0.02 ]'
sleep 2.2
check "watched: not locked"     t "[ \"\$(idle)\" = '0 $N' ] && [ \$(p9msg -r locked) = 0 ]"
c -w win/$N/ctl hide; sleep 0.3
check "hidden: it counts"       t "[ \"\$(idle | cut -d' ' -f2)\" = 0 ] && [ \$(idle | cut -d' ' -f1) -lt 1000 ]"
c -w win/$N/ctl unhide; sleep 0.2
check "shown again"             t "[ \"\$(idle)\" = '0 $N' ]"
echo end >&3; sleep 0.7
check "the film ends: not at once" t '[ $(p9msg -r locked) = 0 ]'
check "then it locks"           waitfor '[ $(p9msg -r locked) = 1 ]'
c key open; c rune 0xA; waitfor '[ $(p9msg -r locked) = 0 ]'
check "unlocked, and locks again" waitfor '[ $(p9msg -r locked) = 1 ]'
c key open; c rune 0xA; waitfor '[ $(p9msg -r locked) = 0 ]'; p9msg -w session/ctl idle 0
sleep 1.8
check "0: never"                t '[ $(p9msg -r locked) = 0 ] && [ "$(p9msg -r session/idle)" = 0 ]'
check "nonsense is refused"     t "! p9msg -w session/ctl idle x && ! p9msg -w session/ctl idle -1"
p9msg -w session/ctl idle 0.02
check "set while it runs"       waitfor '[ $(p9msg -r locked) = 1 ]'
c key open; c rune 0xA; waitfor '[ $(p9msg -r locked) = 0 ]'; p9msg -w session/ctl idle 0
c lid 1; sleep 0.5
check "the lid, with a second monitor: not locked" t '[ $(p9msg -r locked) = 0 ]'
c outputs A 1000x700; c lid 0; sleep 0.3
check "the lid opens: not locked" t '[ $(p9msg -r locked) = 0 ]'
c lid 1
check "it closes: locked"       waitfor '[ $(p9msg -r locked) = 1 ]'
c lock; c quit; wait $P; P=
check "no program broke"        t "! grep -iE 'panic|protocol|error|bad message' $T/log $T/all $T/s.log"
echo "$pass passed, $fail failed"
[ $fail = 0 ] || tail -n 12 $T/log $T/s.log
[ $fail = 0 ]
