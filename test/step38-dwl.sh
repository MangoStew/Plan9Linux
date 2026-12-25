#!/bin/sh
# Step-38 test, headless: experiments/dwlfs, p9wm's files for a dwl with
# wmsock.c in it. It needs that dwl, and foot, wl-copy and wl-paste in PATH:
#   cp -r ~/src/dwl /tmp/dwl && experiments/dwlfs/dwl/patch.sh /tmp/dwl && make -C /tmp/dwl
#   DWL=/tmp/dwl/dwl ./dev.sh test/step38-dwl.sh
# (that dwl's autostart, if it has one, empty). WLR_RENDERER=pixman or gles2
# chooses who draws. With $BIN, dwlfs and p9msg are taken from there and not
# built; $P9WM is a p9wm to try tile.sh with (bin/p9wm); $SMALL=1, for a slow
# machine, leaves the 3 MB snarf out.
cd "$(dirname "$0")/.." || exit 1
[ -x "${DWL:-}" ] || { echo "SKIP: no \$DWL"; exit 0; }
for i in foot wl-copy wl-paste; do command -v $i >/dev/null || { echo "SKIP: no $i"; exit 0; }; done
T=$(mktemp -d "${TMPDIR:-/tmp}/dwlfs.XXXXXX")
P= F= E=
trap 'kill $E $F $P 2>/dev/null; wait $P 2>/dev/null; rm -rf "$T"' EXIT
if [ -z "${BIN:-}" ]; then
	BIN=$T/bin
	go build -o "$BIN/" ./experiments/dwlfs ./gui/tools/p9msg || exit 1
fi
mkdir -p "$T/srv" "$T/run" "$T/home"
chmod 700 "$T/run" "$T/srv"
export XDG_RUNTIME_DIR=$T/run P9SRV=$T/srv HOME=$T/home T BIN DWL
export PATH=$BIN:$PATH
unset WAYLAND_DISPLAY DISPLAY
export WLR_BACKENDS=headless WLR_LIBINPUT_NO_DEVICES=1 WLR_HEADLESS_OUTPUTS=2 WLR_RENDERER=${WLR_RENDERER:-pixman}
m() { "$BIN/p9msg" "$@"; }
r() { m -r "$1"; }
w() { m -w "$@"; }
waitfor() { for i in $(seq 60); do eval "$1" >/dev/null 2>&1 && return 0; sleep 0.1; done; return 1; }
pass=0 fail=0
t() { eval "$1"; }
check() { d=$1; shift; if out=$("$@" 2>&1); then pass=$((pass+1)); echo "PASS $d"; else fail=$((fail+1)); echo "FAIL $d: $out"; fi; }
ev() { waitfor "grep -qx -- '$1' $T/ev"; }		# an event came
evs() { grep -cE -- "$1" "$T/ev"; }
geo() { r win/$1/ctl | awk '{ print $1, $2, $3, $4 }'; }
state() { r win/$1/ctl | awk '{ print $5, $6 }'; }
order() { m -l win | tr '\n' ' '; }
# a window with this title, that stays
term() { m new foot -T "$1" sh -c "'exec sleep 600'"; }
num() { sed -n "s/^label \([0-9]*\) $1\$/\1/p" "$T/ev" | tail -n 1; }

"$DWL" >"$T/dwl.log" 2>&1 & P=$!
waitfor 'ls $T/run/wayland-*.wm'
export WAYLAND_DISPLAY=$(cd "$T/run" && ls | sed -n 's/\.wm$//p')
check "the socket is ours only"   t "[ \$(stat -c %a $T/run/$WAYLAND_DISPLAY.wm) = 600 ]"
check "no dwl: says so"           t "WAYLAND_DISPLAY=none $BIN/dwlfs 2>&1 | grep -q wmsock.c"
"$BIN/dwlfs" 2>"$T/log" & F=$!
waitfor '[ -S $T/srv/wsys ]'
check "a second dwlfs: refused"   t "$BIN/dwlfs 2>&1 | grep -q another"
m -f event >"$T/ev" 2>/dev/null & E=$!
sleep 0.3

