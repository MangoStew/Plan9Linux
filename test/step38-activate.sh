#!/bin/sh
# Step-38 test, headless: a Wayland program's window comes to the front when
# the user clicked its notification, and not whenever it likes (test/acttest.c).
#   ./dev.sh ./build.sh && ./dev.sh test/step38-activate.sh
cd "$(dirname "$0")/.." || exit 1
. ./cc.sh
for i in dbus-daemon dbus-monitor notify-send; do command -v $i >/dev/null || { echo "SKIP: no $i"; exit 0; }; done
T=$(mktemp -d "${TMPDIR:-/tmp}/p9wm.XXXXXX")
mkdir -p "$T/ns" "$T/srv" "$T/cfg" "$T/run" "$T/bin"
chmod 700 "$T/run"
unset WAYLAND_DISPLAY DISPLAY P9WM_SESSION
export NAMESPACE=$T/ns P9SRV=$T/srv XDG_CONFIG_HOME=$T/cfg XDG_RUNTIME_DIR=$T/run PATH="$T/bin:$PWD/bin:$PATH"
export DBUS_SESSION_BUS_ADDRESS="unix:path=$T/bus"
P= PIDS=
trap 'kill $P $PIDS 2>/dev/null; rm -rf "$T"' EXIT
W="9p -a unix!$T/srv/wsys"
pass=0 fail=0
t() { eval "$1"; }
waitfor() { for i in $(seq 60); do eval "$1" >/dev/null 2>&1 && return 0; sleep 0.05; done; return 1; }
check() { d=$1; shift; if out=$("$@" 2>&1); then pass=$((pass+1)); echo "PASS $d"; else fail=$((fail+1)); echo "FAIL $d: $out"; fi; }
status() { waitfor "p9msg -r status | grep -qF '$1'" || { p9msg -r status; return 1; }; }
say() { n=$(wc -l <$T/$1.out); echo "$2" 1<>"$T/$1.in"; waitfor "[ \$(wc -l <$T/$1.out) -gt $n ]"; }	# say NAME LINE
stays() { sleep 0.2; status "$1"; }

wp=$($PKG_CONFIG --variable=pkgdatadir wayland-protocols)
for i in "xdg $wp/stable/xdg-shell/xdg-shell.xml" "act $wp/staging/xdg-activation/xdg-activation-v1.xml"; do
	wayland-scanner client-header ${i#* } $T/${i% *}.h
	wayland-scanner private-code ${i#* } $T/${i% *}.c
done
$CC -O1 -w -I$T -o $T/bin/acttest test/acttest.c $T/xdg.c $T/act.c $($PKG_CONFIG --cflags --libs wayland-client) || exit 1
cat >"$T/init.lua" <<'X'
warren = require "warren"
warren.bar, warren.wallpaper, warren.lock, warren.notify = false, false, false, false
warren.keys() warren.start()
X
echo "<busconfig><type>session</type><listen>$DBUS_SESSION_BUS_ADDRESS</listen><auth>EXTERNAL</auth><policy context=\"default\"><allow send_destination=\"*\" eavesdrop=\"true\"/><allow eavesdrop=\"true\"/><allow own=\"*\"/></policy></busconfig>" >"$T/bus.conf"
dbus-daemon --config-file="$T/bus.conf" --nofork 2>"$T/bus.log" & PIDS="$PIDS $!"

p9wm -b headless -gpu off -size 800x600 -wl -init "$T/init.lua" -term 'sleep 600' 2>"$T/log" & P=$!
waitfor "grep -q 'Wayland display wayland-' $T/log"
export WAYLAND_DISPLAY=$(sed -n 's/.*Wayland display \(wayland-[0-9]*\).*/\1/p' $T/log | head -1)
p9session -only notify,dbus 2>"$T/n.log" & PIDS="$PIDS $!"
waitfor 'p9msg -r notify/log'
dbus-monitor --session "interface='org.freedesktop.Notifications'" >"$T/mon" 2>&1 & PIDS="$PIDS $!"
for i in a b; do
	mkfifo "$T/$i.in"
	acttest $i <>"$T/$i.in" >"$T/$i.out" 2>&1 & PIDS="$PIDS $!"
	[ $i = a ] && { waitfor 'p9msg -r win/1/label | grep -q a'; status '"window":1,'; p9msg do view 2; }
done
check "a on 1, b on 2"          t "status '\"windows\":[1,1,' && status '\"workspace\":2,' && status '\"window\":2,'"
say a own;        check "a doesn't come by itself"    stays '"window":2,'
say a "use none"; check "nor with a made-up token"    stays '"window":2,'
say b get; tok=$(tail -1 $T/b.out)
say a "use $tok"; check "b, which has the focus, lets it" t "status '\"workspace\":1,' && status '\"window\":1,'"
p9msg do view 2; status '"window":2,'
say a "use $tok"; check "a token is for once"         stays '"window":2,'

# a click on its notification: ActivationToken, then ActionInvoked
clicked() {
	timeout 5 notify-send -t 0 -A default=Open hello >"$T/said" 2>&1 & N=$!
	for i in 1 2 3 4 5; do
		id=$(timeout 0.3 p9msg -f notify/event | sed -n 's/^new {"id":\([0-9]*\),.*/\1/p' | tail -1)
		[ -n "$id" ] && break
	done
	p9msg -w notify/ctl choose $id 0
	waitfor "! kill -0 $N"
}
clicked
check "its program hears a token"   waitfor "grep -A2 'member=ActivationToken' $T/mon | grep -q 'string \"[A-Z2-7]*\"'"
tok=$(grep -A2 'member=ActivationToken' $T/mon | sed -n 's/.*string "\(.*\)"/\1/p' | tail -1)
check "before what was chosen"  t "grep -o 'member=A[a-zA-Z]*' $T/mon | tr '\n' ' ' | grep -q 'member=ActivationToken member=ActionInvoked'"
say a "use $tok"; check "with it a comes"             t "status '\"workspace\":1,' && status '\"window\":1,'"
say b own;        check "and nobody else after it"    stays '"window":1,'
p9msg do view 2; status '"window":2,'; clicked
say a own;        check "one that knows no tokens may, too" status '"window":1,'
p9msg do view 2; status '"window":2,'; clicked; sleep 3.2
say a own;        check "but not later"               stays '"window":2,'
p9msg do view 1; p9msg do float; p9msg do view 2; p9msg do send 1; p9msg do view 1; waitfor 'p9msg -w win/2/ctl current'; status '"window":2,'
say b get; say a "use $(tail -1 $T/b.out)"; check "on the same workspace" status '"window":1,'
check "no complaints"           t "! grep -E 'lua:|bad message|p9wl: from|protocol error|p9wl exited' $T/log && [ ! -s $T/n.log ]"
p9msg quit; wait $P; P=
echo "$pass passed, $fail failed"
[ $fail = 0 ] || tail -n 5 "$T"/*log
[ $fail = 0 ]
