#!/bin/sh
# Step-13 test, headless: programs ported from Wayland (gui/ports/, doc/PORTING.org),
# in windows of p9wm by their files. Needs p9mountd (see step5-wsys.sh):
#   export P9D=/var/guix/profiles/per-user/$USER/p9/bin/p9d
#   sg p9 -c "./dev.sh test/step13-ports.sh"		all, at the same time
#   sg p9 -c "./dev.sh test/step13-ports.sh mpv"	one of: emacs mpv sock kitty kittygpu
# The first run builds gui/ports/guix.scm: a few minutes.
cd "$(dirname "$0")/.." || exit 1
export P9MOUNTD=${P9MOUNTD:-/run/p9mountd.sock}
[ -w "$P9MOUNTD" ] || { echo "SKIP: no access to $P9MOUNTD"; exit 0; }
pick() { grep -v -e -debug; }
withbin() { while read d; do [ -x "$d/bin/$1" ] && echo "$d/bin/$1"; done | head -n 1; }

if [ $# != 1 ]; then
	guix build -f gui/ports/guix.scm >/dev/null 2>&1 || echo "gui/ports/guix.scm doesn't build"
	R=$(mktemp -d "${TMPDIR:-/tmp}/p9wm.XXXXXX")
	trap 'rm -rf "$R"' EXIT
	for i in emacs mpv sock kitty kittygpu; do
		{ sh test/step13-ports.sh $i >$R/$i 2>&1; echo $? >$R/$i.status; } &
	done
	wait
	bad=0
	for i in emacs mpv sock kitty kittygpu; do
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
unset DISPLAY HISTFILE	# what is typed here is not for your history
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
echo 'wm.bind("super-return", function() wm.spawn(os.getenv("T") .. "/spawned") end)' >$T/init.lua
wl=; [ $1 != emacs ] || { wl=-wl; export XDG_RUNTIME_DIR=$T/run; mkdir -m 700 $T/run; }	# GTK, by p9wl
bin/p9wm -b headless -size 800x600 -init $T/init.lua -ns $wl -term 'sleep 600' 2>"$T/log" & P=$!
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
sock)	# p9win's sockets (sock in shm) and a program that doesn't behave
	. ./cc.sh; check "builds" $CC -w -o $T/socktest test/socktest.c -lpthread
	run "sh -c '$T/socktest >>$L 2>&1'"
	has asleep; has sockets
	for i in shown "a second program: in use" "no slot: said at the next show" "not a memfd: refused" "nonsense: refused, and it goes on" \
		"paced: a frame" "paced: lost" "opened and closed 20"; do
		check "$i"                has "$i"
	done
	check "no wait timed out"         t "! grep -q 'timed out' $L"
	# it sleeps now, and its socket gets full (about 280 messages): what comes
	# then, the key going up as well, it is told when it reads again
	c press 0x62
	for i in $(seq 200); do c mouse $((200+i)) 200 0; c mouse $((200+i)) 210 0; done
	c release 0x62
	c mouse 321 234 0; echo 'resize 100 100 600 480' | $W write win/$N/ctl
	waitfor "grep -q '^last' $L"; check "slow: its socket was full" has "it was full"
	check "slow: the pointer's last place, and no key stuck" has "last at 217 130; no key is down"
	check "slow: the last size"       has "size 492 372"
	check "closed and opened again"   has "opened again"
	echo delete | $W write win/$N/ctl
	check "its window deleted: it hears" has gone
	check "p9wm lives"                $W read ctl
	;;
