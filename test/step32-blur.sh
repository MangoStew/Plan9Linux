#!/bin/sh
# Step-32 test: a blur is kept while nothing under it changes. After each few of
# many random changes (windows moved, raised, hidden, drawn in; panels; the
# look), the screen must be what it is when all blurs are made anew: "redraw"
# forgets them. With the KMS backend as step12 has it (test/kmsfake.c: two
# buffers in turn), and headless. And /wm/event in a drag.
#   ./dev.sh ./build.sh && ./dev.sh test/step32-blur.sh [SEED]
cd "$(dirname "$0")/.." || exit 1
. ./cc.sh
command -v python3 >/dev/null || { echo "SKIP: no python3"; exit 0; }
T=$(mktemp -d "${TMPDIR:-/tmp}/p9wm.XXXXXX")
unset WAYLAND_DISPLAY DISPLAY P9WM_GPU P9WM_FORCE_KMS P9WM_SESSION
export PATH="$PWD/bin:$PATH" T
trap 'kill $(cat $T/*/pid) 2>/dev/null; rm -rf "$T"' EXIT
cat >$T/w.lua <<'E'
-- a see-through window or panel that changes a little with each key and click
local n = 0
local p = arg[1] == "panel" and panel{ size = { 300, 40 }, anchor = "top", margin = 30, layer = "top" }
	or window{ title = arg[1], size = { 300, 200 }, color = arg[2] }
function p.draw(c)
	if arg[1] == "panel" then c:rect(0, 0, 300, 40, { color = "20304080" }) end
	c:rect(0, 0, 40, 40, { color = p.over and "00ff00" or "ff000080", click = "it" })
	c:rect(50 + n * 13 % 200, 10, 10, 10, { color = "ffffff" })
end
function p.enter() p:redraw() end
p.leave = p.enter
function p.key() n = n + 1; p:redraw() end
function p.click() n = n + 1; p:redraw() end
E
cat >$T/fuzz.py <<'E'
import os, random, signal, subprocess, sys, time
D, kms, pid, seed = sys.argv[1], sys.argv[2] == "kms", int(sys.argv[3]), int(sys.argv[4])
R = random.Random(seed)
def msg(*a): return subprocess.run(["p9msg", *a], capture_output=True, text=True).stdout
def ppm(f):
    b = open(f, "rb").read(); h = b.split(b"\n", 3)
    if len(h) < 4: h = b.split(None, 4); return b"".join(h[4:])
    return h[3]
def dump(n): msg("dump", f"{D}/{n}.ppm"); return ppm(f"{D}/{n}.ppm")
def shown():
    f = D + "/shown.ppm"
    if os.path.exists(f): os.remove(f)
    os.kill(pid, signal.SIGUSR1)
    for _ in range(100):
        time.sleep(.02)
        if os.path.exists(f):
            time.sleep(.03); return ppm(f)
    raise SystemExit("FAIL nothing shown")
def still():	# nothing draws any more: a blur that is wrong stays so
    a = shown() if kms else dump("a")
    for _ in range(20):
        time.sleep(.1); b = shown() if kms else dump("a")
        if a == b: return a
        a = b
    raise SystemExit("FAIL it never stops")
def differ(a, b):
    if a == b: return 0
    if len(a) != len(b): return 255
    return max(abs(x - y) for x, y in zip(a, b))
ids, did, bad, worst, odd = [], [], 0, 0, 0
def refresh():
    global ids
    ids = [int(x) for x in subprocess.run(["9p", "-a", "unix!" + os.environ["P9SRV"] + "/wsys", "ls", "win"], capture_output=True, text=True).stdout.split() if x.isdigit()]
refresh()
progs = []
def op():
    w = R.choice(ids) if ids else None
    k = R.randrange(13)
    if w is None: k = 12
    if k < 3: s = ("key", "x")
    elif k < 5: s = ("mouse", str(R.randrange(1000)), str(R.randrange(700)), "0")
    elif k == 5: s = ("mouse", str(R.randrange(200, 700)), "50", "1"); msg(*s); s = (*s[:3], "0")
    elif k == 6: s = ("-w", f"win/{w}/ctl", "move %d %d" % (R.randrange(-50, 700), R.randrange(-20, 500)))
    elif k == 7:
        x, y = R.randrange(600), R.randrange(400); s = ("-w", f"win/{w}/ctl", "resize %d %d %d %d" % (x, y, x + R.randrange(150, 500), y + R.randrange(100, 400)))
    elif k == 8: s = ("-w", f"win/{w}/ctl", R.choice(["top", "bottom"]))
    elif k == 9: s = ("-w", f"win/{w}/ctl", R.choice(["hide", "unhide", "unhide"]))
    elif k == 10: s = ("-w", f"win/{w}/ctl", "current")
    elif k == 11 and len(ids) > 5: s = ("-w", f"win/{w}/ctl", "delete")
    else:
        progs.append(subprocess.Popen(["p9ui", os.environ["T"] + "/w.lua", str(len(progs)), R.choice(["000080a0", "80000060", "40604030", "104010"])], stderr=subprocess.DEVNULL)); time.sleep(.15); s = ("new",)
        did.append(s); refresh(); return
    did.append(s); msg(*s)