check "outputs: two monitors"     t "[ \$(r outputs | wc -l) = 2 ] && [ \$(r outputs | grep -c ' 1\$') = 1 ]"
check "ctl: no window"            t "[ \$(r ctl | awk '{ print NF, \$5 }' | tr ' ' _) = 5_0 ]"
check "ctl: nonsense"             t "! m frobnicate"
check "ctl: new with a place"     t "m new -r 1 1 200 200 foot 2>&1 | grep -q 'places new windows'"

# windows come
term one; waitfor '[ -n "$(num one)" ]'; A=$(num one)
check "event: new, label"         t "[ -n '$A' ] && ev 'new $A' && ev 'label $A one'"
check "event: focus"              ev "focus $A"
check "event: geom, as ctl says"  t "waitfor \"grep -qx \\\"geom $A \$(geo $A)\\\" $T/ev\""
term two; waitfor '[ -n "$(num two)" ]'; B=$(num two)
check "a second window"           t "[ -n '$B' ] && [ '$B' != '$A' ] && ev 'focus $B'"
check "ctl: the current one"      t "[ \$(r ctl | awk '{ print \$5 }') = $B ]"
check "win/N/ctl: current or not" t "[ \"\$(state $B)\" = 'current visible' ] && [ \"\$(state $A)\" = 'notcurrent visible' ]"
check "win/N: none such"          t "! r win/99/ctl && ! r win/0$A/ctl"
check "both tiled: side by side"  t "[ \"\$(geo $A)\" != \"\$(geo $B)\" ]"

# label
check "label"                     t "[ \"\$(r win/$A/label)\" = one ]"
w win/$A/label 'my own  name'
check "label: written"            t "[ \"\$(r win/$A/label)\" = 'my own  name' ] && ev 'label $A my own  name'"
m new foot -T first sh -c "'sleep 1; printf \"\\033]0;caf\\303\\251 \\001x\\007\"; exec sleep 600'"
check "label: the program's news" t "waitfor '[ -n \"\$(num \"café.*\")\" ]'"
C=$(num "café.*")
w win/$C/ctl delete
check "delete: closed"            t "ev 'close $C' && ! r win/$C/ctl"

# where they are
w win/$A/ctl move 40 50
check "move: a tiled window"      t "[ \"\$(geo $A | cut -d' ' -f1,2)\" = '40 50' ]"
w win/$A/ctl resize 100 120 700 520
check "resize"                    t "[ \"\$(geo $A)\" = '100 120 700 520' ] && ev 'geom $A 100 120 700 520'"
sleep 0.7
check "resize: and it stays"      t "[ \"\$(geo $A)\" = '100 120 700 520' ]"
check "move: off the screen"      t "! w win/$A/ctl move 90000 0"
check "resize: nothing"           t "! w win/$A/ctl resize 5 5 5 90"
check "resize: absurd"            t "! w win/$A/ctl resize -2147483648 0 2147483647 9"
check "wctl: nonsense"            t "! w win/$A/ctl fly && ! w win/$A/ctl move 1 && ! w win/$A/ctl move 1 2 3"
check "refused: it is where it was" t "[ \"\$(geo $A)\" = '100 120 700 520' ]"
O2=$(r outputs | awk '$2 > 0 { print $2; exit }')
w win/$A/ctl move $((O2 + 60)) 70
check "move: to the other monitor" t "[ \"\$(geo $A | cut -d' ' -f1,2)\" = '$((O2 + 60)) 70' ] && [ \"\$(state $A | cut -d' ' -f2)\" = visible ]"
w win/$A/ctl move 100 120
G=$(geo $B)
w win/$B/ctl full 1
check "full 1: a monitor's size"  t "[ \"\$(geo $B)\" = \"\$(r outputs | awk '\$2 == 0 { print \$2, \$3, \$4, \$5 }')\" ]"
w win/$B/ctl full 0
check "full 0: as before"         t "[ \"\$(geo $B)\" = '$G' ]"

