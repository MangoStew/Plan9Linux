#!/bin/sh
# Step-35 test: import -ssh and exportfs, through a real sshd of ours on
# this machine, with keys made for it, and real mounts.
#   ./dev.sh ./build.sh
#   P9D=$(guix build -f guix-tools.scm)/bin/p9d sg p9 -c "./dev.sh test/step35-ssh.sh"
# HOME is an empty one there, so that nobody's .bashrc has a say.
# p9mountd takes only a store-built p9d (see step5-wsys.sh). P9: another p9. Needs sshd.
cd "$(dirname "$0")/.." || exit 1
T=$(mktemp -d "${TMPDIR:-/tmp}/p9ssh.XXXXXX")
P9=${P9:-$PWD/bin/p9} P9MOUNTD=${P9MOUNTD:-/run/p9mountd.sock} P9D=${P9D:-bin/p9d}
export T P9 P9MOUNTD
S= F= N= W=
trap 'kill $S $F $N $W 2>/dev/null; rm -rf "$T"' EXIT
waitfor() { for i in $(seq 50); do eval "$1" >/dev/null 2>&1 && return 0; sleep 0.1; done; return 1; }
pass=0 fail=0
check() { d=$1; shift; if out=$("$@" 2>&1); then pass=$((pass+1)); echo "PASS $d"; else fail=$((fail+1)); echo "FAIL $d: $out"; fi; }
[ -w "$P9MOUNTD" ] || { echo "SKIP: no access to $P9MOUNTD"; exit 0; }
SSHD=$(command -v sshd) SSH=$(command -v ssh) || { echo "SKIP: no sshd or ssh"; exit 0; }

umask 077
mkdir -p "$T/far" "$T/near" "$T/bin" "$T/pub/sub" "$T/m" "$T/home"
echo hello >"$T/pub/hello"; echo deep >"$T/pub/sub/deep"; head -c 3000000 /dev/urandom >"$T/pub/big"
mkdir "$T/pub/it's here"; echo odd >"$T/pub/it's here/f"; ln -s /etc/passwd "$T/pub/leak"
for k in host key only other; do ssh-keygen -q -t ed25519 -N '' -f "$T/$k"; done
{ cat "$T/key.pub"; echo "restrict,command=\"$P9 exportfs -r $T/pub\" $(cat "$T/only.pub")"; } >"$T/auth"
PORT=$((20000 + $$ % 20000))
cat >"$T/sshd.conf" <<X
Port $PORT
ListenAddress 127.0.0.1
HostKey $T/host
AuthorizedKeysFile $T/auth
PidFile none
StrictModes no
PasswordAuthentication no
KbdInteractiveAuthentication no
SetEnv P9SRV=$T/far HOME=$T/home
X
"$SSHD" -D -e -f "$T/sshd.conf" 2>"$T/sshd.log" & S=$!
echo "[127.0.0.1]:$PORT $(cat "$T/host.pub")" >"$T/known"
# p9d finds this ssh first: ours, but not the user's keys and settings
cat >"$T/bin/ssh" <<X
#!$(command -v sh)
exec $SSH -F none -o IdentitiesOnly=yes -o IdentityFile=\$(cat $T/use) -o UserKnownHostsFile=\$(cat $T/knows) "\$@"
X
chmod +x "$T/bin/ssh"; echo "$T/key" >"$T/use"; echo "$T/known" >"$T/knows"
$P9D -srv "$T/far" -conf "$T" 2>"$T/far.log" & F=$!
PATH="$T/bin:$PATH" $P9D -srv "$T/near" -conf "$T" 2>"$T/near.log" & N=$!
waitfor '[ -S "$T/near/p9d" ] && [ -S "$T/far/p9d" ]'; waitfor 'grep -q listening "$T/sshd.log"'
export H="127.0.0.1!$PORT"
near() { P9SRV=$T/near timeout 60 "$P9" rfork sh -c 'i() { "$P9" import -ssh -p "$P9" "$@"; }; '"$1"; }

