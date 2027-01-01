#!/bin/sh
# Step-39 test, headless: warren's panels (p9ui :notes, :quick, :calendar, :clip,
# :switch, :shot, :settings), alt-tab, and the files that they show.
#   ./dev.sh ./build.sh && ./dev.sh test/step39-panels.sh
# BUS=own: with p9session as the D-Bus bus, and no dbus-daemon.
cd "$(dirname "$0")/.." || exit 1
for i in dbus-daemon go; do command -v $i >/dev/null || { echo "SKIP: no $i"; exit 0; }; done
T=$(mktemp -d "${TMPDIR:-/tmp}/p9wm.XXXXXX")
mkdir -p "$T/ns" "$T/srv" "$T/cfg/p9wm/settings" "$T/run" "$T/home"
chmod 700 "$T/run"
unset DISPLAY WAYLAND_DISPLAY
export NAMESPACE=$T/ns P9SRV=$T/srv P9WM_SESSION=$T/srv XDG_CONFIG_HOME=$T/cfg XDG_CACHE_HOME=$T/cache XDG_RUNTIME_DIR=$T/run
export DBUS_SESSION_BUS_ADDRESS=unix:path=$T/bus DBUS_SYSTEM_BUS_ADDRESS=unix:path=$T/nobus	# not the real ones
export PULSE_SERVER=unix:$T/none PIPEWIRE_REMOTE=none
P= PIDS=
trap 'kill $P $PIDS 2>/dev/null; rm -rf "$T"' EXIT
go test -c -o "$T/player" ./gui/session/p9session || exit 1
export HOME=$T/home PATH="$PWD/bin:$PATH"
W="9p -a unix!$T/srv/wsys"
pass=0 fail=0
t() { eval "$1"; }
waitfor() { for i in $(seq 100); do eval "$1" >/dev/null 2>&1 && return 0; sleep 0.05; done; return 1; }
check() { d=$1; shift; if out=$("$@" 2>&1); then pass=$((pass+1)); echo "PASS $d"; else fail=$((fail+1)); echo "FAIL $d: $out"; fi; }
c() { p9msg "$@"; }
has() { waitfor "p9msg -r $1 | grep -qF '$2'" || { p9msg -r $1; return 1; }; }
hasnt() { waitfor "! p9msg -r $1 | grep -qF '$2'" || { p9msg -r $1; return 1; }; }
said() { waitfor "grep -qxF '$1' $T/ev" || { tail -n 5 $T/ev; return 1; }; }
# the picture that has these words, and its number
drawn() { for i in $($W ls ui | tr ' ' '\n' | grep '^[0-9]'); do p9msg -r ui/$i/draw 2>/dev/null | grep -qF "$1" && echo $i && return 0; done; return 1; }
there() { waitfor "drawn '$1'" || { echo "nothing says $1"; return 1; }; }
gone() { waitfor "! drawn '$1'" || { echo "$1 is still there"; return 1; }; }
cur() { waitfor "[ \"\$(p9msg -r ctl | awk '{ print \$5 }')\" = $1 ]" || { c -r ctl; return 1; }; }
png() { od -An -tu1 -j16 -N8 "$1" | awk '{ print $3 * 256 + $4, $7 * 256 + $8 }'; }

printf '#!/bin/sh\nread -r p; [ "$p" = pw ]\n' >$T/auth; chmod +x $T/auth
cat >"$T/init.lua" <<'X'
warren = require "warren"
warren.wallpaper, warren.lock = false, false
warren.keys() warren.start()
X
printf 'mouse natural 1\n' >$T/cfg/p9wm/settings/input
printf 'screen 1.25\n' >$T/cfg/p9wm/settings/scale
printf 'screen 99999999999999999999 0\n' >$T/cfg/p9wm/settings/arrange	# nobody can read that
export TMPDIR="$T/a b"; mkdir -p "$T/a b" $T/a; echo mine >$T/a/file
echo "<busconfig><type>session</type><listen>$DBUS_SESSION_BUS_ADDRESS</listen><auth>EXTERNAL</auth><policy context=\"default\"><allow send_destination=\"*\" eavesdrop=\"true\"/><allow eavesdrop=\"true\"/><allow own=\"*\"/></policy></busconfig>" >"$T/bus.conf"
if [ "$BUS" = own ]; then	# p9session is the bus
	export DBUS_SESSION_BUS_ADDRESS=unix:path=$T/run/bus
	sed -i "s/^warren.keys/warren.bus = true; &/" "$T/init.lua"
else
	dbus-daemon --config-file="$T/bus.conf" --nofork 2>"$T/bus.log" & PIDS="$PIDS $!"
