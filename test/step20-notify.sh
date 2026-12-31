#!/bin/sh
# Step-20 test, headless: /wm/notify, by p9session.
#   ./dev.sh ./build.sh && ./dev.sh test/step20-notify.sh
cd "$(dirname "$0")/.." || exit 1
T=$(mktemp -d "${TMPDIR:-/tmp}/p9wm.XXXXXX")
export PATH="$PWD/bin:$PATH" NAMESPACE=$T/ns P9SRV=$T/srv
unset DISPLAY WAYLAND_DISPLAY DBUS_SESSION_BUS_ADDRESS
export XDG_RUNTIME_DIR=$T/ns	# no bus but ours
mkdir -p "$T/ns" "$T/srv"
P= Q= F= D= U= N=
trap 'kill $P $Q $F $D $U $N 2>/dev/null; rm -rf "$T"' EXIT
pass=0 fail=0
t() { eval "$1"; }
waitfor() { for i in $(seq 60); do eval "$1" >/dev/null 2>&1 && return 0; sleep 0.05; done; return 1; }
check() { d=$1; shift; if out=$("$@" 2>&1); then pass=$((pass+1)); echo "PASS $d"; else fail=$((fail+1)); echo "FAIL $d: $out"; fi; }
W="9p -a unix!$T/srv/wsys"
V="9p -a unix!$T/srv/wsyswin -A new"
ev() { waitfor "grep -qxF '$1' $T/ev"; }
write() { printf "$2" | $W write notify/$1; }
now() { timeout 0.5 p9msg -f notify/event; }	# what a new reader is told

p9wm -b headless -gpu off -size 800x600 -init none 2>"$T/log" & P=$!
waitfor '[ -S "$T/srv/wsyswin" ] && p9msg -r ctl'
p9session -only notify 2>"$T/n.log" & Q=$!
waitfor 'p9msg -r notify/log'
p9msg -f notify/event >"$T/ev" & F=$!
sleep 0.2
write send 'make is done\n'; T0=$(date +%s)
check "send"              ev 'new {"id":1,"urgent":false,"title":"make is done","body":""}'
write urgent 'disk <full>\n/home: "0" left\nreally\n'
check "urgent, with a body" ev 'new {"id":2,"urgent":true,"title":"disk <full>","body":"/home: \"0\" left\nreally"}'
write send 'a\033[31mb\001\342\200\256c\n'
check "no control characters" ev 'new {"id":3,"urgent":false,"title":"a[31mbc","body":""}'
check "nothing isn't one" t "! p9msg -w notify/send ' ' && ! p9msg -w notify/ctl dismiss 99 && ! p9msg -w notify/ctl nonsense"
check "a new reader gets those there" t "[ \"\$(now | wc -l)\" = 3 ]"
p9msg -w notify/send "$(head -c 5000 /dev/zero | tr '\0' x; echo; head -c 9000 /dev/zero | tr '\0' '"')"
check "a long one is cut"  t "waitfor 'grep -q \"^new .\\\"id\\\":4\" $T/ev' && [ \$(tail -1 $T/ev | wc -c) -lt 3000 ] && tail -1 $T/ev | grep -q '}\$'"
p9msg -w notify/ctl dismiss 3
check "dismiss"           ev 'gone 3'
check "the log"           t "p9msg -r notify/log | grep -q ' ! disk <full>: /home: \"0\" left really' && [ \$(p9msg -r notify/log | wc -l) = 4 ]"
n0=$(p9msg -r notify/log | wc -l)
echo hello | $V write notify/send
check "a program may send" t "[ \$(p9msg -r notify/log | wc -l) = $((n0+1)) ]"
check "and read nothing"  t "[ \"\$($V ls notify | tr '\n' ' ')\" = 'send urgent ' ] && ! $V read notify/log && ! $V read notify/event && ! $V read notify/send"
check "they go by themselves, urgent ones don't" t "for i in \$(seq 90); do grep -qx 'gone 1' $T/ev && break; sleep 0.1; done; d=\$((\$(date +%s) - $T0)); grep -qx 'gone 1' $T/ev && [ \$d -ge 5 ] && [ \$d -le 8 ] && ! grep -qx 'gone 2' $T/ev"
for i in $(seq 60); do p9msg -w notify/send "n$i"; done
check "a flood pushes no urgent one out" t "now >$T/now; [ \$(wc -l <$T/now) = 50 ] && grep -q 'disk <full>' $T/now && grep -q '\"n60\"' $T/now && ! grep -q '\"n5\"' $T/now"
p9msg -w notify/ctl dismiss all
check "dismiss all"       t "[ -z \"\$(now)\" ] && ev 'gone 2'"
check "only what was asked for" t "! p9msg -r session/state && ! p9msg -r settings/colors && ! p9session -only nonsense && ! p9session -only notify true"

