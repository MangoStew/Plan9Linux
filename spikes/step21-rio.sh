#!/bin/sh
# Step-21 test, headless: a window's files against rio(4), as a Plan 9 program
# uses them: wctl's messages and blocking reads, wsys/, wdir, kbdin, consctl,
# exclusive opens. Raw 9P, no mount.
#   ./dev.sh ./build.sh && ./dev.sh spikes/step21-rio.sh
cd "$(dirname "$0")/.." || exit 1
command -v python3 >/dev/null || { echo "SKIP: no python3"; exit 0; }
T=$(mktemp -d "${TMPDIR:-/tmp}/p9wm.XXXXXX")
mkdir -p "$T/ns" "$T/srv"
export NAMESPACE=$T/ns P9SRV=$T/srv T
P=
trap 'kill $P 2>/dev/null; rm -rf "$T"' EXIT
bin/p9wm -b headless -size 1000x800 -init none -term 'sleep 600' 2>"$T/log" & P=$!
for i in $(seq 50); do [ -S "$T/srv/wsyswin" ] && break; sleep 0.1; done
python3 -I - "$T" <<'PY'
import os,socket,struct,sys,time
T=sys.argv[1]; n=[0,0]
s16=lambda b: struct.pack('<H',len(b))+b
class Err(Exception): pass
class C:
    def __init__(c,spec='',srv='wsys'):
        c.s=socket.socket(socket.AF_UNIX); c.s.connect(f'{T}/srv/{srv}'); c.s.settimeout(5); c.n=0; c.late={}
        c.rpc(100,struct.pack('<I',8216)+s16(b'9P2000'),0xffff); c.root=c.fid()
        c.rpc(104,struct.pack('<II',c.root,0xffffffff)+s16(b'glenda')+s16(spec.encode()))
    def fid(c): c.n+=1; return c.n
    def send(c,t,b,tag=1): c.s.sendall(struct.pack('<IBH',7+len(b),t,tag)+b)
    def recv(c,tag):
        while tag not in c.late:
            b=b''
            while len(b)<4 or len(b)<struct.unpack('<I',b[:4])[0]:
                k=c.s.recv((struct.unpack('<I',b[:4])[0] if len(b)>=4 else 4)-len(b))
                if not k: raise Err('hangup')
                b+=k
            c.late[struct.unpack('<H',b[5:7])[0]]=b
        b=c.late.pop(tag)
        if b[4]==107: raise Err(b[9:].decode())
        return b[7:]
    def rpc(c,t,b,tag=1): c.send(t,b,tag); return c.recv(tag)
    def open(c,path,mode=0):
        f=c.fid(); w=[x.encode() for x in path.split('/') if x]
        r=c.rpc(110,struct.pack('<IIH',c.root,f,len(w))+b''.join(map(s16,w)))
        if struct.unpack('<H',r[:2])[0]!=len(w): raise Err('file does not exist')
        c.rpc(112,struct.pack('<IB',f,mode)); return f
    def close(c,f): c.rpc(120,struct.pack('<I',f))
    def rd(c,f,off=0,cnt=8000): return c.rpc(116,struct.pack('<IQI',f,off,cnt))[4:]
    def ask(c,f,tag,cnt=8000): c.send(116,struct.pack('<IQI',f,0,cnt),tag)
    def waits(c,tag,t=.3):
        c.s.settimeout(t)
        try: c.recv(tag); return False
        except TimeoutError: return True
        finally: c.s.settimeout(5)
    def wr(c,f,m): c.rpc(118,struct.pack('<IQI',f,0,len(m))+m)
    def read(c,p): f=c.open(p); b=c.rd(f); c.close(f); return b.decode()
    def write(c,p,m):
        f=c.open(p,1)
        try: c.wr(f,m.encode())
        finally: c.close(f)
    def ls(c,p):
        b=c.rd(c.open(p)); l=[]
        while b: k=struct.unpack('<H',b[41:43])[0]; l.append(b[43:43+k].decode()); b=b[struct.unpack('<H',b[:2])[0]+2:]
        return sorted(l)
