#!/bin/sh
# Step-22 test, headless: the screen lock, p9auth, p9session (/wm/session)
# and p9run's restarts.
#   ./dev.sh ./build.sh && ./dev.sh test/step22-lock.sh
cd "$(dirname "$0")/.." || exit 1
. ./cc.sh
R=$PWD
T=$(mktemp -d "${TMPDIR:-/tmp}/p9wm.XXXXXX")
export PATH="$PWD/bin:$PATH" NAMESPACE=$T/ns P9SRV=$T/srv XDG_CONFIG_HOME=$T/config
unset DISPLAY WAYLAND_DISPLAY
mkdir -p "$T/ns" "$T/srv" "$T/stub" "$T/run" "$T/config/p9wm/session"
P= Q= K= F= E= U=
trap 'kill $P $Q $K $F $E $U 2>/dev/null; rm -rf "$T"' EXIT
pass=0 fail=0
t() { eval "$1"; }
waitfor() { for i in $(seq 80); do eval "$1" >/dev/null 2>&1 && return 0; sleep 0.05; done; return 1; }
check() { d=$1; shift; if out=$("$@" 2>&1); then pass=$((pass+1)); echo "PASS $d"; else fail=$((fail+1)); echo "FAIL $d: $out"; fi; }
W="9p -a unix!$T/srv/wsys"
V="9p -a unix!$T/srv/wsyswin -A new"
c() { p9msg "$@"; }
lk() { [ "$(p9msg -r locked)" = "$1" ]; }
pix() { p9msg dump "$T/s.ppm" && od -An -tu1 -j$((15 + 3*(800*$2 + $1))) -N3 "$T/s.ppm" | tr -s ' \n' ' '; }

cat >"$T/auth" <<'X'
#!/bin/sh
IFS= read -r p
[ -e "$0.slow" ] && sleep 0.6
[ -e "$0.broken" ] && exit 7
[ "$p" = ' pá"s$ ' ]
X
cat >"$T/init.lua" <<'X'
wm.bind("super-x", function() wm.tell("bound") end)
wm.bind("super-shift-l", wm.lock)
wm.on("new", function() end)
X
grep -q 'function wm.on' gui/p9wm/wm/prelude.lua || sed -i '/wm.on/d' "$T/init.lua"
chmod +x "$T/auth"
start() { p9wm -b headless -gpu ${GPU:-off} -size 800x600 -init "$T/init.lua" "$@" 2>>"$T/log" & P=$!; waitfor 'p9msg -r locked'; }

# without a password there is no locking
printf '#!/bin/sh\necho "$(id -un) L 2026-01-01"\n' >"$T/stub/passwd"; chmod +x "$T/stub/passwd"
PATH=$T/stub:$PATH start -lockfile "$T/locked"
check "no password: it refuses, and says so" t "! c lock 2>$T/e; grep -q 'has no password' $T/e && lk 0 && [ ! -e $T/locked ]"
p9ui :power theme.urgent=ff0000 2>>"$T/power.log" & U=$!
waitfor '[ -n "$(c -r ui | grep ^[0-9])" ]'; sleep 0.3; c key l
check "the power menu says so" waitfor '[ "$(pix 400 253)" = " 255 0 0 " ]'
c key x
check "a key ends it" waitfor '! kill -0 $U'
c quit; wait $P

start -auth "$T/auth" -lockfile "$T/locked"
p9msg -f event >"$T/ev" & E=$!
cat >"$T/config/p9wm/session/run" <<X
# a comment
sh -c 'echo x >>$T/crashes; exit 1'
true
X
p9session "sleep 1000" 2>"$T/s.log" & Q=$!
waitfor 'p9msg -r session/state' && waitfor 'p9msg -r notify/log'
check "session: its programs"  waitfor "p9msg -r session/programs | grep -q '^sleep running' && p9msg -r session/programs | grep -q '^true ended'"
check "session: a failed one again" waitfor "[ \$(wc -l <$T/crashes) -ge 2 ]"
pid=$(p9msg -r session/programs | sed -n 's/^sleep running //p')
p9msg -w session/ctl restart sleep
check "session: restart"       waitfor "! kill -0 $pid && p9msg -r session/programs | grep '^sleep running' | grep -qv ' $pid\$'"
p9msg -w session/ctl stop sleep
check "session: stop"          waitfor "p9msg -r session/programs | grep -q '^sleep stopped'"
p9msg -w session/ctl start sleep
check "session: start"         waitfor "p9msg -r session/programs | grep -q '^sleep running'"