end, n = time.time() + 40, 0
for i in range(5): progs.append(subprocess.Popen(["p9ui", os.environ["T"] + "/w.lua", str(i), "000080a0"], stderr=subprocess.DEVNULL)); time.sleep(.1)
progs.append(subprocess.Popen(["p9ui", os.environ["T"] + "/w.lua", "panel"])); time.sleep(.4)
refresh()
while time.time() < end:
    for _ in range(R.randrange(1, 5)): op()
    time.sleep(.2); refresh(); n += 1
    a = still()
    b = dump("b")
    msg("redraw"); time.sleep(.05)
    c = dump("c")
    d, e = differ(a, c), differ(b, c)
    # Once in some thousand pictures the GPU gives a few pixels as they were
    # before the last thing drawn there; not on the screen, and not the next
    # time. A blur that is wrong is many, and stays.
    if d <= 2 and e > 2 and len(few := {i//3 for i, (x, y) in enumerate(zip(b, c)) if x != y}) <= 16:
        odd += 1; e = 0; print("the GPU's:", len(few), "pixels, once")
    worst = max(worst, d, e)
    if d > 2 or e > 2:
        bad += 1; print("differs:", d, e, "after", did[-6:]); os.rename(f"{D}/b.ppm", f"{D}/bad-b.ppm"); os.rename(f"{D}/c.ppm", f"{D}/bad-c.ppm")
        if bad > 3: break
for q in progs: q.kill()
print(f"{n} times compared, {len(did)} changes, largest difference {worst}, seed {seed}")
sys.exit(bad > 0 or odd > 1 or n < 20)
E
one() {
	n=$1 kind=$2 style=$3 seed=$4; shift 4
	D=$T/$n; mkdir -p $D/ns $D/srv $D/run $D/cfg; chmod 700 $D/run
	export NAMESPACE=$D/ns P9SRV=$D/srv XDG_CONFIG_HOME=$D/cfg XDG_RUNTIME_DIR=$D/run XDG_CACHE_HOME=$D/cache
	{ echo "wm.style{ $style }"; cat test/gestures.lua; } >$D/init.lua
	pass=0 fail=0
	check() { d=$1; shift; if out=$("$@" 2>&1); then pass=$((pass+1)); echo "PASS $n: $d ${out##*
}"; else fail=$((fail+1)); echo "FAIL $n: $d: $out"; fi; }
	waitfor() { for i in $(seq 50); do eval "$1" >/dev/null 2>&1 && return 0; sleep 0.1; done; return 1; }
	if [ $kind = kms ]; then
		env LD_PRELOAD=$T/kmsfake.so KMSFAKE=$D bin/p9wm -b kms -init $D/init.lua -term 'sleep 600' 2>$D/log & P=$!
	else
		bin/p9wm -b headless -gpu on -size 1024x768 -init $D/init.lua -term 'sleep 600' 2>$D/log & P=$!
	fi
	echo $P >$D/pid
	check "starts" waitfor "p9msg -r ctl"
	if ! grep -q 'drawing on the GPU' $D/log; then echo "SKIP $n: no GPU"; kill $P; return; fi
	check "as if all blurs were new:" python3 $T/fuzz.py $D $kind $P $seed
	check "p9wm lives" kill -0 $P
	if [ $kind = headless ]; then
		p9ui $T/w.lua drag 000080 2>/dev/null & U=$!; sleep 0.5
		p9msg -f event >>$D/ev & F=$!; sleep 0.2
		w=$(9p -a unix!$P9SRV/wsys ls win | sort -n | tail -1)
		p9msg -w win/$w/ctl current; p9msg -w win/$w/ctl 'resize 300 300 600 500'; sleep 0.3; : >$D/ev
		p9msg mouse 301 400 0; p9msg mouse 301 400 4	# button 3 on its border
		for i in $(seq 60); do p9msg mouse $((301+i)) 400 4; done
		p9msg mouse 361 400 0; sleep 0.3
		g=$(grep -c "^geom $w " $D/ev); last=$(grep "^geom $w " $D/ev | tail -1)
		at=$(p9msg -r win/$w/ctl | awk '{print $1, $2, $3, $4}')
		check "a drag is told ($g times for 60 steps)" [ $g -ge 1 -a $g -le 25 ]
		check "and where it ended" [ "$last" = "geom $w $at" ]
		kill $U $F
	fi
	p9msg quit
	echo "$n: $pass passed, $fail failed"
	[ $fail = 0 ] || tail -8 $D/log
}
# A program that is slow to draw at a new size: its picture goes on to the
# window's new edge, not a gap; for one that never does, a margin after a while.
late() {
	n=late D=$T/late; mkdir -p $D/ns $D/srv $D/run $D/cfg; chmod 700 $D/run
	command -v foot >/dev/null || { echo "SKIP late: no foot"; return; }
	export NAMESPACE=$D/ns P9SRV=$D/srv XDG_CONFIG_HOME=$D/cfg XDG_RUNTIME_DIR=$D/run XDG_CACHE_HOME=$D/cache
	{ echo 'wm.style{ blur=2, alpha=true, anim=0, opacity={1,1}, background="406040" }'; cat test/gestures.lua; } >$D/init.lua
	pass=0 fail=0
	check() { d=$1; shift; if out=$("$@" 2>&1); then pass=$((pass+1)); echo "PASS $n: $d"; else fail=$((fail+1)); echo "FAIL $n: $d: $out"; fi; }
	waitfor() { for i in $(seq 50); do eval "$1" >/dev/null 2>&1 && return 0; sleep 0.1; done; return 1; }
	px() { p9msg dump $D/px.ppm; python3 -c "
b = open('$D/px.ppm', 'rb').read().split(b'\n', 3)[-1]; o = 3*($2*1024 + $1); print(b[o:o+3].hex())"; }
	same() { a=$(px 450 380) r=$(px 700 250) b=$(px 300 600) c=$(px 860 660); echo "$a, right $r, below $b, corner $c"; [ $a = $r -a $a = $b -a $a = $c ]; }
	bin/p9wm -b headless -gpu $2 -size 1024x768 -wl -init $D/init.lua -term 'sleep 600' 2>$D/log & P=$!
	echo $P >$D/pid
	waitfor "grep -q 'Wayland display' $D/log"
	disp=$(sed -n 's/.*Wayland display \(wayland-[0-9]*\).*/\1/p' $D/log | tail -1)
	for a in 0.8 1.0; do
		WAYLAND_DISPLAY=$disp foot -o colors-dark.alpha=$a -o colors-dark.background=1b1916 -o colors.alpha=$a -o colors.background=1b1916 sleep 60 2>/dev/null & F=$!
		echo $F >>$D/pid
		waitfor "9p -a unix!$P9SRV/wsys ls win | grep -q ."; sleep 0.8
		w=win/$(9p -a unix!$P9SRV/wsys ls win | sort -n | tail -1)/ctl
		# many times: the frame may come in the same millisecond, or not
		bad=
		for i in 1 2 3 4 5; do
			p9msg -w $w 'resize 100 100 500 400'; sleep 0.4; kill -STOP $F
			p9msg -w $w "resize 100 100 900 $((700+i))"; sleep 0.1
			v=$(same) || bad="$bad $v;"
			[ $i = 5 ] || { kill -CONT $F; sleep 0.2; }
		done
		check "alpha $a, $1: no gap while it doesn't draw" [ -z "$bad" ]
		sleep 1.8; m=$(px 700 250)
		check "a margin if it never does" [ $m != $(px 450 380) ]
		kill -CONT $F
		check "and none once it does" waitfor "[ \$(px 700 250) = \$(px 450 380) ]"
		kill $F; waitfor "! 9p -a unix!$P9SRV/wsys ls win | grep -q ."
	done
	p9msg quit
	echo "$n: $pass passed, $fail failed"
}
S=${1:-1}
# what is to be drawn again, by itself: random boxes against a map of pixels
if $CC -O2 -w -o $T/damagetest test/damagetest.c gui/p9wm/wm/damage.c && out=$($T/damagetest); then echo "PASS damage: nothing left out"
else echo "FAIL damage: $out"; fi >$T/0
if $CC -g -w -fsanitize=address,undefined -fno-sanitize-recover=all -o $T/xcursortest test/xcursortest.c gui/p9wm/wm/xcursor.c && out=$(ASAN_OPTIONS=detect_leaks=0 $T/xcursortest $T/theme 2>&1); then echo "PASS arrow: themes, and broken ones"
else echo "FAIL arrow: $out"; fi >>$T/0
if bin/p9wm -probe >/dev/null 2>&1; then
	$CC -shared -fPIC -O1 -w -o $T/kmsfake.so test/kmsfake.c $($PKG_CONFIG --cflags --libs libdrm gbm libseat) -ldl || exit 1
	one still kms 'radius=12, blur=2, alpha=true, anim=0, shadow={26,"00000090",0,8}, opacity={1,0.9}' $S >$T/1 2>&1 &
	one moving kms 'radius=12, blur=3, alpha=true, anim=100, shadow={26,"00000090",0,8}, opacity={1,0.9}' $((S+1)) >$T/2 2>&1 &
else echo "SKIP: no KMS device, or no access" >$T/1
fi
one headless headless 'radius=12, blur=2, alpha=true, anim=0, opacity={1,0.9}' $((S+2)) >$T/3 2>&1 &
late GPU on >$T/4 2>&1 &
wait
cat $T/[0-4]
! grep -q '^FAIL' $T/[0-4]
