#!/bin/sh
# Step-18 test: import, /net, rcpu and rexport between two real machines, this
# one ("here") and one reached by ssh ("far"), both ways.
#   ./dev.sh ./build.sh
#   P9D=$(guix build -f guix-tools.scm)/bin/p9d FAR=user@host sg p9 -c "./dev.sh spikes/step18-two.sh"
# FAR needs ssh with a key, and nothing installed: p9 and p9d are copied to a
# new directory in FARDIR (default: its home) and removed at the end. FARWM is
# a p9wm there, if there is one, for the window tests. Without p9mountd there,
# only this side mounts. Both sides listen for the length of the test, with a
# new random password. No sound, camera or screen is asked for.
cd "$(dirname "$0")/.." || exit 1
: "${FAR:?want FAR=user@host}"
T=$(mktemp -d "${TMPDIR:-/tmp}/p9two.XXXXXX")
export T PATH="$PWD/bin:$PATH" P9MOUNTD=${P9MOUNTD:-/run/p9mountd.sock}
P9D=${P9D:-bin/p9d} MB=${MB:-2}	# size of the big file: 9 copies cross the network
N= B= X= S= R= FP= FW=
far() { timeout 25 ssh -o BatchMode=yes -o ConnectTimeout=8 -o ControlMaster=auto -o ControlPath="$T/ssh" -o ControlPersist=60 "$FAR" "$@"; }
end() {
	kill $N $B $X $S 2>/dev/null
	case $R in */p9two.*) far "kill $FP $FW 2>/dev/null; rm -rf '$R'";; esac
	ssh -o ControlPath="$T/ssh" -O exit "$FAR" 2>/dev/null
	rm -rf "$T"
}
trap end EXIT
trap 'exit 1' INT TERM
waitfor() { for i in $(seq 50); do eval "$1" >/dev/null 2>&1 && return 0; sleep 0.1; done; return 1; }
pass=0 fail=0
now() { date +%s%N; }
check() { # each step has a time limit of its own (far, near, cpu)
	d=$1 began=$(now); shift
	if out=$("$@" 2>&1); then pass=$((pass+1)) r="PASS $d"; else fail=$((fail+1)) r="FAIL $d: $out"; fi
	echo "$r ($((($(now) - began) / 1000000)) ms)"
}
t() { eval "$1"; }
[ -w "$P9MOUNTD" ] || { echo "SKIP: no access to $P9MOUNTD"; exit 0; }

R=$(far "mktemp -d \"${FARDIR:-\$HOME}/p9two.XXXXXX\"") || { echo "no ssh to $FAR"; exit 1; }
set -- $(far 'echo $SSH_CONNECTION; hostname')
HERE=$1 THERE=$3 FARNAME=$5
echo "here $HERE, far $THERE ($FARNAME, $R)"
umask 077
mkdir -p "$T/srv" "$T/conf" "$T/bad/srv" "$T/bad/conf" "$T/pub" "$T/m"
PW=$(od -An -N16 -tx1 /dev/urandom | tr -d ' \n')
echo "key proto=dp9ik dom=test user=glenda !password=$PW" >"$T/conf/keys"
echo "key proto=dp9ik dom=test user=glenda !password=wrong" >"$T/bad/conf/keys"
printf '%s rw glenda\n/srv/theirs rw glenda\ncpu rw glenda\npost rw glenda\n' "$T/pub" >"$T/conf/exports"
echo "of here" >"$T/pub/hello"
head -c $((MB * 1000000)) /dev/urandom >"$T/pub/big"
export SUM="$(md5sum <"$T/pub/big")"

far "umask 077; mkdir -p '$R/bin' '$R/srv' '$R/conf' '$R/pub'; echo 'of far' >'$R/pub/hello'"
tar -C bin -czf - p9 p9d | far "tar -C '$R/bin' -xzf -"
scp -q -o ControlPath="$T/ssh" "$T/conf/keys" "$FAR:$R/conf/keys"
scp -q -o ControlPath="$T/ssh" "$T/pub/big" "$FAR:$R/pub/big"
printf '%s ro glenda\n%s/w rw glenda\n/net rw glenda\n/srv/mine rw glenda\n/srv/wsys rw glenda\n/proc ro glenda\n/sd ro glenda\ncpu rw glenda\npost rw glenda\n' "$R/pub" "$R/pub" |
	far "mkdir '$R/pub/w'; cat >'$R/conf/exports'"
