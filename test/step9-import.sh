#!/bin/sh
# Step-9 test: import and export over dp9ik and TLS, between two p9d's on
# this machine: "far" exports, "near" imports, with real mounts.
#   ./dev.sh ./build.sh
#   P9D=$(guix build -f guix-tools.scm)/bin/p9d sg p9 -c "./dev.sh test/step9-import.sh"
# p9mountd takes only a store-built p9d (see step5-wsys.sh).
cd "$(dirname "$0")/.." || exit 1
T=$(mktemp -d "${TMPDIR:-/tmp}/p9imp.XXXXXX")
export T PATH="$PWD/bin:$PATH" P9MOUNTD=${P9MOUNTD:-/run/p9mountd.sock}
P9D=${P9D:-bin/p9d}
F= N= P= H=
trap 'kill $F $N $P $H 2>/dev/null; rm -rf "$T"' EXIT
waitfor() { for i in $(seq 50); do eval "$1" >/dev/null 2>&1 && return 0; sleep 0.1; done; return 1; }
pass=0 fail=0
t() { eval "$1"; }
check() { d=$1; shift; if out=$("$@" 2>&1); then pass=$((pass+1)); echo "PASS $d"; else fail=$((fail+1)); echo "FAIL $d: $out"; fi; }
[ -w "$P9MOUNTD" ] || { echo "SKIP: no access to $P9MOUNTD"; exit 0; }

mkdir -p "$T/far/srv" "$T/far/conf" "$T/far/ns" "$T/near/srv" "$T/near/conf" "$T/bad/srv" "$T/bad/conf" "$T/pub/sub" "$T/m"
umask 077
echo "key proto=dp9ik dom=test user=glenda !password='open sesame'" >"$T/far/conf/keys"
cp "$T/far/conf/keys" "$T/near/conf/keys"
echo "key proto=dp9ik dom=test user=glenda !password=wrong" >"$T/bad/conf/keys"
printf '/net rw glenda\n/srv/wsys rw glenda\n%s ro glenda\n%s rw glenda\n' "$T/pub" "$T/pub/sub" >"$T/far/conf/exports"
echo hello >"$T/pub/hello"; head -c 3000000 /dev/urandom >"$T/pub/big"
ln -s /etc/passwd "$T/pub/leak"
PORT=$((20000 + $$ % 10000 * 2)) # and the next one
$P9D -srv "$T/far/srv" -conf "$T/far/conf" -listen "tcp!127.0.0.1!$PORT" 2>"$T/far/log" & F=$!
$P9D -srv "$T/near/srv" -conf "$T/near/conf" 2>"$T/near/log" & N=$!
$P9D -srv "$T/bad/srv" -conf "$T/bad/conf" 2>"$T/bad/log" & H=$!
waitfor '[ -S "$T/near/srv/p9d" ] && [ -S "$T/bad/srv/p9d" ]' ; waitfor "grep -q listening $T/far/log"
A="127.0.0.1!$PORT"
near() { P9SRV=$T/near/srv p9 rfork sh -c "$1"; }
export A

check "import a directory"         near 'p9 import $A $T/pub $T/m && [ "$(cat $T/m/hello)" = hello ] && cmp $T/m/big $T/pub/big'
check "read-only"                  near 'p9 import $A $T/pub $T/m && ! (echo x >$T/m/hello) 2>/dev/null && ! (echo x >$T/m/new) 2>/dev/null && [ "$(cat $T/pub/hello)" = hello ]'
check "a link out of it is refused" near 'p9 import $A $T/pub $T/m && ls $T/m >/dev/null && ! cat $T/m/leak 2>/dev/null'
check "a tree below, read-write"   near 'p9 import $A $T/pub/sub $T/m && echo there >$T/m/f && [ "$(cat $T/pub/sub/f)" = there ] && rm $T/m/f && [ ! -e $T/pub/sub/f ]'
check "ns shows it"                near 'p9 import $A $T/pub $T/m && p9 ns | grep -q "^import .*$A.* .*$T/pub.* $T/m"'
mkdir "$T/u"; echo mine >"$T/u/mine"
check "in a union"                 near 'p9 import -a $A $T/pub $T/u && [ "$(cat $T/u/mine $T/u/hello | tr "\n" " ")" = "mine hello " ] && p9 ns | grep -q "^import -a .*$A.* $T/u"'
check "unmount it by name"         near 'p9 import $A $T/pub $T/m && p9 unmount "$A!$T/pub" $T/m && [ ! -e $T/m/hello ]'
check "and out of a union"         near 'p9 import -a $A $T/pub $T/u && p9 unmount "$A!$T/pub" $T/u && [ -e $T/u/mine ] && [ ! -e $T/u/hello ]'
check "not exported: refused"      near '! p9 import $A /etc $T/m 2>/dev/null'
check "wrong password"             env P9SRV="$T/bad/srv" p9 rfork sh -c '! p9 import $A $T/pub $T/m 2>$T/err && grep -q "authentication failed" $T/err'
check "the far side says why"      grep -q 'authentication failed' "$T/far/log"

# demo 2: connections leave from the far side
python3 -c 'import socket;s=socket.create_server(("127.0.0.1",'$((PORT+1))'));c,_=s.accept();c.sendall(b"got "+c.recv(100));c.close()' & S=$!
sleep 0.3
check "import /net, and connect by it" near 'p9 import $A /net $T/m && exec 3<>$T/m/tcp/clone && { read n <&3 || [ -n "$n" ]; } && echo "connect 127.0.0.1!'$((PORT+1))'" >&3 && exec 4<>$T/m/tcp/$n/data && printf ping >&4 && [ "$(head -c 8 <&4)" = "got ping" ]'
kill $S 2>/dev/null

# a window on another machine's screen
NAMESPACE=$T/far/ns bin/p9wm -b headless -size 800x600 -init none -srv "$T/far/srv" 2>"$T/wmlog" & P=$!
waitfor '[ -S "$T/far/srv/wsys" ]'
W="9p -a unix!$T/far/srv/wsys"
wins() { $W ls win | tr '\n' ' '; }
hdr() { printf '%11s %11d %11d %11d %11d ' "$@"; }
near 'p9 import $A /srv/wsys $T/m new:-r:100:100:308:308 && echo remote >$T/m/label && { printf "%11s %11d %11d %11d %11d " k8 0 0 200 200; head -c 40000 /dev/zero; } >$T/m/window && head -c 49 $T/m/mouse >$T/mouse; sleep 1' 2>"$T/rw" & R=$!
check "remote window: made, labelled" waitfor '[ -n "$(wins)" ] && [ "$($W read win/$(wins | tr -d " ")/label)" = remote ]'
check "remote window: drawn"       waitfor "[ \"\$($W read screen | tail -c +\$((61+4*(200*800+200))) | head -c 3 | od -An -tx1 | tr -d ' ')\" = 000000 ]"
sleep 0.3
echo mouse 150 160 0 | $W write ctl; echo mouse 151 161 1 | $W write ctl
check "remote window: its mouse"   waitfor "[ \$(wc -c <$T/mouse) = 49 ]"
wait $R
check "remote window: gone with the mount" waitfor '[ -z "$(wins)" ]'
check "nothing left mounted"       t '! grep -q "$T" /proc/self/mountinfo'
[ $fail = 0 ] || { echo "--- far"; tail -20 "$T/far/log"; echo "--- near"; tail "$T/near/log"; cat "$T/rw"; }
echo "$pass passed, $fail failed"
[ $fail = 0 ]
