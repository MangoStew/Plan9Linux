#!/bin/sh
# Step-20 test, headless: /wm/notify, by p9session.
#   ./dev.sh ./build.sh && ./dev.sh test/step20-notify.sh
cd "$(dirname "$0")/.." || exit 1
T=$(mktemp -d "${TMPDIR:-/tmp}/p9wm.XXXXXX")
export PATH="$PWD/bin:$PATH" NAMESPACE=$T/ns P9SRV=$T/srv
unset DISPLAY WAYLAND_DISPLAY
mkdir -p "$T/ns" "$T/srv"
P= Q= F=
trap 'kill $P $Q $F 2>/dev/null; rm -rf "$T"' EXIT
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
p9msg quit; wait $P; P=
check "it ends with p9wm" waitfor "! kill -0 $Q && [ ! -e $T/srv/wm/notify ]"
Q= F=
echo "$pass passed, $fail failed"
[ $fail = 0 ] || tail -5 "$T"/*log
[ $fail = 0 ]
