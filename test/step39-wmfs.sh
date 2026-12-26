#!/bin/sh
# Step-39 test, headless: experiments/wmfs, a Hyprland as files. It runs in a
# container of its own (guix shell -C) that has the GPU's render node but no
# display and no seat, so that this Hyprland can't take the screen. Hyprland
# wants a parent for its buffers: a headless labwc.
#   ./dev.sh test/step39-wmfs.sh
# Without Guix it takes Hyprland, labwc, grim, wl-clipboard, foot, xterm, file and
# bubblewrap from the PATH. LIVE=1, in the terminal or by ssh, is something else:
# the Hyprland that runs, on its real screen, with wmfs in it after setup.sh. It
# goes to workspace 7 and types there, and closes what it opened.
# $KEEP=1 leaves the folder with logs and pictures.
if [ -n "${LIVE:-}" ]; then
	INSIDE=1 T=$(mktemp -d "${TMPDIR:-/tmp}/wmfs.XXXXXX")
	mkdir "$T/home"; trap 'rm -rf "$T"' EXIT
fi
if [ -z "${INSIDE:-}" ]; then
	cd "$(dirname "$0")/.." || exit 1
	[ -e /dev/dri/renderD128 ] || { echo "SKIP: no GPU"; exit 0; }
	T=$(mktemp -d "${TMPDIR:-/tmp}/wmfs.XXXXXX")
	trap '[ -n "${KEEP:-}" ] && echo "kept: $T" || rm -rf "$T"' EXIT
	mkdir "$T/bin" "$T/home"
	go build -o "$T/bin/" ./experiments/wmfs ./gui/tools/p9msg || exit 1
	cp test/step39-wmfs.sh "$T/test.sh"; cp experiments/wmfs/setup.sh experiments/wmfs/shell.bash "$T/bin"
	export T INSIDE=1
	if ! command -v guix >/dev/null; then
		for c in Hyprland labwc grim wl-copy foot xterm file bwrap; do command -v $c >/dev/null || { echo "SKIP: no $c"; exit 0; }; done
		timeout 120 bwrap --unshare-all --die-with-parent --ro-bind / / --dev /dev --dev-bind /dev/dri/renderD128 /dev/dri/renderD128 \
			--proc /proc --tmpfs /tmp --tmpfs /run --bind "$T" "$T" sh "$T/test.sh"
		exit
	fi
	timeout 120 guix shell -C --expose=/dev/dri/renderD128 --expose=/sys --share="$T" --preserve='^(T|INSIDE)$' \
		bash coreutils ncurses grep sed gawk procps font-dejavu mesa hyprland labwc grim wl-clipboard foot xterm file diffutils -- sh "$T/test.sh"
	exit
fi

if [ -z "${LIVE:-}" ]; then
[ -e /dev/dri/card0 ] && { echo "a display in here: not started"; exit 1; }
export XDG_RUNTIME_DIR=/tmp/r HOME=$T/home P9SRV=/tmp/srv LANG=C.UTF-8 PATH=$T/bin:$PATH SHELL=$(command -v bash)
unset HYPRLAND_INSTANCE_SIGNATURE WAYLAND_DISPLAY DISPLAY XDG_CONFIG_HOME XDG_DATA_HOME XDG_STATE_HOME
export HYPRLAND_NO_CRASHREPORTER=1 PS1='$ '
mkdir -m 700 /tmp/r /tmp/srv
cat >"$T/hyprland.lua" <<'L'
hl.config({ misc = { disable_hyprland_logo = true, disable_splash_rendering = true, force_default_wallpaper = 0 },
	animations = { enabled = false }, ecosystem = { no_update_news = true, no_donation_nag = true } })
