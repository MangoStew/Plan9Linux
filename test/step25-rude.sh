#!/bin/sh
# Step-25 test, headless: a client that does what others don't must not take
# p9wl or p9wm, and so all the others, with it.
#   ./dev.sh ./build.sh && ./dev.sh test/step25-rude.sh
# P9WL_ASAN=1 as in step 7.
cd "$(dirname "$0")/.." || exit 1
. ./cc.sh
T=$(mktemp -d "${TMPDIR:-/tmp}/p9wm.XXXXXX")
mkdir -p "$T/ns" "$T/srv" "$T/cfg" "$T/run" "$T/bin"
chmod 700 "$T/run"
unset WAYLAND_DISPLAY DISPLAY
export NAMESPACE=$T/ns P9SRV=$T/srv XDG_CONFIG_HOME=$T/cfg XDG_RUNTIME_DIR=$T/run
for f in p9wm p9wl p9; do ln -s "${BIN:-$PWD/bin}/$f" "$T/bin/"; done
if [ -n "$P9WL_ASAN" ]; then
	rm "$T/bin/p9wl"
	P9WL_CFLAGS="-fsanitize=address,undefined -fno-omit-frame-pointer" gui/p9wl/build.sh "$T/bin/p9wl" || exit 1
	export ASAN_OPTIONS=detect_leaks=0
fi
export PATH="$T/bin:$PATH"
P=
trap 'kill $P 2>/dev/null; rm -rf "$T"' EXIT
waitfor() { for i in $(seq 60); do eval "$1" >/dev/null 2>&1 && return 0; sleep 0.1; done; return 1; }
pass=0 fail=0
check() { d=$1; shift; if out=$("$@" 2>&1); then pass=$((pass+1)); echo "PASS $d"; else fail=$((fail+1)); echo "FAIL $d: $out"; fi; }

xdg=$($PKG_CONFIG --variable=pkgdatadir wayland-protocols)/stable/xdg-shell/xdg-shell.xml
wayland-scanner client-header $xdg $T/xdg.h
wayland-scanner private-code $xdg $T/xdg.c
$CC -O1 -w -I$T -o $T/bin/rudetest test/rudetest.c $T/xdg.c \
	$($PKG_CONFIG --cflags --libs wayland-client) || exit 1

"$T/bin/p9wm" -b headless -size 1024x768 -wl -x=false -term 'sleep 600' 2>"$T/log" & P=$!
# p9wl dies at most once a check: the next one has the display of its successor
display() { WAYLAND_DISPLAY=$(sed -n 's/.*Wayland display \(wayland-[0-9]*\).*/\1/p' $T/log | tail -1); export WAYLAND_DISPLAY; [ -S "$T/run/$WAYLAND_DISPLAY" ]; }
check "p9wl gives a display"       waitfor "grep -q 'Wayland display wayland-' $T/log"
rude() {
	waitfor display; display
	n=$(grep -c 'p9wl exited' $T/log)
	timeout 10 rudetest $1 || return 1
	sleep 0.2
	[ "$(grep -c 'p9wl exited' $T/log)" = $n ] || { echo "p9wl died"; return 1; }
}
check "a window hidden and shown"  rude top
check "a popup hidden"             rude popup
check "drawn after its window"     rude late
check "rows shorter than the width" rude stride

# Plan 9 programs: devdraw messages. Afterwards no window may be left.
draw() {
	python3 test/rudedraw.py "$T/ns/p9wm" $1 || return 1
	waitfor '[ -z "$(9p -a unix!$T/srv/wsys ls win)" ]' || { echo "windows left"; return 1; }
	kill -0 $P
}
check "lengths beyond the message" draw strings
check "drawing before a window"    draw early
check "two windows, one connection" draw twice
check "sizes: huge, none, inverted" draw sizes
check "an image raised as a window" draw top
check "20 MB pasted"               draw snarf
echo "$pass passed, $fail failed"
[ $fail = 0 ] || { tail -30 "$T/log"; exit 1; }