emacs)
	e=$(guix build emacs-pgtk 2>/dev/null | pick | withbin emacs)
	[ -x "$e" ] || { echo "SKIP: no emacs-pgtk"; exit 0; }
	printf '%s\n' ';; -*- lexical-binding: t -*-' '(set-background-color "#112233")' >$T/init.el
	printf '#!/bin/sh\nHOME=%s XDG_CONFIG_HOME=%s GDK_BACKEND=wayland exec %s -Q -l %s 2>>%s\n' $T/home $T/home $e $T/init.el $T/err >$T/spawned; chmod +x $T/spawned
	waitfor "grep -q 'Wayland display' $T/log"; : >$L; c rune 10 8
	waitfor '[ $(wins) = 1 ]'; N=$($W ls win | tail -1); sleep 1; echo 'resize 100 100 700 500' | $W write win/$N/ctl
	check "starts, with a title"      label 'GNU Emacs'
	check "draws"                     waitfor '[ $(px 400 400) = 332211 ] || [ $(px 400 400) = 112233 ]'
	[ $fail = 0 ] || c dump $S/dbg.ppm
	sleep 0.5; c key '(write-region "typed é" nil "'$L'")'; sleep 0.3
	c rune 0x6A 2	# ctrl-j evaluates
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
	c rune 0x78 2; sleep 0.2
	c key '52'; sleep 0.3
	check "a second frame"            waitfor '[ $(wins) = 2 ]'; sleep 1
	c key '(kill-emacs)'; c rune 0x6A 2
	check "ends"                      gone
	;;
mpv)
	m=$(guix build -f gui/ports/guix.scm 2>/dev/null | pick | withbin mpv)
	[ -x "$m" ] || { echo "SKIP: no mpv from gui/ports/guix.scm"; exit 0; }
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
	run "$m --no-config --untimed --frames=600 av://lavfi:testsrc2=size=1920x1080:rate=600 >>$L 2>&1"
	waitfor '[ $(wins) = 1 ]'; s=$(date +%s%N); gone; e=$(date +%s%N)
	echo "     1920x1080 scaled into 592x392: $((600000000000/(e-s))) frames a second"
	;;
kitty|kittygpu)
	k=$(guix build -f gui/ports/guix.scm 2>/dev/null | pick | withbin kitty)
	[ -x "$k" ] || { echo "SKIP: no kitty from gui/ports/guix.scm"; exit 0; }
	k=${KITTY:-$k}; K="$k --config NONE -o background=#112233 -o confirm_os_window_close=0 -o clipboard_control='write-clipboard read-clipboard'"
	terminal "$K"
	if [ $1 = kittygpu ]; then
		still="$K -o cursor_blink_interval=0 sh -c 'seq 30; exec sleep 60'"
		shot() { waitfor '[ $(px 690 490) = 332211 ]'; sleep 1; $W read win/$N/window | cksum; }
		copied() { for p in $(pgrep -f 'bin/kitty.*seq 30'); do grep memfd:p9win /proc/$p/maps; done 2>/dev/null | grep -q .; }
		run "$still 2>>$T/err"; a=$(shot)
		check "no copy in memory"         t "! copied"
		# Mesa on Intel says a wrong modifier for a large one, if it isn't told which there are
		echo 'resize 0 0 1400 760' | $W write win/$N/ctl; sleep 1
		check "nor for a large window"    t "waitfor '[ \$(px 790 590) = 332211 ]' && ! copied"
		echo delete | $W write win/$N/ctl; gone
		run "env P9GL=readback $still 2>>$T/err"; b=$(shot)
		check "read back: a copy in memory" copied
		check "the same picture both ways"  [ "$a" = "$b" ]
		echo delete | $W write win/$N/ctl; gone
	fi
	# what is in a window, and typing into one that isn't current: win/N/text and win/N/type
	run "$K --listen-on unix:$P9SRV/kitty-test -o allow_remote_control=socket-only bash 2>>$T/err"
	text() { waitfor "p9msg -r win/$1/text | grep -qx '$2'"; }
	sleep 1; p9msg -w win/$N/type 'echo one$((40+2))
'
	check "type, and its text"        text $N one42
	c press 0xF017; c press 0xF016; k 0x6E; c release 0xF016; c release 0xF017
	waitfor '[ $(wins) = 2 ]'; M=$($W ls win | sort -n | tail -1); sleep 1
	p9msg -w win/$N/type 'echo two$((40+2))
