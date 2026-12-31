#!/bin/sh
# Step-8 test, headless: each window's devices as files (gui/p9wm/files.go):
# mouse, cons, consctl, kbd, cursor, draw/, window, shm, /wm/screen; attach "new".
#   ./dev.sh ./build.sh && ./dev.sh test/step8-files.sh
# With p9mountd (see step5-wsys.sh), also gui/examples/paint.sh on a real /wm:
#   P9D=/var/guix/profiles/per-user/$USER/p9/bin/p9d sg p9 -c "./dev.sh test/step8-files.sh"
cd "$(dirname "$0")/.." || exit 1
. ./cc.sh
T=$(mktemp -d "${TMPDIR:-/tmp}/p9wm.XXXXXX")
mkdir -p "$T/ns" "$T/srv"
export NAMESPACE=$T/ns P9SRV=$T/srv T PATH="$PWD/bin:$PATH"
export P9MOUNTD=${P9MOUNTD:-/run/p9mountd.sock}
P= D= K= H=
trap 'kill $P $D $K $H 2>/dev/null; rm -rf "$T"' EXIT
W="9p -a unix!$T/srv/wsys"
c() { echo "$*" | $W write ctl; }
waitfor() { for i in $(seq 50); do eval "$1" >/dev/null 2>&1 && return 0; sleep 0.1; done; return 1; }
pass=0 fail=0
t() { eval "$1"; }
check() { d=$1; shift; if out=$("$@" 2>&1); then pass=$((pass+1)); echo "PASS $d"; else fail=$((fail+1)); echo "FAIL $d: $out"; fi; }
hdr() { printf '%11s %11d %11d %11d %11d ' "$@"; }
rep() { p=$1; for i in $(seq $2); do p=$p$p; done; printf "$p"; }	# 2^n times
# px x y: the screen's pixel, bbggrr (x8r8g8b8 in memory)
px() { $W read screen | tail -c +$((61 + 4*($2*800+$1))) | head -c 3 | od -An -tx1 | tr -d ' \n'; }

${P9D:-bin/p9d} -srv "$T/srv" 2>"$T/p9d.log" & D=$!
waitfor '[ -S "$T/srv/p9d" ]'
bin/p9wm -b headless -size 800x600 -init none -ns -term 'sleep 600' 2>"$T/log" & P=$!
waitfor '[ -S "$T/srv/wsys" ]'

check "screen: an image"          t "[ \"\$($W read screen | head -c 60)\" = \"\$(hdr x8r8g8b8 0 0 800 600)\" ] && [ \$($W read screen | wc -c) = $((60+4*800*600)) ]"
c new -r 100 100 308 308	# contents 104 104, 200x200
c new -r 400 100 608 308
check "window: no picture at first" t "! $W read win/1/window"

