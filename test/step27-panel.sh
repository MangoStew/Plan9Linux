#!/bin/sh
# Step-27 test, headless: panels (gui/p9wm/panel.go), transparency, p9ui :bar and :wall,
# and warren's bar and wallpaper. Again on the GPU, if there is one or llvmpipe.
#   ./dev.sh ./build.sh && ./dev.sh test/step27-panel.sh
cd "$(dirname "$0")/.." || exit 1
command -v python3 >/dev/null || { echo "SKIP: no python3"; exit 0; }
T=$(mktemp -d "${TMPDIR:-/tmp}/p9wm.XXXXXX")
export T PATH="$PWD/bin:$PATH" XDG_CONFIG_HOME=$T/conf
unset DISPLAY WAYLAND_DISPLAY
P= Q= C=
trap 'exec 8>&- 9>&-; kill $P $Q $C 2>/dev/null; rm -rf "$T"' EXIT
pass=0 fail=0
t() { eval "$1"; }
waitfor() { for i in $(seq 60); do eval "$1" >/dev/null 2>&1 && return 0; sleep 0.05; done; return 1; }
check() { d=$G$1; shift; if out=$("$@" 2>&1); then pass=$((pass+1)); echo "PASS $d"; else fail=$((fail+1)); echo "FAIL $d: $out"; fi; }
start() {	# start GPU INIT
	rm -rf "$T/$1"; mkdir -p "$T/$1/ns" "$T/$1/srv"
	export NAMESPACE=$T/$1/ns P9SRV=$T/$1/srv
	L=$T/$1/log
	p9wm -b headless -gpu $1 -size 800x600 -init "$2" -term "sleep 600" 2>"$L" & P=$!
	waitfor 'p9msg -r outputs'
	p9msg -f event >"$T/ev" & Q=$!
	W="9p -a unix!$P9SRV/wsys"
	sleep 0.1
}
stop() { p9msg quit; wait $P; P=; kill $Q 2>/dev/null; wait $Q 2>/dev/null; Q=; }
px() { p9msg -r screen | python3 -c "
import sys; d = sys.stdin.buffer.read(); w = int(d[36:48]); o = 60 + 4*($2*w + $1); print('%02x%02x%02x' % (d[o+2], d[o+1], d[o]))"; }
near() { python3 -c "
import sys; a, b = (bytes.fromhex(x) for x in sys.argv[1:]); sys.exit(any(abs(p-q) > 3 for p, q in zip(a, b)))" "$(px $1 $2)" $3; }
panels() { echo $($W ls panel | grep -v clone); }
at() { p9msg -r panel/$1/ctl | awk 'NR == 1 {print $1, $2, $3, $4}'; }
win() { p9msg -r win/$1/ctl | awk '{print $1, $2, $3, $4}'; }
cat >"$T/plain.lua" <<'X'
warren = require "warren"
warren.gap, warren.edge, warren.bar, warren.wallpaper, warren.lock = 0, 0, false, false, false
warren.keys()
X
echo 'warren.start()' | cat "$T/plain.lua" - >"$T/a.lua"

# the client: panels by 9P alone, from Python, as another language would
cat >"$T/c.py" <<'X'
import os, socket, struct, sys, threading
s = socket.socket(socket.AF_UNIX); s.connect(os.environ["P9SRV"] + "/wsys"); s.settimeout(3)
def rd(n):
    b = b""
    while len(b) < n:
        c = s.recv(n - len(b))
        if not c: raise EOFError
        b += c
    return b
def rpc(t, body):
    s.sendall(struct.pack("<IBH", 7+len(body), t, 65535 if t == 100 else 1) + body)
    n, r, _ = struct.unpack("<IBH", rd(7)); b = rd(n-7)
    if r == 107: raise OSError(b[2:].decode())
    return b
st = lambda x: struct.pack("<H", len(x)) + x.encode()
rpc(100, struct.pack("<I", 65536) + st("9P2000")); rpc(104, struct.pack("<II", 0, 0xFFFFFFFF) + st("x") + st(""))
nf = 1
def opn(path, mode):
    global nf; f = nf; nf += 1; w = path.split("/")
    rpc(110, struct.pack("<IIH", 0, f, len(w)) + b"".join(map(st, w))); rpc(112, struct.pack("<IB", f, mode)); return f
def write(f, b):
    while b:
        n, = struct.unpack("<I", rpc(118, struct.pack("<IQI", f, 0, min(len(b), 60000)) + b[:60000])); b = b[n:]
def read(f, n=4096): return rpc(116, struct.pack("<IQI", f, 0, n))[4:]
def image(f, w, h, argb):	# premultiplied
    write(f, b"%11s %11d %11d %11d %11d " % (b"a8r8g8b8", 0, 0, w, h) + struct.pack("<I", argb)*(w*h))
fids = {}
for l in sys.stdin:
    a = l.split()
    try:
        if a[0] == "new": c = opn("panel/clone", 2); i = read(c).decode().strip(); fids[i] = c; r = i
        elif a[0] == "set": write(fids[a[1]], " ".join(a[2:]).replace("|", "\n").encode()); r = "ok"
        elif a[0] == "image":
            k = "w" + a[1]
            if k not in fids: fids[k] = opn(f"panel/{a[1]}/window", 1)
            image(fids[k], int(a[2]), int(a[3]), int(a[4], 16)); r = "ok"
        elif a[0] == "open": fids["m" + a[1]], fids["c" + a[1]] = opn(f"panel/{a[1]}/mouse", 0), opn(f"panel/{a[1]}/kbd", 0); r = "ok"
        elif a[0] == "mouse":
            k = "m" + a[1]
            r = read(fids[k], 49).decode(); r = " ".join(r.split()[:-1])
        elif a[0] == "cons":
            k = "c" + a[1]
            r = read(fids[k]).decode().replace("\0", "")
        elif a[0] == "close": rpc(120, struct.pack("<I", fids[a[1]])); r = "ok"
    except OSError as e: r = "error " + str(e)
    print(r, flush=True)
X
mkfifo "$T/in" "$T/out"
client() { python3 "$T/c.py" <"$T/in" >"$T/out" 2>"$T/c.err" & C=$!; exec 8>"$T/in" 9<"$T/out"; }
noclient() { exec 8>&- 9<&-; wait $C 2>/dev/null; C=; }
ask() { echo "$*" >&8; read -r a <&9; echo "$a"; }
say() { [ "$(ask "$@")" = ok ]; }

files() {	# the files, on the CPU or the GPU
	client
	p9msg new; waitfor 'p9msg -r win/1/ctl'
	N=$(ask new)
	check "clone gives a number"     t "[ $N = 2 ] && [ \"\$(panels)\" = 2 ]"
	check "the policy has no part in it" t "! grep -q '^new 2' $T/ev && grep -qx 'panel new 2' $T/ev && [ \"\$($W ls win)\" = 1 ]"
	say set $N 'layer top|anchor top left right|size 0 30|reserve 30'
	check "it goes to its edge"      t "[ \"\$(at $N)\" = '0 0 800 30' ]"
	check "but isn't there undrawn"  t "[ \"\$(win 1)\" = '0 0 800 600' ]"
	say image $N 800 30 80800000		# half red
	check "drawn, windows leave it room" waitfor "[ \"\$(win 1)\" = '0 30 800 600' ]"
	check "what is below shows through" waitfor "near 400 15 8d0c0b"
	check "its settings read back"   t "p9msg -r panel/$N/ctl | grep -qx 'anchor top left right' && p9msg -r panel/$N/ctl | grep -qx 'reserve 30'"
	check "a bad line changes none"  t "ask set $N 'size 0 99|layer sideways' | grep -q 'bad panel setting: layer' && [ \"\$(at $N)\" = '0 0 800 30' ]"
	check "window managers can't move it" t "! p9msg -w wctl resize 2>/dev/null; ! echo move 5 5 | $W write panel/$N/ctl 2>/dev/null && [ \"\$(at $N)\" = '0 0 800 30' ]"

	M=$(ask new)
	say set $M 'anchor top left|size 50 20|margin 5 0 0 7|reserve 0'
	say image $M 50 20 ff00ff00
	check "another goes below it"    t "[ \"\$(at $M)\" = '7 35 57 55' ]"
	check "over the windows"         waitfor "[ \$(px 20 45) = 00ff00 ]"
	say set $M 'reserve -1'
	check "reserve -1: over the bar" t "[ \"\$(at $M)\" = '7 5 57 25' ]"
	B=$(ask new)
	say set $B 'layer background|size 0 0|reserve -1|input none'
	say image $B 800 600 ff0000ff
	check "a wallpaper is below"     waitfor "[ \$(px 400 300) = ffffff ] && near 400 15 80007f"

	# the mouse
	say open $N; say open $M
	p9msg mouse 410 12 0
	check "the mouse, in its own numbers" t "[ \"\$(ask mouse $N)\" = 'm 410 12 0' ]"
	p9msg mouse 410 12 1; p9msg mouse 410 12 0
	check "a click"                  t "[ \"\$(ask mouse $N)\" = 'm 410 12 1' ] && [ \"\$(ask mouse $N)\" = 'm 410 12 0' ]"
	check "that isn't the windows'"  t "p9msg -r win/1/ctl | grep -q ' current'"
	p9msg mouse 400 200 0
	r=$(ask mouse $N)
	check "it hears the pointer leave" t "echo '$r'; [ '$r' = 'm 400 200 0' ]"
	say set $M 'margin 100 0 0 100'; p9msg mouse 105 105 0; ask mouse $M >/dev/null
	p9msg mouse 90 95 0; r=$(ask mouse $M)
	check "to the left and above, too" t "echo '$r'; [ '$r' = 'm -10 -5 0' ]"
	say set $M 'margin 5 0 0 7'
	say set $N 'input 0 0 100 30'
	p9msg mouse 400 10 0; p9msg mouse 90 10 0
	check "input: only there"        t "[ \"\$(ask mouse $N)\" = 'm 90 10 0' ]"

	# the keyboard
	say set $M 'keyboard exclusive|layer overlay'
	p9msg key a
	r=$(ask cons $M) r="$r $(ask cons $M)"
	check "it takes the keyboard"    t "[ '$r' = 'ka ca' ]"
	check "the window keeps the focus" t "p9msg -r win/1/ctl | grep -q ' current' && p9msg -r panel/$M/ctl | grep -q ' current'"
	p9msg do full
	check "fullscreen: top gives way, overlay not" waitfor "[ \$(px 400 15) = ffffff ] && [ \$(px 20 12) = 00ff00 ]"
	p9msg do full
	check "and is back"              waitfor "near 400 15 80007f"

	# monitors
	p9msg outputs A 800x600 B 640x480
	check "its monitor went: the first" t "[ \"\$(at $N)\" = '0 0 800 30' ]"
	say set $N 'output B'
	check "another monitor"          t "[ \"\$(at $N)\" = '800 0 1440 30' ]"
	check "whose room it takes"      waitfor "[ \"\$(win 1)\" = '0 0 800 600' ]"
	p9msg outputs A 800x600
	check "unplugged: nowhere"       waitfor "[ \$(px 400 10) = ffffff ]"
	say set $N 'output A'; say image $N 800 30 80800000
	check "and here again"           waitfor "[ \"\$(win 1)\" = '0 30 800 600' ]"

	echo hide | $W write panel/$N/ctl
	check "hidden: no room"          waitfor "[ \"\$(win 1)\" = '0 0 800 600' ] && [ \$(px 400 15) = ffffff ]"
	echo show | $W write panel/$N/ctl
	check "shown"                    waitfor "[ \"\$(win 1)\" = '0 30 800 600' ] && near 400 15 80007f"
	say close $N
	check "closing clone removes it" waitfor "[ \"\$(win 1)\" = '0 0 800 600' ] && [ \"\$(panels)\" = '$M $B' ] && grep -qx 'panel close $N' $T/ev"
	noclient
	check "hanging up, the others"   waitfor "[ -z \"\$(panels)\" ]"
	check "none for ordinary programs" t "! 9p -a unix!$P9SRV/wsyswin -A new ls panel 2>/dev/null | grep -q clone"
}

G=
start off "$T/a.lua"; files
# p9ui :bar
mkfifo "$T/bar"
p9ui :bar -bg 102030 -fg ffffff -size 0x20 <"$T/bar" >"$T/clicks" 2>"$T/bar.err" & C=$!
exec 8>"$T/bar"
echo '%{A:left}%{B#ff0000}WWWW%{B-}%{A}%{r}%{A3:right}%{B#00ff00}%{D:%H:%M}%{B-}%{A}' >&8
check "p9ui :bar: a bar"             waitfor "[ \"\$(win 1)\" = '0 20 800 600' ] && [ \$(px 400 10) = 102030 ]"
check "its text"                   waitfor "[ \$(px 12 1) = ff0000 ] && [ \$(px 788 1) = 00ff00 ]"
p9msg mouse 20 8 0; p9msg mouse 20 8 1; p9msg mouse 20 8 0; p9msg mouse 780 8 1; p9msg mouse 780 8 0; p9msg mouse 780 8 4; p9msg mouse 780 8 0
check "clicks on it"               waitfor '[ "$(tr "\n" " " <"$T/clicks")" = "left right " ]'
p9msg outputs A 800x600 B 640x480
check "one on each monitor"        waitfor '[ $(px 1100 10) = 102030 ]'
p9msg -w scale B 2
check "as large as things are there" waitfor '[ $(px 1100 30) = 102030 ] && [ $(px 400 30) != 102030 ]'
exec 8>&-
check "no more lines: no bar"      waitfor "[ \"\$(win 1)\" = '0 0 800 600' ] && [ -z \"\$(panels)\" ]"
wait $C; C=
check "no complaints"              t "! grep -i 'lua:\|on output\|panic\|bad ' $L && ! [ -s $T/bar.err ]"
stop

# warren's own
python3 - "$T/wall.png" <<'X'
import struct, sys, zlib
w, h = 80, 60
ch = lambda t, d: struct.pack(">I", len(d)) + t + d + struct.pack(">I", zlib.crc32(t+d))
open(sys.argv[1], "wb").write(b"\x89PNG\r\n\x1a\n" + ch(b"IHDR", struct.pack(">IIBBBBB", w, h, 8, 2, 0, 0, 0))
    + ch(b"IDAT", zlib.compress((b"\0" + b"\x30\x60\x90"*w)*h)) + ch(b"IEND", b""))
X
{ cat "$T/plain.lua"; echo "warren.bar, warren.wallpaper = '-size 0x24', '$T/wall.png'"; echo 'warren.modules = false'; echo 'warren.start()'; } >"$T/b.lua"
start off "$T/b.lua"
check "warren: a bar and a wallpaper" waitfor '[ $(px 400 300) = 306090 ] && [ $(px 200 12) = 1b1916 ]'
check "the workspace in it"        waitfor '[ $(px 14 12) = 336b78 ] && [ $(px 11 1) != 336b78 ]'
p9msg do terminal; p9msg do send 3
check "3 has a window"             waitfor 'p9msg -r status | grep -qF "[0,0,1,"'; sleep 0.3
check "the map: a tunnel, an empty room, a full one" waitfor '[ $(px 31 12) = 3d372f ] && [ $(px 40 12) = 1b1916 ] && [ $(px 58 12) = e8e4d0 ]'
p9msg mouse 58 10 0; p9msg mouse 58 10 1; p9msg mouse 58 10 0
check "a click on it goes there"   waitfor 'p9msg -r status | grep -qF "\"workspace\":3"'
check "the window is below the bar" waitfor "[ \"\$(win 3 || win 1)\" = '0 24 800 600' ] || [ \"\$(for i in \$($W ls win); do win \$i; done)\" = '0 24 800 600' ]"
p9msg reload; sleep 0.5
check "a reload leaves one of each" waitfor "[ \$($W ls panel | grep -vc clone) = 2 ] && [ \$(px 200 12) = 1b1916 ]"
p9msg outputs A 800x600 B 640x480
check "a second monitor's map is at its left too" waitfor '[ $(px 814 12) = 948a7b ]'
p9msg outputs A 800x600
check "no lua errors"              t "! grep -i 'lua:\|on [a-z]*: \|key:\|p9ui' $L"
stop

echo 'warren.wallpaper = ":pines" warren.start()' | cat "$T/plain.lua" - >"$T/p.lua"
start off "$T/p.lua"
check "warren: the pines"          waitfor '[ -n "$(panels)" ] && [ $(px 400 20) != $(px 400 560) ] && [ $(px 400 20) != 1b1916 ]'
stop

G="gpu: "
# the CPU has no effects to compare
{ echo 'wm.style{ radius=0, anim=0, shadow=0, blur=0, alpha=false, opacity={1,1} }'; cat "$T/a.lua"; } >"$T/g.lua"
start on "$T/g.lua"
if grep -q 'drawing on the GPU' "$L"; then
	files
	check "the CPU draws the same"  p9msg gpucheck
	stop
	# effects: blur under a panel, fades, and an ordinary window's alpha
	{ echo 'wm.style{ blur=2, anim=150, alpha=true, border=0, background="203040" }'; cat "$T/a.lua"; } >"$T/g.lua"
	start on "$T/g.lua"
	client
	N=$(ask new); say set $N 'anchor bottom|size 200 40|margin 0 0 20 0'
	say image $N 200 40 80808080
	check "a panel fades in, to the right colour" waitfor 'near 400 560 9098a0'
	noclient
	check "and out"                 waitfor '[ $(px 400 560) = 203040 ]'
	p9msg do terminal; waitfor 'p9msg -r win/2/ctl'
	W2=$($W ls win | tail -1)
	cat >"$T/shm.py" <<'X'
import os, fcntl, mmap, sys, time
sys.stdout.flush(); w, h = 800, 600
fd = os.memfd_create("t", os.MFD_ALLOW_SEALING); os.ftruncate(fd, 4*w*h); fcntl.fcntl(fd, 1033, 2)
mmap.mmap(fd, 4*w*h)[:] = b"\x00\x00\x40\x40"*(w*h)
print(f"buf {os.getpid()} {fd} {w} {h} {4*w}", flush=True); print("show", flush=True); time.sleep(float(sys.argv[1]))
print("alpha 1", flush=True); time.sleep(3)
X
	python3 "$T/shm.py" 1 | $W write -l win/$W2/shm & C=$!
	check "shm: alpha is ignored"   waitfor '[ $(px 400 300) = 400000 ]'
	check "alpha 1: it counts"      waitfor 'near 400 300 582430'
	kill $C 2>/dev/null; wait $C 2>/dev/null; C=
	stop
else
	echo "SKIP: no GPU"; stop
fi
echo "$pass passed, $fail failed"
[ $fail = 0 ] || for f in "$T"/*/log "$T"/*.err; do echo "== $f"; tail -n 5 "$f"; done
[ $fail = 0 ]