'; p9msg key 'echo three$((40+2))
'
	check "type: not the current one" t "text $N two42 && p9msg -r win/$M/ctl | grep -q ' current'"
	check "key: a line break at its end is Return" text $M three42
	for x in echo ' ' ' a' ' ' 'b;' ' echo' ' c'; do p9msg -w win/$N/type "$x"; done; p9msg -w win/$N/type '
'
	check "type: a space by itself"   t "text $N 'a b' && text $N c"
	for x in echo ' ' d; do p9msg key "$x"; done; p9msg key '
'
	check "key: too"                  text $M d
	check "each has its own text"     t "! p9msg -r win/$M/text | grep -q two42 && ! p9msg -r win/$N/text | grep -q three42"
	# a command from a script: its output, its status, its end
	r=$(p9msg run -in $N 'echo r$((40+2)); (exit 3)' 2>$T/runerr); check "run: output and status" [ "$? $r" = "3 r42" ]
	check "run: which window"         grep -qx "\[window $N\]" $T/runerr
	for i in 1 2 3 4 5 6 7 8; do p9msg run -in $N "sleep 0.$i; echo same" 2>/dev/null; p9msg run -in $N 'echo same' 2>/dev/null; done >$T/same
	check "run: the same one again, slow and fast" [ "$(sort $T/same | uniq -c | tr -s ' ')" = " 16 same" ]
	check "run: without output"       [ -z "$(p9msg run -in $N true 2>/dev/null)" ]
	check "run: no line end"          [ "$(p9msg run -in $N 'printf nonl' 2>/dev/null)" = nonl ]
	check "run: many lines"           [ "$(p9msg run -in $N seq 300 2>/dev/null | cksum)" = "$(seq 300 | cksum)" ]
	long=$(seq 1 400 | sed 's/$/	a tab, "quotes" and $words/')
	check "run: 400 lines typed"      [ "$(p9msg run -in $N "cat <<'X' | cksum
$long
X" 2>/dev/null)" = "$(echo "$long" | cksum)" ]
	x=$(head -c 3000 /dev/zero | tr '\0' x); p9msg run -in $N clear 2>/dev/null; p9msg -w win/$N/type "printf $x | wc -c
"
	check "type: 3000 letters"        text $N 3000
	p9msg -w win/$N/ctl current; p9msg key "printf $x$x | wc -c