fi
p9wm -b headless -gpu off -size 1200x800 -wl -auth $T/auth -init "$T/init.lua" -term 'sleep 600' 2>"$T/log" & P=$!
waitfor 'p9msg -r clip/list && p9msg -r notify/state && p9msg -r media/state' || { cat $T/log; exit 1; }
c -f event >$T/ev & PIDS="$PIDS $!"
P9_FAKE_PLAYER=1 "$T/player" -test.run TestBePlayer >$T/heard 2>&1 & PIDS="$PIDS $!"

check "what :settings kept holds from the start" t "has input 'mouse natural 1' && has scale 'screen 1.25'"
check "nonsense there: a window manager all the same" t "waitfor 'grep -q \"settings: \" $T/log' && has status workspace"
c -w scale "screen 1"
cat >$T/w.lua <<'X'
local w = window{ title = arg[1], size = { 300, 200 }, color = arg[2] }
X
n=0; for i in "red ff0000" "green 00ff00" "blue 0000ff"; do
	n=$((n+1)); [ $n = 3 ] && c do view 2
	p9ui $T/w.lua $i & PIDS="$PIDS $!"
	name=${i% *}; waitfor "$W ls win | tr ' ' '\n' | while read w; do [ \"\$(p9msg -r win/\$w/label)\" = $name ] && echo \$w; done | grep ."
	for w in $($W ls win | tr ' ' '\n'); do [ "$(c -r win/$w/label)" = $name ] && eval $name=$w; done
	cur $(eval echo \$$name)
done

# alt is 4, super 8; a tap, then what lets go of alt
check "alt-tab: the window before, on another workspace" t "c rune 9 4 && c modup && cur $green && has status '\"workspace\":1'"
check "and back: it is over when alt is let go" t "said released && c rune 9 4 && c modup && cur $blue"
check "without the picture, if it is short" t "sleep 0.4; ! drawn ' green'"
check "held: the windows are shown" t "c rune 9 4 && there '\"green\"' && there '\"red\"' && cur $blue"
check "small pictures of them" waitfor "p9msg -r ui/\$(drawn '\"green\"')/draw | grep -c '^image' | grep -qx 3"
check "again: the next, and it goes" t "c rune 9 4 && c modup && cur $red && gone '\"green\"'"
check "locked while alt is held: it is over" t "c rune 9 4 && there '\"green\"' && c lock && c key pw && c rune 10 && waitfor '[ \$(c -r locked) = 0 ]' && gone '\"green\"'"
check "back, with shift" t "c rune 9 5 && c modup && cur $green"
c rune 0x6F 8	# super-o
check "all windows, by a key" there 'type a name'
check "letters look for one" t "c key bl && there '\"bl\"' && ! drawn '\"red\"' && c rune 10 && cur $blue && gone 'type a name'"

check "their pictures are gone, and nothing else" t "waitfor '[ -z \"\$(ls \"$T/a b\")\" ]' && [ \$(cat $T/a/file) = mine ]"

c -w notify/send "$(printf 'Hello\nthere')"
check "the bell counts" there ' "1" '
c rune 0x6E 8
check "the list of notifications, by a key" t "there '\"Notifications\"' && there '\"there\"' && has notify/state '\"unread\":0'"
check "the key again: it goes" t "c rune 0x6E 8 && gone '\"Notifications\"'"
check "and the bar's click opens it" t "sleep 0.4; c do on screen notes && there '\"Notifications\"'"
check "another panel takes its place" t "c do calendar && there \"\$(date +%Y)\\\"\" && gone '\"Notifications\"'"
check "escape" t "c rune 27 && gone \"\$(date +%Y)\\\"\""
check "do not disturb, by the bell's button 3" t "c do quiet && has notify/state '\"quiet\":true' && c do quiet && has notify/state '\"quiet\":false'"

c -w snarf 'copied one'; waitfor "p9msg -r clip/list | grep -q one"; c -w snarf 'copied two'
check "what was copied" t "has clip/list 'copied two' && has clip/list 'copied one'"
c rune 0x76 8; there '"copied one"'
CL=$(drawn '"copied one"'); set -- $($W read ui/$CL/draw | awk '/^click/ { print $2 + $4/2, $3 + $5/2 }' | tail -n 1)
# the panel is in the middle of 1200 800, 520 by 410
x=$(awk "BEGIN { print int(340 + $1) }") y=$(awk "BEGIN { print int(195 + $2) }")
c mouse $x $y 0; c mouse $x $y 4; c mouse $x $y 0
check "button 3: a menu" there '"Forget all"'
c rune 27; c rune 27; gone 'Copied before'
check "is in a list, and return has it again" t "c rune 0x76 8 && there '\"copied one\"' && c key one && gone '\"copied two\"' && c rune 10 && has snarf 'copied one' && gone 'Copied before'"

