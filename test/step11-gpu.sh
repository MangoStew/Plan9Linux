#!/bin/sh
# Step-11 test, headless: p9wm drawing on the GPU, frame by frame, against
# its own CPU drawing (ctl gpucheck), and OpenGL clients' dmabufs.
#   ./dev.sh ./build.sh && ./dev.sh test/step11-gpu.sh
# Needs a render node (/dev/dri/renderD*). P9WL_ASAN=1 as in step 7.
cd "$(dirname "$0")/.." || exit 1
. ./cc.sh
ls /dev/dri/renderD* >/dev/null 2>&1 || { echo "SKIP: no render node"; exit 0; }
T=$(mktemp -d "${TMPDIR:-/tmp}/p9wm.XXXXXX")
mkdir -p "$T/ns" "$T/srv" "$T/cfg/kitty" "$T/run" "$T/bin"
chmod 700 "$T/run"
unset WAYLAND_DISPLAY DISPLAY P9WM_GPU
export NAMESPACE=$T/ns P9SRV=$T/srv XDG_CONFIG_HOME=$T/cfg XDG_RUNTIME_DIR=$T/run XDG_CACHE_HOME=$T/cache T
printf 'shell /bin/sh\nshell_integration disabled\nconfirm_os_window_close 0\n' >"$T/cfg/kitty/kitty.conf"
export ENV= PS1='$ ' SHELL=/bin/sh
for f in p9wm p9wl p9; do ln -s "$PWD/bin/$f" "$T/bin/"; done
if [ -n "$P9WL_ASAN" ]; then
	rm "$T/bin/p9wl"
	P9WL_CFLAGS="-fsanitize=address,undefined -fno-omit-frame-pointer" gui/p9wl/build.sh "$T/bin/p9wl" || exit 1
	export ASAN_OPTIONS=detect_leaks=0
fi
mkdir -p "$T/cfg/p9wm"
cp test/gestures.lua "$T/cfg/p9wm/init.lua"
export PATH="$T/bin:$PATH"
P=
trap 'kill $P 2>/dev/null; rm -rf "$T"' EXIT
W="9p -a unix!$T/srv/wsys"
c() { echo "$*" | $W write ctl; }
wins() { echo $($W ls win); }
last() { $W ls win | sort -n | tail -1; }
px() { c dump $T/f.ppm; tail -c +$((17 + 3*($2*1024+$1))) $T/f.ppm | head -c 3 | od -An -tx1 | tr -d ' \n'; }
waitfor() { for i in $(seq 60); do eval "$1" >/dev/null 2>&1 && return 0; sleep 0.1; done; return 1; }
pass=0 fail=0
check() { d=$1; shift; if out=$("$@" 2>&1); then pass=$((pass+1)); echo "PASS $d"; else fail=$((fail+1)); echo "FAIL $d: $out"; fi; }
same() { e=$(c gpucheck 2>&1); [ -z "$e" ] || { echo "$e"; return 1; }; }
at() { [ "$(px $1 $2)" = $3 ] || { echo "$(px $1 $2) at $1 $2, not $3"; return 1; }; }