# pictures
{ hdr x8r8g8b8 10 10 26 26; rep '\001\002\003\000' 8; } | $W write win/1/window
check "window: written, shown"    waitfor "[ \$(px 114 114) = 010203 ] && [ \$(px 129 129) = 010203 ]"
check "window: only its rectangle" t "[ \$(px 113 114) = ffffff ] && [ \$(px 130 129) = ffffff ]"
check "window: stays after close" t "sleep 0.3; [ \$(px 114 114) = 010203 ]"
check "window: reads back"        t "[ \"\$($W read win/1/window | head -c 60)\" = \"\$(hdr x8r8g8b8 0 0 200 200)\" ] && [ \"\$($W read win/1/window | tail -c +$((61+4*(12*200+12))) | head -c 3 | od -An -tx1)\" = ' 01 02 03' ]"
{ hdr r8g8b8 -8 0 8 16; rep '\011\012\013' 8; hdr k8 40 0 56 16; rep '\100' 8; } | $W write win/1/window
check "window: r8g8b8, clipped; two" waitfor "[ \$(px 104 104) = 090a0b ] && [ \$(px 144 104) = 404040 ]"
check "window: bad headers refused" t "! { hdr x9 0 0 1 1; } | $W write win/1/window && ! { hdr k8 5 5 5 5; } | $W write win/1/window && ! { hdr k8 0 0 99999 1; } | $W write win/1/window"
# 2x1 of 0a0b0c, then 510 more by runs of 62 and one of 14: 32x16; the writes cut it anywhere
qoi() { hdr qoi $1 20 $(($1+32)) 36; printf '\376\014\013\012'; rep '\375' 3; printf '\316'; }
qoi 60 | $W write win/1/window
check "window: compressed"        waitfor "[ \$(px 164 124) = 0a0b0c ] && [ \$(px 195 139) = 0a0b0c ] && [ \$(px 196 139) = ffffff ]"
{ qoi 60; qoi 100; } | $W write win/1/window
check "window: two of them"       waitfor "[ \$(px 235 139) = 0a0b0c ]"
check "window: one too long"      t "! { hdr qoi 60 60 61 61; printf '\375'; } | $W write win/1/window"
check "window: a bad jpeg"        t "! { hdr jpeg 0 0 8 8; printf '%11s nojpeg' 6; } | $W write win/1/window && ! { hdr jpeg 0 0 8 8; printf '%11s ' -1; } | $W write win/1/window"
$W read screen >$T/s.was; $W read screen.qoi >$T/s.qoi
check "screen.qoi: smaller"       t "[ \"\$(head -c 4 $T/s.qoi)\" = qoif ] && [ \$(wc -c <$T/s.qoi) -lt 40000 ]"
c new -r 0 0 808 608; { hdr qoi 0 0 800 600; tail -c +15 $T/s.qoi | head -c -8; } | $W write win/3/window
rgb() { tail -c +61 $1 | od -An -v -tx4 -w4 | cut -c 4-; }	# without the 4th byte, which says nothing
$W read win/3/window >$T/s3
check "screen.qoi: the same picture" t "[ \$(wc -c <$T/s3) -gt 1000000 ] && [ \"\$(rgb $T/s3 | cksum)\" = \"\$(rgb $T/s.was | cksum)\" ]"
echo delete | $W write win/3/ctl
$W read win/1/window >$T/img; $W write win/2/window <$T/img
check "window: copied to another" waitfor "[ \$(px 414 114) = 010203 ]"

# mouse
echo current | $W write win/1/ctl
$W read win/1/mouse >$T/m & K=$!
sleep 0.3
c mouse 150 160 0; c mouse 151 161 1; c mouse 152 162 0
check "mouse: records"            waitfor "head -c 49 $T/m | grep -Eq '^[mr] +[0-9]+ +[0-9]+ +0 +[0-9]+ \$' && [ \$(wc -c <$T/m) -ge 147 ] && [ \$((\$(wc -c <$T/m) % 49)) = 0 ]"
check "mouse: x y in the window"  grep -Eq 'm +47 +57 +1 ' $T/m
echo 'resize 100 100 358 358' | $W write win/1/ctl
check "mouse: r on a resize"      waitfor "grep -Eq 'r +[0-9]+ +[0-9]+ +0' $T/m"
kill $K; wait $K 2>/dev/null
{ hdr k8 240 240 248 248; rep '\100' 6; } | $W write win/1/window
check "resized window draws"      waitfor "[ \$(px 345 345) = 404040 ]"

# keyboard
$W read win/1/cons >$T/k & K=$!
sleep 0.3
c key abx; sleep 0.1
check "cons: waits for the line"  test ! -s $T/k
c rune 8; c key cé; c rune 0xA
check "cons: an edited line"      waitfor "[ \"\$(cat $T/k)\" = 'abcé' ]"
c key hi; c rune 4; c rune 4
check "cons: ^D ends a line, then the file" waitfor "[ \"\$(tail -1 $T/k)\" = hi ] && ! kill -0 $K"