def check(d,ok): n[not ok]+=1; print('PASS' if ok else 'FAIL',d,flush=True)
def err(f,*a):
    try: f(*a)
    except Err as e: return str(e)
    return ''
def until(f):
    for _ in range(30):
        if f(): return True
        time.sleep(.1)
    return False
full=C()
a=C('new -r 100 100 400 300'); i=a.read('winid').split()[0]
geom=lambda w=None: [int(x) for x in full.read(f'win/{w or i}/ctl').split()[:4]]
def ctl(m): a.write('wctl',m); return geom()

check("rio's files",{'cons','consctl','cursor','kbdin','label','mouse','screen','snarf','text','wctl','wdir','window','winid','winname','wsys'}<=set(a.ls('/')))
check('wsys/N: as its program has them',a.ls('wsys')==[i] and {'cons','wctl','winid','label'}<=set(a.ls('wsys/'+i)) and a.read(f'wsys/{i}/winid')==a.read('winid')=='%11d '%int(i))

f=a.open('wctl'); r=a.rd(f).decode()
check('wctl: rectangle and state','%11d %11d %11d %11d '%(100,100,400,300)==r[:48] and r[48:]=='current visible ')
a.ask(f,9); check('wctl: the next read waits',a.waits(9))
full.write(f'win/{i}/ctl','move 120 130'); check('wctl: for a change',a.recv(9)[4:52].split()==[b'120',b'130',b'420',b'330'])
a.ask(f,9); full.write('ctl','unfocus'); check('wctl: of focus too',b'notcurrent' in a.recv(9))
a.write('label','x'); a.ask(f,9); check('wctl: not of others',a.waits(9)); a.rpc(108,struct.pack('<H',9),3)
check('wctl: one reader, any writer',err(a.open,'wctl')=='file in use' and geom()==[120,130,420,330] and not err(a.write,'wctl','top'))
check('wctl: a short read is refused','small' in err(a.rd,f,0,20))
a.close(f); f=a.open('wctl',2); a.close(f); check('wctl: and free again',True)

check('resize -r',ctl('resize -r 100 100 400 300')==[100,100,400,300])
check('resize -dx, relative',ctl('resize -dx 200 -dy +50')==[100,100,300,350])
check('move -minx',ctl('move -minx +20 -miny 10')==[120,10,320,260])
check('move: kept on the screen',ctl('move -minx 5000')==[800,10,1000,260])
check('our own forms',ctl('move 10 20')==[10,20,210,270])
check('errors',err(a.write,'wctl','frob')=='unrecognized wctl command' and err(a.write,'wctl','move -minx')=='missing or bad wctl parameter' and err(a.write,'wctl','top now')=='extraneous text in wctl message')
check('scroll and set do no harm',not err(a.write,'wctl','scroll') and not err(a.write,'wctl','noscroll') and not err(a.write,'wctl','set -pid 1'))
a.write('wctl','hide'); h='hidden' in full.read(f'win/{i}/ctl'); a.write('wctl','unhide'); check('hide, unhide',h and 'visible' in full.read(f'win/{i}/ctl'))

