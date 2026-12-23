#!/bin/sh
# Step-10 test, headless: SDL programs in p9wm windows, through the driver in
# gui/ports/sdl/. They are linked against the ordinary SDL; ours is put in their place
# by SDL3_DYNAMIC_API and SDL_DYNAMIC_API. Needs p9mountd (see step5-wsys.sh):
#   export P9D=/var/guix/profiles/per-user/$USER/p9/bin/p9d
#   sg p9 -c "./dev.sh test/step10-sdl.sh"
# It builds gui/ports/sdl/guix.scm (a minute, once) and a DOOM (chocolate-doom, freedoom).
cd "$(dirname "$0")/.." || exit 1
. ./cc.sh
T=$(mktemp -d "${TMPDIR:-/tmp}/p9wm.XXXXXX")
mkdir -p "$T/ns" "$T/srv"
export NAMESPACE=$T/ns P9SRV=$T/srv T PATH="$PWD/bin:$PATH"
export P9MOUNTD=${P9MOUNTD:-/run/p9mountd.sock}
P= D=
trap 'kill $P $D 2>/dev/null; rm -rf "$T"' EXIT
[ -w "$P9MOUNTD" ] || { echo "SKIP: no access to $P9MOUNTD"; exit 0; }
W="9p -a unix!$T/srv/wsys"
c() { echo "$*" | $W write ctl; }
waitfor() { for i in $(seq 25); do eval "$1" >/dev/null 2>&1 && return 0; sleep 0.1; done; return 1; }
pass=0 fail=0
t() { eval "$1"; }
check() { d=$1; shift; if out=$("$@" 2>&1); then pass=$((pass+1)); echo "PASS $d"; else fail=$((fail+1)); echo "FAIL $d: $out"; fi; }
px() { $W read screen | tail -c +$((61 + 4*($2*800+$1))) | head -c 3 | od -An -tx1 | tr -d ' \n'; }
last() { $W ls win | sort -n | tail -1; }
pick() { grep -v -e -debug; }

ours=$(guix build -f gui/ports/sdl/guix.scm 2>/dev/null | pick)
stock=$(guix build sdl3 2>/dev/null | pick)
lib() { for d in $ours; do ls $d/lib/$1 2>/dev/null; done; }
export SDL3_DYNAMIC_API=$(lib libSDL3.so.0) SDL_DYNAMIC_API=$(lib libSDL2-2.0.so.0)
unset SDL_VIDEODRIVER SDL_VIDEO_DRIVER DISPLAY
export WAYLAND_DISPLAY=none	# not on the desktop this runs in
export SDL_AUDIO_DRIVER=dummy SDL_AUDIODRIVER=dummy
echo "ours: $SDL3_DYNAMIC_API $SDL_DYNAMIC_API"
check "builds against the stock SDL" $CC -O1 -o $T/sdltest test/sdltest.c -I$stock/include -L$stock/lib -Wl,-rpath,$stock/lib -lSDL3

${P9D:-bin/p9d} -srv "$T/srv" 2>"$T/p9d.log" & D=$!
waitfor '[ -S "$T/srv/p9d" ]'
bin/p9wm -b headless -size 800x600 -init none -ns -term 'sleep 600' 2>"$T/log" & P=$!
waitfor '[ -S "$T/srv/wsys" ]'
export L=$T/out
has() { waitfor "grep -qx '$1' $L"; }
run() { [ -s "$L" ] && cat $L >>$T/all; : >$L; c new -r 100 100 608 508 "$T/sdltest $* >>$L 2>&1"; N=$(last); }	# contents 500x400
k() { c press $1; sleep 0.05; c release $1; }

run surface
check "the plan9 driver"          has "driver plan9"
[ $fail = 0 ] || { cat $L; tail -20 $T/log; exit 1; }
check "fixed size: gets its size" has "size 320 200"
check "the window has it"         waitfor "$W read win/$N/ctl | grep -Eq '^ +100 +100 +428 +308 '"
check "its title"                 waitfor "[ \"\$($W read win/$N/label)\" = sdltest ]"
check "surface: pixels"           waitfor "[ \$(px 110 110) = 112233 ] && [ \$(px 423 303) = 112233 ]"
c mouse 150 160 0; c mouse 151 162 0; c mouse 151 162 1; c mouse 151 162 0; c mouse 151 162 8; c mouse 151 162 0
check "mouse: motion, button, wheel" t "has 'motion 47 58 by 1 2' && has 'button 1 down' && has 'button 1 up' && has 'wheel 1'"
c press 0xF016; c press 0x61; c release 0x61; c release 0xF016
check "keys: a with shift"        t "has 'down Left Shift' && has 'down A' && has 'up A' && has 'up Left Shift'"
check "text"                      has "text a"
k 0xF00E; k 0x1B; k 0xE9
check "keys: arrow, escape"         t "has 'down Up' && has 'up Up' && has 'down Escape'"
check "keys: é, not on a US keyboard" waitfor "grep -Eq '^down (É|é)' $L" || grep -a ^down $L | od -c | tail -4
c setsnarf 2>/dev/null; echo -n 'from p9wm' | $W write snarf
k 0xF003
check "clipboard both ways"       t "has 'clipboard from p9wm' && waitfor '[ \"\$($W read snarf)\" = \"from SDL\" ]'"
k 0xF001
check "fullscreen"                t "has 'fullscreen 1' && has 'size 800 600' && waitfor '[ \$(px 2 2) = 112233 ] && [ \$(px 797 597) = 112233 ]'"
k 0xF001
check "and back"                  waitfor "$W read win/$N/ctl | grep -Eq '^ +100 +100 +428 +308 '"
echo 'resize 100 100 408 408' | $W write win/$N/ctl
check "resized: told, repainted"  t "has 'size 300 300' && waitfor '[ \$(px 402 402) = 112233 ]'"
k 0xF004
check "resizes itself"            t "has 'size 400 300' && waitfor '[ \$(px 500 400) = 112233 ]'"
k 0xF007
check "moves the pointer"         waitfor "grep -q '^motion 11 12 ' $L"