xdg=$($PKG_CONFIG --variable=pkgdatadir wayland-protocols)/stable/xdg-shell/xdg-shell.xml
wayland-scanner client-header $xdg $T/xdg.h
wayland-scanner private-code $xdg $T/xdg.c
wp=$($PKG_CONFIG --variable=pkgdatadir wayland-protocols)
dm=$wp/stable/linux-dmabuf/linux-dmabuf-v1.xml
[ -f $dm ] || dm=$wp/unstable/linux-dmabuf/linux-dmabuf-unstable-v1.xml
for i in "dmabuf $dm" "viewporter $wp/stable/viewporter/viewporter.xml" "syncobj $wp/staging/linux-drm-syncobj/linux-drm-syncobj-v1.xml"; do
	wayland-scanner client-header ${i#* } $T/${i% *}.h
	wayland-scanner private-code ${i#* } $T/${i% *}.c
done
$CC -O1 -w -I$T -o $T/bin/wltest test/wltest.c $T/xdg.c $T/dmabuf.c $T/viewporter.c $T/syncobj.c \
	$($PKG_CONFIG --cflags --libs wayland-client gbm libdrm) || exit 1
$CC -O1 -w -I$T -o $T/bin/gltest test/gltest.c $T/xdg.c \
	$($PKG_CONFIG --cflags --libs wayland-client wayland-egl egl glesv2) || exit 1

"$T/bin/p9wm" -b headless -gpu on -size 1024x768 -wl -term 'sleep 600' 2>"$T/log" & P=$!
check "p9wm draws on the GPU"      waitfor "grep -q 'drawing on the GPU' $T/log"
grep 'drawing on the GPU' $T/log
check "p9wl gives a display"       waitfor "grep -q 'Wayland display wayland-' $T/log"
check "an empty screen"            same

# Plan 9 windows
c new 9term
waitfor "[ -n \"\$(wins)\" ]"; sleep 1
N=$(last)
check "9term"                      same
for i in 1 2 3 4 5; do c key "ls -l /; echo $i"; c key '
'; sleep 0.1; same >/dev/null; done
sleep 0.3
check "text, scrolled"             same
echo 'resize 100 100 700 500' | $W write win/$N/ctl; sleep 0.3
check "resized"                    same
c new acme; sleep 2
A=$(last)
check "acme on top"                same
echo 'move 300 200' | $W write win/$A/ctl; sleep 0.2
check "moved"                      same
echo hide | $W write win/$N/ctl; same
c key 'echo hidden
'; sleep 0.3
echo unhide | $W write win/$N/ctl; sleep 0.2
check "drawn while hidden"         same
c mouse 5 5 0; c mouse 5 5 4; sleep 0.1
check "the menu"                   same
c mouse 5 30 4; sleep 0.1
check "another item"               same
c mouse 1000 700 4; c mouse 1000 700 0; sleep 0.1
check "and gone"                   same
for i in $(wins); do echo delete | $W write win/$i/ctl; done
waitfor "[ -z \"\$(wins)\" ]"
check "windows closed"             same

# Wayland, shared memory
D=$(sed -n 's/.*Wayland display \(wayland-[0-9]*\).*/\1/p' $T/log | tail -1)
export WAYLAND_DISPLAY=$D
LIBGL_ALWAYS_SOFTWARE=1 kitty 2>>$T/kitty.log & F=$!
check "kitty"                      waitfor "[ -n \"\$(wins)\" ]"
sleep 0.7
c key 'ls -l /
'; sleep 0.5
check "kitty is the same too"      same
check "in memory p9wl shares"      grep -q memfd:p9wl /proc/$(pgrep -P $P p9wl)/maps
kill $F; waitfor "[ -z \"\$(wins)\" ]"

# OpenGL
gltest frames 500 2>$T/gl.log & G=$!
check "an OpenGL window"           waitfor "[ -n \"\$(wins)\" ]"
N=$(last)
echo 'resize 100 100 508 408' | $W write win/$N/ctl	# 400x300 inside
check "its renderer is the GPU"    waitfor "grep -q gltest: $T/gl.log && ! grep -qi -e llvmpipe -e softpipe $T/gl.log"
check "500 frames: buffers come back" waitfor "grep -q '500 frames' $T/gl.log"
cat $T/gl.log
sleep 0.5
check "top left: red"              waitfor "at 110 110 ff0000"
check "top right: green"           at 490 110 00ff00
check "bottom left: blue"          at 110 390 0000ff
check "bottom right: white"        at 490 390 ffffff
check "no copy: p9wl shares none"  sh -c "! grep memfd:p9wl /proc/$(pgrep -P $P p9wl)/maps"
$W read win/$N/window >$T/win.img
check "its picture as a file"      test "$(wc -c <$T/win.img)" = $((60 + 4*400*300))
check "with its pixels"            test "$(tail -c +61 $T/win.img | head -c 3 | od -An -tx1 | tr -d ' \n')" = 0000ff
echo 'resize 100 100 708 508' | $W write win/$N/ctl
check "resized"                    waitfor "at 690 490 ffffff && at 110 490 0000ff && at 690 110 00ff00"
c new 'sleep 600'; sleep 0.3; S=$(last)
echo 'resize 50 50 300 300' | $W write win/$S/ctl
check "a window over it"           waitfor "at 200 200 ffffff && at 400 120 ff0000 || at 200 200 ffffff && at 390 120 ff0000"
echo delete | $W write win/$S/ctl
check "and gone again"             waitfor "at 200 200 ff0000"
kill $G; waitfor "[ -z \"\$(wins)\" ]"
check "it exits: the background"   waitfor "at 200 200 777777"

gltest sub 2>>$T/gl.log & G=$!
waitfor "[ -n \"\$(wins)\" ]"; N=$(last)
echo 'resize 100 100 508 408' | $W write win/$N/ctl
check "a subsurface, blended"      waitfor "at 150 150 7f8000 || at 150 150 7f8100"
check "and beside it"              at 180 150 ff0000

kill $G; waitfor "[ -z \"\$(wins)\" ]"

# viewports
views() {	# $1: gpu or cpu
	wltest view >$T/view.log 2>&1 & G=$!
	waitfor "[ -n \"\$(wins)\" ]"; N=$(last)
	echo 'move 100 100' | $W write win/$N/ctl
	check "$1: a buffer shown larger"  waitfor "at 110 110 ff0000 && at 290 110 00ff00 && at 110 290 0000ff && at 290 290 ffffff"
	[ $1 = cpu ] || check "$1: as the CPU scales it" same
	kill $G; waitfor "[ -z \"\$(wins)\" ]"
	wltest view crop >$T/view.log 2>&1 & G=$!
	waitfor "[ -n \"\$(wins)\" ]"; N=$(last)
	echo 'move 100 100' | $W write win/$N/ctl
	check "$1: a part of it, no bleeding" waitfor "at 105 105 00ff00 && at 303 203 00ff00 && at 200 150 00ff00"
	[ $1 = cpu ] || check "$1: and that, as the CPU" same
	kill $G; waitfor "[ -z \"\$(wins)\" ]"
}
views gpu

# explicit sync
# a click goes through a subsurface with an empty input region (icecat's picture)
wltest input >$T/input.log 2>&1 & G=$!
waitfor "[ -n \"\$(wins)\" ]"; N=$(last)
echo 'move 100 100' | $W write win/$N/ctl
waitfor "at 200 200 00ff00"
c mouse 200 200 0; c mouse 200 200 1; c mouse 200 200 0
check "a click through a subsurface" waitfor "grep -qx 'button: window' $T/input.log"
kill $G; waitfor "[ -z \"\$(wins)\" ]"
mkfifo $T/fifo
wltest sync <$T/fifo >$T/sync.log 2>&1 & G=$!
exec 7>$T/fifo
waitfor "[ -n \"\$(wins)\" ]"; N=$(last)
echo 'move 100 100' | $W write win/$N/ctl
check "explicit sync: drawn, shown" waitfor "at 200 200 ff0000"
waitfor "grep -q 'green waits' $T/sync.log"; sleep 0.3
check "not drawn: the old one stays" at 200 200 ff0000
check "which isn't released"       sh -c "! grep early $T/sync.log"
echo >&7
check "drawn: shown"               waitfor "at 200 200 00ff00"
check "the old one's point comes"  waitfor "grep -qx 'red released' $T/sync.log"
kill $G; exec 7>&-; waitfor "[ -z \"\$(wins)\" ]"
wltest nopoint >$T/sync2.log 2>&1
check "no point: an error"         grep -qx 'error 4' $T/sync2.log
gltest sub 2>>$T/gl.log & G=$!
waitfor "[ -n \"\$(wins)\" ]"

# many at once, killed at any moment
for i in 1 2 3 4 5 6; do gltest frames 100000 2>/dev/null & K="$K $!"; done
sleep 1; kill -9 $K; kill $G
check "clients killed while drawing" waitfor "[ -z \"\$(wins)\" ]"
check "the screen is right"        waitfor same
check "p9wl lives"                 test "$(grep -c 'Wayland display wayland-' $T/log)" = 1
check "nothing was refused"        sh -c "! grep -e \"can't use\" -e 'bad ' -e Sanitizer -e 'runtime error' $T/log"

# without a GPU no client is offered dmabufs
c quit; wait $P
unset WAYLAND_DISPLAY
"$T/bin/p9wm" -b headless -gpu off -wl -term 'sleep 600' 2>"$T/log2" & P=$!
waitfor "grep -q 'Wayland display wayland-' $T/log2"
D=$(sed -n 's/.*Wayland display \(wayland-[0-9]*\).*/\1/p' $T/log2 | tail -1)
WAYLAND_DISPLAY=$D gltest 2>$T/gl2.log & G=$!
check "-gpu off: OpenGL in software" waitfor "[ -n \"\$(wins)\" ] && grep -q -i llvmpipe $T/gl2.log"
kill $G; waitfor "[ -z \"\$(wins)\" ]"
export WAYLAND_DISPLAY=$D
views cpu
echo "$pass passed, $fail failed"
[ $fail = 0 ] || { echo "--- log"; tail -20 "$T/log"; }
[ $fail = 0 ]
