#!/bin/sh
# Step-0 mount spike. Needs the root helper running first (other terminal):
#   sudo ./bin/spikemount serve
# Then:  ./dev.sh spikes/step0-mount.sh
set -u
cd "$(dirname "$0")/.." || exit 1
H=${HELPER:-/run/p9mountd-spike.sock}
T=$(mktemp -d "${TMPDIR:-/tmp}/p9spike.XXXXXX")
trap 'kill $HP $UP 2>/dev/null; rm -rf "$T"' EXIT

mkdir -p "$T/a/sub" "$T/b" "$T/m1" "$T/m2" "$T/mu"
echo "from a" > "$T/a/both"; echo "only a" > "$T/a/x"; echo inner > "$T/a/sub/f"
echo "from b" > "$T/b/both"; echo "only b" > "$T/b/z"

bin/hello9p -a "$T/hello.sock" 2>"$T/hello.log" & HP=$!
bin/union9p -a "$T/union.sock" "$T/a" -c "$T/b" 2>"$T/union.log" & UP=$!
sleep 0.5

pass=0 fail=0
check() { # check "description" cmd...
	d=$1; shift
	if out=$("$@" 2>&1); then pass=$((pass+1)); echo "PASS $d"
	else fail=$((fail+1)); echo "FAIL $d: $out"; fi
}
[ -S "$H" ] || { echo "helper socket $H missing: run 'sudo ./bin/spikemount serve' first"; exit 1; }

echo "== policy: refused outside a namespace"
check "helper refuses caller in initial namespace" \
	sh -c "bin/spikemount client -s $H -m a -9 $T/hello.sock -t $T/m1 2>&1 | grep -q 'initial mnt namespace'"

echo "== inside rfork"
bin/rfork sh -c '
T='"$T"' H='"$H"'
pass=0 fail=0
check() { d=$1; shift; if out=$("$@" 2>&1); then pass=$((pass+1)); echo "PASS $d"; else fail=$((fail+1)); echo "FAIL $d: $out"; fi; }

check "method a: fd passing + move_mount"  bin/spikemount client -s $H -m a -9 $T/hello.sock -t $T/m1
check "method b: helper setns + move_mount" bin/spikemount client -s $H -m b -9 $T/hello.sock -t $T/m2
for m in m1 m2; do
	check "$m: ls" ls -l $T/$m
	check "$m: cat hello" sh -c "cat $T/$m/hello | grep -q \"hello from Linux 9P\""
	check "$m: echo > echo; cat echo" sh -c "echo via-$m > $T/$m/echo && grep -q via-$m $T/$m/echo"
	check "$m: read-only file refuses write" sh -c "! echo x > $T/$m/hello"
	check "$m: owner is me" sh -c "[ \$(stat -c %u $T/$m/hello) = \$(id -u) ]"
done
check "mount options nosuid,nodev" sh -c "grep \" $T/m1 \" /proc/self/mountinfo | grep -q nosuid,nodev"

echo "-- union through v9fs"
check "mount union"           bin/spikemount client -s $H -m a -9 $T/union.sock -t $T/mu
check "ls merges, dedups"     sh -c "[ \"\$(ls $T/mu | tr \"\\n\" \" \")\" = \"both sub x z \" ]"
check "both comes from a"     sh -c "grep -q \"from a\" $T/mu/both"
check "z comes from b"        sh -c "grep -q \"only b\" $T/mu/z"
check "cd below union"        sh -c "cd $T/mu/sub && grep -q inner f && cd .. && [ -e x ]"
check "create goes to -c (b)" sh -c "echo new > $T/mu/new && [ -e $T/b/new ] && [ ! -e $T/a/new ]"
check "append + read back"    sh -c "echo more >> $T/mu/new && [ \$(wc -l < $T/mu/new) = 2 ]"
check "mkdir in union"        sh -c "mkdir $T/mu/d && [ -d $T/b/d ]"
check "rename"                sh -c "mv $T/mu/new $T/mu/renamed && [ -e $T/b/renamed ] && [ ! -e $T/b/new ]"
check "truncate"              sh -c ": > $T/mu/renamed && [ ! -s $T/b/renamed ]"
check "chmod"                 sh -c "chmod 600 $T/mu/renamed && [ \$(stat -c %a $T/b/renamed) = 600 ]"
check "rm + rmdir"            sh -c "rm $T/mu/renamed && rmdir $T/mu/d && [ ! -e $T/b/renamed ]"
check "rm nonempty dir fails" sh -c "! rmdir $T/mu/sub"
check "file change seen live (cache=none)" sh -c "echo changed > $T/a/x && grep -q changed $T/mu/x"
echo "inside: $pass passed, $fail failed"
exit $fail
'
inner=$?

echo "== outside again"
check "mounts invisible on host" sh -c "! grep -q $T /proc/self/mountinfo"

echo "outside: $pass passed, $fail failed; inside failures: $inner"
echo "--- server logs:"; cat "$T/hello.log" "$T/union.log"
[ $fail -eq 0 ] && [ $inner -eq 0 ]
