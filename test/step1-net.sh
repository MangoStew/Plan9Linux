#!/bin/sh
# Step-1 end-to-end test: p9d's /net mounted by the kernel inside rfork,
# driven only by shell scripts and standard tools.
# Needs p9mountd (other terminal): sudo ./bin/p9mountd -p9d "$PWD/bin/p9d"
# Then:  ./dev.sh test/step1-net.sh  [-i]   (-i: also test internet access)
cd "$(dirname "$0")/.." || exit 1
H=${P9MOUNTD:-/run/p9mountd.sock}
[ -S "$H" ] || { echo "helper socket $H missing: run p9mountd first (see test/step2-ns.sh)"; exit 1; }
INTERNET=${1:-}
T=$(mktemp -d "${TMPDIR:-/tmp}/p9net.XXXXXX")
export P9SRV=$T/srv P9MOUNTD=$H PATH="$PWD/bin:$PATH"
${P9D:-bin/p9d} -srv "$P9SRV" 2>"$T/p9d.log" & P=$!  # P9D: test another p9d build
trap 'kill $P 2>/dev/null; rm -rf "$T"' EXIT
sleep 0.5

timeout 60 bin/9/rfork bash -c '
pass=0 fail=0
check() { d=$1; shift; if out=$("$@" 2>&1); then pass=$((pass+1)); echo "PASS $d"; else fail=$((fail+1)); echo "FAIL $d: $out"; fi; }

check "/srv/net posted"        test -S /srv/net
check "mount /srv/net on /net" p9 mount /srv/net /net
check "ls /net"                sh -c "[ \"\$(ls /net | tr \"\\n\" \" \")\" = \"cs dns tcp udp \" ]"

check "local httpd + hget, files only" sh -c "
	9p/examples/httpd-once 8099 \"hello from /net\" 2>/dev/null & sleep 0.3
	timeout 5 9p/examples/hget 127.0.0.1!8099 / 2>/dev/null | grep -q \"hello from /net\""
check "short reads: read() returns what arrived" sh -c "
	exec 3<>/net/tcp/clone; read -r n <&3 || true; printf \"announce 127.0.0.1!8098\" >&3
	( exec 4<>/net/tcp/clone; read -r m <&4 || true; printf \"connect 127.0.0.1!8098\" >&4
	  exec 5<>/net/tcp/\$m/data; printf abc >&5; sleep 1 ) &
	exec 6<>/net/tcp/\$n/listen; read -r m <&6 || true
	got=\$(timeout 5 dd bs=8192 count=1 status=none </net/tcp/\$m/data); [ \"\$got\" = abc ]"
check "conversation dirs listed"  sh -c "ls /net/tcp | grep -qx 0"
check "status after hangup"       sh -c "sleep 1.2; grep -l ^Closed /net/tcp/*/status | grep -q ."
check "cs answers one line per read" sh -c "
	exec 3<>/net/cs; printf \"net!127.0.0.1!9fs\" >&3
	[ \"\$(timeout 5 cat <&3 | tr \"\\n\" \"|\")\" = \"/net/tcp/clone 127.0.0.1!564|/net/udp/clone 127.0.0.1!564|\" ]"
check "connect refused -> ECONNREFUSED" sh -c "
	exec 3<>/net/tcp/clone; ! printf \"connect 127.0.0.1!1\" >&3 2>/tmp/e.\$\$; grep -q \"Connection refused\" /tmp/e.\$\$; r=\$?; rm -f /tmp/e.\$\$; exit \$r"
check "bad ctl -> EINVAL" sh -c "
	exec 3<>/net/tcp/clone; ! printf frob >&3 2>/tmp/e.\$\$; grep -q \"Invalid argument\" /tmp/e.\$\$; r=\$?; rm -f /tmp/e.\$\$; exit \$r"
check "Ctrl-C on blocked listen (Tflush)" sh -c "
	exec 3<>/net/tcp/clone; read -r n <&3 || true; printf \"announce 127.0.0.1!0\" >&3
	timeout -s INT 1 cat /net/tcp/\$n/listen; [ \$? = 124 ] && grep -q ^Listen /net/tcp/\$n/status"
check "udp echo through files" sh -c "
	exec 3<>/net/udp/clone; read -r s <&3 || true; printf \"announce 127.0.0.1!8097\" >&3
	exec 4<>/net/udp/clone; read -r c <&4 || true; printf \"connect 127.0.0.1!8097\" >&4
	exec 5<>/net/udp/\$c/data; printf ping >&5
	[ \"\$(timeout 5 dd bs=1500 count=1 status=none </net/udp/\$s/data)\" = ping ]"
if [ -n "'"$INTERNET"'" ]; then
	check "dns example.com ip" sh -c "exec 3<>/net/dns; printf \"example.com ip\" >&3; timeout 5 cat <&3 | grep -q \"^example.com ip\""
	check "hget example.com (internet)" sh -c "timeout 15 9p/examples/hget example.com / 2>/dev/null | grep -q \"Example Domain\""
fi
echo "inside: $pass passed, $fail failed"; exit $fail'
r=$?
echo "--- p9d log:"; cat "$T/p9d.log"
exit $r