# D-Bus's: notify-send is a program that knows only that
if command -v dbus-daemon >/dev/null && command -v notify-send >/dev/null; then
	export DBUS_SESSION_BUS_ADDRESS="unix:path=$T/bus"
	owned() { timeout 2 dbus-send --session --print-reply --dest=org.freedesktop.DBus / org.freedesktop.DBus.NameHasOwner string:org.freedesktop.Notifications | grep -q "boolean $1"; }
	ask() { : >"$T/said"; timeout 10 notify-send "$@" >"$T/said" 2>&1 & N=$!; }
	said() { waitfor "! kill -0 $N" && [ "$(cat "$T/said")" = "$1" ]; }
	draw() { p9msg -r ui/$($W ls ui | grep '^[0-9]' | tail -1)/draw; }
	click() { p9msg mouse $1 $2 0; p9msg mouse $1 $2 $3; p9msg mouse $1 $2 0; }
	# no service files: else the bus starts mako
	echo "<busconfig><type>session</type><listen>$DBUS_SESSION_BUS_ADDRESS</listen><auth>EXTERNAL</auth><policy context=\"default\"><allow send_destination=\"*\" eavesdrop=\"true\"/><allow eavesdrop=\"true\"/><allow own=\"*\"/></policy></busconfig>" >"$T/bus.conf"
	dbus-daemon --config-file="$T/bus.conf" --nofork 2>"$T/bus.log" & D=$!
	waitfor '[ -S $T/bus ]'
	sleep 0.5; check "-only notify leaves D-Bus's alone" owned false
	kill $Q $F; wait $Q $F 2>/dev/null
	p9session -only notify,dbus 2>"$T/n.log" & Q=$!
	waitfor 'p9msg -r notify/log' && waitfor 'owned true'
	p9msg -f notify/event >"$T/ev" & F=$!
	p9ui :osd 2>"$T/osd.log" & U=$!
	sleep 0.2
	timeout 5 notify-send -a mail 'New <mail>' '<b>From</b> A &amp; B'
	check "notify-send"       ev 'new {"id":1,"urgent":false,"title":"New <mail>","body":"From A & B","app":"mail"}'
	check "it is drawn, and whose it is" waitfor 'draw | grep -q "New <mail>" && draw | grep -q "^text.*\"mail\""'
	check "and in the log"    t "p9msg -r notify/log | grep -q '  \[mail\] New <mail>: From A & B'"
	timeout 5 notify-send -r 1 -t 0 other; check "not replaced by another program" t "ev 'new {\"id\":2,\"urgent\":false,\"title\":\"other\",\"body\":\"\"}' && now | grep -q mail"
	p9msg -w notify/ctl dismiss all
	ask -t 0 -A default=Open -A yes=Accept -A no=Refuse call
	check "with choices"      waitfor 'draw | grep -q Refuse'
	cp "$T/ev" "$T/ev.choices"
	click 700 70 1; check "a button of it"    said no
	ask -t 0 -A default=Open -A yes=Accept call; waitfor 'draw | grep -q Accept'
	click 600 30 1; check "a click on the rest" said default
	ask -t 0 -A default=Open call; waitfor 'draw | grep -q call'
	click 600 30 4; check "button 3 only dismisses" said ''
	ask -t 300 brief; check "its own time"  ev 'gone 6'	# not after 6 s
	check "no complaints"     t '[ ! -s $T/osd.log ] && [ ! -s $T/n.log ]'
	kill $U $D; U= D=
else
	echo "SKIP: no dbus-daemon, or no notify-send"
fi

p9msg quit; wait $P; P=
check "it ends with p9wm" waitfor "! kill -0 $Q && [ ! -e $T/srv/wm/notify ]"
Q= F=
echo "$pass passed, $fail failed"
[ $fail = 0 ] || tail -n 5 "$T"/*log
[ $fail = 0 ]
