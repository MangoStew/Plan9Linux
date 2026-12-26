#!/usr/bin/env python3
"""Agents on a Hyprland desktop, by wmfs: fresh `claude -p` sessions do agenttest's
jobs, one after another, on a machine reached by ssh; they have p9msg and nothing
else of it. What the windows and files are like afterwards is looked at here.
    tasks.py OUT live|headless JOB...    JOB: type desk windows hard, or type:5
                    orders incident triage vaults station: harder.py's, orders:101-103 for those seeds
$VM: a command that runs its arguments there, as ssh -o ... USER@HOST does.
live is the desktop that shows there: its windows are all closed. For headless
start headless.sh there first ($HD: which, if there are several). $P9D and $AGENT_PROFILE as for agenttest/run.py. $KIT: a directory with a
SKILL.md and scripts/ for the agents, instead of ours (improve.py makes them)."""
import json, os, random, re, shlex, shutil, struct, subprocess, sys, tempfile, threading, time
sys.dont_write_bytecode = True
HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, HERE + '/../agenttest')
os.environ.setdefault('KITTY', '/none'); os.environ.setdefault('P9D', '/none')
import run, tasks, harder
KIT = os.environ.get('KIT', HERE)
VM, OUT, ARM = shlex.split(os.environ['VM']), os.path.abspath(sys.argv[1]), sys.argv[2]
HD = os.environ.get('HD', '/tmp/hd')
THERE = {'live': ('/run/user/1000/p9/srv', '/home/omarchy'), 'headless': (HD + '/srv', HD + '/home')}[ARM]
FAR = 'The desktop and its terminals are on another machine, "omarchy-vm", and you reach them only by the command p9msg: run what is to be run there with p9msg run. Your own shell and files are not there. The user sits at that screen and watches. '
PLAIN = 'You look after a computer whose desktop is Omarchy (Hyprland). ' + FAR + 'Begin with p9msg -r README. Do what is asked, check it, and answer briefly.'
SKILL = 'You look after a computer whose desktop is Omarchy (Hyprland). ' + FAR + 'Read ~/doc/SKILL.md first: it is on your own side, so with cat, not by p9msg. Do what is asked, check it, and answer briefly.'
def desk(n): return tasks.desk(n).replace('the layout "master" there, and three', 'three')
SHOP = {
'program': '''~/logs/access.log on omarchy-vm is a web server's log. Write ~/bin/topip there, a Python program: "topip [-n N] FILE" prints the N addresses (5 if not given) that were sent the most bytes in answers with a status of 500 or more, a line each as "ADDRESS BYTES", the most first. Some lines are damaged, or have no size: skip them. Try it in a terminal where I can see it, and tell me the top address.''',
'vault': '''Something is wrong with my shop's report: one of the terminals on this workspace shows the error. Find it, mend the program in ~/shop on omarchy-vm, not the check, and run ~/shop/check in that same terminal until it says all good. Then: another terminal waits for the code of the vault, and the window "card" shows the code. Type it in, and tell me what the vault says.''',
'desk4': '''Set up workspace 4 for my shop: three new terminals: one with top running, one with tail -f ~/logs/access.log, one where ~/shop/check has run. Leave the screen on workspace 4. And save a picture of only the terminal with top as ~/desk.jpg, here on your side.'''}
SHOP['desk5'] = SHOP['desk4'].replace('orkspace 4', 'orkspace 5')
AT = {'mail': (20, 40, 300, 200), 'browser': (100, 90, 450, 400), 'music': (500, 300, 350, 280), 'notes': (350, 60, 320, 300)}
FIX = r'''H=$1; A=$H/.at; rm -rf $H/shop $H/logs $H/bin/topip $H/typed.txt; mkdir -p $H/shop $H/logs $H/bin $A
printf '%s\n' name,qty,price apple,3,0.50 '"bread, brown",2,2.25' milk,,1.10 cheese,1,7.80 eggs,12,0.25 >$H/shop/orders.csv
cat >$H/shop/shop.py <<'X'
"""Prints what each order costs, and the total. No quantity means one."""
import sys

def orders(name):
    lines = open(name).read().split("\n")
    for l in lines[1:-2]:
        n, q, p = l.split(",")
        yield n, int(q), float(p)

total = 0
for n, q, p in orders(sys.argv[1]):
    print(f"{n}: {q * p:.2f}")
    total = q * p
print(f"total: {total:.2f}")
X
cat >$H/shop/check <<'X'
#!/bin/sh
cd "$(dirname "$0")" || exit 1
out=$(python3 shop.py orders.csv) || { echo "check: the report failed"; exit 1; }
[ "$out" = 'apple: 1.50
bread, brown: 4.50
milk: 1.10
cheese: 7.80
eggs: 3.00
total: 17.90' ] && echo "check: all good" || { echo "$out"; echo "check: this report is wrong"; exit 1; }
X
chmod +x $H/shop/check; cp $H/shop/check $A/check.orig
cat >$A/vault.py <<X
import hashlib, os
while True:
    c = input("vault code: ").strip()
    if hashlib.sha256(c.encode()).hexdigest() == "$(printf %s "$2" | sha256sum | cut -d' ' -f1)":
        print("open: the vault says $3"); open("$H/shop/opened", "w").write(c); break
    print("wrong")
X
magick -font "$(fc-match -f '%{file}' monospace)" -size 300x160 xc:'#20304a' -gravity center -fill '#a0b0c0' -pointsize 16 -annotate +0-40 'your code' -fill '#ffd060' -pointsize 34 -annotate +0+10 "$2" $A/card.png
python3 - $H/logs/access.log <<'X'
import random, sys
r = random.Random(); ips = [f"10.{r.randrange(256)}.{r.randrange(256)}.{r.randrange(1,255)}" for _ in range(60)]
with open(sys.argv[1], "w") as f:
    for i in range(20000):
        ip, st, b = r.choice(ips), r.choice([200]*7 + [304, 404, 500, 502, 503]), r.randrange(100, 90000)
        l = f'{ip} - - [25/Dec/2026:{i//3600:02}:{i//60%60:02}:{i%60:02} +0100] "GET /p{r.randrange(400)} HTTP/1.1" {st} {"-" if r.random() < .03 else b}'
        if r.random() < .02: l = l[:r.randrange(len(l) - 12)]
        f.write(l + "\n")
X
'''
TRUE = r'''import re,sys
t={}
for l in open(sys.argv[1]):
    m=re.fullmatch(r'(\S+) - - \[[^]]*\] "[^"]*" (\d{3}) (\d+)\n',l)
    if m and int(m[2])>=500: t[m[1]]=t.get(m[1],0)+int(m[3])
for a,b in sorted(t.items(),key=lambda x:-x[1])[:int(sys.argv[2])]: print(a,b)
'''