hl.monitor({ output = "", mode = "preferred", position = "0x0", scale = 1 })
hl.bind("SUPER + B", hl.dsp.exec_cmd("touch $HOME/bound"))
L
else
	export HYPRLAND_INSTANCE_SIGNATURE=${HYPRLAND_INSTANCE_SIGNATURE:-$(ls -t "$XDG_RUNTIME_DIR/hypr" | head -n 1)} WAYLAND_DISPLAY=${WAYLAND_DISPLAY:-wayland-1}
	hyprctl eval "hl.bind('SUPER + B', hl.dsp.exec_cmd('touch $T/home/bound'))" >/dev/null
	PD=none
fi
cd "$T/home" || exit 1
head_() { [ -z "${LIVE:-}" ] && check "$@"; }	# not on a desktop in use
pass=0 fail=0
check() { d=$1; shift; if out=$(eval "$*" 2>&1); then pass=$((pass+1)); echo "PASS $d"; else fail=$((fail+1)); echo "FAIL $d: $out"; fi; }
until_() { for i in $(seq 50); do eval "$1" >/dev/null 2>&1 && return 0; sleep 0.1; done; echo "never: $1"; return 1; }
r() { p9msg -r "$1"; }
w() { p9msg -w "$@"; }
no() { ! "$@"; }
id() { r windows | sed -n "s/^id=\([0-9]*\) title=\"$1\".*/\1/p"; }
f() { r win/$1/info | sed -n "s/.* $2=\([^ ]*\).*/\1/p"; }		# a field of a window
geo() { echo "$(f $1 x) $(f $1 y) $(f $1 w) $(f $1 h)"; }
socks() { ls /tmp/r | grep '^wayland-[0-9]*$'; }

if [ -z "${LIVE:-}" ]; then
WLR_BACKENDS=headless WLR_LIBINPUT_NO_DEVICES=1 labwc >"$T/parent.log" 2>&1 & P1=$!
until_ 'socks | grep -q .'; PD=$(socks)
WAYLAND_DISPLAY=$PD Hyprland -c "$T/hyprland.lua" >"$T/hypr.log" 2>&1 & P2=$!
until_ 'ls /tmp/r/hypr/*/.socket2.sock && socks | grep -vx $PD' || { tail "$T/hypr.log"; exit 1; }
sleep 0.5
# started from elsewhere: no HYPRLAND_INSTANCE_SIGNATURE, no WAYLAND_DISPLAY
wmfs -term foot 2>"$T/log" & F=$!
until_ '[ -S /tmp/srv/wsys ]' || { cat "$T/log"; exit 1; }
W0=1
else
	w workspaces 7 || { echo "no wmfs here"; exit 1; }
	W0=7; sleep 0.5
fi
check "a second one: refused"        'wmfs 2>&1 | grep -q another'
check "host"                         'r host | grep -q "^Hyprland 0" && r host | grep -q "nothing is missing"'
head_ "no window yet"                '[ -z "$(r windows)" ]'
check "screens"                      'r screens | grep -q "x=0 y=0 w=[0-9]* h=[0-9]* usable=0,[0-9]*,.* scale=[0-9.]* workspace=\"$W0\" focused=yes"'
SW=$(r screens | sed 's/.* w=\([0-9]*\).*/\1/') SH=$(r screens | sed 's/.* h=\([0-9]*\).*/\1/')

w new "foot -D $PWD -T one bash --norc"; until_ '[ -n "$(id one)" ]'; A=$(id one)
w new "foot -D $PWD -T two bash --norc"; until_ '[ -n "$(id two)" ]'; B=$(id two)
sleep 0.7
head_ "windows: two, with ids"       '[ "$A $B" = "1 2" ] && [ $(r windows | wc -l) = 2 ]'
head_ "win/: README and them"        '[ "$(p9msg -l win | sort | tr "\n" " ")" = "1 2 README " ]'
check "info: program, focus, pid"    '[ "$(f $B app) $(f $B focused) $(f $A focused)" = "\"foot\" yes no" ] && kill -0 $(f $B pid)'
check "events: new, title"           'r events | grep -qx "[0-9]* new $A .*" && r events | grep -qx "[0-9]* new $B two"'
check "no such window"               'no r win/9/info && no w win/9/ctl focus'