c new -r 100 100 700 500 sleep 40; waitfor '$W ls win | grep -q 1'
p9msg -w win/1/ctl current
$W read win/1/cons >"$T/k" & K=$!
$W read win/1/mouse >"$T/m" 2>/dev/null & F=$!
sleep 0.2; before=$(pix 400 200)
c key 'seen'; c rune 0xA
check "unlocked: the window has the keys" waitfor "grep -qx seen $T/k"
: >"$T/m"
p9msg -f session/event >"$T/sev" & SE=$!
c rune 0x6C 9 	# super-shift-l
check "the lock key"           waitfor 'lk 1'
check "it is on the disk"      test -e "$T/locked"
check "told: event, session"   waitfor "grep -qx 'locked 1' $T/ev && grep -qx locked $T/sev && [ \$(p9msg -r session/state) = locked ]"
check "the window can't be seen" t "[ '$before' != \"\$(pix 400 200)\" ] && [ \"\$(pix 400 200)\" = \"\$(pix 5 5)\" ]"
c new -r 0 0 800 600 sleep 40; sleep 0.2
check "nor a new one"          t "[ \"\$(pix 400 200)\" = \"\$(pix 795 595)\" ]"
p9msg -w win/2/ctl delete; p9msg -w win/1/ctl current
c key 'secret'; c mouse 400 300 1; c mouse 400 300 0; c rune 0x78 8; sleep 0.2
p9msg -w kbdin more
check "keys and mouse reach nothing" t "! grep -q secret $T/k && [ ! -s $T/m ] && ! grep -q bound $T/ev"
check "what is typed shows as dots" t "[ \"\$(pix 400 300)\" != \"\$(pix 5 5)\" ] || [ \"\$(pix 413 300)\" != \"\$(pix 5 5)\" ]"
c rune 0xA; sleep 0.3
check "a wrong password"       lk 1
c key ' pá"s$ x'; c rune 0x15; c rune 0xA; sleep 0.2
check "cleared, and an empty one" lk 1
touch "$T/auth.broken"; c key ' pá"s$ '; c rune 0xA; sleep 0.3
check "a broken checker opens nothing" lk 1; rm "$T/auth.broken"
check "no file unlocks"        t "! c unlock; ! c lock off; ! p9msg -w locked 0; ! p9msg -w session/state unlocked; ! p9msg -w session/ctl unlock; lk 1"
check "a window's view can't lock, but sees it" t "[ \"\$($V ls session | sort | tr '\n' ' ')\" = 'event state ' ] && [ \$($V read session/state) = locked ]"
pid=$(p9msg -r session/programs | sed -n 's/^sleep running //p')
kill -9 $P; wait $P 2>/dev/null
check "p9session ends with p9wm" waitfor "! kill -0 $Q && ! kill -0 $pid"
Q=; kill $E $SE $K $F 2>/dev/null; E= K= F=
rm -f "$T/srv/wsys"
start -auth "$T/auth" -lockfile "$T/locked"
check "killed while locked: it starts locked" lk 1
c key ' pá"s$ xé'; c rune 8; c rune 8; touch "$T/auth.slow"; c rune 0xA; c key zzz
check "typed while it checks: ignored; then open" waitfor "lk 0 && [ ! -e $T/locked ]"
rm "$T/auth.slow"
sleep 0.1; c lock; long=$(head -c 3000 /dev/zero | tr '\0' a); c key "$long"; c rune 0xA; sleep 0.3
check "a very long one"        lk 1
c key ' pá"s$ '; c rune 0xA
check "and again open"         waitfor 'lk 0'
c quit; wait $P; P=
check "nothing typed is in the log" t "! grep -iE 'secret|$(printf ' pá"s' | od -An -tx1 | tr -d ' \n')' $T/log"

# on the GPU's drawing path
GPU=on start -auth "$T/auth"
c new -r 100 100 700 500 sleep 40; sleep 0.2; a=$(pix 400 200); c lock; c key abc
check "gpu: covered, with dots" t "[ '$a' != \"\$(pix 400 200)\" ] && [ \"\$(pix 400 200)\" = \"\$(pix 5 5)\" ] && [ \"\$(pix 400 300)\" != \"\$(pix 5 5)\" ]"
c quit; wait $P; P=

