#!/bin/sh
# Step-26 test: rcpu -h any and /srv/res. Three p9d's on this machine: two to
# run on ("a", "b"), one to ask from; a fourth in the list is down.
#   ./dev.sh ./build.sh; ./dev.sh test/step26-any.sh
# The make -j check needs p9mountd (our files on /mnt/term), run as step 9;
# the rest doesn't. /res by a mount is in step 16.
cd "$(dirname "$0")/.." || exit 1
T=$(mktemp -d "${TMPDIR:-/tmp}/p9any.XXXXXX")
export T PATH="$PWD/bin:$PATH"
P9D=${P9D:-bin/p9d}
A= B= N= J=
trap 'kill $J $A $B $N 2>/dev/null; rm -rf "$T"' EXIT
trap 'exit 1' INT TERM
waitfor() { for i in $(seq 80); do eval "$1" >/dev/null 2>&1 && return 0; sleep 0.1; done; return 1; }
pass=0 fail=0
check() { d=$1; shift; if out=$("$@" 2>&1); then pass=$((pass+1)); echo "PASS $d"; else fail=$((fail+1)); echo "FAIL $d: $out"; fi; }
t() { eval "$1"; }
umask 077
for m in a b near; do
	mkdir -p "$T/$m/srv" "$T/$m/conf"
	echo "key proto=dp9ik dom=test user=glenda !password='open sesame'" >"$T/$m/conf/keys"
	printf '/res ro glenda\ncpu rw glenda\n' >"$T/$m/conf/exports"
done
PORT=$((20000 + $$ % 20000))
up() { SHELL="$(command -v bash)" $P9D -srv "$T/$1/srv" -conf "$T/$1/conf" -listen "tcp!127.0.0.1!$2" 2>>"$T/$1/log" & }
up a $PORT; A=$!
up b $((PORT+1)); B=$!
$P9D -srv "$T/near/srv" -conf "$T/near/conf" 2>"$T/near/log" & N=$!
waitfor 'grep -q listening "$T/a/log" && grep -q listening "$T/b/log" && [ -S "$T/near/srv/p9d" ]'
any() { P9SRV=$T/near/srv p9 rcpu -n -h any "$@" </dev/null; }
where='basename ${P9SRV%/srv}' # which of the two it runs on

check "res: cores and load"        t '9p -a "unix!$T/a/srv/res" read cpu | grep -q "^cores [1-9]"'
check "no list: says so"           t '! any -c true 2>"$T/err" && grep -q "conf/cpus" "$T/err"'
printf '# down, then two\n127.0.0.1!%s\n127.0.0.1!%s\n127.0.0.1!%s glenda\n' $((PORT+2)) $PORT $((PORT+1)) >"$T/near/conf/cpus"
check "runs, past the one down"    t 'any -c "$where" | grep -qx "[ab]"'
check "exit status"                t 'any -c exit 7; [ $? = 7 ]'
for i in 1 2 3 4 5 6; do any -c "$where >$T/job$i; exec sleep 60" 2>/dev/null & J="$J $!"; done
check "six at once: three on each" waitfor '[ "$(cat "$T"/job* | sort | uniq -c | tr -s " \n" " ")" = " 3 a 3 b " ]'
kill $J; J=
if [ -w "${P9MOUNTD:=/run/p9mountd.sock}" ]; then
	export P9MOUNTD; . ./cc.sh
	mkdir "$T/src"
	cat >"$T/farcc" <<'Y'
#!/bin/sh
exec p9 rcpu -h any -c sh -c 'cd "/mnt/term$1" && shift && basename "${P9SRV%/srv}" >>../ran && exec COMPILER "$@"' sh "$PWD" "$@" </dev/null
Y
	sed -i "s|COMPILER|$CC|" "$T/farcc"; chmod +x "$T/farcc"
	for i in 1 2 3 4 5 6 7 8; do echo "int f$i(void) { return $i; }" >"$T/src/f$i.c"; done
	echo 'int f8(void); int main(void) { return f8(); }' >"$T/src/main.c"
	check "make -j: compiles there, files here" t 'P9SRV=$T/near/srv make -s -C "$T/src" -j8 CC="$T/farcc" -f - <<Y
prog: main.o f1.o f2.o f3.o f4.o f5.o f6.o f7.o f8.o
	$CC -o prog main.o f*.o
%.o: %.c
	\$(CC) -c -o \$@ \$<
Y
"$T/src/prog"; [ $? = 8 ]'
	check "make -j: on both"   t 'grep -q a "$T/ran" && grep -q b "$T/ran"'
else echo "SKIP make -j: no access to $P9MOUNTD"
fi
kill $A; wait $A 2>/dev/null; A=
check "one goes down: the other"   t 'for i in 1 2 3; do [ "$(any -c "$where")" = b ] || exit 1; done'
kill $B; wait $B 2>/dev/null; B=
check "all down: says why"         t '! any -c true 2>"$T/err" && grep -q "no machine to run on.*refused" "$T/err"'
up a $PORT; A=$!
waitfor '[ $(grep -c listening "$T/a/log") = 2 ]'
check "back at once"               t '[ "$(any -c "$where")" = a ]'
check "rexport: not to any"        t '! P9SRV=$T/near/srv timeout 5 p9 rexport -s x "$T" any 2>/dev/null'
[ $fail = 0 ] || for m in a b near; do echo "--- $m"; tail -20 "$T/$m/log"; done
echo "$pass passed, $fail failed"
[ $fail = 0 ]
