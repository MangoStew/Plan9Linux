#!/bin/sh
# Step-5 test, headless: per-window views of wsys and p9wm -ns.
#   ./dev.sh ./build.sh && ./dev.sh test/step5-wsys.sh
# The mount checks need a p9mountd that trusts the p9d used; they are
# skipped without one. With the installed p9mountd (group p9) and a store
# build of p9d (./run.sh makes one):
#   P9D=/var/guix/profiles/per-user/$USER/p9/bin/p9d sg p9 -c "./dev.sh test/step5-wsys.sh"
# Or, with this checkout's p9d, in another terminal:
#   sudo ./bin/p9mountd -s /run/p9mountd-dev.sock -p9d "$PWD/bin/p9d"
# then: P9MOUNTD=/run/p9mountd-dev.sock ./dev.sh test/step5-wsys.sh
cd "$(dirname "$0")/.." || exit 1
T=$(mktemp -d "${TMPDIR:-/tmp}/p9wm.XXXXXX")
mkdir -p "$T/ns" "$T/srv"
export NAMESPACE=$T/ns P9SRV=$T/srv T PATH="$PWD/bin:$PATH"
export P9MOUNTD=${P9MOUNTD:-/run/p9mountd.sock}
P= D=
trap 'kill $P $D 2>/dev/null; rm -rf "$T"' EXIT
W="9p -a unix!$T/srv/wsys"
c() { echo "$*" | $W write ctl; }
wctl() { timeout 1 $W -A $1 read wctl; }	# as in rio, the next read waits for a change
waitfor() { for i in $(seq 50); do eval "$1" >/dev/null 2>&1 && return 0; sleep 0.1; done; return 1; }
pass=0 fail=0
t() { eval "$1"; }
check() { d=$1; shift; if out=$("$@" 2>&1); then pass=$((pass+1)); echo "PASS $d"; else fail=$((fail+1)); echo "FAIL $d: $out"; fi; }

${P9D:-bin/p9d} -srv "$T/srv" 2>"$T/p9d.log" & D=$!
waitfor '[ -S "$T/srv/p9d" ]'
bin/p9wm -b headless -size 800x600 -init none -ns -term 'sleep 600' 2>"$T/log" & P=$!
waitfor '[ -S "$T/srv/wsys" ]'

# ---- views, over 9P ----
c new -r 10 10 210 110; c new -r 300 10 500 110
check "view: winid"               t "[ \$($W -A 1 read winid) = 1 ] && [ \$($W -A 2 read winid) = 2 ]"
check "view: wctl is the window's" t "wctl 1 | grep -q '^ *10 *10 *210 *110 ' && wctl 2 | grep -q '^ *300 '"
echo 'move 20 30' | $W -A 1 write wctl
check "view: wctl write"          t "$W read win/1/ctl | grep -q '^ *20 *30 *220 *130 '"
echo one | $W -A 1 write label
check "view: label"               t "[ \"\$($W read win/1/label)\" = one ] && [ \"\$($W -A 2 read label)\" != one ]"
check "view: the shared files too" t "$W -A 1 ls win | grep -qx 2 && $W -A 1 read ctl"
check "root: no window files"     t "! $W read winid"
check "view: no such window"      t "! $W -A 9 read winid && ! $W -A 01 read winid"
echo delete | $W write win/2/ctl
check "view: gone with the window" waitfor "! $W -A 2 read winid"

# ---- -ns: programs in their own namespace ----
cat >"$T/prog" <<'X'
#!/bin/sh
{ readlink /proc/self/ns/mnt; [ -d /wm ] && echo wmdir; } >$T/out.$winid.tmp
mv $T/out.$winid.tmp $T/out.$winid
echo $$ >$T/pid.$winid
sleep 600
X
chmod +x "$T/prog"
c new $T/prog; c new $T/prog
waitfor "[ -s $T/pid.3 ] && [ -s $T/pid.4 ]"
check "ns: own mount namespace each" t "[ \$(cat $T/out.3 $T/out.4 | grep mnt: | sort -u | wc -l) = 2 ] && ! grep -qF \$(readlink /proc/self/ns/mnt) $T/out.3"
check "ns: /wm is there"          grep -qx wmdir $T/out.3
echo delete | $W write win/3/ctl
check "ns: delete ends the program" waitfor "! kill -0 \$(cat $T/pid.3)"

if [ -w "$P9MOUNTD" ]; then
	cat >"$T/mprog" <<'X'
#!/bin/sh
{
	echo id $(cat /wm/winid)
	echo mine >/wm/label && echo label $(cat /wm/label)
	echo 'move 40 50' >/wm/wctl && echo wctl $(dd bs=128 count=1 </wm/wctl 2>/dev/null)
	echo wins $(ls /wm/win)
	head -n 1 /wm/event & e=$!
	sleep 0.5; echo 'move 60 70' >/wm/wctl; wait $e
	echo bogus >/wm/wctl || echo refused
	echo done
} >$T/m.$winid 2>&1
sleep 600
X
	chmod +x "$T/mprog"
	c new -r 0 0 200 100 $T/mprog
	waitfor "grep -qx done $T/m.5"
	check "mount: winid"      grep -qx 'id 5' $T/m.5
	check "mount: label"      t "grep -qx 'label mine' $T/m.5 && [ \"\$($W read win/5/label)\" = mine ]"
	check "mount: wctl"       grep -q '^wctl 40 50 240 150' $T/m.5
	check "mount: win/"       grep -q '^wins .*5' $T/m.5
	check "mount: event"      grep -q '^geom 5 60 70 260 170' $T/m.5
	check "mount: errors"     grep -qx refused $T/m.5
	printf '#!/bin/sh\ncat /wm/winid >%s/mcp.out 2>&1\nsleep 600\n' "$T" >"$T/nsprog"; chmod +x "$T/nsprog"
	call() { printf '{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"%s","arguments":%s}}\n' "$1" "$2"; }
	{ call start '{"ns":true,"wayland":false,"term":"'$T/nsprog'"}'; call ctl '{"command":"new"}'
	  waitfor "[ -s $T/mcp.out ]"; call log '{}'; } | bin/p9mcp >"$T/mcp.log"
	check "p9mcp: start with ns has /wm" t "grep -qx '[0-9 ]*' $T/mcp.out || { cat $T/mcp.out $T/mcp.log; false; }"
	[ $fail = 0 ] || cat "$T/m.5"
else
	echo "SKIP mount checks: no access to $P9MOUNTD (see the top of this script)"
	check "ns: runs without the mount" grep -q p9mountd "$T/log"
fi
c quit; wait $P; P=
check "no mounts leaked"          t "! grep -q $T /proc/self/mountinfo"

echo "$pass passed, $fail failed"
[ $fail = 0 ] || { echo "--- p9wm log"; cat "$T/log"; echo "--- p9d log"; cat "$T/p9d.log"; }
[ $fail = 0 ]
