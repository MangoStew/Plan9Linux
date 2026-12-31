#!/bin/sh
# Step-12 test: the KMS backend without a VT. test/kmsfake.c stands in for
# the seat and for the kernel's side of commits; the DRM device, its real
# monitors, buffers, fences and GPU are the machine's. The desktop that runs
# meanwhile isn't touched. Reads the buffer "shown" and compares it with p9wm's
# own full redraw, for each kind of buffer.
#   ./dev.sh ./build.sh && ./dev.sh test/step12-kms.sh
cd "$(dirname "$0")/.." || exit 1
. ./cc.sh
bin/p9wm -probe >/dev/null 2>&1 || { echo "SKIP: no KMS device, or no access"; exit 0; }
T=$(mktemp -d "${TMPDIR:-/tmp}/p9wm.XXXXXX")
unset WAYLAND_DISPLAY DISPLAY P9WM_GPU P9WM_FORCE_KMS
trap 'kill $(cat $T/*/pid) 2>/dev/null; rm -rf "$T"' EXIT
$CC -shared -fPIC -O1 -w -o $T/kmsfake.so test/kmsfake.c $($PKG_CONFIG --cflags --libs libdrm gbm libseat) -ldl || exit 1

xdg=$($PKG_CONFIG --variable=pkgdatadir wayland-protocols)/stable/xdg-shell/xdg-shell.xml
wayland-scanner client-header $xdg $T/xdg.h
wayland-scanner private-code $xdg $T/xdg.c
$CC -O1 -w -I$T -o $T/gltest test/gltest.c $T/xdg.c $($PKG_CONFIG --cflags --libs wayland-client wayland-egl egl glesv2) || exit 1

# an arrow of our own, its hot spot at 3 4 (6 8 on a dense monitor)
$CC -O1 -w -o $T/xcursortest test/xcursortest.c gui/p9wm/wm/xcursor.c && $T/xcursortest $T/theme || exit 1
export XCURSOR_PATH=$T/theme/.icons XCURSOR_THEME=mine XCURSOR_SIZE=24

