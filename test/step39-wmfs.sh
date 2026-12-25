#!/bin/sh
# Step-39 test, headless: experiments/wmfs, a Hyprland as files. It runs in a
# container of its own (guix shell -C) that has the GPU's render node but no
# display and no seat, so that this Hyprland can't take the screen. Hyprland
# wants a parent for its buffers: a headless labwc.
#   ./dev.sh test/step39-wmfs.sh
# $KEEP=1 leaves the folder with logs and pictures.
if [ -z "${INSIDE:-}" ]; then
	cd "$(dirname "$0")/.." || exit 1
	command -v guix >/dev/null || { echo "SKIP: no guix"; exit 0; }
	[ -e /dev/dri/renderD128 ] || { echo "SKIP: no GPU"; exit 0; }
	T=$(mktemp -d "${TMPDIR:-/tmp}/wmfs.XXXXXX")
	trap '[ -n "${KEEP:-}" ] && echo "kept: $T" || rm -rf "$T"' EXIT
	mkdir "$T/bin" "$T/home"
	go build -o "$T/bin/" ./experiments/wmfs ./gui/tools/p9msg || exit 1
	cp test/step39-wmfs.sh "$T/test.sh"
	export T INSIDE=1
	timeout 120 guix shell -C --expose=/dev/dri/renderD128 --expose=/sys --share="$T" --preserve='^(T|INSIDE)$' \
		bash coreutils grep sed gawk procps font-dejavu mesa hyprland labwc grim wl-clipboard foot xterm file diffutils -- sh "$T/test.sh"
	exit
fi

[ -e /dev/dri/card0 ] && { echo "a display in here: not started"; exit 1; }
export XDG_RUNTIME_DIR=/tmp/r HOME=$T/home P9SRV=/tmp/srv LANG=C.UTF-8 PATH=$T/bin:$PATH SHELL=$(command -v bash)
export HYPRLAND_NO_CRASHREPORTER=1 PS1='$ '
mkdir -m 700 /tmp/r /tmp/srv
cd "$HOME" || exit 1
cat >"$T/hyprland.lua" <<'L'
hl.config({ misc = { disable_hyprland_logo = true, disable_splash_rendering = true, force_default_wallpaper = 0 },
	animations = { enabled = false }, ecosystem = { no_update_news = true, no_donation_nag = true } })
hl.monitor({ output = "", mode = "preferred", position = "0x0", scale = 1 })
hl.bind("SUPER + B", hl.dsp.exec_cmd("touch $HOME/bound"))
L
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

WLR_BACKENDS=headless WLR_LIBINPUT_NO_DEVICES=1 labwc >"$T/parent.log" 2>&1 & P1=$!
until_ 'socks | grep -q .'; PD=$(socks)
WAYLAND_DISPLAY=$PD Hyprland -c "$T/hyprland.lua" >"$T/hypr.log" 2>&1 & P2=$!
until_ 'ls /tmp/r/hypr/*/.socket2.sock && socks | grep -vx $PD' || { tail "$T/hypr.log"; exit 1; }
sleep 0.5

# started from elsewhere: no HYPRLAND_INSTANCE_SIGNATURE, no WAYLAND_DISPLAY
wmfs 2>"$T/log" & F=$!
until_ '[ -S /tmp/srv/wsys ]' || { cat "$T/log"; exit 1; }
check "a second one: refused"        'wmfs 2>&1 | grep -q another'
check "host"                         'r host | grep -q "^Hyprland 0" && r host | grep -q "nothing is missing"'
check "no window yet"                '[ -z "$(r windows)" ]'
check "screens"                      'r screens | grep -q "x=0 y=0 w=[0-9]* h=[0-9]* usable=0,0,.* scale=1 workspace=\"1\" focused=yes"'
SW=$(r screens | sed 's/.* w=\([0-9]*\).*/\1/') SH=$(r screens | sed 's/.* h=\([0-9]*\).*/\1/')

