#!/bin/sh
# Step-19 test, headless: services, the trees of other programs in /wm
# (gui/p9wm/services.go), and the settings of p9session.
#   ./dev.sh ./build.sh && ./dev.sh test/step19-services.sh
cd "$(dirname "$0")/.." || exit 1
command -v python3 >/dev/null || { echo "SKIP: no python3"; exit 0; }
T=$(mktemp -d "${TMPDIR:-/tmp}/p9wm.XXXXXX")
export T PATH="$PWD/bin:$PATH" NAMESPACE=$T/ns P9SRV=$T/srv XDG_CONFIG_HOME=$T/conf
unset DISPLAY WAYLAND_DISPLAY
mkdir -p "$T/ns" "$T/srv" "$T/conf/theme"
P= Q= F= H=
trap 'kill $P $Q $F $H 2>/dev/null; rm -rf "$T"' EXIT
pass=0 fail=0
t() { eval "$1"; }
waitfor() { for i in $(seq 60); do eval "$1" >/dev/null 2>&1 && return 0; sleep 0.05; done; return 1; }
check() { d=$1; shift; if out=$("$@" 2>&1); then pass=$((pass+1)); echo "PASS $d"; else fail=$((fail+1)); echo "FAIL $d: $out"; fi; }
colors() { p9msg -r settings/colors; }
has() { colors | grep -qx "$1"; }
W="9p -a unix!$T/srv/wsys"

printf 'accent=aa0000\nbg=101010\njunk line\n' >"$T/conf/theme/current.sh"
cat >"$T/init.lua" <<'X'
warren = require "warren"
warren.bar, warren.wallpaper = false, false
warren.keys() warren.start()
warren.commands.settings = function(s)
	local f = io.open(os.getenv("T") .. "/told", "a") f:write(s, "\n") f:close()
end
X
p9wm -b headless -gpu off -size 800x600 -init "$T/init.lua" -term "sleep 600" 2>"$T/log" & P=$!
waitfor '[ -S "$T/srv/wsys" ] && [ -S "$T/srv/wsyswin" ] && p9msg -r status'
check "no service, no name"      t "! colors && ! $W ls | grep -q settings"
p9session -only settings 2>"$T/set.log" & Q=$!
check "it appears"               waitfor '$W ls | grep -qx settings'
check "the theme's colours"      t "has accent=aa0000 && has bg=101010 && [ \$(colors | wc -l) = 2 ]"
p9msg -f settings/event >"$T/ev" & F=$!
check "event names what there is" waitfor '[ "$(cat "$T/ev" | tr "\n" " ")" = "colors wallpaper " ]'
p9msg -w settings/colors accent=#00BB00 fg=ffffff
check "a write changes them"     t "has accent=00bb00 && has fg=ffffff && has bg=101010"
check "event tells"              waitfor '[ "$(tail -1 "$T/ev")" = colors ] && [ $(wc -l <"$T/ev") = 3 ]'
check "the window manager is told" waitfor 'grep -qx "accent=00bb00 bg=101010 fg=ffffff" "$T/told"'
check "a bad write changes nothing" t "! p9msg -w settings/colors accent=123456 bg=xyz && ! p9msg -w settings/colors 'a b' && ! p9msg -w settings/colors ' ' && has accent=00bb00"
p9msg -w settings/colors accent=
check "KEY= has the theme's again" t "has accent=aa0000 && has fg=ffffff"
printf '# a palette\naccent=0000cc\nbg=202020\n' | $W write settings/colors
check "a palette, whole"         t "has accent=0000cc && has bg=202020"
: >"$T/wall.png"; p9msg -w settings/wallpaper "$T/wall.png"
check "wallpaper"                t "[ \"\$(p9msg -r settings/wallpaper)\" = $T/wall.png ] && ! p9msg -w settings/wallpaper /nonexistent && ! p9msg -w settings/wallpaper $T"

cat >"$T/view.py" <<'X'
import os,socket,struct,sys
T=os.environ['T']; s16=lambda x:struct.pack('<H',len(x))+x; bad=0
s=socket.socket(socket.AF_UNIX); s.settimeout(5); s.connect(T+'/srv/wsyswin'); n=1
def rpc(t,b,tag=1):
    s.sendall(struct.pack('<IBH',7+len(b),t,tag)+b); r=b''
    while len(r)<4 or len(r)<struct.unpack('<I',r[:4])[0]: r+=s.recv(9000)
    return None if r[4]==107 else r[7:]