# places
check "place"                        'w win/$A/ctl place 40 50 500 300 && [ "$(geo $A)" = "40 50 500 300" ]'
check "odd sizes"                    'for p in "0 0 600 695" "5 7 333 201" "0 0 600 696" "11 13 402 303"; do w win/$A/ctl place $p; [ "$(geo $A)" = "$p" ] || { echo "$p: $(geo $A)"; exit 1; }; done; w win/$A/ctl place 40 50 500 300'
check "fit: with its frame"          'w win/$A/ctl fit 100 90 400 300 && f_=$(f $A frame) && IFS=, read -r a b c d <<X
$f_
X
[ "$(geo $A)" = "$((100 + a)) $((90 + b)) $((400 - a - c)) $((300 - b - d))" ] && [ $b -gt 0 ]; s=$?; w win/$A/ctl place 40 50 500 300; [ $s = 0 ]'
check "move: same size"              'w win/$A/ctl move 60 70 && [ "$(geo $A)" = "60 70 500 300" ]'
check "size: same place"             'w win/$A/ctl size 610 310 && [ "$(geo $A)" = "60 70 610 310" ]'
check "move of a tiled one"          'g=$(f $B w); w win/$B/ctl move 5 6 && [ "$(geo $B)" = "5 6 $g $(f $B h)" ]'
check "a place that is none"         'no w win/$A/ctl place 1 2 3 && r error | grep -q "win/$A/ctl: place 1 2 3: place takes 4 numbers, not 3"'
check "tile"                         'w win/$B/ctl tile && [ $(f $B floating) = no ] && [ $(f $B w) -gt $((SW - 60)) ]'
check "several lines"                'w win/$B/ctl "float
place 700 10 400 300" && [ "$(geo $B)" = "700 10 400 300" ]'
check "fullscreen on and off"        'w win/$B/ctl fullscreen on && [ "$(geo $B) $(f $B fullscreen)" = "0 0 $SW $SH yes" ] && w win/$B/ctl fullscreen off && [ "$(geo $B)" = "700 10 400 300" ]'

# the focus, hiding, workspaces
check "focus"                        'w win/$A/ctl focus && [ "$(f $A focused) $(f $B focused)" = "yes no" ] && until_ "r events | tail -n 3 | grep -q \" focus $A\""'
check "hide"                         'w win/$A/ctl hide && [ "$(f $A hidden) $(f $A visible)" = "yes no" ] && [ $(f $B visible) = yes ]'
check "show: where it was"           'w win/$A/ctl show && [ "$(f $A hidden) $(f $A visible) $(f $A workspace) $(geo $A)" = "no yes \"$W0\" 60 70 610 310" ]'
check "hide and show at an edge"     'w win/$A/ctl place 0 0 600 $SH && w win/$A/ctl hide && [ "$(geo $A) $(f $A workspace)" = "0 0 600 $SH \"$W0\"" ] && w win/$A/ctl show && [ "$(geo $A)" = "0 0 600 $SH" ]'
check "move a hidden one"            'w win/$A/ctl hide && w win/$A/ctl move 60 70 && w win/$A/ctl show && [ "$(geo $A)" = "60 70 600 $SH" ]'
check "focus shows a hidden one"     'w win/$A/ctl hide && w win/$A/ctl focus && [ "$(f $A visible) $(f $A focused)" = "yes yes" ]'
check "workspace of a window"        'w win/$B/ctl workspace 3 && [ "$(f $B workspace) $(f $B visible)" = "\"3\" no" ] && r workspaces | grep -q "name=\"3\" .*windows=1 shown=no"'
check "go to a workspace"            'w workspaces 3 && [ "$(f $B visible) $(f $A visible)" = "yes no" ] && w workspaces $W0'
check "one with a name"              'w win/$B/ctl workspace mail && [ "$(f $B workspace)" = "\"mail\"" ]'