# focus, stacking
w win/$A/ctl current
check "current"                   t "ev 'focus $A' && [ \"\$(state $A)\" = 'current visible' ]"
w win/$B/ctl focus
check "focus"                     t "[ \"\$(state $B)\" = 'current visible' ]"
term three; waitfor '[ -n "$(num three)" ]'; D=$(num three)
w win/$D/ctl move 300 300
check "win: lists them"           t "[ \$(m -l win | sort -n | tr -d '\n') = $A$B$D ]"
w win/$A/ctl top
check "top"                       t "order | grep -q ' $A \$'"
w win/$A/ctl bottom; w win/$D/ctl top
check "bottom"                    t "order | grep -q '$A .*$D \$' && [ \"\$(state $D | cut -d' ' -f2)\" = visible ]"

# hide
w win/$A/ctl hide
check "hide"                      t "ev 'hide $A' && [ \"\$(state $A)\" = 'notcurrent hidden' ]"
check "hide: twice is once"       t "w win/$A/ctl hide && [ \$(evs '^hide $A\$') = 1 ]"
check "hide: focus doesn't show it" t "w win/$A/ctl focus && [ \"\$(state $A)\" = 'notcurrent hidden' ]"
w win/$A/ctl show
check "show: without the keyboard" t "ev 'unhide $A' && [ \"\$(state $A)\" = 'notcurrent visible' ]"
w win/$A/ctl hide; w win/$A/ctl current
check "current: shows a hidden one" t "[ \"\$(state $A)\" = 'current visible' ]"
w win/$A/ctl hide; w win/$A/ctl unhide
check "unhide: where it was"      t "[ \"\$(state $A)\" = 'current visible' ] && [ \"\$(geo $A)\" = '100 120 700 520' ]"

# snarf
w snarf 'from the file'
check "snarf: a program pastes"   t "[ \"\$(timeout 5 wl-paste -n)\" = 'from the file' ]"
check "snarf: read back"          t "[ \"\$(r snarf)\" = 'from the file' ]"
printf 'from a program\n!é' | wl-copy
check "snarf: a program copied"   t "waitfor '[ \"\$(r snarf)\" = \"\$(printf \"from a program\\n!é\")\" ]'"
printf '!not an error' | wl-copy
check "snarf: begins with !"      t "waitfor '[ \"\$(r snarf)\" = \"!not an error\" ]'"
printf x | wl-copy -t image/png
check "snarf: no text there"      t "waitfor '[ -z \"\$(r snarf)\" ]'"
if [ -z "${SMALL:-}" ]; then
	head -c 2300000 /dev/urandom | base64 >"$T/big"
	wl-copy -t text/plain <"$T/big"; sleep 0.5
	check "snarf: 3 MB from a program" t "r snarf | cmp - $T/big"
	w snarf small
	check "snarf: then small again" t "[ \"\$(timeout 5 wl-paste -n)\" = small ]"
fi
# a program that has it and says nothing: dwl goes on meanwhile
wl-copy hello; sleep 0.3
Q=
for i in $(pgrep -f "wl-copy hello"); do	# ours, not of a test beside this one
	tr '\0' '\n' <"/proc/$i/environ" 2>/dev/null | grep -qx "XDG_RUNTIME_DIR=$T/run" && Q=$i
done
check "snarf: a program to stop"  kill -STOP "$Q"
( r snarf >"$T/late" 2>&1; echo $? >"$T/late.status" ) &
sleep 0.3
check "snarf: it is stuck, the rest goes on" t "[ ! -e $T/late.status ] && timeout 1 $BIN/p9msg -r ctl"
check "snarf: it is stuck: an error" t "waitfor '[ -e $T/late.status ]' && grep -q 'answer' $T/late"
kill -CONT "$Q"

# rude clients of the socket itself
if command -v python3 >/dev/null; then
	check "the socket: rubbish, floods, silence" python3 -I - "$T/run/$WAYLAND_DISPLAY.wm" <<'PY'
