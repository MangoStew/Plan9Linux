#!/bin/sh
# Step-14 test, headless: wsyswin, the view a program has of its own windows
# only (cmd/p9wm/view.go), tried as a program that wants more would.
#   ./dev.sh ./build.sh && ./dev.sh spikes/step14-views.sh
# With p9mountd (see step5-wsys.sh), also -ns's real mount:
#   P9D=/var/guix/profiles/per-user/$USER/p9/bin/p9d sg p9 -c "./dev.sh spikes/step14-views.sh"
cd "$(dirname "$0")/.." || exit 1
command -v python3 >/dev/null || { echo "SKIP: no python3"; exit 0; }
T=$(mktemp -d "${TMPDIR:-/tmp}/p9wm.XXXXXX")
mkdir -p "$T/ns" "$T/srv" "$T/bin"
export NAMESPACE=$T/ns P9SRV=$T/srv T
export P9MOUNTD=${P9MOUNTD:-/run/p9mountd.sock}
unset DISPLAY WAYLAND_DISPLAY
P= D=
trap 'kill $P $D 2>/dev/null; rm -rf "$T"' EXIT
W="9p -a unix!$T/srv/wsys"
waitfor() { for i in $(seq 50); do eval "$1" >/dev/null 2>&1 && return 0; sleep 0.1; done; return 1; }

# in place of p9 rfork: keep the pass, for the test to use
cat >"$T/bin/p9" <<'X'
#!/bin/sh
echo "$wmpass" >$T/pass.$winid.tmp; mv $T/pass.$winid.tmp $T/pass.$winid
exec sleep 600
X
chmod +x "$T/bin/p9"
PATH="$T/bin:$PWD/bin:$PATH" bin/p9wm -b headless -size 800x600 -init none -ns 2>"$T/log" & P=$!
waitfor '[ -S "$T/srv/wsyswin" ]'
cat >"$T/view.py" <<'X'
import os,socket,struct,subprocess,sys,time
T=os.environ['T']; bad=0
class Err(Exception): pass
s16=lambda x:struct.pack('<H',len(x))+x
class C:
    def __init__(c,spec,srv='wsyswin'):
        c.s=socket.socket(socket.AF_UNIX); c.s.settimeout(5); c.s.connect(T+'/srv/'+srv); c.n=1
        c.rpc(100,struct.pack('<I',8192)+s16(b'9P2000'),0xffff); c.attach(spec)
    def attach(c,spec): c.root=c.fid(); c.rpc(104,struct.pack('<II',c.root,0xffffffff)+s16(b'x')+s16(spec.encode()))
    def fid(c): c.n+=1; return c.n
    def rpc(c,t,b,tag=1):
        c.s.sendall(struct.pack('<IBH',7+len(b),t,tag)+b)
        h=c.get(4); r=c.get(struct.unpack('<I',h)[0]-4)
        if r[0]==107: raise Err(r[5:].decode())
        return r[3:]
    def get(c,n):
        b=b''
        while len(b)<n:
            d=c.s.recv(n-len(b))
            if not d: raise EOFError
            b+=d
        return b
    def open(c,path,mode):
        f=c.fid(); w=[x.encode() for x in path.split('/') if x]
        r=c.rpc(110,struct.pack('<IIH',c.root,f,len(w))+b''.join(map(s16,w)))
        if struct.unpack('<H',r[:2])[0]!=len(w): raise Err('file does not exist')
        c.rpc(112,struct.pack('<IB',f,mode)); return f
    def rd(c,f,off=0): return c.rpc(116,struct.pack('<IQI',f,off,8000))[4:]
    def read(c,path): f=c.open(path,0); b=c.rd(f); c.rpc(120,struct.pack('<I',f)); return b.decode()
    def write(c,path,m):
        f=c.open(path,1)
        try: c.rpc(118,struct.pack('<IQI',f,0,len(m))+m.encode())
        finally: c.rpc(120,struct.pack('<I',f))
    def ls(c,path):
        b=c.rd(c.open(path,0)); l=[]
        while b:
            n=struct.unpack('<H',b[:2])[0]; k=struct.unpack('<H',b[41:43])[0]; l.append(b[43:43+k].decode()); b=b[n+2:]
        return sorted(l)
def check(d,ok):
    global bad; bad+=not ok; print('PASS' if ok else 'FAIL',d)
def no(f,*a):
    try: f(*a)
    except Err: return True
    return False
def passof(i):
    for _ in range(50):
        try: return open(f'{T}/pass.{i}').read().strip()
        except OSError: time.sleep(.1)
full=C('','wsys')
full.write('ctl','new'); full.write('ctl','new'); p1,p2=passof(1),passof(2)
cur=lambda: int(full.read('ctl').split()[4])

check('no pass: nothing opens',all(no(C,x) for x in ('','1','2','1 ','pass-','pass-'+'0'*32)))
a=C(p1)
check('its own window',a.read('winid').split()==['1'] and a.ls('win')==['1'])
check("the pass is one connection's",no(C,p1))
a.attach(p1); check('which may attach again, as the kernel does',a.read('winid').split()==['1'])
check("not with another window's pass",no(a.attach,p2))
b=C(p2); check('that pass is still good',b.read('winid').split()==['2'])
a.attach(p1)
check('no ctl, no screen',a.ls('/').count('ctl')==0 and no(a.read,'ctl') and no(a.read,'screen') and no(a.write,'ctl','new'))
check("not the other window's files",all(no(a.read,'win/2/'+x) for x in ('ctl','label','kbd','cons','window','shm')))
check('nor by ..',no(a.read,'win/1/../2/label') and no(a.read,'../win/2/label'))
a.write('label','mine'); a.write('wctl','move 40 50')
check('label and move',full.read('win/1/label')=='mine' and full.read('win/1/ctl').split()[:2]==['40','50'])