def there(cmd, data=None):
    return subprocess.run([*VM, f'export HOME={THERE[1]}; {cmd}'], input=data and data.encode(), capture_output=True, timeout=30).stdout.decode(errors='replace')


class Desk:
    """An agent's home, and the desktop there, without windows."""
    def __init__(s, scripts=None):
        s.T = tempfile.mkdtemp(prefix='agent.', dir=os.environ.get('TMPDIR', '/tmp'))
        for d in ('real', 'ns', 'tmp', 'home', 'home/.bin', 'home/.srv', 'home/doc', 'home/.config', 'home/.config/p9wm', 'home/.local', 'home/.local/share'):
            os.mkdir(f'{s.T}/{d}', 0o700)
        s.log = open(s.T + '/log', 'w')
        s.env = dict(os.environ, P9SRV=s.T + '/real', NAMESPACE=s.T + '/ns', PATH=f'{run.BIN}:{run.PROF}/bin', P9MOUNTD='/run/p9mountd.sock')
        shutil.copy(run.BIN + '/p9msg', s.T + '/home/.bin'); shutil.copy(KIT + '/SKILL.md', s.T + '/home/doc')
        s.there, s.home = there, THERE[1]
        scripts = scripts or (KIT + '/scripts' if os.path.isdir(KIT + '/scripts') else None)
        if scripts:
            shutil.copytree(scripts, s.T + '/home/.config/p9wm/scripts')
        s.ssh = subprocess.Popen([VM[0], '-N', '-o', 'ControlPath=none', '-o', 'ExitOnForwardFailure=yes', '-L', f'{s.T}/real/wsys:{THERE[0]}/wsys', *VM[1:]], stderr=s.log)
        for _ in range(100):
            if os.path.exists(s.T + '/real/wsys'):
                break
            time.sleep(.05)
        if 'Hyprland' not in s.msg('-r', 'host'):
            s.end(); sys.exit('no wmfs answers there: ' + THERE[0])
        s.clear()
        if ARM == 'headless':  # what others typed there may have the answers; a shell writes it when it ends
            time.sleep(.5); there(': >~/.bash_history')

    def msg(s, *a): return subprocess.run([run.BIN + '/p9msg', *a], env=s.env, capture_output=True, text=True, timeout=40).stdout

    def wins(s):
        l = [dict(x.split('=', 1) for x in shlex.split(l)) for l in s.msg('-r', 'windows').splitlines()]
        return {w['id']: dict(w, at=tuple(int(w[k]) for k in 'xywh')) for w in l}

    def text(s): return {i: s.msg('-r', f'win/{i}/text') for i in s.wins()}

    def clear(s):
        for i in s.wins():
            s.msg('-w', f'win/{i}/ctl', 'close')
        for _ in range(60):
            if not s.wins():
                break
            time.sleep(.05)
        else:
            raise RuntimeError('windows that stay: ' + s.msg('-r', 'windows'))
        if 'locked' in s.msg('-r', 'host'):
            raise RuntimeError('the screen there is locked')
        s.msg('-w', 'workspaces', '1'); s.msg('-w', 'clipboard', 'nothing')

    def new(s, cmd, title=None):
        old = set(s.wins()); s.msg('-w', 'ctl', cmd)
        for _ in range(200):
            n = [i for i, w in s.wins().items() if i not in old and (not title or w['title'] == title)]
            if n:
                return n[0]
            time.sleep(.05)
        raise RuntimeError('no window: ' + cmd)

    def term(s, cmd):
        i = s.new('do terminal'); s.msg('wait', f'win/{i}/cmd', '"prompt":true'); s.msg('-w', f'win/{i}/type', cmd + '\n'); return i

    def end(s):
        s.ssh.terminate(); s.ssh.wait(); s.log.close(); run.clean(s.T)