# kbd: keys down and up
echo current | $W write win/1/ctl
$W read win/1/kbd >$T/kb & K=$!
sleep 0.3
check "kbd: one reader"           t "! $W read win/1/kbd </dev/null"
kb() { tr '\0' '\n' <$T/kb; }
want() { printf "$1" >$T/want; waitfor "kb | cmp -s - $T/want" || { kb | od -c; return 1; }; }
SH=$(printf '\357\200\226')	# Kshift, U+F016
c press 0xF016; c press 0x61; c release 0x61; c release 0xF016
check "kbd: press and release"    want "k$SH\nk${SH}a\nca\nK$SH\nK\n"
: >$T/kb; kill $K; wait $K 2>/dev/null
$W read win/1/kbd >$T/kb & K=$!
sleep 0.3
c press 0x77; c press 0x64
echo current | $W write win/2/ctl
check "kbd: all up when the focus goes" want "kw\ncw\nkwd\ncd\nK\n"
c key z; c release 0x77; c release 0x64
echo current | $W write win/1/ctl
c key é
check "kbd: only its window's keys" want "kw\ncw\nkwd\ncd\nK\nké\ncé\nK\n"
kill $K; wait $K 2>/dev/null
$W read win/1/cons >$T/k2 & K=$!
sleep 0.3
c key 'back'; c rune 0xA
check "kbd: closed, cons types again" waitfor "[ \"\$(cat $T/k2)\" = back ]"
kill $K; wait $K 2>/dev/null

# a window of one's own, by attaching
before=$($W ls win | sort | tr '\n' ' ')
9p -a "unix!$T/srv/wsys" -A 'new -r 500 400 708 508' read mouse >/dev/null & K=$!
wins() { $W ls win | sort | tr '\n' ' '; }
check "attach new: a window"      waitfor "[ \"\$(wins)\" != \"$before\" ]"
N=$($W ls win | sort -n | tail -1)
check "attach new: where asked"   t "$W read win/$N/ctl | grep -Eq '^ +500 +400 +708 +508 '"
kill $K; wait $K 2>/dev/null
check "attach new: gone with the connection" waitfor "[ \"\$(wins)\" = \"$before\" ]"
check "attach new: bad arguments" t "! 9p -a unix!$T/srv/wsys -A 'new -r 1 2' read winid && ! 9p -a unix!$T/srv/wsys -A 'new x' read winid && [ \"\$(wins)\" = \"$before\" ]"
check "attach new: idle, it goes too" t "9p -a unix!$T/srv/wsys -A new read winid" && waitfor "[ \"\$(wins)\" = \"$before\" ]"

# shm: pictures in shared memory
cat >$T/shm.py <<'X'
import fcntl,os,sys,time	# hold memfds of 100x50 (a colour each), sealed or not
for name,seal,color in ('good',2,b'\x21\x22\x23\0'),('unsealed',0,b'\0\0\0\0'):
	fd=os.memfd_create('t',os.MFD_ALLOW_SEALING)
	os.write(fd,color*5000)
	if seal: fcntl.fcntl(fd,1033,seal)	# F_ADD_SEALS
	print(name,os.getpid(),fd)