w new 'foot -T one bash --norc'; until_ '[ -n "$(id one)" ]'; A=$(id one)
w new 'foot -T two bash --norc'; until_ '[ -n "$(id two)" ]'; B=$(id two)
sleep 0.7
check "windows: two, with ids"       '[ "$A $B" = "1 2" ] && [ $(r windows | wc -l) = 2 ]'
check "win/: README and them"        '[ "$(p9msg -l win | sort | tr "\n" " ")" = "1 2 README " ]'
check "info: program, focus, pid"    '[ "$(f $B app) $(f $B focused) $(f $A focused)" = "\"foot\" yes no" ] && kill -0 $(f $B pid)'
check "events: new, title"           'r events | grep -qx "[0-9]* new 1 .*" && r events | grep -qx "[0-9]* new 2 two"'
check "no such window"               'no r win/9/info && no w win/9/ctl focus'

# places
check "place"                        'w win/$A/ctl place 40 50 500 300 && [ "$(geo $A)" = "40 50 500 300" ]'
check "move: same size"              'w win/$A/ctl move 60 70 && [ "$(geo $A)" = "60 70 500 300" ]'
check "size: same place"             'w win/$A/ctl size 610 310 && [ "$(geo $A)" = "60 70 610 310" ]'
check "move of a tiled one"          'g=$(f $B w); w win/$B/ctl move 5 6 && [ "$(geo $B)" = "5 6 $g $(f $B h)" ]'
check "a place that is none"         'no w win/$A/ctl place 1 2 3 && r error | grep -q "win/1/ctl: place 1 2 3: place takes 4 numbers, not 3"'
check "tile"                         'w win/$B/ctl tile && [ $(f $B floating) = no ] && [ $(f $B w) -gt $((SW - 60)) ]'
check "several lines"                'w win/$B/ctl "float
place 700 10 400 300" && [ "$(geo $B)" = "700 10 400 300" ]'
check "fullscreen on and off"        'w win/$B/ctl fullscreen on && [ "$(geo $B) $(f $B fullscreen)" = "0 0 $SW $SH yes" ] && w win/$B/ctl fullscreen off && [ "$(geo $B)" = "700 10 400 300" ]'

# the focus, hiding, workspaces
check "focus"                        'w win/$A/ctl focus && [ "$(f $A focused) $(f $B focused)" = "yes no" ] && until_ "r events | tail -n 3 | grep -q \" focus $A\""'
check "hide"                         'w win/$A/ctl hide && [ "$(f $A hidden) $(f $A visible)" = "yes no" ] && [ $(f $B visible) = yes ]'
check "show: where it was"           'w win/$A/ctl show && [ "$(f $A hidden) $(f $A visible) $(f $A workspace) $(geo $A)" = "no yes \"1\" 60 70 610 310" ]'
check "hide and show at an edge"     'w win/$A/ctl place 0 0 600 $SH && w win/$A/ctl hide && [ "$(geo $A) $(f $A workspace)" = "0 0 600 $SH \"1\"" ] && w win/$A/ctl show && [ "$(geo $A)" = "0 0 600 $SH" ]'
check "move a hidden one"            'w win/$A/ctl hide && w win/$A/ctl move 60 70 && w win/$A/ctl show && [ "$(geo $A)" = "60 70 600 $SH" ]'
check "focus shows a hidden one"     'w win/$A/ctl hide && w win/$A/ctl focus && [ "$(f $A visible) $(f $A focused)" = "yes yes" ]'
check "workspace of a window"        'w win/$B/ctl workspace 3 && [ "$(f $B workspace) $(f $B visible)" = "\"3\" no" ] && r workspaces | grep -q "name=\"3\" .*windows=1 shown=no"'
check "go to a workspace"            'w workspaces 3 && [ "$(f $B visible) $(f $A visible)" = "yes no" ] && w workspaces 1'
check "one with a name"              'w win/$B/ctl workspace mail && [ "$(f $B workspace)" = "\"mail\"" ]'

