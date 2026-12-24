#!/bin/sh
# Step-7 test, headless: Wayland programs through p9wl. Real kitty, and a menu
# and bars of ours (test/bartest.c), under warren: keys, mouse, snarf, closing, monitors, and p9wl dying.
#   ./dev.sh ./build.sh && ./dev.sh test/step7-wayland.sh
# P9WL_ASAN=1 tests a p9wl built with the address sanitizer.
cd "$(dirname "$0")/.." || exit 1
. ./cc.sh
T=$(mktemp -d "${TMPDIR:-/tmp}/p9wm.XXXXXX")
mkdir -p "$T/ns" "$T/srv" "$T/cfg/kitty" "$T/run" "$T/bin"
chmod 700 "$T/run"
unset WAYLAND_DISPLAY DISPLAY
export NAMESPACE=$T/ns P9SRV=$T/srv XDG_CONFIG_HOME=$T/cfg XDG_RUNTIME_DIR=$T/run XDG_CACHE_HOME=$T/cache T
printf 'shell /bin/sh\nshell_integration disabled\nconfirm_os_window_close 0\n' >"$T/cfg/kitty/kitty.conf"
export ENV= PS1='$ ' SHELL=/bin/sh
for f in p9wm p9wl p9; do ln -s "$PWD/bin/$f" "$T/bin/"; done
if [ -n "$P9WL_ASAN" ]; then
	rm "$T/bin/p9wl"
	P9WL_CFLAGS="-fsanitize=address,undefined -fno-omit-frame-pointer" gui/p9wl/build.sh "$T/bin/p9wl" || exit 1
	export ASAN_OPTIONS=detect_leaks=0