was=set(full.ls('win')); a.write('wctl',f"new -r 500 100 800 300 -cd /etc sh -c 'pwd >{T}/pwd; exec sleep 600'")
new=(set(full.ls('win'))-was).pop()
check('new: a command, a place, a directory',geom(new)==[500,100,800,300] and until(lambda: os.path.exists(T+'/pwd') and open(T+'/pwd').read()=='/etc\n'))
a.write('wctl',f'move -id {new} -minx 480 -miny 90'); check('-id: another window',geom(new)==[480,90,780,290])
check('-id: none such',err(a.write,'wctl','top -id 999')=='no such window id')
check("wdir: its program's",full.read(f'win/{new}/wdir')=='/etc')
full.write(f'win/{new}/wdir','ssh\n'); x=full.read(f'win/{new}/wdir'); full.write(f'win/{new}/wdir','/tmp'); check('wdir: written',x=='/etc/ssh' and full.read(f'win/{new}/wdir')=='/tmp')
was=set(full.ls('win')); a.write('wctl','new -hide sleep 600'); m=(set(full.ls('win'))-was).pop(); check('new -hide','hidden' in full.read(f'win/{m}/ctl'))
a.write('wctl',f'delete -id {m}'); a.write('wctl',f'delete -id {new}'); check('delete -id',set(full.ls('win'))=={i})

a.write('wctl','current'); k=a.open('cons',2); q=a.open('consctl',1)
check('consctl: one at a time',err(a.open,'consctl',1)=='file in use')
full.write('kbdin','hi\n'); check('kbdin: typed, a line',a.rd(k)==b'hi\n')
a.wr(q,b'holdon'); full.write('kbdin','later\n'); a.ask(k,8); w=a.waits(8); a.wr(q,b'holdoff'); check('holdon, holdoff',w and a.recv(8)[4:]==b'later\n')
a.wr(q,b'rawon'); full.write('kbdin','x'); check('rawon',a.rd(k)==b'x')
check('consctl: nonsense',err(a.wr,q,b'frob')=='unknown control message')
a.close(q); full.write('kbdin','y'); a.ask(k,8); w=a.waits(8); full.write('kbdin','\n'); check('rawon ends with the close',w and a.recv(8)[4:]==b'y\n')

q=a.open('consctl',1); [a.wr(q,m) for m in (b'rawon',b'rawon',b'rawoff')]; full.write('kbdin','z'); w=a.rd(k)==b'z'
[a.wr(q,m) for m in (b'holdon',b'holdon',b'holdoff')]; full.write('kbdin','n'); a.ask(k,8); w=w and a.waits(8); a.wr(q,b'rawon'); check('raw and hold nest; rawon ends hold',w and a.recv(8)[4:]==b'n'); a.close(q)

t=a.open('kbdtap',2); check('kbdtap: one at a time',err(a.open,'kbdtap')=='file in use')
q=a.open('consctl',1); a.wr(q,b'rawon'); full.write('kbdin','u'); l=[a.rd(t) for _ in range(4)]
check('kbdtap: the window, down, typed, up',l==[b'z%d\0'%int(i),b'ku\0',b'cu\0',b'K\0'])
a.ask(k,8); check('kbdtap: and the window gets nothing',a.waits(8))
a.wr(t,b'c\xe3\x81\x82\0'); check('kbdtap: what is written is typed',a.recv(8)[4:]=='\u3042'.encode())
check('kbdtap: errors',err(a.wr,t,b'c')=='malformed key' and err(a.wr,t,b'\0c')=='null message type')
b=a.open('kbd'); a.wr(t,b'kab\0Kb\0'); check('kbdtap: keys down and up, for kbd',[a.rd(b) for _ in range(3)]==[b'ka\0',b'kab\0',b'Kb\0']); a.close(b)
full.write('kbdin','v'*40); full.write('ctl','unfocus'); a.close(t); check('kbdtap: closed, free again',not err(lambda: a.close(a.open('kbdtap'))))
a.write('wctl','current'); a.ask(k,8)
try: a.recv(8)
except TimeoutError: pass
full.write('kbdin','w'); f=b''
for _ in range(50):
    f+=a.rd(k)
    if b'w' in f: break
check('kbdtap: closed, typing goes on',f.endswith(b'w')); a.close(q)