PORT=$((20000 + $$ % 20000)); export A="$THERE!$PORT" R
farup() { # start p9d there
	FP=$(far "cd '$R'; nohup bin/p9d -srv '$R/srv' -conf '$R/conf' -listen 'tcp!$THERE!$PORT' >>log 2>&1 </dev/null & echo \$!")
	n=$((n+1)); waitfor "far \"[ \\\$(grep -c 'listening on' $R/log) = $n ]\""
}
n=0; farup || { echo "p9d there:"; far "cat $R/log"; exit 1; }
$P9D -srv "$T/srv" -conf "$T/conf" -listen "tcp!$HERE!$PORT" 2>"$T/log" & N=$!
$P9D -srv "$T/bad/srv" -conf "$T/bad/conf" 2>"$T/bad/log" & B=$!
waitfor '[ -S "$T/srv/p9d" ] && [ -S "$T/bad/srv/p9d" ]'; waitfor 'grep -q listening "$T/log"'
near() { P9SRV=$T/srv timeout 25 p9 rfork sh -c "$1"; }
cpu() { P9SRV=$T/srv timeout 25 p9 rcpu -h "$A" "$@" </dev/null; }
farp9() { far "P9SRV='$R/srv' '$R/bin/p9' $*"; }

# ---- files
check "import a directory"         near 'p9 import $A $R/pub $T/m && [ "$(cat $T/m/hello)" = "of far" ]'
check "$MB MB, intact" near 'p9 import $A $R/pub $T/m && [ "$(md5sum <$T/m/big)" = "$SUM" ]'
check "read-only"                  near 'p9 import $A $R/pub $T/m && ! (echo x >$T/m/new) 2>/dev/null'
check "write $MB MB"               near 'p9 import $A $R/pub/w $T/m && cat $T/pub/big >$T/m/big'
check "it got there"               t '[ "$(far md5sum "<$R/pub/w/big")" = "$SUM" ]'
check "50 small files, made and read" near 'p9 import $A $R/pub/w $T/m && mkdir $T/m/d && for i in $(seq 50); do echo $i >$T/m/d/$i; done && [ "$(cat $T/m/d/* | sort -n | md5sum)" = "$(seq 50 | md5sum)" ] && rm -r $T/m/d'
check "wrong password"             t '! P9SRV=$T/bad/srv p9 rfork sh -c "p9 import \$A \$R/pub \$T/m" 2>"$T/err" && grep -q "authentication failed" "$T/err"'
check "not exported: refused"      near '! p9 import $A /etc $T/m 2>/dev/null'

# ---- its network: the other end sees the far machine's address
python3 -c 'import socket,sys
s=socket.create_server((sys.argv[1],0)); print(s.getsockname()[1],flush=True)
c,a=s.accept(); c.sendall(a[0].encode()+b"\n"); c.close()' "$HERE" >"$T/sport" & S=$!
waitfor '[ -s "$T/sport" ]'; export TO="$HERE!$(cat "$T/sport")" THERE
check "import /net, and connect from there" near 'p9 import $A /net $T/m && exec 3<>$T/m/tcp/clone && { read n <&3 || [ -n "$n" ]; } && echo "connect $TO" >&3 && exec 4<>$T/m/tcp/$n/data && read who <&4 && [ "$who" = "$THERE" ]'

# ---- processes, disks
check "its processes"              near 'p9 import $A /proc $T/m && grep -q p9d $T/m/'"$FP"'/args'
check "its disks"                  near 'p9 import $A /sd $T/m && cat $T/m/sdctl >/dev/null'

# ---- rcpu from here
check "rcpu: runs there"           t '[ "$(cpu -n -c hostname)" = "$FARNAME" ]'
check "rcpu: exit status"          t 'cpu -n -c exit 7; [ $? = 7 ]'
check "rcpu: $MB MB in"            t '[ "$(P9SRV=$T/srv p9 rcpu -n -h "$A" -c md5sum <"$T/pub/big")" = "$SUM" ]'
check "rcpu: $MB MB out"           t '[ "$(cpu -n -c "cat $R/pub/big" | md5sum)" = "$SUM" ]'
P9SRV=$T/srv p9 rcpu -n -h "$A" -c "echo \$\$ >$R/pid; exec sleep 61" </dev/null 2>/dev/null & X=$!
waitfor 'far "[ -s $R/pid ]"'; kill -KILL $X
check "rcpu: gone with the client" waitfor 'far "! kill -0 \$(cat $R/pid)"'
if far '[ -w /run/p9mountd.sock ]'; then
	check "rcpu: our files there"  t '[ "$(cpu -c cat "/mnt/term$T/pub/hello")" = "of here" ]'
else echo "SKIP rcpu with our files there: no p9mountd on $FARNAME"
fi

# ---- rcpu from there: its command runs here, with its files on /mnt/term
check "rcpu from there"            t '[ "$(farp9 rcpu -h "$HERE!$PORT" -c hostname "</dev/null")" = "$(hostname)" ]'
check "rcpu from there: its files here" t '[ "$(farp9 rcpu -h "$HERE!$PORT" -c "cat /mnt/term$R/pub/hello" "</dev/null")" = "of far" ]'
check "rcpu from there: $MB MB by /mnt/term" t '[ "$(farp9 rcpu -h "$HERE!$PORT" -c "md5sum" "/mnt/term$R/pub/big" "</dev/null" | cut -c1-32)" = "$(echo "$SUM" | cut -c1-32)" ]'