check "a directory"            near 'i $H $T/pub $T/m && [ "$(cat $T/m/hello)" = hello ] && cmp $T/m/big $T/pub/big'
check "written, too"           near 'i $H $T/pub $T/m && echo there >$T/m/f && [ "$(cat $T/pub/f)" = there ] && rm $T/m/f && [ ! -e $T/pub/f ]'
check "a link out of it: no"   near 'i $H $T/pub $T/m && ls $T/m >/dev/null && ! cat $T/m/leak 2>/dev/null'
export Q="$T/pub/it's here"
check "a quote in its name: p9mountd won't" near '! i $H "$Q" $T/m 2>$T/err && grep -q "p9mountd: label" $T/err'
check "ssh!host is the same"   near '"$P9" import -p "$P9" "ssh!$H" $T/pub $T/m && [ "$(cat $T/m/hello)" = hello ]'
check "ns prints it"           near 'i $H $T/pub $T/m && "$P9" ns | grep -q "^import .*ssh!127.0.0.1!.* .*$T/pub.* $T/m"'
check "unmount by name"        near 'i $H $T/pub $T/m && "$P9" unmount "ssh!$H!$T/pub" $T/m && [ ! -e $T/m/hello ]'
check "no such directory"      near '! i $H $T/none $T/m 2>$T/err && grep -q "no such file" $T/err'
check "no such service"        near '! i $H /srv/none $T/m 2>$T/err && grep -q "no service none" $T/err'
check "no p9 there"            near '! "$P9" import -ssh -p /none/p9 $H $T/pub $T/m 2>$T/err && grep -qi "/none/p9.*\(no such\|not found\)" $T/err'
check "not the control socket" near '! i $H /srv/p9d $T/m 2>/dev/null'
check "rcpu says it can't"     near '! "$P9" rcpu -h "ssh!$H" -c true 2>$T/err && grep -q "is for import" $T/err'

python3 -c 'import socket;s=socket.create_server(("127.0.0.1",'$((PORT+1))'));c,_=s.accept();c.sendall(b"got "+c.recv(100));c.close()' & W=$!
sleep 0.3
check "/net, and connect by it" near 'i $H /net $T/m && exec 3<>$T/m/tcp/clone && { read n <&3 || [ -n "$n" ]; } && echo "connect 127.0.0.1!'$((PORT+1))'" >&3 && exec 4<>$T/m/tcp/$n/data && printf ping >&4 && [ "$(head -c 8 <&4)" = "got ping" ]'
check "below a service"        near 'i $H /proc $T/m && grep -q p9 $T/m/'$N'/args && i $H /net/tcp $T/m && ls $T/m | grep -q clone'

# lost: the ssh dies, and the next use makes another
check "made again when lost"   near 'i $H $T/pub $T/m && cat $T/m/hello >/dev/null && kill $(pgrep -f "ssh -F none .*$T/pub") && sleep 0.5 && [ "$(cat $T/m/sub/deep)" = deep ] && grep -q "connecting again: done" $T/near.log'

echo "$T/other" >"$T/use"
check "an unknown key"         near '! i $H $T/pub $T/m 2>$T/err && grep -q "Permission denied" $T/err'
echo "$T/key" >"$T/use"; echo /dev/null >"$T/knows"
check "an unknown host"        near '! i $H $T/pub $T/m 2>$T/err && grep -q "Host key verification failed" $T/err'
echo "$T/known" >"$T/knows"; echo "$T/only" >"$T/use"
check "a key for one tree gets that one" near 'i $H /etc $T/m && [ "$(cat $T/m/hello)" = hello ] && [ ! -e $T/m/passwd ]'
check "and only to read"       near 'i $H /etc $T/m && ! (echo x >$T/m/hello) 2>/dev/null && ! (echo x >$T/m/new) 2>/dev/null && [ "$(cat $T/pub/hello)" = hello ]'

check "no ssh is left"         waitfor '! pgrep -f "exportfs .$T/pub"'
[ $fail = 0 ] || { echo "--- sshd"; tail -5 "$T/sshd.log"; echo "--- near"; tail -5 "$T/near.log"; }
echo "$pass passed, $fail failed"
[ $fail = 0 ]