# one NAME WANTED-BUFFER [VAR=VALUE] [p9wm flags]: in its own directory
one() {
	n=$1 want=$2 var=$3; shift 3
	D=$T/$n; mkdir -p $D/ns $D/srv $D/run $D/cfg/p9wm; chmod 700 $D/run
	export NAMESPACE=$D/ns P9SRV=$D/srv XDG_CONFIG_HOME=$D/cfg XDG_RUNTIME_DIR=$D/run
	cp test/gestures.lua $D/cfg/p9wm/init.lua
	W="9p -a unix!$D/srv/wsys"
	c() { echo "$*" | $W write ctl; }
	waitfor() { for i in $(seq 50); do eval "$1" >/dev/null 2>&1 && return 0; sleep 0.1; done; return 1; }
	pass=0 fail=0
	check() { d=$1; shift; if out=$("$@" 2>&1); then pass=$((pass+1)); echo "PASS $n: $d"; else fail=$((fail+1)); echo "FAIL $n: $d: $out"; fi; }
	shot() { rm -f $D/shown.ppm; kill -USR1 $P; waitfor "[ -e $D/shown.ppm ]"; }
	same() { sleep 0.3; shot; c dump $D/dump.ppm; cmp $D/shown.ppm $D/dump.ppm; }
	env LD_PRELOAD=$T/kmsfake.so KMSFAKE=$D $var bin/p9wm -b kms -wl "$@" -term 'sleep 600' 2>$D/log & P=$!
	echo $P >$D/pid
	check "starts"             waitfor "$W read ctl"
	[ $fail = 0 ] || { grep -v "^r\|^$" $D/log | head -30; echo "$n: $pass passed, $fail failed"; return; }
	check "the first frame"    same
	check "the arrow is the theme's" waitfor "grep -qE '^kmsfake: cursor (3 4|6 8)\$' $D/log"
	c new 9term; sleep 1
	check "a window"           same
	for i in 1 2 3 4 5 6 7 8; do c key "ls -l /; echo $i
"; sleep 0.05; done
	check "text, many flips"   same
	w=$($W ls win | tail -1)
	for i in 1 2 3 4 5 6 7; do echo "move $((i*90)) $((i*50))" | $W write win/$w/ctl; sleep 0.03; done
	check "moved about"        same
	c mouse 5 5 0; c mouse 5 5 4
	check "the menu"           same
	c mouse 1000 700 4; c mouse 1000 700 0
	kill -USR2 $P; sleep 0.4
	check "back from another VT" same
	c key 'ls /dev
'
	check "and it goes on"     same
	c screen off
	check "the monitors go off" waitfor "grep -q '^kmsfake: dark' $D/log"
	echo "move 300 200" | $W write win/$w/ctl; sleep 0.3
	check "nothing is drawn there" sh -c "! grep -q '^kmsfake: light' $D/log"
	c mouse 40 40 0
	check "the mouse turns them on" waitfor "grep -q '^kmsfake: light' $D/log"
	check "with all that changed" same
	c screen off; sleep 0.2; kill -USR2 $P; sleep 0.4
	check "another VT while they are off" same
	[ -e $D/nogpu ] && want=dumb
	check "the buffer is: $want" sh -c "tail -1 $D/log | grep -q '^kmsfake: $want'"
	[ $n = gpu -o $n = noclient ] && full
	check "nothing bad"        sh -c "! grep -e BAD -e \"can't use\" $D/log"
	tail -1 $D/log
	c quit
	check "quits"              waitfor "! kill -0 $P"
	echo "$n: $pass passed, $fail failed"
	[ $fail = 0 ] || tail -15 $D/log
}
# A fullscreen OpenGL window: its own buffer is on the screen, unless the
# display refuses it or something is on top.
full() {
	client="client's GPU buffer" own=$client
	[ $n = noclient ] && own="GPU buffer"
	is() { for j in 1 2 3 4 5 6; do sleep 0.3; shot; tail -1 $D/log | grep -q "^kmsfake: $1" && return 0; done; return 1; }
	disp=$(sed -n 's/.*Wayland display \(wayland-[0-9]*\).*/\1/p' $D/log | tail -1)
	k=$($W ls win | wc -l)
	WAYLAND_DISPLAY=$disp $T/gltest full frames 200 2>$D/gl.log & G=$!; echo $G >>$D/pid
	check "fullscreen: 200 frames" waitfor "grep '200 frames' $D/gl.log"
	check "shown: $own"        is "$own"
	check "the right picture"  same
	c new 'sleep 600'; sleep 0.3; x=$($W ls win | sort -n | tail -1)
	echo 'resize 50 50 300 300' | $W write win/$x/ctl
	check "a window on top: composed" is "GPU buffer"
	check "and right"          same
	echo delete | $W write win/$x/ctl
	check "gone: $own"         is "$own"
	c mouse 5 5 0
	kill -USR2 $P; sleep 0.4
	check "after a VT switch"  same
	check "still: $own"        is "$own"
	g=$($W ls win | sort -n | tail -1)
	echo 'full 0' | $W write win/$g/ctl
	check "not fullscreen: composed" is "GPU buffer"
	check "and right, too"     same
	echo 'full 1' | $W write win/$g/ctl
	check "again: $own"        is "$own"
	kill -9 $G
	check "killed: composed"   is "GPU buffer"
	check "and right, still"   same
	[ $n = gpu ] || return
	WAYLAND_DISPLAY=$disp $T/gltest full 2>$D/gl.log & G=$!; echo $G >>$D/pid
	check "another: $own"      is "$own"
	>$D/nogpu
	c new 'sleep 600'; sleep 0.5
	check "the GPU fails under it: p9wm goes on" is dumb
	check "and right after that" same
	kill $G; sleep 0.3
	check "and without the window" same
}
one gpu "GPU buffer" A=1 >$T/1 2>&1 &
one plain "GPU buffer, modifier 0xffffffffffffff" KMSREFUSE=mod >$T/2 2>&1 &
one refused "dumb" KMSREFUSE=gpu >$T/3 2>&1 &
one off "dumb" A=1 -gpu off >$T/4 2>&1 &
one noclient "GPU buffer" KMSREFUSE=client >$T/5 2>&1 &
wait
cat $T/[1-5]
! grep -q '^FAIL' $T/[1-5]
