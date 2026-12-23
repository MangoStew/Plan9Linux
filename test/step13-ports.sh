#!/bin/sh
# Step-13 test, headless: programs ported from Wayland (contrib/ports/, doc/PORTING.org),
# in windows of p9wm by their files. Needs p9mountd (see step5-wsys.sh):
#   export P9D=/var/guix/profiles/per-user/$USER/p9/bin/p9d
#   sg p9 -c "./dev.sh test/step13-ports.sh"		all, at the same time
#   sg p9 -c "./dev.sh test/step13-ports.sh foot"	one of: foot emacs mpv kitty kittygpu
# The first run builds contrib/ports/guix.scm: a few minutes.
cd "$(dirname "$0")/.." || exit 1
export P9MOUNTD=${P9MOUNTD:-/run/p9mountd.sock}
[ -w "$P9MOUNTD" ] || { echo "SKIP: no access to $P9MOUNTD"; exit 0; }
pick() { grep -v -e -debug; }
withbin() { while read d; do [ -x "$d/bin/$1" ] && echo "$d/bin/$1"; done | head -n 1; }

if [ $# != 1 ]; then
	guix build -f contrib/ports/guix.scm >/dev/null 2>&1 || echo "contrib/ports/guix.scm doesn't build"
	R=$(mktemp -d "${TMPDIR:-/tmp}/p9wm.XXXXXX")
	trap 'rm -rf "$R"' EXIT
	for i in foot emacs mpv kitty kittygpu; do
		{ sh test/step13-ports.sh $i >$R/$i 2>&1; echo $? >$R/$i.status; } &
	done
	wait
	bad=0
	for i in foot emacs mpv kitty kittygpu; do
		echo "== $i"; cat $R/$i
		[ "$(cat $R/$i.status)" = 0 ] || bad=1
	done
	exit $bad
fi

T=$(mktemp -d "${TMPDIR:-/tmp}/p9wm.XXXXXX")
mkdir -p "$T/ns" "$T/srv" "$T/home"
export NAMESPACE=$T/ns P9SRV=$T/srv T PATH="$PWD/bin:$PATH"
P= D=
trap 'kill $P $D 2>/dev/null; rm -rf "$T"' EXIT
W="9p -a unix!$T/srv/wsys"
c() { echo "$*" | $W write ctl; }
waitfor() { for i in $(seq 80); do eval "$1" >/dev/null 2>&1 && return 0; sleep 0.1; done; return 1; }
pass=0 fail=0
t() { eval "$1"; }
check() { d=$1; shift; if out=$("$@" 2>&1); then pass=$((pass+1)); echo "PASS $d"; else fail=$((fail+1)); echo "FAIL $d: $out"; fi; }
px() { $W read screen | tail -c +$((61 + 4*($2*800+$1))) | head -c 3 | od -An -tx1 | tr -d ' \n'; }
wins() { $W ls win | wc -l; }
unset DISPLAY
[ $1 != kittygpu ] || export P9WM_GPU=on	# frames then stay in GPU memory
export WAYLAND_DISPLAY=none	# not on the desktop this runs in
export L=$T/out
has() { waitfor "grep -aqF -- '$1' $L"; }
run() { : >$L; c new -r 100 100 700 500 "env HOME=$T/home XDG_CONFIG_HOME=$T/home $*"; N=$($W ls win | sort -n | tail -1); }	# contents 592x392
k() { c press $1; sleep 0.05; c release $1; }
gone() { waitfor '[ $(wins) = 0 ]'; }
label() { waitfor "$W read win/$N/label | grep -q '$1'"; }

${P9D:-bin/p9d} -srv "$T/srv" 2>"$T/p9d.log" & D=$!
waitfor '[ -S "$T/srv/p9d" ]'
bin/p9wm -b headless -size 800x600 -init none -ns -term 'sleep 600' 2>"$T/log" & P=$!
waitfor '[ -S "$T/srv/wsys" ]'

# what a terminal should do; $1: the command that starts one
terminal() {
	run "$1 sh $PWD/test/ports-probe.sh $L 2>>$T/err"
	check "starts, with a title"      label probe
	check "draws its background"      waitfor '[ $(px 690 490) = 332211 ] || [ $(px 690 490) = 112233 ]'
	has size; first=$(grep -a ^size $L | head -n 1)
	check "sets the snarf buffer"     waitfor "$W read snarf | grep -q 'from the terminal'"
	sleep 0.3; c key 'plain é'
	check "text"                      has 'plain é'
	c press 0xF017; c press 0x61; c release 0x61; c release 0xF017
	check "ctrl-a"                    has "$(printf '\001')"
	k 0xF00E
	check "an arrow key"              has "$(printf '\033[A')"
	c mouse 200 200 0; c mouse 200 200 1; c mouse 200 200 0
	check "mouse button"              has "$(printf '\033[<0;')"
	c mouse 200 200 8; c mouse 200 200 0
	check "mouse wheel"               has "$(printf '\033[<64;')"
	printf 'pasted text' | $W write snarf
	c current 0 2>/dev/null; sleep 0.2
	c press 0xF017; c press 0xF016; c press 0x76; c release 0x76; c release 0xF016; c release 0xF017
	check "pastes the snarf buffer"   has 'pasted text'
	echo 'resize 100 100 500 400' | $W write win/$N/ctl
	check "resized: tells its shell"  waitfor "[ \"\$(grep -a size $L | tail -n 1)\" != '$first' ]"
	check "resized: draws"            waitfor '[ $(px 490 390) = 332211 ] || [ $(px 490 390) = 112233 ]'
	c dump $T/shot; [ -n "$SHOT" ] && cp $T/shot $SHOT
	echo delete | $W write win/$N/ctl
	check "ends with its window"      waitfor "[ \$(wins) = 0 ] && ! pgrep -f 'ports-probe.sh $L'"
}

case $1 in
foot)
	f=$(guix build foot 2>/dev/null | pick | withbin foot)
	[ -x "$f" ] || { echo "SKIP: no foot"; exit 0; }
	f="p9way $f -c /dev/null -o colors-dark.background=112233"
	terminal "$f"
	echo "- without shared memory, as over a network:"
	export P9NOSHM=1; f="env P9NOSHM=1 $f"
	run "$f sh $PWD/test/ports-probe.sh $L 2>>$T/err"
	check "draws"                     waitfor '[ $(px 690 490) = 332211 ] || [ $(px 690 490) = 112233 ]'
	echo delete | $W write win/$N/ctl; gone
	run "sh -c 'p9way sh -c \"exit 3\"; echo status \$? >>$L'"
	check "p9way: the program's exit status" has "status 3"
	echo delete | $W write win/$N/ctl	# p9wm keeps the window of a program that drew nothing
	gone
	run "p9way sh -c '${f#*p9way } sleep 60 & sleep 1; exec ${f#*p9way } sleep 61' 2>>$T/err"
	check "two windows"               waitfor '[ $(wins) = 2 ]'
	M=$($W ls win | sort -n | tail -1)
	echo delete | $W write win/$M/ctl
	check "one closed, the other stays" t 'waitfor "[ \$(wins) = 1 ]"; sleep 0.5; [ $(wins) = 1 ]'
	echo delete | $W write win/$N/ctl
	check "both closed: all ends"     t "gone && waitfor '! pgrep -P $P p9way'"
	;;
