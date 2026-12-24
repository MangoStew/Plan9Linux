#!/bin/sh
# Step-23 test, headless: the XFCE desktop (gui/desktops/xfce/, gui/p9wm/wm/lua/xfwm.lua), with
# XFCE's own unmodified programs, a kitty and a Plan 9 window.
#   ./dev.sh ./build.sh && ./dev.sh test/step23-xfce.sh
# XFCE comes from Guix (gui/desktops/xfce/programs.scm). SHOTS=DIR keeps pictures.
cd "$(dirname "$0")/.." || exit 1
XFCE=$(guix shell -m gui/desktops/xfce/programs.scm -- sh -c 'echo $GUIX_ENVIRONMENT') || exit 1
T=$(mktemp -d "${TMPDIR:-/tmp}/p9wm.XXXXXX")
mkdir -p "$T/ns" "$T/srv" "$T/run" "$T/bin" "$T/home/Desktop"; chmod 700 "$T/run"
unset DISPLAY WAYLAND_DISPLAY DBUS_SESSION_BUS_ADDRESS GTK_THEME
export HOME=$T/home NAMESPACE=$T/ns P9SRV=$T/srv XDG_RUNTIME_DIR=$T/run
export XDG_CONFIG_HOME=$T/home/.config XDG_CACHE_HOME=$T/home/.cache XDG_DATA_HOME=$T/home/.local/share
export XDG_STATE_HOME=$T/home/.local/state
unset XDG_DATA_DIRS GIO_EXTRA_MODULES GUIX_GDK_PIXBUF_MODULE_FILES GUIX_GTK3_PATH
GUIX_PROFILE=$XFCE; . "$XFCE/etc/profile"; unset GUIX_PROFILE; export XDG_CONFIG_DIRS=$XFCE/etc/xdg
# never the session this runs in
for f in loginctl systemctl; do printf '#!/bin/sh\necho "$0 $*" >>%s/loginctl\n' "$T" >"$T/bin/$f"; chmod +x "$T/bin/$f"; done
export PATH="$T/bin:$PWD/bin:$PATH" SHELL=/bin/sh ENV= PS1='$ '
P=
trap 'kill $P 2>/dev/null; sleep 0.3; rm -rf "$T"' EXIT
export WAYLAND_DISPLAY=wayland-0
W="9p -a unix!$T/srv/wsys"
c() { p9msg "$*"; }
key() { c rune "$@"; }
info() { $W read win/$1/ctl; }
rect() { info $1 | awk '{print $1, $2, $3, $4}'; }
cur() { $W read ctl | awk '{print $5}'; }
nwin() { $W ls win | wc -l; }
last() { $W ls win | sort -n | tail -1; }
status() { p9msg -r status; }
click() { c mouse $1 $2 0; sleep 0.15; c mouse $1 $2 ${3:-1}; c mouse $1 $2 0; }
type() { for k in $(printf %s "$1" | od -An -v -tu1); do key $k; done; key 10; }
win() { status | tr ' ' '\n' | sed -n "s/^$1://p"; }	# its workspace, - minimized, + maximized
sum() { c dump $T/f.ppm; md5sum <$T/f.ppm; }
shot() { [ -z "$SHOTS" ] || c dump "$SHOTS/$1.ppm"; }
changed() { [ "$(sum)" != "$1" ]; }
still() { a=; for i in $(seq 40); do b=$(sum); [ "$a" = "$b" ] && return; a=$b; sleep 0.4; done; }
waitfor() { for i in $(seq ${2:-60}); do eval "$1" >/dev/null 2>&1 && return 0; sleep 0.1; done; return 1; }
pass=0 fail=0
check() { d=$1; shift; if out=$("$@" 2>&1); then pass=$((pass+1)); echo "PASS $d"; else fail=$((fail+1)); echo "FAIL $d: $out; $(status 2>&1)"; fi; }
ALT=4 CTL=2 SUPER=8 F=$((0xF000))

p9wm -b headless -gpu off -size 1280x800 -wl -x=false -init gui/desktops/xfce/init.lua 2>"$T/log" & P=$!
waitfor '[ -e $T/run/wayland-0 ]' 100
c new sleep 600
waitfor '[ "$(nwin)" -ge 1 ]'
N=$(last)
key $((F+10)) $ALT
check "the panel keeps its room" waitfor '[ "$(rect $N | cut -d" " -f2)" -gt 10 ]' 200
check "alt-f10 maximizes below it" test "$(rect $N | cut -d' ' -f1,3,4)" = "0 1280 800"
key $((F+10)) $ALT
check "and back"                 waitfor '[ "$(rect $N | cut -d" " -f1)" -gt 10 ]'
check "xfdesktop runs"           waitfor "grep -q xfdesktop $T/log" 100
pixel() { c dump $T/f.ppm; tail -c +$((17+3*($2*1280+$1))) $T/f.ppm | head -c 3 | od -An -tx1; }
check "with its wallpaper"       waitfor '[ "$(pixel 100 600)" != " 2f 34 3f" ]' 100
still; shot desktop