# p9ui :lock, the looks: it draws, p9wm does the rest
start -auth "$T/auth"
c new -r 100 100 700 500 sleep 40
p9ui & U=$!
p9ui :lock 2>>"$T/log" & E=$!
card() { for i in $($W ls ui 2>/dev/null | grep '^[0-9]'); do c -r "ui/$i/draw" 2>/dev/null | grep -q 'radius 26' && c -r "ui/$i/draw" && return; done; return 1; }
st() { [ "$(timeout 0.3 p9msg -f lockstate | head -1)" = "$1" ]; }
waitfor card; sleep 1.2; a=$(pix 400 100)
check "p9ui :lock: not there while open" t "st open && [ '$a' != \"\$(pix 5 5)\" ] && [ \"\$(pix 400 100)\" = '$a' ]"
c lock; sleep 0.3
check "locked: its field"       t "st 'typing 0' && card | grep -q Password && [ \"\$(pix 540 502)\" != \"\$(pix 5 5)\" ]"
c key 'sesame'
check "dots, by number only"   t "waitfor '[ \$(card | grep -c \"radius 4\") = 6 ]' && st 'typing 6' && ! card | grep -q sesame"
c rune 0xA
check "it says wrong"          t "waitfor 'card | grep -q \"Wrong password\"' && st wrong && lk 1"
touch "$T/auth.broken"; c key x; c rune 0xA
check "or that it can't tell"  t "waitfor 'card | grep -q \"check passwords\"' && st broken && lk 1"; rm "$T/auth.broken"
check "lockstate can't be written, nor seen by a window" t "! p9msg -w lockstate open && ! $V read lockstate && lk 1"
kill -9 $E; wait $E 2>/dev/null; E=; c key abc; sleep 0.3
check "killed: locked, p9wm's own dots" t "lk 1 && [ \"\$(pix 540 502)\" = \"\$(pix 5 5)\" ] && [ \"\$(pix 400 300)\" != \"\$(pix 5 5)\" ]"
p9ui :lock 2>>"$T/log" & E=$!
check "started while locked: there again" waitfor '[ "$(pix 540 502)" != "$(pix 5 5)" ] && [ $(card | grep -c "radius 4") = 3 ]'
c rune 0x15; c key ' pá"s$ '; c rune 0xA
check "the right one opens"    t "waitfor 'lk 0' && st open && sleep 0.2 && [ \"\$(pix 400 100)\" = '$a' ]"
c quit; wait $P; P=; kill $E $U 2>/dev/null; E=

# p9auth itself, with a PAM service of ours
pam=$($PKG_CONFIG --variable=libdir pam)/security
mkdir "$T/pam"
printf '#!/bin/sh\n[ "$(%s -d "\\0")" = right ]\n' "$(command -v tr)" >"$T/pwcheck"; chmod +x "$T/pwcheck"
printf 'auth required %s/pam_exec.so quiet expose_authtok %s/pwcheck\n' "$pam" "$T" >"$T/pam/p9wm"
$CC -std=gnu11 -Wno-parentheses "-DCONFDIR=\"$T/pam\"" -o "$T/p9auth" gui/session/p9auth/p9auth.c -lpam
check "p9auth: right and wrong" t "echo right | $T/p9auth && ! echo wrong | $T/p9auth && ! $T/p9auth </dev/null"

# p9run: locked, p9wm is started again; log out is status 3
b=$T/b; mkdir "$b"; cp gui/session/p9run "$b/p9run"
printf '#!/bin/sh\nexit 1\n' >"$b/p9d"
cat >"$b/p9wm" <<X
#!/bin/sh
echo run >>$T/runs
case \$(wc -l <$T/runs) in
1) touch $T/home/.local/state/p9/locked; exit 2;;
2) rm $T/home/.local/state/p9/locked; [ -e $T/dologout ] && touch \$P9SRV/logout; exit 0;;
esac
X
chmod +x "$b"/*; mkdir -p "$T/home" "$T/proc"	# not /proc: it would stop your own p9d
run() { rm -f "$T/runs"; HOME=$T/home XDG_RUNTIME_DIR=$T/run P9RUN_PROC=$T/proc sh "$b/p9run" >/dev/null 2>&1; echo $? $(wc -l <"$T/runs"); }
check "p9run: again while locked" t "[ \"\$(run)\" = '0 2' ]"
touch "$T/dologout"
check "p9run: log out"         t "[ \"\$(run)\" = '3 2' ]"
cp "$b/p9wm" "$T/p9wm.runs"	# one that only says if it would start locked, and what it was given
printf '#!/bin/sh\n[ -e %s ] && l=locked || l=open; echo $l$P9LOGIN >%s; rm -f %s\n' "$T/home/.local/state/p9/locked" "$T/began" "$T/home/.local/state/p9/locked" >"$b/p9wm"
touch "$T/home/.local/state/p9/locked"; run >/dev/null 2>&1
check "p9run: a lock left behind holds" t "[ \"\$(cat $T/began)\" = locked ]"
touch "$T/home/.local/state/p9/locked"; P9LOGIN=1 run >/dev/null 2>&1
check "but not after p9greet's login" t "[ \"\$(cat $T/began)\" = open ]"
cp "$T/p9wm.runs" "$b/p9wm"
sleep 60 & s=$!; mkdir "$T/proc/$s"; echo p9d >"$T/proc/$s/comm"; run >/dev/null
check "p9run: an old p9d goes" t "! kill -0 $s 2>/dev/null"
mkdir "$T/proc/1"; echo p9wm >"$T/proc/1/comm"
check "p9run: one p9wm only"   t "[ \"\$(run 2>/dev/null)\" = 1 ]"
echo "$pass passed, $fail failed"
[ $fail = 0 ] || tail -n 8 "$T"/*log
[ $fail = 0 ]