fi
# bars, wallpapers, and a menu of one command
xml=$($PKG_CONFIG --variable=pkgdatadir wlr-protocols)/unstable/wlr-layer-shell-unstable-v1.xml
xdg=$($PKG_CONFIG --variable=pkgdatadir wayland-protocols)/stable/xdg-shell/xdg-shell.xml
for x in client-header:layer.h private-code:layer.c; do wayland-scanner ${x%:*} $xml $T/${x#*:}; done
wayland-scanner private-code $xdg $T/xdg.c
$CC -O1 -I$T -o $T/bin/bartest test/bartest.c $T/layer.c $T/xdg.c $($PKG_CONFIG --cflags --libs wayland-client) || exit 1
printf '#!/bin/sh\nbartest menu 30 -1 005577 && exec kitty\n' >"$T/bin/menu"; chmod +x "$T/bin/menu"
mkdir -p "$T/cfg/p9wm"
warren() { echo "local e = require 'warren'; e.gap, e.edge, e.split, e.menu, e.bar, e.wallpaper, e.lock, e.term = 0, 0, 0.55, 'menu', false, false, false, 'kitty'; $1 e.keys() e.start()"; }
warren >"$T/cfg/p9wm/init.lua"
export PATH="$T/bin:$PATH"
P=
trap 'kill $P 2>/dev/null; sleep 0.5; rm -rf "$T"' EXIT	# kitty writes its cache as it ends
W="9p -a unix!$T/srv/wsys"
c() { echo "$*" | $W write ctl; }
key() { c rune "$@"; }
typ() { c key "$*"; key 0xA; }
rect() { $W read win/$1/ctl | awk '{print $1, $2, $3, $4}'; }
cur() { $W read ctl | awk '{print $5}'; }
wins() { echo $($W ls win); }
rgb() { c dump $T/f.ppm; tail -c +$((17 + 3*($2*1024+$1))) $T/f.ppm | head -c 3 | od -An -tx1 | tr -d ' \n'; }
waitfor() { for i in $(seq 80); do eval "$1" >/dev/null 2>&1 && return 0; sleep 0.1; done; return 1; }
pass=0 fail=0
check() { d=$1; shift; if out=$("$@" 2>&1); then pass=$((pass+1)); echo "PASS $d"; else fail=$((fail+1)); echo "FAIL $d: $out"; for i in $($W ls win); do echo "  $i: $($W read win/$i/ctl)"; done; fi; }
SUPER=8 SHIFT=1 CTL=2

"$T/bin/p9wm" -b headless -size 1024x768 -wl -term 'sleep 600' 2>"$T/log" & P=$!
check "p9wl gives a display"       waitfor "grep -q 'Wayland display wayland-' $T/log"
key 0xA $SUPER
check "super-return: kitty"        waitfor "[ \"\$(wins)\" = 1 ] && [ \"\$($W read win/1/label)\" = 'p9wl kitty' ]"
check "fills the screen"           test "$(rect 1)" = "0 0 1024 768"
sleep 0.5
typ 'echo "$WAYLAND_DISPLAY" >$T/out1'
check "typing reaches it"          waitfor "grep -qx 'wayland-0' $T/out1"
typ 'echo "a|B~{é}" | tr a-z A-Z >$T/out2'
check "shifted keys"               waitfor "grep -q '^A|B~{' $T/out2"
typ 'printf "\033]2;hello there\007"'
check "title becomes the label"    waitfor "[ \"\$($W read win/1/label)\" = 'p9wl hello there' ]"
typ 'echo "üñ✓ß a" >$T/out6'
check "letters on no key"          waitfor "grep -qx 'üñ✓ß a' $T/out6"
typ 'stty size >$T/size1'
waitfor "[ -s $T/size1 ]"

key 0x70 $SUPER
check "super-p: menu shows"        waitfor "[ \$(rgb 2 2) = 005577 ]"
check "the menu is no window"      test "$(wins)" = 1
sleep 0.3
c key ki
key 0xA
check "menu starts a second kitty" waitfor "[ \"\$(wins)\" = '1 2' ]"
check "warren tiles both"           waitfor "[ \"\$(rect 1)\" = '0 0 563 768' ] && [ \"\$(rect 2)\" = '563 0 1024 768' ]"
key 0x0A $((SUPER|SHIFT))
check "super-shift-return: to the front" waitfor "[ \"\$(rect 2)\" = '0 0 563 768' ] && [ \"\$(rect 1)\" = '563 0 1024 768' ]"
check "the new one has focus"      test "$(cur)" = 2
sleep 0.5
typ 'echo two >$T/out3'
check "and the keys"               waitfor "grep -qx two $T/out3"
key 0x6A $SUPER
check "super-j: focus moves"       waitfor "[ \$(cur) = 1 ]"
sleep 0.2
typ 'stty size >$T/size2'
check "the first was resized"      waitfor "[ -s $T/size2 ] && ! cmp -s $T/size1 $T/size2"
key 0x70 $SUPER; waitfor "[ \$(rgb 2 2) = 005577 ]"; sleep 0.3
key 0x1B
check "escape leaves the menu"     waitfor "! pgrep -f '^bartest menu' && [ \$(rgb 2 2) != 005577 ]"
check "no window came of it"       test "$(wins)" = "1 2"

# mouse and snarf
typ 'clear; echo snarfword'
sleep 0.5
c mouse 600 12 0; c mouse 600 12 1; c mouse 600 12 0; sleep 0.05
c mouse 600 12 1; c mouse 600 12 0
typ 'printf "\033]52;c;ZnJvbSBraXR0eQ==\007"'
check "kitty's clipboard is snarf" waitfor "[ \"\$($W read snarf)\" = 'from kitty' ]"
printf 'to kitty' | $W write snarf
sleep 0.2
c key 'echo '
key 0x76 $((CTL|SHIFT))
sleep 0.4
c key ' >$T/out4'; key 0xA
check "snarf pastes into kitty"    waitfor "grep -qx 'to kitty' $T/out4"
c mouse 100 400 0; c mouse 100 400 1; c mouse 100 400 0
check "click focuses"              waitfor "[ \$(cur) = 2 ]"
c mouse 200 400 1 $SUPER; c mouse 260 430 1 $SUPER; c mouse 260 430 0
check "super-drag floats it"       waitfor "[ \"\$(rect 2)\" = '60 30 623 798' ]"
key 0x20 $((SUPER|SHIFT))
check "and back to tiled"          waitfor "[ \"\$(rect 2)\" = '0 0 563 768' ]"

# beside a Plan 9 window
c new sleep 600
check "a Plan 9 window tiles too"  waitfor "[ \$(cur) = 3 ] && [ \"\$(rect 3)\" = '563 0 1024 384' ]"
rm -f $T/out5
typ 'echo leak >$T/out5'; sleep 0.5
check "its keys don't leak"        test ! -e $T/out5
key 0x63 $((SUPER|SHIFT))
check "it closes"                  waitfor "[ \"\$(wins)\" = '1 2' ]"

# workspaces hide and show
key 0x32 $SUPER
check "workspace 2 is empty"       waitfor "[ \$(cur) = 0 ]"
key 0x31 $SUPER
check "workspace 1 has them back"  waitfor "[ \$(cur) != 0 ]"

# monitors
c outputs A 1024x768 B 800x600
key 0x2E $((SUPER|SHIFT))
check "a window goes to B"         waitfor "$W read win/2/ctl | grep -q '^ *1024 ' || $W read win/1/ctl | grep -q '^ *1024 '"
c outputs A 1024x768
check "unplugged: comes back"      waitfor "! $W read win/2/ctl | grep -q '^ *1024 '"

# closing
key 0x63 $((SUPER|SHIFT))
check "super-shift-c closes one"   waitfor "[ \$($W ls win | wc -l) = 1 ]"
w=$(wins)
typ exit
check "exit closes the other"      waitfor "[ -z \"\$(wins)\" ]"

# p9wl dies: its windows go, p9wm stays, a new one starts
key 0xA $SUPER; waitfor "[ -n \"\$(wins)\" ]"
pkill -KILL -P $P -x p9wl
check "p9wl killed: windows go"    waitfor "[ -z \"\$(wins)\" ]"
check "p9wl starts again"          waitfor "[ \$(grep -c 'Wayland display wayland-' $T/log) = 2 ]"
key 0xA $SUPER
check "and kitty works"            waitfor "[ -n \"\$(wins)\" ]"

# p9wm nested in p9wm: there the keys are physical ones, as on a VT
if grep -q . "$T/bin/p9wm" && [ -z "$NONEST" ]; then
	key 0x63 $((SUPER|SHIFT)); waitfor "[ -z \"\$(wins)\" ]"
	mkdir -p $T/in/srv $T/in/ns $T/in/cfg/p9wm
	warren 'e.mod = "alt";' >$T/in/cfg/p9wm/init.lua
	cat >$T/bin/inner <<-X
		#!/bin/sh
		export NAMESPACE=$T/in/ns P9SRV=$T/in/srv P9WM_INIT=$T/in/cfg/p9wm/init.lua
		exec p9wm -b nested -wl -term 'sleep 600' 2>$T/in/log
	X
	chmod +x $T/bin/inner
	c new $T/bin/inner
	ALT=4 V="9p -a unix!$T/in/srv/wsys"
	check "nested: p9wm is a window"   waitfor "[ \"\$(wins)\" = '4 5' ] || [ \$($W ls win | wc -l) = 2 ]"
	waitfor "grep -q 'Wayland display wayland-' $T/in/log"; sleep 0.5
	key 0xA $ALT
	check "nested: alt-return, kitty"  waitfor "[ \"\$($V ls win)\" = 1 ]"
	sleep 0.7
	typ 'echo "Deep $WAYLAND_DISPLAY" >$T/out6'
	check "nested: keys, shift"        waitfor "grep -qx 'Deep wayland-1' $T/out6"
	key 0x70 $ALT; sleep 0.7; c key ki; key 0xA
	check "nested: menu starts kitty"  waitfor "[ \$($V ls win | wc -l) = 2 ]"
	sleep 0.5
	key 0x64 $CTL
	check "nested: ctrl-d ends it"     waitfor "[ \$($V ls win | wc -l) = 1 ]"
	echo 'new sleep 600' | $V write ctl
	N=$($V ls win | sort -n | tail -1)
	$V read win/$N/kbd >$T/kb & KB=$!
	sleep 0.4
	c key A
	# shift down, a down (unshifted), A typed, both up
	check "nested: kbd, real keys"     waitfor "[ \"\$(tr '\\0' ' ' <$T/kb | od -An -tx1 | tr -d ' \n')\" = 6bef8096206bef809661206341204bef8096204b20 ]"
	od -An -c $T/kb >$T/kb.txt; [ $fail = 0 ] || cat $T/kb.txt
	kill $KB; wait $KB 2>/dev/null
	echo quit | $V write ctl
	sleep 0.3
fi
# bars and wallpapers
for i in $($W ls win); do echo delete | $W write win/$i/ctl; done
waitfor "[ -z \"\$(wins)\" ]"
c new 'sleep 600'
N=$($W ls win | sort -n | tail -1)
check "a window fills the screen"  waitfor "[ \"\$(rect $N)\" = '0 0 1024 768' ]"
D=$(sed -n 's/.*Wayland display \(wayland-[0-9]*\).*/\1/p' $T/log | tail -1)
bar() { WAYLAND_DISPLAY=$D $T/bin/bartest $2 $3 $4 $5 2>>$T/log & echo $! >$T/bar.$1; }
bar top top 30 30 ff0000
check "a bar: the window makes room" waitfor "[ \"\$(rect $N)\" = '0 30 1024 768' ] && [ \$(rgb 500 10) = ff0000 ]"
bar left left 50 50 00ff00
check "a second, beside"           waitfor "[ \"\$(rect $N)\" = '50 30 1024 768' ] && [ \$(rgb 10 400) = 00ff00 ] && [ \$(rgb 10 10) = ff0000 ]"
bar wall wall 0 -1 0000ff
check "a wallpaper is below"       waitfor "[ \$(rgb 500 10) = ff0000 ] && [ \$(rgb 60 60) = ffffff ]"
echo delete | $W write win/$N/ctl
check "and shows without windows"  waitfor "[ \$(rgb 60 60) = 0000ff ] && [ \$(rgb 500 10) = ff0000 ]"
c new 'sleep 600'
N=$($W ls win | sort -n | tail -1)
kill $(cat $T/bar.top)
check "a bar goes: the room is back" waitfor "[ \"\$(rect $N)\" = '50 0 1024 768' ]"
kill $(cat $T/bar.left) $(cat $T/bar.wall)
check "all gone"                   waitfor "[ \"\$(rect $N)\" = '0 0 1024 768' ]"
# a bar over two windows: beside where it takes the mouse, a click is the window's
c new 'sleep 600'
waitfor "[ \"\$($W ls win | sort -n | tail -1)\" != $N ]"; N2=$($W ls win | sort -n | tail -1)
echo current | $W write win/$N/ctl
echo 'resize 0 0 500 700' | $W write win/$N/ctl; echo 'resize 520 0 1000 700' | $W write win/$N2/ctl
echo current | $W write win/$N/ctl
bar half half 30 -1 ff00ff
waitfor "[ \$(rgb 900 10) = ff00ff ] && [ \$(cur) = $N ]"
c mouse 900 10 0; c mouse 900 10 1; c mouse 900 10 0
check "a click beside a bar's input region: the window's" waitfor "[ \$(cur) = $N2 ]"
c mouse 100 10 0; c mouse 100 10 1; c mouse 100 10 0; sleep 0.2
check "and in it: the bar's"       test "$(cur)" = $N2
kill $(cat $T/bar.half); waitfor "[ \$(rgb 900 10) != ff00ff ]"
echo delete | $W write win/$N2/ctl; waitfor "! $W ls win | grep -qx $N2"
old=" $(wins) "
key 0xA $SUPER
new() { for i in $(wins); do case $old in *" $i "*) ;; *) echo $i;; esac; done; }
waitfor "[ -n \"\$(new)\" ]"; F=$(new)
sleep 0.5
typ 'DEVDRAW=/none 9term sleep 600 &'
check "9term from kitty: its own window" waitfor "[ \"\$(new | wc -l)\" = 2 ] && [ \"\$(new | grep -vx '$F' | xargs -I{} $W read win/{}/label | cut -c1-4)\" != p9wl ]"
c quit; wait $P; r=$?; P=
check "quit"                       test $r = 0
check "p9wl left with it"          waitfor "! pgrep -f '$T/ns/p9wm.wl'"
check "no complaints from p9wl"    sh -c "! grep -E 'AddressSanitizer|runtime error|bad message|bad buffer|p9wl: from|protocol error' $T/log"
[ $fail = 0 ] || { echo "--- log"; grep -v '^warn' "$T/log" | tail -60; }
echo "$pass passed, $fail failed"
[ $fail = 0 ]