# mouse-look: the pointer goes right for ever, past the window's edge
k 0xF002
check "relative mode"             has "relative 1"
sleep 0.2; cat $L >>$T/all; : >$L
i=0
while [ $i -lt 12 ]; do	# from wherever it is (after our moves: the middle, 304,254)
	c mouse 344 254 0; sleep 0.1; c mouse 384 254 0; sleep 0.1; c mouse 420 254 0; sleep 0.1
	i=$((i+1))
done
check "relative: motion adds up"  waitfor "[ \$(awk '/^motion/ { split(\$0, a, \" by \"); split(a[2], b, \" \"); x += b[1] } END { print x }' $L) = $((12*116)) ]"
k 0xF002
echo delete | $W write win/$N/ctl
check "ends with its window"      waitfor "! pgrep -f $T/sdltest"

run gl 300 300 resizable
check "gl: renderer"              waitfor "grep '^gl ' $L"; grep '^gl ' $L
check "resizable: takes the window's size" has "size 500 400"
check "gl: pixels, right way up"  waitfor "[ \$(px 110 110) = 112233 ] && [ \$(px 110 500) = 445566 ]"
echo 'resize 100 100 708 588' | $W write win/$N/ctl
check "gl: follows a resize"      waitfor "[ \$(px 702 106) = 112233 ] && [ \$(px 702 580) = 445566 ]"
if [ "$P9WM_GPU" = on ]; then	# P9WM_GPU=on: the picture never is in memory
	check "gl: no copy in memory"   sh -c "! grep memfd:SDL /proc/$(pgrep -f "^$T/sdltest gl")/maps"
	check "gl: the window as a file" t "[ \"\$($W read win/$N/window | tail -c +61 | head -c 3 | od -An -tx1 | tr -d ' \n')\" = 112233 ]"
fi
k 0xF005; sleep 2; k 0xF006
check "gl: speed"                 waitfor "grep '^fps' $L"; grep '^fps' $L
echo delete | $W write win/$N/ctl; waitfor "! pgrep -f $T/sdltest"

run render
check "2D renderer"               waitfor "grep '^renderer ' $L"; grep '^renderer ' $L
check "2D renderer: pixels"       waitfor "[ \$(px 110 110) = 112233 ] && [ \$(px 423 303) = 112233 ]"
echo delete | $W write win/$N/ctl; waitfor "! pgrep -f $T/sdltest"
# SDL hides the window and shows it again; meanwhile another has the focus
c new -r 640 10 790 90 sleep 600; O=$(last)
run render
check "beside another window: pixels" waitfor "[ \$(px 110 110) = 112233 ] && [ \$(px 423 303) = 112233 ]"
echo delete | $W write win/$N/ctl; echo delete | $W write win/$O/ctl; waitfor "! pgrep -f $T/sdltest"

# an SDL2 game as it comes
doom=$(guix build chocolate-doom 2>/dev/null | pick | tail -1) wad=$(guix build freedoom 2>/dev/null | tail -1)
wad=$(find $wad/ -name 'freedoom1.wad' | head -1)
if [ -x "$doom/bin/chocolate-doom" ] && [ -n "$wad" ]; then
	mkdir -p $T/home
	: >$L
	c new -r 0 0 800 600 "env HOME=$T/home XDG_DATA_HOME=$T/home $doom/bin/chocolate-doom -iwad $wad -window -nosound -warp 1 1 >>$L 2>&1"; N=$(last)
	check "doom: starts"              waitfor "$W read win/$N/label | grep -i doom"
	sleep 3
	colours() { $W read win/$N/window | tail -c +61 | od -An -v -tx4 -w4 | sort -u | wc -l; }
	check "doom: draws a level"       waitfor "[ \$(colours) -gt 40 ]"
	a=$($W read win/$N/window | cksum)
	c press 0xF00E; sleep 1; c release 0xF00E
	check "doom: walks"               t "[ \"\$($W read win/$N/window | cksum)\" != \"$a\" ]"
	[ -n "${SHOT:-}" ] && c dump $SHOT
	echo delete | $W write win/$N/ctl
	check "doom: ends with its window" waitfor "! pgrep chocolate-doom"
else
	echo "SKIP doom: not built"
fi
c quit; wait $P; r=$?; P=
check "quit"                      test $r = 0
[ $fail = 0 ] || { tail -20 "$T/log"; cat $T/all $L | uniq -c | tail -200; }
echo "$pass passed, $fail failed"
[ $fail = 0 ]