"
	check "key: 6000 letters"         text $N 6000
	check "run: where it was"         [ "$(p9msg run -in $N 'cd /; pwd' 2>/dev/null)" = / ]
	p9msg run -in $N -t 0.5 'sleep 2; echo end$((40+2))' >/dev/null 2>&1; check "run: too long" [ $? = 124 ]
	p9msg wait win/$N/text '^end4' >/dev/null
	a=$(date +%s%N); r=$(p9msg run -b -in $N 'echo up; sleep 3; echo e$((40+3))' 2>/dev/null); b=$(( ($(date +%s%N)-a)/1000000 ))
	check "run -b: the window, at once"  t "[ '$r' = $N ] && [ $b -lt 2000 ] && p9msg -r win/$N/cmd | grep -q '\"prompt\":false'"
	p9msg run -b -in $N true >/dev/null 2>&1; check "run -b: after the one before"  [ $? = 0 ]
	r=$(p9msg run -b -in $N missingcommand 2>/dev/null); check "run -b: it can't start" t "[ $? = 127 ] && echo '$r' | grep -q missingcommand"
	check "wait: for a line"          [ "$(p9msg wait win/$N/text '^end4')" = end42 ]
	p9msg wait -t 0.3 win/$N/text nosuch >/dev/null 2>&1; check "wait: in vain" [ $? = 124 ]
	cat >>$T/init.lua <<-X
		wm.on("do", function() wm.new(100, 100, 700, 500, [[env HOME=$T/home XDG_CONFIG_HOME=$T/home $K --listen-on unix:$P9SRV/kitty-new -o allow_remote_control=socket-only bash]]) end)
	X
	p9msg reload; sleep 0.5
	check "run: in a new terminal"    [ "$(p9msg run 'echo n$((40+2))' 2>/dev/null)" = n42 ]
	p9msg shot $T/s.jpg; p9msg shot $T/s.png
	check "shot: a JPEG and a PNG"    [ "$(head -c 3 $T/s.jpg | od -An -tx1) $(head -c 4 $T/s.png | od -An -tx1)" = " ff d8 ff  89 50 4e 47" ]
	# one window's picture: its size, though another covers it; and a part
	size() { od -An -tu1 -j16 -N8 $1 | awk '{ print $1*16777216+$2*65536+$3*256+$4 "x" $5*16777216+$6*65536+$7*256+$8 }'; }
	p9msg shot -in $N $T/w.png; p9msg shot -in $N $T/w.jpg; p9msg shot -r 10,20,110,70 $T/r.png; p9msg shot -in $N -r 0,0,50,9999 $T/wr.png
	check "shot: a window"            [ "$(size $T/w.png) $(head -c 2 $T/w.jpg | od -An -tx1)" = "592x392  ff d8" ]
	check "shot: a part"              [ "$(size $T/r.png) $(size $T/wr.png)" = "100x50 50x392" ]
	check "shot: no such part"        t "! p9msg shot -r 9000,0,9001,1 $T/no.png && ! p9msg shot -in 999 $T/no.png && [ ! -e $T/no.png ]"
	echo delete | $W write win/$($W ls win | sort -n | tail -1)/ctl
	echo delete | $W write win/$M/ctl; echo delete | $W write win/$N/ctl; gone
	# kitty reads a few ms of it at a time (patch.sh): no letter or escape sequence may break
	awk 'BEGIN { for(i = 0; i < 12000; i++) printf "\033[%dm\033]2;t%d\033\\%d é→日本 \033[1;38;2;%d;99;200mx\033[0m%s\r\n", 31+i%7, i, i, i%256, substr("abcdefghijklmnopqrstuvwxyz", 1, i%27) }' >$T/much
	split -b 1009 -a 4 $T/much $T/part.
	pic() { run "$K -o cursor_blink_interval=0 sh -c '$1; echo; echo all >>$L; exec sleep 60' 2>>$T/err"; has all; label t11999; sleep 0.5; $W read win/$N/window | cksum; echo delete | $W write win/$N/ctl; gone; }
	a=$(pic "cat $T/much") b=$(pic "for i in $T/part.*; do cat \$i; done")
	check "much at once: as piece by piece" [ "$a" = "$b" ]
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
	# the monitor's scale: fewer, larger letters in as many pixels; and it follows
	size() { waitfor "[ \"\$(grep -a ^size $L | tail -n 1)\" $1 '$2' ]"; }
	last() { grep -a ^size $L | tail -n 1; }
	run "$K sh $PWD/test/ports-probe.sh $L 2>>$T/err"; has size; sleep 0.5; one=$(last)
	O=$(p9msg -r scale | { read n _; echo $n; })
	p9msg -w scale "$O 2"
	check "scale 2: larger letters"   t "size != '$one' && [ \$(last | cut -d' ' -f3) -lt \$((\$(echo $one | cut -d' ' -f3)*2/3)) ]"
	sleep 0.5; two=$(last)
	echo delete | $W write win/$N/ctl; gone
	run "$K sh $PWD/test/ports-probe.sh $L 2>>$T/err"; has size
	check "started at 2: the same"    size = "$two"
	p9msg -w scale "$O 1"
	check "back to 1"                 size = "$one"
	echo delete | $W write win/$N/ctl; gone
	if [ $1 = kittygpu ]; then
		# a larger window before the program has drawn in it: its old picture, and no white
		run "$still 2>>$T/err"; shot >/dev/null
		z=$(pgrep -f 'bin/kitty.*seq 30'); echo 'resize 100 100 500 400' | $W write win/$N/ctl; sleep 0.5
		kill -STOP $z; echo 'resize 100 100 700 500' | $W write win/$N/ctl
		check "larger: keeps its picture" waitfor '[ $(px 480 380) = 332211 ]'
		check "larger: no white"          t '[ $(px 690 490) = 000000 ] && [ $(px 600 450) = 000000 ]'
		kill -CONT $z
		check "then it draws"             waitfor '[ $(px 690 490) = 332211 ]'
		echo delete | $W write win/$N/ctl; gone
		. ./cc.sh; $CC -w -o $T/slottest test/slottest.c gui/ports/p9win.c $($PKG_CONFIG --cflags --libs egl) -lpthread
		run "$T/slottest"; label swapped; echo 'resize 100 100 690 490' | $W write win/$N/ctl; sleep 0.5
		check "new buffers, none shown: the old picture" test "$(px 400 300)" = 0000ff
		echo delete | $W write win/$N/ctl; gone
		# half of 112233 on half of the background, 604020; bytes are b g r
		near() { waitfor "( set -- \$(px $1 $2 | sed 's/../0x& /g'); [ \$((\$1-$3)) -ge -3 -a \$((\$1-$3)) -le 3 -a \$((\$2-$4)) -ge -3 -a \$((\$2-$4)) -le 3 -a \$((\$3-$5)) -ge -3 -a \$((\$3-$5)) -le 3 ] )"; }
		echo 'wm.style{ alpha=true, background="604020" }' >>$T/init.lua; p9msg reload
		for i in dmabuf readback; do
			run "env P9GL=$i $K -o background_opacity=0.5 sleep 60 2>>$T/err"
			check "see-through, $i"   near 690 490 41 49 56
			echo delete | $W write win/$N/ctl; gone
		done
		run "$K sleep 60 2>>$T/err"
		check "not asked for: opaque"     near 690 490 51 34 17
		echo delete | $W write win/$N/ctl; gone
	fi
	: >$L; run "env P9NOSOCK=1 $K sh $PWD/test/ports-probe.sh $L 2>>$T/err"; has size
	c key abc
	check "without its socket: keys by kbd" has 'abc'
	check "and pictures by shm"       waitfor '[ $(px 690 490) = 332211 ]'
	echo delete | $W write win/$N/ctl; gone
	# as warren starts it: with no window to be in; and closing doesn't ask
	{ echo '#!/bin/sh'; echo "cd $PWD; exec env HOME=$T/home XDG_CONFIG_HOME=$T/home $k --config NONE -o background=#112233 sh -c 'echo wsysid \$wsysid >>$L; exec sleep 987' 2>>$T/err"; } >$T/spawned; chmod +x $T/spawned
	: >$L; c rune 0xA 8
	check "spawned: a window of its own" waitfor '[ $(wins) = 1 ]'
	N=$($W ls win | sort -n | tail -1)
	check "draws, without Wayland"    waitfor "$W read win/\$N/window | tail -c 4 | od -An -tx1 | grep -q '33 22 11\|11 22 33' && ! $W read win/$N/label | grep -q p9wl"
	check "Plan 9 programs in it get their own" has "/new"
	last4() { $W read win/$N/window | tail -c 4 | od -An -tx1; }
	for i in '100 100 420 380' '60 60 640 520'; do
		echo "resize $i" | $W write win/$N/ctl
		check "resized to $i: draws all of it" waitfor "last4 | grep -q '33 22 11\|11 22 33'"
	done
	echo delete | $W write win/$N/ctl
	check "closes without asking"     waitfor "[ \$(wins) = 0 ] && ! pgrep -f 'sleep 987'"
	;;
*)
	echo "usage: step13-ports.sh [emacs|mpv|kitty|kittygpu]"; exit 2;;
esac
c quit; wait $P; r=$?; P=
check "quit"                      test $r = 0
[ $fail = 0 ] || { tail -20 "$T/log"; tail -30 $T/err; od -c $L | tail -20; } 2>/dev/null
echo "$pass passed, $fail failed"
[ $fail = 0 ]
