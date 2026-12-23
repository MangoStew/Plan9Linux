#!/bin/sh
# Step-17 test, headless: X programs under -wl, through xwayland-satellite,
# and a window's text and cons.
#   ./dev.sh ./build.sh
#   XBIN=$(guix build xwayland-satellite xorg-server-xwayland xterm xdotool xclip | sed 's,$,/bin,' | paste -sd:)
#   XBIN=$XBIN ./dev.sh test/step17-x.sh
cd "$(dirname "$0")/.." || exit 1
T=$(mktemp -d "${TMPDIR:-/tmp}/p9x.XXXXXX")
mkdir -p "$T/ns" "$T/srv" "$T/cfg" "$T/run" "$T/home"
chmod 700 "$T/run"
unset WAYLAND_DISPLAY DISPLAY
export NAMESPACE=$T/ns P9SRV=$T/srv XDG_CONFIG_HOME=$T/cfg XDG_RUNTIME_DIR=$T/run T HOME=$T/home
export ENV= PS1='$ ' SHELL=/bin/sh PATH="$PWD/bin:$PATH${XBIN:+:$XBIN}"
P=
trap 'kill $P 2>/dev/null; wait $P 2>/dev/null; pkill -f "$T/ns/p9wm" ; rm -rf "$T"' EXIT
W="9p -a unix!$T/srv/wsys"
c() { echo "$*" | $W write ctl; }
wins() { echo $($W ls win); }
sum() { c dump $T/f.ppm; md5sum <$T/f.ppm; }
label() { $W read win/$1/label; }
typ() { c key "$*"; c rune 0xA; }
waitfor() { for i in $(seq 100); do eval "$1" >/dev/null 2>&1 && return 0; sleep 0.1; done; return 1; }
pass=0 fail=0
check() { d=$1; shift; if out=$("$@" 2>&1); then pass=$((pass+1)); echo "PASS $d"; else fail=$((fail+1)); echo "FAIL $d: $out"; fi; }
t() { eval "$1"; }

start() { p9wm -b headless -size 1024x768 -wl -term 'sleep 600' "$@" 2>"$T/log" & P=$!; waitfor '[ -S "$T/srv/wsys" ]'; }
stop() { kill $P; wait $P 2>/dev/null; rm -f "$T/srv/wsys"; }

# ---- text and cons, in a 9term
start
for i in 1 2 3; do	# 9term sometimes dies at startup (doc/HACKING.org, Pitfalls)
	c new "sh -c 'printf \"\$DISPLAY\" >\$T/display; exec 9term sh'"
	sleep 1; [ -n "$(wins)" ] && break
done
waitfor '[ -n "$(wins)" ]' || { echo 'FAIL no first window'; cat "$T/log"; exit 1; }
w=$(wins)
typ 'echo $((6*7))marks'
check "text: a 9term's"            waitfor "$W read win/$w/text | grep -qx 42marks"
printf 'from outside\n' | $W write win/$w/cons
check "cons: a write is seen"      waitfor "$W read win/$w/text | grep -q 'from outside'"
typ 'echo still'
check "cons: typing goes on"       waitfor "$W read win/$w/text | grep -qx still"
n=$(9p -a unix!$T/srv/wsyswin ls / >/dev/null 2>&1; c new -r 0 0 100 100 sleep 600; sleep 0.3; wins | tr ' ' '\n' | grep -vx $w | tail -1)
check "text: none in another"      t '[ -n "$n" ] && ! $W read win/$n/text 2>/dev/null && ! echo x | $W write win/$n/cons 2>/dev/null'
echo delete | $W write win/$n/ctl; waitfor '[ "$(wins)" = $w ]'
if ! command -v xwayland-satellite >/dev/null || ! command -v Xwayland >/dev/null; then
	check "without Xwayland: no DISPLAY" t '[ ! -s "$T/display" ] && grep -q "no X programs" "$T/log"'
	echo "SKIP X: set XBIN"; echo "$pass passed, $fail failed"; [ $fail = 0 ]; exit
fi

# ---- X
D=$(cat "$T/display"); N=${D#:}
check "DISPLAY is set"             t '[ -S /tmp/.X11-unix/X$N ] && [ -e /tmp/.X$N-lock ]'
check "no X server before it's used" t '! pgrep -P $P -f xwayland-satellite'
s0=$(sum)
export DISPLAY=$D
xterm -T 'an X program' -e sh 2>"$T/xerr" & X=$!
check "xterm: a window"            waitfor '[ $(wins | wc -w) = 2 ]'
x=$(wins | tr ' ' '\n' | grep -vx $w | tail -1)
check "xterm: its label"           waitfor '[ "$(label $x)" = "p9wl an X program" ]'
check "xterm: drawn"               waitfor '[ "$(sum)" != "$s0" ]'
echo current | $W write win/$x/ctl; sleep 0.5
typ 'echo "aB|~\$" >$T/typed; stty size >$T/size'
check "xterm: typing"              waitfor 'grep -qxF "aB|~\$" "$T/typed"'
check "xterm: fills its tile"      t 'set -- $($W read win/$x/ctl) && read r k <"$T/size" && [ $r -gt 20 ] && [ $k -gt 60 ]'
printf 'from plan 9' | $W write snarf
check "snarf to X"                 waitfor '[ "$(timeout 2 xclip -o -selection clipboard)" = "from plan 9" ]'
printf 'from X' | xclip -i -selection clipboard 2>/dev/null
check "X to snarf"                 waitfor '[ "$($W read snarf)" = "from X" ]'
xterm -T second -e 'sleep 100' 2>/dev/null &
check "a second one"               waitfor '[ $(wins | wc -w) = 3 ]'
echo delete | $W write win/$x/ctl
check "closed by the window system" waitfor '! kill -0 $X'
pkill -P $P -f xwayland-satellite
check "X server killed: its windows go" waitfor '[ $(wins | wc -w) = 1 ]'
xterm -T again -e 'sleep 100' 2>/dev/null &
check "and it starts again"        waitfor '[ $(wins | wc -w) = 2 ]'
stop
check "nothing left behind"        waitfor '! [ -e /tmp/.X11-unix/X$N ] && ! [ -e /tmp/.X$N-lock ] && ! pgrep -f "xwayland-satellite :$N "'
rm -f "$T/display"; start -x=false; c new "sh -c 'printf \"\$DISPLAY\" >\$T/display; echo >\$T/up; exec sleep 100'"
check "-x=false: none"             t 'waitfor "[ -e $T/up ]" && [ ! -s "$T/display" ]'
[ $fail = 0 ] || { echo "---"; tail -30 "$T/log"; cat "$T/xerr"; }
echo "$pass passed, $fail failed"
[ $fail = 0 ]