def walk(*w):
    global n; n+=1; r=rpc(110,struct.pack('<IIH',1,n,len(w))+b''.join(s16(x.encode()) for x in w))
    return n if r and struct.unpack('<H',r[:2])[0]==len(w) else None
def opn(m,*w): f=walk(*w); return f if f and rpc(112,struct.pack('<IB',f,m)) is not None else None
def read(f): return rpc(116,struct.pack('<IQI',f,0,8000))[4:]
def qid(*w): return struct.unpack('<Q',rpc(124,struct.pack('<I',walk(*w)))[13:21])[0]
def check(d,ok): global bad; bad+=not ok; print('PASS' if ok else 'FAIL',d)
rpc(100,struct.pack('<I',8192)+s16(b'9P2000'),0xffff); rpc(104,struct.pack('<II',1,0xffffffff)+s16(b'x')+s16(b'new'))
f=opn(0,'settings','colors'); check('a program reads settings',f and b'accent=0000cc' in read(f))
check('but does not write them',opn(1,'settings','colors') is None and opn(1,'settings','wallpaper') is None and opn(17,'settings','colors') is None)
check('sees them listed',b'settings' in read(opn(0)))
check('and not a service that refuses views',walk('private') is None and b'private' not in read(opn(0)))
q=[qid(*w) for w in (['settings'],['settings','colors'],['settings','event'],['event'],['snarf'],['outputs'],['label'],['win'])]
check('file numbers differ',len(set(q))==len(q))
sys.exit(bad!=0)
X
# a service that refuses views, one that hangs, and one that takes our name
cat >"$T/fake.py" <<'X'
import os,socket,struct,threading
T=os.environ['T']
def srv(name,hang=False):
    p=f'{T}/srv/wm/{name}'; l=socket.socket(socket.AF_UNIX); l.bind(p); l.listen()
    def one(c):
        while True:
            h=c.recv(4)
            if not h: return
            b=c.recv(struct.unpack('<I',h)[0]-4); t,tag=b[0],b[1:3]
            if hang: continue
            if t==100: r=bytes([101])+tag+b[3:7]+struct.pack('<H',6)+b'9P2000'
            elif t==104 and b[-2:]==b'\0\0': r=bytes([105])+tag+b'\x80'+b'\0'*12
            else: r=bytes([107])+tag+struct.pack('<H',2)+b'no'
            c.sendall(struct.pack('<I',len(r)+4)+r)
    while True:
        c,_=l.accept(); threading.Thread(target=one,args=(c,),daemon=True).start()
for a in (('private',),('hung',True)): threading.Thread(target=srv,args=a,daemon=True).start()
srv('ctl')
X
python3 "$T/fake.py" & H=$!
waitfor '[ -S "$T/srv/wm/ctl" ] && [ -S "$T/srv/wm/hung" ]'
python3 "$T/view.py" >"$T/view.out" 2>&1; r=$?
cat "$T/view.out"; pass=$((pass + $(grep -c ^PASS "$T/view.out"))); [ $r = 0 ] || fail=$((fail + 1))
check "one that hangs holds nobody up" t "timeout 5 $W ls >$T/ls && grep -qx private $T/ls && ! grep -qx hung $T/ls && timeout 1 p9msg -r status"
check "nobody takes ctl"         t "[ \$(grep -cx ctl $T/ls) = 1 ] && p9msg -r ctl | grep -q 800"

kill -9 $Q; wait $Q 2>/dev/null
check "killed, only its name goes" t "! colors && ! $W ls | grep -qx settings && p9msg -r status"
wait $F; F=
p9session -only settings 2>>"$T/set.log" & Q=$!
check "started again, it has kept them" waitfor 'has accent=0000cc && [ "$(p9msg -r settings/wallpaper)" = "$T/wall.png" ]'
O=$Q; p9session -only settings 2>>"$T/set.log" & Q=$!
sleep 0.3; p9msg -w settings/colors reset; p9msg -w settings/wallpaper reset
check "another takes its place; reset" t "has accent=aa0000 && has bg=101010 && ! has fg=ffffff && [ -z \"\$(ls $T/conf/p9wm/settings)\" ]"
p9msg quit; wait $P; P=
check "they end with p9wm"       waitfor "! kill -0 $Q && ! kill -0 $O"
check "and leave no socket"      t "[ ! -e $T/srv/wm/settings ]"
Q=
echo "$pass passed, $fail failed"
[ $fail = 0 ] || tail -5 "$T"/*log
[ $fail = 0 ]
