#!/bin/sh
# Step-40 test, headless: which file? p9ui :choose, /wm/choose, and the portals
# that browsers ask by D-Bus (gui/session/p9session/{choose,portal}.go).
#   ./dev.sh ./build.sh && ./dev.sh test/step40-choose.sh
# BUS=own: with p9session as the D-Bus bus, and no dbus-daemon.
cd "$(dirname "$0")/.." || exit 1
for i in dbus-daemon go; do command -v $i >/dev/null || { echo "SKIP: no $i"; exit 0; }; done
T=$(mktemp -d "${TMPDIR:-/tmp}/p9wm.XXXXXX")
mkdir -p "$T/ns" "$T/srv" "$T/cfg" "$T/run" "$T/home/Downloads" "$T/home/it's a folder" "$T/tmp"
chmod 700 "$T/run"
unset DISPLAY WAYLAND_DISPLAY
export NAMESPACE=$T/ns P9SRV=$T/srv P9WM_SESSION=$T/srv XDG_CONFIG_HOME=$T/cfg XDG_CACHE_HOME=$T/cache XDG_RUNTIME_DIR=$T/run
export DBUS_SESSION_BUS_ADDRESS=unix:path=$T/bus DBUS_SYSTEM_BUS_ADDRESS=unix:path=$T/nobus	# not the real ones
export PULSE_SERVER=unix:$T/none PIPEWIRE_REMOTE=none
P= PIDS=
trap 'kill $P $PIDS 2>/dev/null; rm -rf "$T"' EXIT
go test -c -o "$T/asker" ./gui/session/p9session || exit 1
export HOME=$T/home PATH="$PWD/bin:$PATH" TMPDIR=$T/tmp
W="9p -a unix!$T/srv/wsys"
pass=0 fail=0
t() { eval "$1"; }
waitfor() { for i in $(seq 100); do eval "$1" >/dev/null 2>&1 && return 0; sleep 0.05; done; return 1; }
check() { d=$1; shift; if out=$("$@" 2>&1); then pass=$((pass+1)); echo "PASS $d"; else fail=$((fail+1)); echo "FAIL $d: $out"; fi; }
c() { p9msg "$@"; }
drawn() { for i in $($W ls ui | tr ' ' '\n' | grep '^[0-9]'); do p9msg -r ui/$i/draw 2>/dev/null | grep -qF "$1" && echo $i && return 0; done; return 1; }
there() { waitfor "drawn '$1'" || { echo "nothing says $1"; return 1; }; }
gone() { waitfor "! drawn '$1'" || { echo "$1 is still there"; return 1; }; }
cur() { waitfor "[ \"\$(c -r win/\$(c -r ctl | awk '{ print \$5 }')/label)\" = '$1' ]" || { c -r ctl; return 1; }; }
# what it was told: $1 a file, $2 the line
is() { waitfor "grep -qxF -- \"$2\" $T/$1" || { cat $T/$1; return 1; }; }
choose() { f=$1; shift; (p9ui :choose "$@" >$T/$f 2>&1; echo "end $?" >>$T/$f) & PIDS="$PIDS $!"; }
asks() { (P9_FAKE_ASKER=$1 "$T/asker" -test.run TestBeAsker >$T/$1 2>&1; echo end >>$T/$1) & PIDS="$PIDS $!"; }
# a click on what has that name in the picture that says $1: the place under the words $2
clickon() {
	set -- $(c -r ui/$(drawn "$1")/draw | awk -v w="$2" 'index($0, "text ") == 1 && index($0, "\"" w "\"") { print $2 + 4, $3; exit }') $(c -r win/$(c -r ctl | awk '{ print $5 }')/ctl)
	x=$(awk "BEGIN { print int($1 + $3 + 2) }") y=$(awk "BEGIN { print int($2 + $4 + 2) }")
	c mouse $x $y 0; c mouse $x $y 1 $3; c mouse $x $y 0
}
echo x >"$HOME/b.png"; echo x >"$HOME/a.png"; echo x >"$HOME/C.PNG"; echo x >"$HOME/notes.txt"; echo x >"$HOME/.hid"; echo x >"$HOME/it's a folder/in it"
printf 'odd\nname' | { read -r a; echo x >"$HOME/$a
name"; }

cat >"$T/init.lua" <<'X2'
warren = require "warren"
warren.wallpaper, warren.lock = false, false
warren.keys() warren.start()
X2
echo "<busconfig><type>session</type><listen>$DBUS_SESSION_BUS_ADDRESS</listen><auth>EXTERNAL</auth><policy context=\"default\"><allow send_destination=\"*\" eavesdrop=\"true\"/><allow eavesdrop=\"true\"/><allow own=\"*\"/></policy></busconfig>" >"$T/bus.conf"
if [ "$BUS" = own ]; then	# p9session is the bus
	export DBUS_SESSION_BUS_ADDRESS=unix:path=$T/run/bus
	sed -i "s/^warren.keys/warren.bus = true; &/" "$T/init.lua"
else
	dbus-daemon --config-file="$T/bus.conf" --nofork 2>"$T/bus.log" & PIDS="$PIDS $!"
fi
p9wm -b headless -gpu off -size 1200x800 -init "$T/init.lua" -term 'sleep 600' 2>"$T/log" & P=$!
waitfor "$W ls choose && p9msg -r settings/colors && drawn screen" || waitfor "$W ls choose" || { cat $T/log; exit 1; }

choose a "$HOME"
check "a window, with what is there" t "there '\"a.png\"' && there '\"notes.txt\"' && there '\"Downloads\"' && ! drawn '.hid' && ! drawn odd && cur 'Open a file'"
check "letters look for one, return takes it" t "c key not && c rune 10 && is a $HOME/notes.txt && is a 'end 0' && gone '\"a.png\"'"
choose b -many -filter '*.png' "$HOME"
check "only pictures, whatever the case" t "there '\"C.PNG\"' && there '\"b.png\"' && ! drawn notes.txt"
check "more than one" t "cur 'Open a file' && c key a. && c rune 0xF800 1 && c rune 10 && is b $HOME/a.png && is b $HOME/b.png && is b 'end 0'"
choose d "$HOME"; there '"a.png"'; cur 'Open a file'
check "into a folder, and up" t "c key it && c rune 10 && there '\"in it\"' && c rune 8 && there '\"a.png\"'"
check "escape: none" t "c rune 27 && is d 'end 1'"
choose e; cur 'Open a file'
check "a path, typed" t "there '\"Everything\"' && c key '~/it' && c key \"'s a folder/../b.png\" && c rune 10 && is e $HOME/b.png"
choose f -folder "$HOME"; cur 'Choose a folder'
check "a folder" t "there '\"Downloads\"' && c key do && c rune 10 && is f $HOME/Downloads"
check "no such folder, no such option" t "! p9ui :choose -what; p9ui :choose 999; [ \$? = 1 ]"

asks save
check "a program asks where to save, by D-Bus" t "there '\"new.txt\"' && cur 'Keep it' && grep -c . $T/log"
check "another name, the ending stays" t "c key other && c rune 10 && is save 'save 0 map[choices:@a(ss) [] uris:[\\\"file://$HOME/other.txt\\\"]]'"
asks save; there '"new.txt"'; cur 'Keep it'
check "one that is there: it asks" t "c rune 1 2; c rune 0x61 2; c key b.png && c rune 10 && there '\"Replace b.png?\"' && c rune 27 && gone Replace && ! grep -q '^save' $T/save"
check "and takes it" t "cur 'Keep it' && c rune 10 && there '\"Replace b.png?\"' && sleep 0.2 && c rune 10 && is save 'save 0 map[choices:@a(ss) [] uris:[\\\"file://$HOME/b.png\\\"]]'"
asks open
check "which to open: its filters" t "there '\"Pictures\"' && cur 'Send a picture' && there '\"a.png\"' && ! drawn notes.txt"
clickon '"a.png"' "b.png"; clickon '"a.png"' Open
check "with the mouse" t "waitfor 'grep -q \"^open 0 .*current_filter.*Pictures.*b.png\" $T/open' || { cat $T/open; false; }"
asks leave
check "a program that ends takes its window along" t "there '\"Send a picture\"' || cur 'Send a picture'; is leave end && gone '\"a.png\"' && [ -z \"\$($W ls choose | grep '^[0-9]')\" ]"
asks looks
check "dark or light" t "waitfor 'grep \"looks @u 1\" $T/looks' || { cat $T/looks; false; }"
asks shot; there 'Mark a part'; sleep 0.3; c rune 10
check "a picture of the screen" t "waitfor 'grep \"shot 0 .*uri:.*screenshot.png\" $T/shot' && ls $T/tmp/p9shot*/screenshot.png"
asks shot; there 'Mark a part'; sleep 0.3; c rune 27
check "which the user doesn't give" t "waitfor 'grep \"shot 1\" $T/shot' || { cat $T/shot; false; }"
check "no script had an error" t "! grep -i 'exit status\|: on \|timer:\|stack\|portal:\|choose:' $T/log"

echo "$pass passed, $fail failed"
[ $fail = 0 ]