o=C('none'); r=o.read('wctl'); check('attach none: no window','nowindow' in r and r.split()[:4]==['0','0','1000','800'] and 'winid' not in o.ls('/'))
check('none: a message needs one',err(o.write,'wctl','top')=='command needs to be run within a window' and not err(o.write,'wctl',f'top -id {i}'))
os.makedirs(T+"/a b"); was=set(full.ls('win')); o.write('wctl',f"new -cd '{T}/a b' sh -c 'pwd >{T}/pwd2; exec sleep 600'"); new=(set(full.ls('win'))-was).pop()
check('none: new, and -cd in quotes',until(lambda: os.path.exists(T+'/pwd2') and open(T+'/pwd2').read()==T+'/a b\n')); o.write('wctl',f'delete -id {new}')
check('unhide, hide: errors',err(a.write,'wctl','unhide')=='window not hidden' and not err(a.write,'wctl','hide') and err(a.write,'wctl','hide')=='window already hidden' and not err(a.write,'wctl','unhide'))
h=C('new -hide -cd /etc'); check('attach: new -hide -cd','hidden' in h.read('wctl') and h.read('wdir')=='/etc')

r=full.fid(); full.rpc(104,struct.pack('<II',r,0xffffffff)+s16(b'glenda')+s16(b'new')); x=full.fid()
full.rpc(110,struct.pack('<IIH',r,x,1)+s16(b'winid')); full.rpc(112,struct.pack('<IB',x,0)); m=full.rd(x).decode().split()[0]
full.close(r); w=m in full.ls('win'); full.close(x); check('two mounts on a connection: the window ends with its last file',w and m not in full.ls('win') and i in full.ls('win'))

f=a.open('mouse',2); check('mouse: one at a time',err(a.open,'mouse')=='file in use')
x=a.open('mouse',1); check('mouse: but another to write',True); a.close(x); check('mouse: which leaves the reader be',err(a.open,'mouse')=='file in use')
full.write('ctl','mouse 60 70 0'); check('mouse: a record',len(a.rd(f))==49)
[full.write('ctl',f'mouse {m}') for m in ('60 70 1','80 90 1','100 110 1','100 110 0')]; time.sleep(.2); l=[a.rd(f).split() for _ in range(3)]
check('mouse: a slow reader still learns where a button went down',[int(l[1][1])-int(l[0][1]),int(l[1][2])-int(l[0][2])]==[40,40] and [x[3] for x in l]==[b'1',b'1',b'0'])
full.write('ctl','mouse 61 70 1'); full.write('ctl','mouse 61 70 0'); time.sleep(.2); a.close(f); f=a.open('mouse')
a.ask(f,7); check('mouse: nothing old for the next program',a.waits(7))
c=a.open('cursor',2); a.wr(c,bytes(72)); check('cursor: read and write, as libdraw opens it','not implemented' in err(a.rd,c)); a.close(c)

d=a.open('draw/new',2); check('winname: libdraw is to use all of it',a.read('winname').startswith('noborder') and len(a.rd(d))==144); a.close(d)
i32=lambda *l: struct.pack('<%di'%len(l),*l)
def alloc(k,r,scr=0,col=0xFFFFFFFF): return b'b'+i32(k,scr)+b'\0'+struct.pack('<I',0x68081828)+b'\0'+i32(*r)+i32(*r)+struct.pack('<I',col)
def fill(dst,src,r): return b'd'+i32(dst,src,src)+i32(*r)+bytes(16)
e=C('new -r 0 0 200 200'); j=e.read('winid').split()[0]; d=e.open('draw/new',2); N=e.rd(d).split()[0].decode(); D=e.open(f'draw/{N}/data',2); M=e.open('mouse',2)
nm=lambda k: (lambda w: b'n'+i32(k)+bytes([len(w)])+w)(e.read('winname').encode())
one=b'b'+i32(9,0)+b'\0'+struct.pack('<I',0x68081828)+b'\1'+i32(0,0,1,1)+i32(-9999,-9999,9999,9999)+struct.pack('<I',0xFF0000FF)
e.wr(D,one+nm(1)); full.write(f'win/{j}/ctl','resize 0 0 300 300')
while e.rd(M)[:1]!=b'r': pass
e.wr(D,nm(2)); x=err(e.wr,D,fill(1,9,(0,0,50,50))+fill(2,9,(0,0,300,300))+b'v'); time.sleep(.2)
w=e.open('window'); w=e.rd(w)[60:]
check('resize: drawing on the old image harms not the new',x=='' and w[0]<255==w[2])
def news(t=.4): # the resizes told
    k=0
    while True:
        e.ask(M,5); e.s.settimeout(t)
        try: k+=e.recv(5)[4:5]==b'r'
        except TimeoutError: e.s.settimeout(5); e.rpc(108,struct.pack('<H',5),6); return k