emacs)
	e=$(guix build emacs-pgtk 2>/dev/null | pick | withbin emacs)
	[ -x "$e" ] || { echo "SKIP: no emacs-pgtk"; exit 0; }
	printf '%s\n' ';; -*- lexical-binding: t -*-' '(set-background-color "#112233")' >$T/init.el
	run "GDK_BACKEND=wayland p9way $e -Q -l $T/init.el 2>>$T/err"
	check "starts, with a title"      label 'GNU Emacs'
	check "draws"                     waitfor '[ $(px 400 400) = 332211 ] || [ $(px 400 400) = 112233 ]'
	[ $fail = 0 ] || c dump $S/dbg.ppm
	sleep 0.5; c key '(write-region "typed é" nil "'$L'")'; sleep 0.3
	c press 0xF017; c press 0x6A; c release 0x6A; c release 0xF017	# ctrl-j evaluates
	check "keys: a line of Lisp, run by ctrl-j" has 'typed é'
	a=$(px 150 300)
	c mouse 125 155 0; c mouse 126 155 1; sleep 0.1; c mouse 126 155 0
	check "a menu opens"              waitfor "[ \$(px 150 300) != $a ]"
	[ -n "$SHOT" ] && c dump $SHOT
	k 0x1B
	check "escape closes it"          waitfor "[ \$(px 150 300) = $a ]"
	c mouse 126 155 1; sleep 0.1; c mouse 126 155 0; waitfor "[ \$(px 150 300) != $a ]"
	c mouse 600 400 0; c mouse 600 400 1; sleep 0.1; c mouse 600 400 0
	check "so does a click elsewhere" waitfor "[ \$(px 150 300) = $a ]"
	echo 'resize 50 50 750 550' | $W write win/$N/ctl
	check "resized: draws"            waitfor '[ $(px 700 400) = 332211 ] || [ $(px 700 400) = 112233 ]'
	c press 0xF017; c press 0x78; c release 0x78; c release 0xF017; sleep 0.2
	c key '52'; sleep 0.3
	check "a second frame"            waitfor '[ $(wins) = 2 ]'; sleep 1
	c key '(kill-emacs)'; c press 0xF017; c press 0x6A; c release 0x6A; c release 0xF017
	check "ends"                      gone
	;;