# typing: A has the focus, B is covered or elsewhere
w win/$B/ctl workspace $W0; w win/$A/ctl focus
check "type into another window"     'w win/$B/type "echo one Two \"3\" >b
" && until_ "grep -qx \"one Two 3\" b"'
check "the focus stays"              '[ "$(f $A focused) $(f $B focused)" = "yes no" ]'
check "all of ASCII"                 'cat >want <<\X
 !"#$%&'"'"'()*+,-./0123456789:;<=>?@ABCDEFGHIJKLMNOPQRSTUVWXYZ[\]^_`abcdefghijklmnopqrstuvwxyz{|}~
X
	w win/$B/type "cat >ascii
$(cat want)
"; w win/$B/keys ctrl-d; until_ "cmp want ascii"'
check "other characters"             'w win/$B/type "echo héllo ✓ ação Ωμέγα Привет 日本 >u
" && until_ "grep -qx \"héllo ✓ ação Ωμέγα Привет 日本\" u"'
check "a long text, whole"           'seq 1 700 | tr "\n" " " | fold -w 900 >long; echo >>long; w win/$B/type "cat >got
$(cat long)
"; w win/$B/keys ctrl-d; until_ "cmp long got"'
check "into a hidden one"            'w win/$B/ctl hide && w win/$B/type "echo hidden >h
" && until_ "grep -qx hidden h" && [ $(f $B hidden) = yes ] && w win/$B/ctl show'
check "keys with names"              'w win/$B/type "echo abX" && w win/$B/keys backspace c space shift-greater 2>/dev/null; w win/$B/keys "backspace"; w win/$B/type "c >k" && w win/$B/keys return && until_ "grep -q ^ab k"'
check "a key that is none"           'no w win/$B/keys "ctrl-foo" && r error | grep -q "unknown key \"ctrl-foo\""'
check "type: where the focus is"     'w type "echo here >top
" && until_ "grep -qx here top"'
check "keys: the desktop's own"     'w keys super-b && until_ "[ -e bound ]"'

# two at once: the texts don't mix
a=$(printf "%0400d" 0 | tr 0 a) b=$(printf "%0400d" 0 | tr 0 b)
both() {
	w type "echo $a >ta
" & w win/$B/type "echo $b >tb
"
	wait $!
	until_ 'grep -qx $a ta && grep -qx $b tb'
}
check "typing at both together"      both

# the mouse: a program that says where it was clicked
clicked() { grep -aq "\[<$1;[0-9]*;[0-9]*M.*\[<$1;[0-9]*;[0-9]*m" clicked; }
cat >clicks.sh <<'X'
stty raw -echo; printf '\033[?1000h\033[?1006h'; exec cat >clicked
X
w new "foot -D $PWD -T mouse sh clicks.sh"; until_ '[ -n "$(id mouse)" ]'; M=$(id mouse); sleep 0.5
w win/$M/ctl place 100 100 640 480; w win/$A/ctl focus; sleep 0.3
check "click"                        'w win/$M/ctl click 200 100 && until_ "clicked 0" && [ $(f $M focused) = yes ]'
check "click right"                  'w win/$M/ctl click 300 200 right && until_ "clicked 2"'
wheel() { [ "$(grep -ao "\[<$1;" clicked | wc -l)" -ge $2 ]; }
check "scroll down, up"              'w win/$M/ctl scroll 300 200 3 && w win/$M/ctl scroll 300 200 -2 && until_ "wheel 65 3 && wheel 64 2"'
check "click outside: refused"       'no w win/$M/ctl click 640 1 && r error | grep -q "outside the window, which is 640 by 480"'

# pictures and the clipboard
size() { file "$1" | sed 's/.*data, \([0-9]*\) x \([0-9]*\),.*/\1 \2/'; }
check "a window's picture"           'r win/$M/window.png >"$T/m.png" && [ "$(size "$T/m.png")" = "640 480" ]'
check "of a covered one"             'w win/$A/ctl place 0 0 $SW $SH && r win/$M/window.png >"$T/m2.png" && cmp "$T/m.png" "$T/m2.png"'
check "of a hidden one"              'w win/$M/ctl hide; r win/$M/window.png >"$T/m3.png"; [ "$(size "$T/m3.png")" = "640 480" ]; s=$?; w win/$M/ctl show; [ $s = 0 ]'
check "as a JPEG"                    'r win/$M/window.jpg >"$T/m.jpg" && file "$T/m.jpg" | grep -q "JPEG.*640x480"'
check "the screen"                   'r screen.png >"$T/s.png" && [ "$(size "$T/s.png")" = "$SW $SH" ]'
head_ "clipboard: empty"             '[ -z "$(r clipboard)" ]'
check "clipboard: there and back"    'w clipboard "some téxt" && [ "$(r clipboard)" = "some téxt" ] && [ "$(wl-paste -n 2>/dev/null || WAYLAND_DISPLAY=$(socks | grep -vx $PD) wl-paste -n)" = "some téxt" ]'

# an X program
w new "sh -c 'cd $PWD; exec xterm -T xone -e bash --norc'"; until_ '[ -n "$(id xone)" ]'; X=$(id xone)
w new "sh -c 'cd $PWD; exec xterm -T xtwo -e bash --norc'"; until_ '[ -n "$(id xtwo)" ]'; Y=$(id xtwo); sleep 1
check "X: into another X window"     'w win/$Y/ctl focus && w win/$X/type "echo to-x >x1
" && until_ "grep -qx to-x x1" && [ $(f $Y focused) = yes ]'
check "X: from a Wayland one"        'w win/$A/ctl focus && w win/$X/type "echo X/2 >x2
" && until_ "grep -qx X/2 x2" && [ $(f $A focused) = yes ]'

# terminals: their text, the last command, p9msg run
head_ "setup, and again: no change"  'setup.sh -n && cp .bashrc b && setup.sh -n | grep -c "there already" | grep -qx 2 && cmp .bashrc b'
check "run: output"                  '[ "$(p9msg run "uname -r" 2>err)" = "$(uname -r)" ]'
C=$(sed -n 's/.*window \([0-9]*\).*/\1/p' err)
run() { p9msg run -in $C "$@" 2>/dev/null; }
check "run: a status"                'run "echo a; (exit 3)"; [ $? = 3 ]'
check "run: no output"               '[ -z "$(run true)" ]'
check "run: no line break at the end" '[ "$(run "printf abc")" = abc ]'
check "run: the same again"          '[ "$(run "printf abc")" = abc ]'
check "run: several lines"           '[ "$(run "for i in 1 2; do
echo x\$i
done")" = "x1
x2" ]'
check "run: long output"             'run "seq 700" >o; seq 700 | cmp - o'
check "run: more than foot keeps"    'p9msg run -in $C "seq 30000" >o 2>oerr; [ $(wc -l <o) -gt 900 ] && seq 30000 | tail -n $(wc -l <o) | cmp - o && grep -q beginning oerr'
check "run: a line wider than it"    'run "printf %0500d 7" >o; [ "$(cat o)" = "$(printf %0500d 7)" ]'
check "run: after clear"             'run clear; [ "$(run "echo new")" = new ] && ! r win/$C/text | grep -q x1'
check "run: cd"                      'run "cd /tmp"; [ "$(run pwd)" = /tmp ]'
check "run: 30 at speed"             'bad=; for i in $(seq 30); do [ "$(run "echo n$i; (exit $i)")" = n$i ] || { echo at $i; r win/$C/cmd; r win/$C/text | tail -n 6; bad=1; break; }; done; [ -z "$bad" ]'
check "run: too long"                'run -t 1 "echo begun; sleep 3"; [ $? = 124 ] && r win/$C/cmd | grep -q "\"prompt\":false.*begun"; sleep 2.5'
check "return on an empty line"      'w win/$C/type "

"; sleep 0.3; r win/$C/cmd | grep -q "\"prompt\":true,.*begun"'
check "text while a pager runs"      'w win/$C/type "printf \"\\033[?1049hwhole\"; sleep 2; printf \"\\033[?1049l\"
"; sleep 0.7; r win/$C/text | grep -qx whole; sleep 2; [ "$(run "echo clean")" = clean ]'
check "text of a full screen: soon"  'w win/$C/type "printf \"\033[?1049hquick\"; sleep 3; printf \"\033[?1049l\"
" && until_ "r win/$C/text | grep -q ^quick" && t0=$(date +%s%N) && r win/$C/text >/dev/null && r win/$C/text | grep -q quick && [ $((($(date +%s%N) - t0) / 1000000)) -lt 900 ]; s=$?; until_ "r win/$C/cmd | grep -q prompt.:true"; [ $s = 0 ]'
check "run: clear, then output"      '[ "$(run "clear; echo anew")" = anew ]'
check "cmd of what cleared, and runs" 'w win/$C/type "clear; echo going; sleep 2
" && until_ "r win/$C/cmd | grep -q \"prompt.:false.*going.n\""; s=$?; until_ "r win/$C/cmd | grep -q prompt.:true"; [ $s = 0 ]'
check "-w from a pipe"               'printf "echo by pipe\n" | p9msg -w win/$C/type && until_ "r win/$C/text | grep -qx \"by pipe\""'
check "shot -s: waits till it rests" 'w win/$C/type "for i in 1 2 3 4 5 6 7 8; do seq \$RANDOM | tail -n 9; sleep 0.3; done; clear; echo rest
" && sleep 0.2; t0=$(date +%s%N); p9msg shot -s -in $C s.jpg && [ $((($(date +%s%N) - t0) / 1000000)) -gt 2000 ] && r win/$C/text | grep -qx rest'
check "shot -s: not for ever"        'w win/$C/type "while :; do seq \$RANDOM | tail -n 30; sleep 0.1; done
"; p9msg shot -s -t 2 -in $C s.jpg 2>err && grep -q "still changing" err; s=$?; w win/$C/keys ctrl-c; until_ "r win/$C/cmd | grep -q prompt.:true"; [ $s = 0 ]'
check "many reads at once"           'rm -f many.*; for i in $(seq 30); do { r win/$C/text && r windows && r win/$C/cmd; } >many.$i 2>&1 & k_="${k_-} $!"; done; wait $k_; ! grep -l "gone\|busy\|exist\|p9msg:" many.*'
check "not current, not disturbed"   'w win/$A/ctl focus; [ "$(p9msg run -in $C "echo there" 2>oerr)" = there ] && [ "$(f $A focused)" = yes ] || { cat oerr; r win/$C/cmd; r win/$C/text | tail -5; false; }'
head_ "a terminal without setup"     'no r win/$A/text && r error | grep -q "setup.sh"'

check "close"                        'w win/$B/ctl close && until_ "[ -z \"\$(id two)\" ]" && until_ "r events | grep -q \" close $B\$\"" && no r win/$B/info'
check "ids aren't used again"        'w new "foot -T late sleep 60" && until_ "[ -n \"\$(id late)\" ]" && [ $(id late) -gt $Y ]'
if [ -n "${LIVE:-}" ]; then
	for t in one two mouse xone xtwo late; do for i in $(id $t); do w win/$i/ctl close; done; done; w win/$C/ctl close; w workspaces 1
	hyprctl eval "hl.unbind('SUPER + B')" >/dev/null
else
kill $P2
head_ "Hyprland gone: so are we"     'until_ "no kill -0 $F" && [ ! -e /tmp/srv/wsys ]'
kill $P1
cp /tmp/r/hypr/*/hyprland.log "$T/" 2>/dev/null
fi
echo "$pass passed, $fail failed"
[ $fail = 0 ]