def warp(dst,src,r,m,fl=0): return b'w'+i32(dst,0,0,*r,src,0,0,src,0,0,*m,0,0,8192)+bytes([fl])
def px(): f=e.open('window'); b=e.rd(f)[60:]; e.close(f); return lambda x: tuple(b[4*x:4*x+3][::-1])
e.wr(D,alloc(20,(0,0,2,1))+b'y'+i32(20,0,0,1,1)+b'\xff\0\0\0'+b'y'+i32(20,1,0,2,1)+b'\0\xff\0\0')
e.wr(D,warp(2,20,(0,0,8,8),(2048,0,0,0,1024,0))+b'v'); time.sleep(.1); p=px(); check('draw: w, a picture four times as wide',[p(x) for x in (0,3,4,7)]==[(0,0,255)]*2+[(0,255,0)]*2)
e.wr(D,warp(2,20,(0,0,8,8),(2048,0,0,0,1024,0),1)+b'v'); time.sleep(.1); p=px(); check('draw: w, smooth',p(0)[2]>p(1)[2]>p(2)[2] and p(1)[1]<p(2)[1]<p(3)[1])
e.wr(D,warp(2,20,(-9,-9,9999,9999),(2**31-1,-2**31,7,-2**31,2**31-1,-2**31),1)+warp(2,20,(0,0,300,300),(0,)*6)+warp(2,20,(5,5,5,5),(1,)*6)+b'v'); check('draw: w, wild numbers',True)
size=lambda *l: [full.write(f'win/{j}/ctl',f'resize 0 0 {x} {x}') for x in l]
size(310,320,330); time.sleep(.2); one=news(); e.wr(D,nm(3)); check('resize: a run of them is one r, attached to the last',one==1 and news()==0)
size(340); k=news(); size(350); m=news(); e.wr(D,nm(4)); check('resize: attached late, to the new one: no more',(k,m)==(1,0) and news()==0)
size(360); k=news(); o=nm(5); size(370); time.sleep(.1); x=err(e.wr,D,o); e.wr(D,nm(5)); check('resize: a name read too early is refused, the next read has the new one',k==1 and x=='no image with that name' and news()==0)
e.wr(D,nm(6)); size(380); check('resize: and the next is told',news()==1)
v=C('new:-dx:300:-dy:200','wsyswin'); j=v.read('winid').split()[0]; g=geom(j)
check('attach: new -dx -dy',[g[2]-g[0],g[3]-g[1]]==[300,200])
check('one program: only its own',v.ls('wsys')==[j] and 'kbdin' not in v.ls('/') and err(v.write,'wctl',f'top -id {i}')=='no such window id')
check('one program: no commands to run',bool(err(v.write,'wctl','new touch '+T+'/no')) and not os.path.exists(T+'/no'))
f=v.open('wctl'); v.rd(f); v.ask(f,9); v.waits(9,.1); full.write(f'win/{j}/ctl','delete')
try: ok=v.recv(9)[4:]==b''
except Err: ok=True
check('wctl: ends with the window',ok)
print(f'{n[0]} passed, {n[1]} failed'); sys.exit(n[1]>0)
PY