mpv)
	m=$(guix build -f contrib/ports/guix.scm 2>/dev/null | pick | withbin mpv)
	[ -x "$m" ] || { echo "SKIP: no mpv from contrib/ports/guix.scm"; exit 0; }
	cat >$T/keys <<-'EOF'
	a print-text key-a
	é print-text key-e-acute
	Shift+LEFT print-text key-shift-left
	Ctrl+b print-text key-ctrl-b
	MBTN_LEFT print-text button-left
	WHEEL_UP print-text wheel-up
	x print-text "at ${mouse-pos} full ${fullscreen} size ${osd-width}x${osd-height}"
	EOF
	run "$m --no-config --no-osc --input-conf=$T/keys --title=probe av://lavfi:color=c=white:size=100x100:rate=25 >>$L 2>&1"
	check "takes --vo=p9 by itself"   has 'VO: [p9] 100x100'
	check "its title"                 label probe
	check "draws: the picture"        waitfor '[ $(px 400 300) = ffffff ]'
	check "draws: black beside it"    waitfor '[ $(px 110 300) = 000000 ]'
	check "while it plays: not idle"  waitfor "[ \"\$(p9msg -r idle)\" = '0 $N' ]"
	c key aé; c press 0xF016; k 0xF011; c release 0xF016; c press 0xF017; k 0x62; c release 0xF017
	check "keys"                      t "has key-a && has key-e-acute && has key-shift-left && has key-ctrl-b"
	c mouse 204 254 0; c mouse 204 254 1; c mouse 204 254 0; c mouse 204 254 8; c mouse 204 254 0
	check "mouse"                     t "has button-left && has wheel-up"
	c key x
	check "mouse place, window size"  t "waitfor 'grep -aEq \"\\\"x\\\": *100\" $L && grep -aEq \"\\\"y\\\": *150\" $L' && has 'full no size 592x392'"
	# p9wm shows the new size before mpv knows of it: ask until it does
	says() { waitfor "c key x; sleep 0.1; tr '\r' '\n' <$L | grep -a 'full ' | tail -n 1 | grep -q '$1'"; }
	c key f
	check "full screen"               t "says 'full yes size 800x600' && waitfor '[ \$(px 400 10) = ffffff ]'"
	c key f
	check "and back"                  t "says 'full no size 592x392' && waitfor '[ \$(px 400 10) != ffffff ]'"
	echo 'resize 100 100 408 308' | $W write win/$N/ctl
	check "resized: draws"            waitfor '[ $(px 254 104) = ffffff ] && [ $(px 106 200) = 000000 ]'
	[ -n "$SHOT" ] && c dump $SHOT
	echo delete | $W write win/$N/ctl
	check "ends with its window"      waitfor "[ \$(wins) = 0 ] && ! pgrep -f 'input-conf=$T/keys'"
	run "p9way $m --no-config --no-osc --vo=wlshm av://lavfi:color=c=white:size=100x100:rate=25 >>$L 2>&1"
	check "under p9way: draws"        waitfor '[ $(px 400 300) = ffffff ]'
	check "there too: not idle"       waitfor "[ \"\$(p9msg -r idle)\" = '0 $N' ]"
	echo delete | $W write win/$N/ctl; gone
	run "$m --no-config --untimed --frames=600 av://lavfi:testsrc2=size=1920x1080:rate=600 >>$L 2>&1"
	waitfor '[ $(wins) = 1 ]'; s=$(date +%s%N); gone; e=$(date +%s%N)
	echo "     1920x1080 scaled into 592x392: $((600000000000/(e-s))) frames a second"
	;;