# ---- rexport, both ways
P9SRV=$T/srv p9 rexport -s mine "$T/pub" "$A" 2>/dev/null & X=$!
waitfor 'far "[ -S $R/srv/mine ]"'
check "rexport, and back by import" near 'p9 import $A /srv/mine $T/m && [ "$(cat $T/m/hello)" = "of here" ] && echo x >$T/m/new && [ "$(cat $T/pub/new)" = x ]'
kill $X; check "rexport: ends"     waitfor 'far "[ ! -e $R/srv/mine ]"'
far "P9SRV='$R/srv' nohup '$R/bin/p9' rexport -s theirs '$R/pub' '$HERE!$PORT' >/dev/null 2>&1 </dev/null & echo \$! >'$R/rx'"
waitfor '[ -S "$T/srv/theirs" ]'
check "rexport from there"         near 'p9 mount /srv/theirs $T/m && [ "$(cat $T/m/hello)" = "of far" ] && [ "$(md5sum <$T/m/big)" = "$SUM" ]'
far "kill \$(cat '$R/rx')"
check "rexport from there: ends"   waitfor '[ ! -e "$T/srv/theirs" ]'

# ---- a window on the far screen
if [ -n "$FARWM" ]; then
	FW=$(far "cd '$R'; mkdir ns; NAMESPACE='$R/ns' nohup '$FARWM' -b headless -size 800x600 -init none -srv '$R/srv' >wmlog 2>&1 </dev/null & echo \$!")
	waitfor 'far "[ -S $R/srv/wsys ]"'
	near 'p9 import $A /srv/wsys $T/m && : >$T/seen; while [ ! -e $T/over ]; do cp $T/m/screen $T/s.new && mv $T/s.new $T/s; ls $T/m/win >$T/wins; [ ! -s $T/say ] || { cat $T/say >$T/m/ctl; rm $T/say; }; sleep 0.2; done' 2>"$T/watch" & W=$!
	near 'p9 import $A /srv/wsys $T/m new:-r:100:100:308:308 && echo remote >$T/m/label && { printf "%11s %11d %11d %11d %11d " k8 0 0 200 200; head -c 40000 /dev/zero; } >$T/m/window && head -c 49 $T/m/mouse >$T/mouse; sleep 1' 2>"$T/rw" & X=$!
	check "far window: made"       waitfor '[ -s "$T/wins" ]'
	check "far window: drawn"      waitfor '[ "$(tail -c +$((61+4*(200*800+200))) "$T/s" | head -c 3 | od -An -tx1 | tr -d " ")" = 000000 ]'
	echo "mouse 150 160 0" >"$T/say.new"; mv "$T/say.new" "$T/say"; waitfor '[ ! -e "$T/say" ]'
	echo "mouse 151 161 1" >"$T/say.new"; mv "$T/say.new" "$T/say"
	check "far window: its mouse"  waitfor '[ "$(wc -c <"$T/mouse")" = 49 ]'
	wait $X
	check "far window: gone with the mount" waitfor '[ ! -s "$T/wins" ]'
	: >"$T/over"; wait $W
	far "kill $FW"; FW=
else echo "SKIP a window there: no FARWM"
fi

# ---- the far p9d goes away and comes back
near 'p9 import $A $R/pub $T/m && exec 3<$T/m/hello && head -c 2 <&3 >$T/r1 && : >$T/go && while [ ! -e $T/back ]; do sleep 0.1; done; cat <&3 >$T/r2; cat $T/m/hello >$T/r3; : >$T/end' & X=$!
waitfor '[ -e "$T/go" ]'; far "kill $FP"; waitfor "far '! kill -0 $FP'"; farup; : >"$T/back"
check "import goes on after a restart there" waitfor '[ -e "$T/end" ] && [ "$(cat "$T/r1" "$T/r2")" = "of far" ] && [ "$(cat "$T/r3")" = "of far" ]'
# it stalls for 3 seconds, as a bad network does
near 'p9 import $A $R/pub $T/m && : >$T/go2 && md5sum <$T/m/big >$T/sum2' & X=$!
waitfor '[ -e "$T/go2" ]'; far "kill -STOP $FP; sleep 3; kill -CONT $FP"
check "import survives a stall"    waitfor '[ "$(cat "$T/sum2")" = "$SUM" ]'
check "nothing left mounted"       t '! grep -q "$T" /proc/self/mountinfo'
[ $fail = 0 ] || { echo "--- far"; far "tail -30 $R/log"; echo "--- here"; tail -20 "$T/log"; cat "$T/rw" "$T/watch" 2>/dev/null; }
echo "$pass passed, $fail failed"
[ $fail = 0 ]