echo "--- taskbar and pager"
click 200 12
check "the taskbar minimizes"    waitfor '[ "$(win $N)" = 1- ]'
click 200 12
check "and brings back"          waitfor '[ "$(win $N)" = 1 ]'
click 1090 12
check "the pager goes to 2"      waitfor '[ "$(status | cut -c1-2)" = 2/ ]'
check "windows stay on 1"        test "$(info $N | awk '{print $6}')" = hidden
key $((F+1)) $CTL
check "ctl-f1 goes back"         waitfor '[ "$(status | cut -c1-2)" = 1/ ]'

echo "--- a program with its own title bar"
kitty --config NONE -o remember_window_size=no -o initial_window_width=80c -o initial_window_height=24c -o confirm_os_window_close=0 2>/dev/null &
waitfor '[ "$(nwin)" = 2 ]'; G=$(last); sleep 1
set -- $(rect $G); w=$(($3-$1)) h=$(($4-$2)) x=$1 y=$2
check "kitty chose its size"     test $w -ge 400 -a $h -ge 300 -a $w -lt 1200
check "in the middle"            test $((x+w/2)) -ge 638 -a $((x+w/2)) -le 642
type "echo hi >$T/typed"
check "typing reaches it"        waitfor "[ -s $T/typed ]"
shot titlebar
click $((x+w-39)) $((y+16))
check "its button maximizes"     waitfor '[ "$(win $G)" = 1+ ]'
click $((1280-39)) 43
check "and restores"             waitfor '[ "$(rect $G)" = "'"$x $y $((x+w)) $((y+h))"'" ]'
c mouse $((x+100)) $((y+200)) 0; sleep 0.2	# kitty takes its title for dragged until the pointer leaves it
click $((x+w-63)) $((y+16))
check "its button minimizes"     waitfor '[ "$(win $G)" = 1- ]'
key 9 $ALT; click 400 12
check "the taskbar shows it"     waitfor '[ "$(win $G)" = 1 ]'
sleep 0.6	# or it is a double click
c mouse $((x+60)) $((y+16)) 0; c mouse $((x+60)) $((y+16)) 1; sleep 0.3
c mouse $((x+90)) $((y+56)) 1; sleep 0.1; c mouse $((x+160)) $((y+76)) 1; sleep 0.1; c mouse $((x+160)) $((y+76)) 0
check "dragging its title moves it" waitfor '[ "$(rect $G | cut -d" " -f1)" -gt '"$((x+20))"' ]'
key 9 $ALT
check "alt-tab"                  waitfor '[ "$(cur)" = $N ]'
key $((F+9)) $ALT; waitfor '[ "$(win $N)" = 1- ]'; b=$(status)
c reload; sleep 0.5
check "a reload forgets nothing" test "$(status)" = "$b"
check "nor starts XFCE again"    test "$(pgrep -s 0 -c -x xfce4-session)" = 1
shot kitty
key $((F+4)) $ALT
check "alt-f4 closes"            waitfor '[ "$(nwin)" = 1 ]'

echo "--- menus"
still; b=$(sum)
click 700 400 4
check "the desktop has a menu"   waitfor 'changed $b' 30
still; shot menu; key 27; sleep 0.5
click 60 12; sleep 0.7
check "the panel has a menu"     changed "$b"
shot apps; key 27

echo "--- log out"
export DBUS_SESSION_BUS_ADDRESS="$(tr '\0' '\n' </proc/$(pgrep -s 0 -x xfce4-panel | head -1)/environ | sed -n 's/^DBUS_SESSION_BUS_ADDRESS=//p')"
check "XFCE's lock is p9wm's"    test "$(xfconf-query -c xfce4-session -p /general/LockCommand)" = "p9msg lock"
xfce4-session-logout --logout --fast
check "logging out ends p9wm"    waitfor '! kill -0 $P' 100
check "without loginctl"         sh -c "! grep loginctl $T/loginctl"
echo "$pass passed, $fail failed"
[ $fail = 0 ] || tail -30 "$T/log"
[ $fail = 0 ]