import socket,struct,sys,time
def c(): s=socket.socket(socket.AF_UNIX); s.connect(sys.argv[1]); s.settimeout(5); return s
def msg(t,b): return struct.pack('<II',len(b),t)+b
def rd(s):
    h=b''
    while len(h)<8:
        k=s.recv(8-len(h))
        if not k: return None
        h+=k
    n,t=struct.unpack('<II',h); b=b''
    while len(b)<n: b+=s.recv(n-len(b))
    return t,b
def ask(s,b):
    s.sendall(msg(7,b))
    while True:
        r=rd(s)
        if r is None or r[0]==7: return r and r[1]
a=c(); a.sendall(struct.pack('<II',1<<31,1)); assert a.recv(1)==b'','too long: not hung up on'
a=c(); a.sendall(msg(0,b'info')); assert a.recv(1)==b'','tag 0: not hung up on'
a=c(); a.sendall(b'\x04\0\0'); a.close()			# half a header
a=c()
for q in (b'',b'x',b'wctl',b'wctl 1',b'wctl 99999999999999 top',b'label -1',b'wread',b'\0info',b'setsnarf'): assert ask(a,q)[:1]==b'!',q
for q in b'info',b'list',b'outputs': assert ask(a,q)[:1]==b'=',q
m=msg(9,b'info')
for i in range(len(m)): a.sendall(m[i:i+1]); time.sleep(.002)	# a byte at a time
assert rd(a)[0]==9
# asks and never reads: dwl hangs up in the end, and serves others meanwhile
f=c(); f.settimeout(.2); q=msg(3,b'outputs')*2000; dead=False; t0=time.time()
while time.time()-t0<20 and not dead:
    try: f.sendall(q)
    except TimeoutError: pass
    except OSError: dead=True
    t=time.time(); assert ask(a,b'info')[:1]==b'='; assert time.time()-t<2,'dwl was busy'
    if time.time()-t0>6: break
f.close(); assert ask(a,b'info')[:1]==b'='
PY
fi
check "after that: dwl is there"  t "kill -0 $P && r ctl"

# a script for p9wm's files, unchanged
check "tile.sh, a script for /wm/event" t "sh experiments/dwlfs/tile.sh once && [ \"\$(geo $B | cut -d' ' -f1)\" != \"\$(geo $D | cut -d' ' -f1)\" ]"

# the end
for i in $A $B $D; do w win/$i/ctl delete; done
check "all closed"                t "ev 'close $A' && ev 'close $B' && ev 'close $D' && ev 'focus 0'"
check "each new had one close"    t "[ \$(evs '^new ') = \$(evs '^close ') ]"
check "no window told twice"      t "[ \$(grep '^new ' $T/ev | sort | uniq -d | wc -l) = 0 ]"
m quit
check "quit: dwl ends, and dwlfs" t "waitfor '! kill -0 $P' && waitfor '! kill -0 $F'"
check "nothing left behind"       t "[ ! -e $T/srv/wsys ] && ! ls $T/run/*.wm"
check "no complaints of a sanitizer" t "! grep -E 'Sanitizer|runtime error' $T/dwl.log"
P9WM=${P9WM:-bin/p9wm}
if [ -x "$P9WM" ]; then
	mkdir "$T/ns" "$T/srv2"
	NAMESPACE=$T/ns P9SRV=$T/srv2 "$P9WM" -b headless -gpu=off -size 900x600 -init none -term 'sleep 60' 2>"$T/p9wm.log" & W=$!
	export P9SRV=$T/srv2
	waitfor 'm new -r 10 10 210 210 && m new -r 20 20 220 220 && m new -r 30 30 230 230'
	sh experiments/dwlfs/tile.sh once
	check "tile.sh with p9wm: the same" t "[ \"\$(geo 1),\$(geo 2),\$(geo 3)\" = '0 0 300 600,300 0 600 600,600 0 900 600' ]"
	kill $W
else
	echo "SKIP: tile.sh with p9wm: no \$P9WM"
fi
[ $fail = 0 ] || { echo "-- dwl:"; tail -n 5 "$T/dwl.log"; echo "-- dwlfs:"; tail -n 5 "$T/log"; echo "-- events:"; tail -n 15 "$T/ev"; }
echo "$pass passed, $fail failed"
[ $fail = 0 ]