kitty|kittygpu)
	k=$(guix build -f contrib/ports/guix.scm 2>/dev/null | pick | withbin kitty)
	[ -x "$k" ] || { echo "SKIP: no kitty from contrib/ports/guix.scm"; exit 0; }
	k="${KITTY:-$k} --config NONE -o background=#112233 -o confirm_os_window_close=0 -o clipboard_control='write-clipboard read-clipboard'"
	K=$k; unset -f k; k() { c press $1; sleep 0.05; c release $1; }
	terminal "$K"
	if [ $1 = kittygpu ]; then
		still="$K -o cursor_blink_interval=0 sh -c 'seq 30; exec sleep 60'"
		shot() { waitfor '[ $(px 690 490) = 332211 ]'; sleep 1; $W read win/$N/window | cksum; }
		copied() { for p in $(pgrep -f 'bin/kitty.*seq 30'); do grep memfd:p9win /proc/$p/maps; done 2>/dev/null | grep -q .; }
		run "$still 2>>$T/err"; a=$(shot)
		check "no copy in memory"         t "! copied"
		echo delete | $W write win/$N/ctl; gone
		run "env P9GL=readback $still 2>>$T/err"; b=$(shot)
		check "read back: a copy in memory" copied
		check "the same picture both ways"  [ "$a" = "$b" ]
		echo delete | $W write win/$N/ctl; gone
	fi
	run "$K sleep 60 2>>$T/err"
	waitfor '[ $(px 400 300) = 332211 ] || [ $(px 400 300) = 112233 ]'
	c press 0xF017; c press 0xF016; k 0x6E; c release 0xF016; c release 0xF017
	check "ctrl-shift-n: a second window" waitfor '[ $(wins) = 2 ]'
	M=$($W ls win | sort -n | tail -1)
	echo delete | $W write win/$M/ctl
	check "one closed, the other stays" t 'waitfor "[ \$(wins) = 1 ]"; sleep 0.5; [ $(wins) = 1 ]'
	big() { c press 0xF017; c press 0xF016; k 0xF00B; c release 0xF016; c release 0xF017; }
	c current $N 2>/dev/null; sleep 0.2; big
	check "ctrl-shift-F11: full screen"          waitfor '[ $(px 2 590) = 332211 ] || [ $(px 2 590) = 112233 ]'
	big
	check "and back"                  waitfor '[ $(px 2 590) != 332211 ] && [ $(px 2 590) != 112233 ]'
	echo delete | $W write win/$N/ctl
	check "both closed: it ends"      gone
	;;
*)
	echo "usage: step13-ports.sh [foot|emacs|mpv|kitty|kittygpu]"; exit 2;;
esac
c quit; wait $P; r=$?; P=
check "quit"                      test $r = 0
[ $fail = 0 ] || { tail -20 "$T/log"; tail -30 $T/err; od -c $L | tail -20; } 2>/dev/null
echo "$pass passed, $fail failed"
[ $fail = 0 ]