# typing: A has the focus, B is covered or elsewhere
w win/$B/ctl workspace 1; w win/$A/ctl focus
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
w new 'foot -T mouse sh clicks.sh'; until_ '[ -n "$(id mouse)" ]'; M=$(id mouse); sleep 0.5
w win/$M/ctl place 100 100 640 480; w win/$A/ctl focus; sleep 0.3
check "click"                        'w win/$M/ctl click 200 100 && until_ "clicked 0" && [ $(f $M focused) = yes ]'
check "click right"                  'w win/$M/ctl click 300 200 right && until_ "clicked 2"'
wheel() { [ "$(grep -ao "\[<$1;" clicked | wc -l)" -ge $2 ]; }
check "scroll down, up"              'w win/$M/ctl scroll 300 200 3 && w win/$M/ctl scroll 300 200 -2 && until_ "wheel 65 3 && wheel 64 2"'
check "click outside: refused"       'no w win/$M/ctl click 640 1 && r error | grep -q "outside the window, which is 640 by 480"'

# pictures and the clipboard
size() { file "$1" | sed 's/.*data, \([0-9]*\) x \([0-9]*\),.*/\1 \2/'; }
check "a window's picture"           'r win/$M/picture.png >"$T/m.png" && [ "$(size "$T/m.png")" = "640 480" ]'
check "of a covered one"             'w win/$A/ctl place 0 0 $SW $SH && r win/$M/picture.png >"$T/m2.png" && cmp "$T/m.png" "$T/m2.png"'
check "of a hidden one"              'w win/$M/ctl hide; r win/$M/picture.png >"$T/m3.png"; [ "$(size "$T/m3.png")" = "640 480" ]; s=$?; w win/$M/ctl show; [ $s = 0 ]'
check "as a JPEG"                    'r win/$M/picture.jpg >"$T/m.jpg" && file "$T/m.jpg" | grep -q "JPEG.*640x480"'
check "the screen"                   'r screen.png >"$T/s.png" && [ "$(size "$T/s.png")" = "$SW $SH" ]'
check "clipboard: empty"             '[ -z "$(r clipboard)" ]'
check "clipboard: there and back"    'w clipboard "some téxt" && [ "$(r clipboard)" = "some téxt" ] && [ "$(wl-paste -n 2>/dev/null || WAYLAND_DISPLAY=$(socks | grep -vx $PD) wl-paste -n)" = "some téxt" ]'

# an X program
w new 'xterm -T xone -e bash --norc'; until_ '[ -n "$(id xone)" ]'; X=$(id xone)
w new 'xterm -T xtwo -e bash --norc'; until_ '[ -n "$(id xtwo)" ]'; Y=$(id xtwo); sleep 1
check "X: into another X window"     'w win/$Y/ctl focus && w win/$X/type "echo to-x >x1
" && until_ "grep -qx to-x x1" && [ $(f $Y focused) = yes ]'
check "X: from a Wayland one"        'w win/$A/ctl focus && w win/$X/type "echo X/2 >x2
" && until_ "grep -qx X/2 x2" && [ $(f $A focused) = yes ]'

check "close"                        'w win/$B/ctl close && until_ "[ -z \"\$(id two)\" ]" && until_ "r events | grep -q \" close $B\$\"" && no r win/$B/info'
check "ids aren't used again"        'w new "foot -T late sleep 60" && until_ "[ -n \"\$(id late)\" ]" && [ $(id late) -gt $Y ]'
kill $P2
check "Hyprland gone: so are we"     'until_ "no kill -0 $F" && [ ! -e /tmp/srv/wsys ]'
kill $P1
cp /tmp/r/hypr/*/hyprland.log "$T/" 2>/dev/null
echo "$pass passed, $fail failed"
[ $fail = 0 ]