full.write('snarf','secret'); full.write('win/2/ctl','current')
check('unfocused: no snarf',no(a.read,'snarf') and no(a.write,'snarf','x') and full.read('snarf')=='secret')
check("unfocused: can't take the focus",no(a.write,'wctl','current') and no(a.write,'wctl','unhide') and no(a.write,'win/1/ctl','current') and cur()==2)
a.write('wctl','hide'); check('nor by hiding first',no(a.write,'wctl','unhide') and cur()==2)
a.write('wctl','show'); check('nor by show, but it is shown','hidden' not in full.read('win/1/ctl') and cur()==2)
full.write('win/1/ctl','hide'); check("show: not if hidden by others",no(a.write,'wctl','show')); full.write('win/1/ctl','unhide'); full.write('win/2/ctl','current')
a.write('wctl','top') ; check('nor by top',cur()==2)
check('no odd wctl',no(a.write,'wctl','') and no(a.write,'wctl','exec sh') and no(a.write,'wctl','spawn sh'))
full.write('win/1/ctl','current')
check('focused: snarf',a.read('snarf')=='secret'); a.write('snarf','new'); check('focused: sets it',full.read('snarf')=='new')

e=a.open('event',0)
full.write('win/2/label','private'); full.write('win/2/ctl','move 300 300'); full.write('win/2/ctl','current')
full.write('win/1/ctl','move 60 70'); time.sleep(.3); ev=a.rd(e).decode()
check('events: its own, and that it lost the focus','geom 1 60 70' in ev and 'focus 0' in ev)
check("events: nothing of the other's",'private' not in ev and 'geom 2' not in ev)

f=a.open('clone',0); n=int(a.rd(f)); 
check('clone: one more of its own',a.ls('win')==['1',str(n)] and no(b.read,f'win/{n}/label'))
a.write(f'win/{n}/label','second'); time.sleep(.2); ev=a.rd(e).decode()
check('clone: its events',f'new {n}' in ev and f'label {n} second' in ev)
a.rpc(120,struct.pack('<I',f)); time.sleep(.3); check('clone: gone when closed',a.ls('win')==['1'])

r=C('new:-r:100:100:300:300'); i=r.read('winid').strip()
check('new: a window, and only that',r.ls('win')==[i] and no(r.read,'win/1/label'))
check("new: no shm (it opens other processes' memory)",no(r.read,'shm') and 'shm' not in r.ls('win/'+i) and 'shm' in a.ls('/') and 'shm' in a.ls('win/1'))
check('new: bad arguments',no(C,'new x') and no(C,'new -r 1 2'))
r.s.close(); time.sleep(.5); check('new: gone with the connection',i not in full.ls('win'))
full.write('win/1/ctl','delete'); time.sleep(.3)
check('a deleted window',a.ls('win')==[] and no(a.write,'wctl','top'))
check('the full tree is as before',C('2','wsys').ls('win')==['2'] and C('2','wsys').read('winid').split()==['2'])
print('failed',bad); sys.exit(bad!=0)
X
python3 "$T/view.py" >"$T/out" 2>&1; bad=$?
cat "$T/out"
kill $P; wait $P 2>/dev/null; P=

if [ -w "$P9MOUNTD" ]; then
	export PATH="$PWD/bin:$PATH"
	${P9D:-bin/p9d} -srv "$T/srv" 2>"$T/p9d.log" & D=$!
	rm -f "$T/srv/wsyswin"
	waitfor '[ -S "$T/srv/p9d" ]'
	bin/p9wm -b headless -init none -ns 2>"$T/log" & P=$!
	waitfor '[ -S "$T/srv/wsyswin" ]'
	cat >"$T/prog" <<'X'
#!/bin/sh
{ echo id $(cat /wm/winid); echo ls $(ls /wm); echo wins $(ls /wm/win); echo "pass [$wmpass]"
  echo hello >/wm/label && echo labelled
  echo 'new' 2>/dev/null >/wm/ctl || echo noctl
  p9 mount /srv/wsys /wm $winid && ls /wm | grep -qx screen && echo full
  echo done; } >$T/m 2>&1
sleep 600
X
	chmod +x "$T/prog"
	echo "new $T/prog" | $W write ctl
	waitfor "grep -qx done $T/m"
	m() { if grep -Eq "$2" "$T/m"; then echo "PASS mount: $1"; else echo "FAIL mount: $1"; bad=1; fi; }
	m "its window" '^id 1$'; m "only that" '^wins 1$'; m "label" '^labelled$'
	m "no ctl" '^noctl$'; m "the pass isn't in its environment" '^pass \[\]$'; m "the full tree, when asked for" '^full$'
	[ $bad = 0 ] || cat "$T/m" "$T/log"
else
	echo "SKIP mount checks: no access to $P9MOUNTD"
fi
echo "$(grep -c ^PASS "$T/out") view checks passed, status $bad"
exit $bad