check "the song in the bar" there '"A <song>"'
check "the media keys" t "c rune 0xF022 && c rune 0xF021 && waitfor 'grep -q PlayPause $T/heard && grep -q Next $T/heard'"
check "the song in :quick" t "c rune 0x61 8 && there '\"One, Two\"'"
check "stay awake" t "c -w session/ctl awake 1 && has session/power 'awake 1' && c -w session/ctl awake 0"
c rune 27; gone '"One, Two"'

p9ui :shot screen -quiet -file $T/all.png
check "a picture of the screen" t "[ \"\$(png $T/all.png)\" = '1200 800' ]"
c -w win/$blue/ctl 'resize 100 100 408 308'
check "two at the same moment: two files" t "p9ui :shot screen -quiet & p9ui :shot screen -quiet & sleep 0.1; waitfor '[ \$(ls $T/home/Pictures/Screenshots/*.png | wc -l) = 2 ]' && ! ls $T/home/Pictures/Screenshots | grep part && rm $T/home/Pictures/Screenshots/*.png"
p9ui :shot window -quiet -file $T/win.png
check "of the window" t "[ \"\$(png $T/win.png)\" = '308 208' ]"
c rune 0xF010	# print
there 'Mark a part'; sleep 0.3
c rune 0xF010	# again: the first goes
overlays() { for i in $($W ls ui | tr ' ' '\n' | grep '^[0-9]'); do p9msg -r ui/$i/draw | grep -F 'Mark a part'; done 2>/dev/null | wc -l; }
check "print twice: one that asks" t "sleep 0.7; [ \$(overlays) = 1 ]"
c mouse 150 150 0; c mouse 150 150 1; c mouse 200 180 1; c mouse 250 230 1; c mouse 250 230 0
check "of a part, by the key and the mouse" t "waitfor 'ls $T/home/Pictures/Screenshots/*.png' && [ \"\$(png $T/home/Pictures/Screenshots/*.png)\" = '100 80' ] && has notify/log Screenshot"

c rune 0x69 8
check "the settings, by a key" there '"Colours"'
S=$(for w in $($W ls win | tr ' ' '\n'); do [ "$(c -r win/$w/label)" = Settings ] && echo $w; done)
check "float" cur $S
clickon() { # the place that is called $2, in the picture that says $1
	set -- $(c -r ui/$(drawn "$1")/draw | awk -v n="\"$2\"" '/^click/ && $NF == n { print $2 + $4/2, $3 + $5/2 }') $(c -r win/$S/ctl)
	x=$(awk "BEGIN { print int($1 + $3 + 2) }") y=$(awk "BEGIN { print int($2 + $4 + 2) }")
	c mouse $x $y 0; c mouse $x $y 1; c mouse $x $y 0
}
clickon '"Colours"' k7
check "another colour, kept, and the bar has it" t "has settings/colors accent=5891d5 && waitfor 'grep -q 5891d5 $T/cfg/p9wm/settings/colors' && waitfor 'grep -q P5891d5 $T/ev'"
c -w settings/colors reset; sleep 0.1
clickon '"Colours"' k4
check "the mouse's page" there '"Speed of the pointer"'
clickon '"Speed of the pointer"' k8	# the first slider
check "a speed is a number" t "sleep 0.3; there '\"Speed of the pointer\"' && ! c -r ui/\$(drawn '\"Speed of the pointer\"')/draw | grep -q string="
clickon '"Colours"' k3
check "the monitors" there '"Size of things"'
clickon '"Colours"' k7; clickon '"Colours"' k8
check "things larger, and kept" t "waitfor 'grep -q \"^screen \" $T/cfg/p9wm/settings/scale' && ! has scale 'screen 1 ' || cat $T/cfg/p9wm/settings/scale"
c reload
check "a reload has it still" t "has scale \"\$(cat $T/cfg/p9wm/settings/scale)\""

c -w win/$blue/label "$red 0"; c -w win/$blue/ctl current; cur $blue
c reload; sleep 0.5; c -w win/$red/ctl delete; sleep 0.3
check "a title like our own notes: a reload goes well" t "c do view 1 && has status '\"workspace\":1' && c do view 2 && has status '\"workspace\":2'"
check "the core's screen off and on" t "c screen off && said 'screen off' && c screen on && said 'screen on'"
check "touched: once, at the next input" t "c touch && c mouse 5 5 0 && said touched"
check "no script had an error" t "! grep -i 'exit status\|: on \|timer:\|stack' $T/log"

echo "$pass passed, $fail failed"
[ $fail = 0 ]
