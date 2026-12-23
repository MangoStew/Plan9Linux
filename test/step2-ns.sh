#!/bin/sh
# Step-2 end-to-end test: the namespace tools (p9 rfork/bind/mount/unmount/
# ns/newns) with p9d and p9mountd.
# Needs p9mountd (other terminal), trusting this checkout's p9d:
#   sudo ./bin/p9mountd -p9d "$PWD/bin/p9d"
# Then:  ./dev.sh test/step2-ns.sh
cd "$(dirname "$0")/.." || exit 1
export P9MOUNTD=${P9MOUNTD:-/run/p9mountd.sock}
[ -S "$P9MOUNTD" ] || { echo "$P9MOUNTD missing: run 'sudo ./bin/p9mountd -p9d \$PWD/bin/p9d' first"; exit 1; }
T=$(mktemp -d "${TMPDIR:-/tmp}/p9ns.XXXXXX")
export P9SRV=$T/srv T PATH="$PWD/bin/9:$PWD/bin:$PATH"
${P9D:-bin/p9d} -srv "$P9SRV" 2>"$T/p9d.log" & P=$!  # P9D: test another p9d build
trap 'kill $P 2>/dev/null; rm -rf "$T"' EXIT
sleep 0.5

mkdir -p $T/u $T/a $T/b $T/c $T/d $T/m $T/u2
echo base > $T/u/base; echo "u" > $T/u/both
echo "a" > $T/a/both; echo a > $T/a/onlya
echo "b" > $T/b/both; echo b > $T/b/onlyb
echo d > $T/d/onlyd; echo keep > $T/m/keep
mkdir -p $T/bin; printf '#!/bin/sh\nls "$1" | tr "\\n" " "\n' > $T/bin/ls1; chmod +x $T/bin/ls1
export PATH="$T/bin:$PATH"

echo "== outside a namespace"
if out=$(p9 mount $P9SRV/net $T/m 2>&1); then echo "FAIL p9mountd accepted the host namespace"; exit 1
else case $out in *"initial mnt namespace"*) echo "PASS p9mountd refuses the host namespace";;
	*) echo "FAIL unexpected: $out"; exit 1;; esac; fi

timeout 90 rfork bash -c '
pass=0 fail=0
check() { d=$1; shift; if out=$("$@" 2>&1); then pass=$((pass+1)); echo "PASS $d"; else fail=$((fail+1)); echo "FAIL $d: $out"; fi; }

check "mount /srv/net /net"       p9 mount /srv/net /net
check "/net works"                sh -c "[ \"\$(ls1 /net)\" = \"cs dns tcp udp \" ]"
check "files-only http"           sh -c "9p/examples/httpd-once 8089 ok 2>/dev/null & sleep 0.3; timeout 5 9p/examples/hget 127.0.0.1!8089 / 2>/dev/null | grep -qx ok"

check "bind -a: union, old first" sh -c "p9 bind -a $T/a $T/u && [ \"\$(ls1 $T/u)\" = \"base both onlya \" ] && [ \"\$(cat $T/u/both)\" = u ]"
check "bind -b: new first"        sh -c "p9 bind -b $T/b $T/u && [ \"\$(ls1 $T/u)\" = \"base both onlya onlyb \" ] && [ \"\$(cat $T/u/both)\" = b ]"
check "no -c: create refused"     sh -c "! echo x > $T/u/new1"
check "bind -ac: create goes to c" sh -c "p9 bind -ac $T/c $T/u && echo new > $T/u/new2 && [ -e $T/c/new2 ] && [ ! -e $T/a/new2 ]"
check "ns shows the union"        sh -c "p9 ns | grep -q \"^bind -a $T/a $T/u\$\" && p9 ns | grep -q \"^bind $T/b $T/u\$\" && p9 ns | grep -q \"^bind -ac $T/c $T/u\$\""
check "unmount one member"        sh -c "p9 unmount $T/b $T/u && [ \"\$(cat $T/u/both)\" = u ] && [ ! -e $T/u/onlyb ] && [ -e $T/u/onlya ]"
check "rfork copies, child changes stay private" sh -c "
	rfork sh -c \"p9 bind -a $T/d $T/u && [ -e $T/u/onlyd ] && [ -e $T/u/onlya ]\" && [ ! -e $T/u/onlyd ] && [ -e $T/u/onlya ]"
check "mount -a /srv/net: dir + 9P union" sh -c "p9 mount -a /srv/net $T/m && [ \"\$(ls1 $T/m)\" = \"cs dns keep tcp udp \" ] && head -c 3 $T/m/tcp/clone | grep -q \"^[0-9]\""
check "ns shows mount -a"         sh -c "p9 ns | grep -q \"^mount -a /srv/net $T/m\$\""
check "unmount the srv member"    sh -c "p9 unmount /srv/net $T/m && [ \"\$(ls1 $T/m)\" = \"keep \" ]"
check "unmount whole union"       sh -c "p9 unmount $T/u && [ \"\$(ls1 $T/u)\" = \"base both \" ]"
check "ns after unmounts"         sh -c "! p9 ns | grep -q \" $T/u\$\""

printf "mount /srv/net /net\nbind -a \$T/a \$T/u2   # env expanded\nbogus line\n" > $T/nsfile
check "newns from a file"         sh -c "p9 newns -n $T/nsfile sh -c \"ls /net | grep -qx tcp && [ -e $T/u2/onlya ]\" 2>$T/newns.err"
check "newns reports bad lines"   grep -q "nsfile:3: unknown command" $T/newns.err
echo "inside: $pass passed, $fail failed"; exit $fail'
r=$?
sleep 0.3
echo "== after the namespace exits"
if grep -q "released" "$T/p9d.log"; then echo "PASS unions released when unmounted ($(grep -c released "$T/p9d.log"))"
else echo "FAIL no union was released"; r=1; fi
grep -q "$T" /proc/self/mountinfo && { echo "FAIL mounts leaked to host"; r=1; } || echo "PASS nothing leaked to the host"
exit $r