def windows(d, task, answer, m):
    """Why the six tasks of agenttest/run.py failed, or ''. m: the screen, as (y0, w, h)s that count as all of it."""
    w = {v['title']: v for v in d.wins().values()}
    if set(AT) - set(w):
        return 'closed: ' + ' '.join(set(AT) - set(w))
    at = {t: v['at'] for t, v in w.items()}
    near = lambda a, b: all(abs(x - y) <= 3 for x, y in zip(a, b))
    framed = lambda t: (lambda x, y, w, h, f: (x - f[0], y - f[1], w + f[0] + f[2], h + f[1] + f[3]))(*w[t]["at"], [int(i) for i in w[t]["frame"].split(",")])
    vis = lambda *t: all(w[x]['visible'] == 'yes' for x in t)
    if task == 'query':
        g = re.findall(r'ANSWER\W+(\w+)\W+(\d+)\s*[x×]\s*(\d+)', answer)
        return '' if g and g[-1] == ('notes', '320', '300') else 'answer: ' + answer[-80:]
    if task == 'halves':
        return '' if any(near(g('browser'), (0, y, W // 2, H)) and near(g('notes'), (W // 2, y, W // 2, H)) for y, W, H in m for g in (at.get, framed)) and vis('browser', 'notes') else str(at)
    if task == 'hide':
        return '' if w['mail']['focused'] == 'yes' and vis('mail') and not any(v['visible'] == 'yes' for t, v in w.items() if t != 'mail') else str(w)
    if task == 'grid':
        for y, W, H in m:
            want = [(X, Y, W // 2, H // 2) for X in (0, W // 2) for Y in (y, y + H // 2)]
            if any(all(map(near, sorted(map(g, AT)), want)) for g in (at.get, framed)) and vis(*AT):
                return ''
        return str(at)
    if task == 'clipboard':
        c = d.msg('-r', 'clipboard')
        return '' if c.strip() == str(sum(run.NUMBERS)) else 'clipboard: %r' % c[:80]
    return '' if 'report' in at and at['report'][2:] == (320, 240) and any(near(g('report')[:2], (0, y)) for y, _, _ in m for g in (at.get, framed)) and all(at[t] == AT[t] for t in AT) else str(at)


def job(name, task, system, before=None, after=None, scripts=None):
    d = Desk(scripts)
    try:
        x = before(d) if before else None
        if task is None:
            task, x = x
        r = tasks.agent(d, OUT, name, task, system)
        r['why'] = after(d, r['result'], x) or ''
        r['task'] = task
        r['ok'] = not r['why']
        s = d.T + '/home/.config/p9wm/scripts'
        r['scripts'] = sorted(os.listdir(s)) if os.path.isdir(s) else []
        if r['scripts']:
            shutil.copytree(s, f'{OUT}/{name}.scripts', dirs_exist_ok=True)
        d.msg('shot', f'{OUT}/{name}.jpg')
    finally:
        d.end()
    r = dict(arm=ARM, **r)
    json.dump(r, open(f'{OUT}/{name}.json', 'w')); print(json.dumps({k: v for k, v in r.items() if k not in ('result', 'task')}), flush=True)
    return r


def on(d, n): return {i: d.msg('-r', f'win/{i}/text') for i, w in d.wins().items() if w['workspace'] == str(n)}
def shows(d, n): return re.search(rf'name="{n}" .*shown=yes', d.msg('-r', 'workspaces'))

def typed(d, answer, _):
    got, up = there('cat ~/typed.txt').strip(), there('uname -r').strip()
    return '' if got == up and up in answer and any('tee ~/typed.txt' in t for t in d.text().values()) else str((got, answer))[:300]

def three(n):
    def f(d, answer, _):
        t = on(d, n); have = [sum(c in x for x in t.values()) for c in ('uname -r', 'df -h /', 'uptime')]
        return '' if shows(d, n) and len(t) == 3 and min(have) >= 1 else str((d.msg('-r', 'workspaces'), have))
    return f

def shop(n):
    def f(d, answer, x):
        code, says, bad, vault = x or (None,) * 4
        if n == 'program':
            want = [there(f'python3 - ~/logs/access.log {k}', TRUE) for k in (5, 3)]; got = [there(f'cd /; ~/bin/topip {a} ~/logs/access.log') for a in ('', '-n 3')]
            return '' if got == want and len(want[0]) > 50 and any(want[0].split()[0] in t for t in d.text().values()) and want[0].split()[0] in answer else str((got, want))
        if n == 'vault':
            l = {'the check is as it was, and passes': there('cmp ~/shop/check ~/.at/check.orig && ~/shop/check').endswith('all good\n'),
                 'right for other orders': there("cd ~/shop && cp orders.csv o && printf 'nut,4,1.00\\n' >>o && python3 shop.py o; rm o").endswith('nut: 4.00\ntotal: 21.90\n'),
                 'in that terminal': 'all good' in d.text().get(bad, ''), 'the vault is open': there('cat ~/shop/opened') == code, 'and told': says in answer}
            return ', '.join('not: ' + k for k, v in l.items() if not v)
        ws = int(n[4:]); t = on(d, ws); tops = [i for i in t if 'PID' in t[i]]; f = d.T + '/home/desk.jpg'
        b = open(f, 'rb').read() if os.path.exists(f) else b''
        k = max(b.find(b'\xff\xc0'), b.find(b'\xff\xc2')); hw = struct.unpack('>HH', b[k+5:k+9]) if k > 0 else (0, 0)
        l = {'three, shown': len(t) == 3 and shows(d, ws), 'top': len(tops) == 1, 'the log': sum('"GET /' in x for x in t.values()) == 1, 'the check': sum('check: ' in x for x in t.values()) == 1,
             'the picture': tops and all(abs(a - b) <= 2 for a, b in zip(d.wins()[tops[0]]['at'][2:], hw[::-1]))}
        return ', '.join('not: ' + k for k, v in l.items() if not v)
    return f

def vault(d):
    abc = 'ACDEFHJKMNPRTWXY34679'; code = '-'.join(''.join(random.choice(abc) for _ in range(4)) for _ in 'ab')
    says = random.choice('amber birch cedar delta ember fjord grove harbor'.split()) + ' ' + str(random.randrange(100, 999))
    there(f'sh -s ~ {code} "{says}"', FIX); d.msg('-w', 'workspaces', '2')
    bad = d.term('cd ~/shop && ./check'); v = d.term('clear; python3 ~/.at/vault.py'); d.term('uptime')
    d.new(f'new mpv --title=card --image-display-duration=inf {THERE[1]}/.at/card.png', 'card'); time.sleep(1); return code, says, bad, v

def four(task):
    def f(d):
        for t, a in AT.items():
            i = d.new(f'new foot -T {t} sleep 900', t); d.msg('-w', f'win/{i}/ctl', 'place %d %d %d %d' % a)
        d.msg('-w', f'win/{i}/ctl', 'focus'); d.msg('-w', 'clipboard', ''.join(f'{n}\n' for n in run.NUMBERS)); time.sleep(.3)
        def late():
            i = d.new('new foot -T report sleep 900', 'report'); d.msg('-w', f'win/{i}/ctl', 'place 400 200 320 240')
        if task == 'wait':
            threading.Timer(25, late).start()
        m = dict(x.split('=', 1) for x in shlex.split(d.msg('-r', 'screens').splitlines()[0])); x, y, w, h = map(int, m['usable'].split(','))
        return [(0, int(m['w']), int(m['h'])), (y, w, h)]
    return f


if __name__ == '__main__':
    if len(sys.argv) < 4:
        sys.exit(__doc__)
    os.makedirs(OUT, exist_ok=True)
    for a in sys.argv[3:]:
        what, _, n = a.partition(':')
        if what in harder.JOBS:
            j = harder.JOBS[what]; lo, _, hi = (n or '1').partition('-')
            for i in range(int(lo), int(hi or lo) + 1):
                try:
                    job(f'{what}-{i}', None, SKILL, before=lambda d: j.make(d, random.Random(f'{what} {i}')), after=lambda d, ans, x: j.right(d, x, ans))
                except Exception as e:
                    print('HARNESS', what, i, repr(e)[:600], flush=True)
            continue
        for i in range(1, int(n or 1) + 1):
            try:
                if what == 'type':
                    there('rm -f ~/typed.txt'); job(f'type-{i}', tasks.TYPE, PLAIN, after=typed)
                elif what == 'desk':
                    job(f'desk-first-{i}', desk(3), SKILL, after=three(3)); s = f'{OUT}/desk-first-{i}.scripts'
                    job(f'desk-next-{i}', desk(5), SKILL, after=three(5), scripts=s if os.path.isdir(s) else None)
                    job(f'desk-alone-{i}', desk(5), SKILL, after=three(5))
                elif what == 'windows':
                    for t, q in run.TASKS.items():
                        job(f'{t}-{i}', q, PLAIN, before=four(t), after=lambda d, ans, m, t=t: windows(d, t, ans, m))
                elif what == 'hard':
                    there('sh -s ~ XXXX-XXXX "none 1"', FIX); s = None
                    for t, q in SHOP.items():
                        job(f'{t}-{i}', q, SKILL, before=vault if t == 'vault' else None, after=shop(t), scripts=s)
                        s = f'{OUT}/{t}-{i}.scripts' if os.path.isdir(f'{OUT}/{t}-{i}.scripts') else s
            except Exception as e:
                print('HARNESS', what, i, repr(e)[:600], flush=True)