print('file',os.getpid(),os.open(sys.argv[0],os.O_RDONLY))
sys.stdout.flush()
time.sleep(600)
X
if command -v python3 >/dev/null; then
	python3 $T/shm.py >$T/shm & H=$!
	waitfor "grep -q file $T/shm"
	b() { echo "buf $(sed -n "s/^$1 //p" $T/shm) $2"; }
	sh1() { printf '%s\n' "$@" | $W write win/1/shm; }
	sh1 "$(b good '100 50 400')" 'show 10 10 20 20'
	check "shm: shows the part asked for" waitfor "[ \$(px 114 114) = 212223 ] && [ \$(px 123 123) = 212223 ] && [ \$(px 124 124) != 212223 ]"
	sh1 "$(b good '100 50 400')" show
	check "shm: all of it; stays after close" waitfor "[ \$(px 104 104) = 212223 ] && [ \$(px 203 153) = 212223 ] && [ \$(px 204 153) != 212223 ]"
	sh1 "$(b good '100 50 400')" 'show -5 -5 9999 9999' 'show 50 50 40 40' 'show 200 0 300 10'
	check "shm: odd rectangles do no harm" t "$W read win/1/label"
	check "shm: refuses too small, not sealed" t "! sh1 \"\$(b good '100 51 400')\" && ! sh1 \"\$(b good '101 50 400')\" && ! sh1 \"\$(b unsealed '100 50 400')\""
	check "shm: refuses other files"  t "! sh1 \"\$(b file '1 1 4')\" && ! sh1 'buf 1 0 1 1 4' && ! sh1 'buf ../1 0 1 1 4'"
	check "shm: show needs a buffer"  t "! sh1 show && ! sh1 nonsense"
	kill $H; wait $H 2>/dev/null; H=
fi
sz=$($W read win/1/window | head -c 60 | awk '{print $4, $5}')
$W read win/1/shm >$T/sz & K=$!
check "shm: reads as the window's size" waitfor "[ \"\$(awk '{print \$1, \$2}' $T/sz)\" = '$sz' ]"
kill $K; wait $K 2>/dev/null

# draw(3), by hand: new, then a rectangle on image 0
cat >$T/draw.py <<'X'
import os,struct,sys,time
w=sys.argv[1]
def le(*v): return b''.join(struct.pack('<i',x) for x in v)
new=os.open(w+'/draw/new',os.O_RDWR)
info=os.read(new,144).decode().split(); print('info',*info[2:8])
d='%s/draw/%s/'%(w,info[0])
data=os.open(d+'data',os.O_RDWR); ref=os.open(d+'refresh',os.O_RDONLY)
print('ls',*sorted(os.listdir(d)))
big=(-1<<29,-1<<29,1<<29,1<<29)
chan=0x68081828
os.write(data,b'b'+le(1,0)+b'\0'+struct.pack('<I',chan)+b'\1'+le(0,0,1,1)+le(*big)+struct.pack('<I',0x0A0B0CFF)
 +b'b'+le(2,0)+b'\0'+struct.pack('<I',0x31)+b'\1'+le(0,0,1,1)+le(*big)+struct.pack('<I',0xFFFFFFFF)
 +b'd'+le(0,1,2)+le(50,60,70,80)+le(0,0,0,0)+b'v')
name=open(w+'/winname').read(); print('name',name.split('.')[0])
os.write(data,b'n'+le(5)+bytes([len(name)])+name.encode())
print('named',*os.read(new,144).decode().split()[1:4])
os.write(data,b'r'+le(5,50,60,51,61)); print('pixel',os.read(data,4096).hex())
try: os.write(data,b'?')
except OSError as e: print('refused')
sys.stdout.flush()
print('done'); sys.stdout.flush()
time.sleep(3)
X

if [ -w "$P9MOUNTD" ]; then
	PY=$(command -v python3)
	if [ -n "$PY" ]; then
		c new -r 0 400 208 508 "$PY $T/draw.py /wm >$T/d 2>&1"
		D3=$($W ls win | sort -n | tail -1)
		check "mount: draw/new info"     waitfor "grep -qx 'info x8r8g8b8 0 0 0 200 100' $T/d"
		check "mount: draw/N"            waitfor "grep -qx 'ls ctl data refresh' $T/d"
		check "mount: draws"             waitfor "[ \$(px 60 470) = 0c0b0a ] && [ \$(px 80 470) = ffffff ]"
		check "mount: winname, 'n', 'r'" waitfor "grep -qx 'named 5 x8r8g8b8 0' $T/d && grep -qx 'pixel 0c0b0a..' $T/d"
		check "mount: a bad message"     waitfor "grep -qx refused $T/d && grep -qx done $T/d"
		check "the window ends with its program" waitfor "! $W read win/$D3/label"
	fi
	# a program p9wm didn't start: its mount makes the window, and ends it
	before=$(wins)
	p9 rfork sh -c "p9 mount /srv/wsys /wm new:-r:500:400:708:508 && cat /wm/winid >$T/id && sleep 2" >$T/new.log 2>&1 &
	check "mount new: a window"      waitfor "[ -s $T/id ] && $W read win/\$((\$(cat $T/id)))/ctl | grep -Eq '^ +500 +400 +708 +508 '"
	check "mount new: gone with the mount" waitfor "[ \"\$(wins)\" = \"$before\" ]"
	if $CC -O2 -o $T/plasma gui/examples/plasma.c; then
		c new -r 400 320 608 528 "$T/plasma >$T/pl"
		N=$($W ls win | sort -n | tail -1)
		check "mount: plasma runs"       waitfor "[ \"\$($W read win/$N/label)\" = plasma ]"
		p1=$(px 500 420)
		check "mount: plasma moves"      waitfor "[ \$(px 500 420) != $p1 ]"
		echo 'resize 400 320 708 578' | $W write win/$N/ctl
		check "mount: plasma follows a resize" waitfor "[ \$(px 700 570) != ffffff ] && [ \$(px 700 570) != 777777 ]"
		echo hide | $W write win/$N/ctl; sleep 0.5; echo unhide | $W write win/$N/ctl
		p1=$(px 500 420)
		check "mount: plasma, hidden and back" waitfor "[ \$(px 500 420) != $p1 ]"
		echo delete | $W write win/$N/ctl
		check "mount: plasma ends with its window" waitfor "! pgrep -x plasma"
		c new -r 0 0 800 600 "$T/plasma 300 >$T/pl"
		check "mount: plasma, 300 frames" waitfor "grep '^300 frames' $T/pl"
		cat $T/pl
	fi
	c new -r 400 320 608 528 $PWD/gui/examples/paint.sh
	N=$($W ls win | sort -n | tail -1)
	check "paint.sh runs"             waitfor "[ \"\$($W read win/$N/label)\" = paint ]"
	sleep 0.5
	c mouse 500 420 0; c mouse 500 420 1
	check "paint.sh: a click paints"  waitfor "[ \$(px 500 420) = 2020c0 ]"
	c mouse 540 460 1; c mouse 540 460 0
	check "paint.sh: dragging"        waitfor "[ \$(px 540 460) = 2020c0 ]"
	c mouse 500 420 2; c mouse 500 420 0
	check "paint.sh: button 2 erases" waitfor "[ \$(px 500 420) = ffffff ]"
	c mouse 500 420 4; c mouse 500 420 0
	check "paint.sh: button 3 quits"  waitfor "! $W read win/$N/label"
else
	echo "SKIP mount checks: no access to $P9MOUNTD"
fi

# over another program: covers it, then gives the window back
for i in 1 2 3; do	# 9term sometimes dies at startup (doc/HACKING.org, Pitfalls)
	c new -r 0 0 308 208 9term
	N=$($W ls win | sort -n | tail -1)
	waitfor "[ \$($W read win/$N/window | wc -c) -gt 100 ]"; sleep 1
	$W read win/$N/label >/dev/null 2>&1 && break
done
b=$(px 200 100)
$W read win/$N/mouse >/dev/null & K=$!
sleep 0.4	# it must be open before the write ends
{ hdr k8 100 50 260 150; head -c 16000 /dev/zero; } | $W write win/$N/window
check "covers a 9term"            waitfor "[ \$(px 200 100) = 000000 ]"
kill $K; wait $K 2>/dev/null
check "and gives it back"         waitfor "[ \$(px 200 100) = $b ]"
c quit; wait $P; r=$?; P=
check "quit"                      test $r = 0
[ $fail = 0 ] || tail -20 "$T/log"
echo "$pass passed, $fail failed"
[ $fail = 0 ]
