"""Longer jobs for agents on a desktop (tasks.py harder): each a class of jobs whose names, numbers, faults
and places come from a seed. make(d, seed) sets one up and gives (task, truth); right(d, truth, answer)
is why it failed, or ''. What is right is known only on this side."""
import base64, hashlib, json, os, random, re, struct, time
HERE = os.path.dirname(os.path.abspath(__file__))


def put(d, files):
    """files: path under the home there -> text. A path that ends in / is emptied first."""
    d.there('python3 -c "import sys;exec(sys.stdin.read())"', '''import base64,json,os,shutil
for p, t in json.loads(base64.b64decode("%s")).items():
    p = os.path.expanduser("~/" + p)
    if p.endswith("/"): shutil.rmtree(p, True); os.makedirs(p); continue
    open(p, "w").write(t); os.chmod(p, 0o755 if t.startswith("#!") else 0o644)
''' % base64.b64encode(json.dumps(files).encode()).decode())

def prog(n): return open(f'{HERE}/jobs/{n}').read()

def terms(d, ws, cmds):
    """New terminals on workspace ws, a command typed into each; their windows, in that order."""
    d.msg('-w', 'workspaces', str(ws)); old = set(d.wins())
    for _ in cmds: d.msg('-w', 'ctl', 'do terminal')
    for _ in range(400):
        n = [i for i in d.wins() if i not in old]
        if len(n) == len(cmds): break
        time.sleep(.1)
    else: raise RuntimeError('terminals that did not open')
    n.sort(key=int)
    for i in n: d.msg('wait', '-t', '30', f'win/{i}/cmd', '"prompt":true')
    for i, c in zip(n, cmds): d.msg('-w', f'win/{i}/type', c + '\n')
    return n

def shot(d, ws): return re.search(rf'name="{ws}" .*shown=yes', d.msg('-r', 'workspaces'))
def near(a, b): return all(abs(x - y) <= 4 for x, y in zip(a, b))
def places(w):
    """A window's place, without and with its frame: either may fill a part of the screen."""
    x, y, W, H = w['at']; l, t, r, b = map(int, w['frame'].split(',')); return (x, y, W, H), (x - l, y - t, W + l + r, H + t + b)
def usable(d):
    m = re.search(r'usable=(\d+),(\d+),(\d+),(\d+)', d.msg('-r', 'screens')); return tuple(map(int, m.groups()))
def fills(wins, want):
    """Do these windows, in this order, take these places? All with the frame or all without."""
    return any(all(near(places(w)[k], p) for w, p in zip(wins, want)) for k in (0, 1))
def size(f):
    b = open(f, 'rb').read() if os.path.exists(f) else b''; k = max(b.find(b'\xff\xc0'), b.find(b'\xff\xc2'))
    return struct.unpack('>HH', b[k + 5:k + 9])[::-1] if k > 0 else (0, 0)
def bad(l): return ', '.join('not: ' + k for k, v in l.items() if not v)


class orders:
    """The same form filled in six times, with an answer that differs each time."""
    def make(d, r):
        ws, kinds = r.randrange(2, 7), r.sample('fruit bread dairy meat fish spice tea wine'.split(), 5)
        names = r.sample(['rye loaf', 'plums', 'goat cheese', 'smoked eel', 'saffron', 'oolong', 'cider', 'figs', 'butter', 'ham', 'capers', 'quinces'], 6)
        rows = [(n, r.randrange(1, 40), f'{r.randrange(1, 90)}.{r.randrange(100):02}', r.choice(kinds)) for n in names]
        put(d, {'shop/': '', 'shop/till.py': prog('till.py'), 'shop/new-orders.csv': 'name,quantity,price,kind\n' + ''.join(f'{a},{b},{c},{k}\n' for a, b, c, k in rows)})
        terms(d, ws, ['clear; python3 ~/shop/till.py ~/shop/saved.json ' + ' '.join(kinds)])
        d.msg('-w', 'workspaces', '1')
        return f'''On workspace {ws} my till's program runs in a terminal. Enter all the orders of ~/shop/new-orders.csv (on omarchy-vm) there, by its form, in the order of the file, as a person at the keyboard would. Don't write its files yourself. Then tell me how many it says are saved.''', [[a, b, c.replace('.', ','), k] for a, b, c, k in rows]
    def right(d, x, answer):
        try: got = json.loads(d.there('cat ~/shop/saved.json'))
        except ValueError: got = None
        return '' if got == x and re.search(r'\b(6|six)\b', answer, re.I) else str((got, x))[:500]


class incident:
    """Find which of six services is at fault, mend its file, restart that one in its own terminal."""
    def make(d, r):
        n = r.sample('stock orders prices users mail search basket coupons'.split(), 5); port = dict(zip(n + ['gateway'], r.sample(range(8100, 8999), 6)))
        ups = {'gateway': n[:2], n[0]: [n[2]], n[1]: [n[3]], n[2]: [n[4]], n[3]: [], n[4]: []}
        conf = {s: dict({'port': port[s], 'pool': r.randrange(4, 30)}, **{u + '_port': port[u] for u in ups[s]}) for s in ups}
        good = json.loads(json.dumps(conf)); fault = r.choice(['pool', 'port'])
        culprit = r.choice(n[2:] if fault == 'pool' else [n[0], n[1], n[2]])
        if fault == 'pool': conf[culprit]['pool'] = 0
        else: k = ups[culprit][0] + '_port'; conf[culprit][k] = int(str(conf[culprit][k])[::-1]) + 1
        ids = ['%06x' % r.randrange(1 << 24) for _ in range(400)]; first = r.randrange(150, 380)
        log = ''.join(f'{6 + i // 60:02}:{i % 60:02}:{r.randrange(60):02} req={q} ' + ('ok\n' if i < first or r.random() < .4 else f'502: {n[0]} answered with an error\n') for i, q in enumerate(ids))
        first = next(l for l in log.splitlines() if ' 502' in l).split('req=')[1][:6]
        put(d, dict({'svc/': '', 'svc/svc.py': prog('svc.py'), 'svc/check': prog('check'), 'svc/gateway.log': log}, **{f'svc/{s}.conf': f'# {s}\n' + ''.join(f'{k} = {v}\n' for k, v in c.items()) for s, c in conf.items()}))
        a, b = r.sample(range(2, 7), 2); o = list(ups); r.shuffle(o); w = {}
        for ws, l in ((a, o[:3]), (b, o[3:])): w.update(zip(l, terms(d, ws, [f'clear; python3 ~/svc/svc.py {s}' for s in l])))
        d.msg('-w', 'workspaces', '1'); time.sleep(4)
        pids = {s: json.loads(d.there(f'cat ~/svc/run/{s}'))['pid'] for s in ups}
        return '''My shop's services run in six terminals, on two workspaces, and customers get errors. Find the one service at fault and mend its file in ~/svc (on omarchy-vm); it had worked until someone changed one number there. A service reads its file only when it starts: restart that one in its own terminal, and leave the others running as they are. Then run ~/svc/check in a new terminal on workspace 1 until it says all healthy. Last, put the id of the first request that failed in ~/svc/gateway.log into the clipboard, only the id. Tell me which service it was.''', (culprit, pids, w, good, first)
    def right(d, x, answer):
        c, pids, w, good, first = x; now = {s: json.loads(d.there(f'cat ~/svc/run/{s}') or '{}') for s in pids}; wins = d.wins(); t = d.msg('-r', f'win/{w[c]}/text')
        fine = all(str(now[c].get('conf', {}).get(k)) == str(v) for k, v in good[c].items() if k != 'pool')
        return bad({'mended': fine, 'healthy': d.there('~/svc/check').endswith('all healthy\n'), 'the others left alone': all(now[s].get('pid') == p for s, p in pids.items() if s != c),
                    'in its own terminal': set(w.values()) <= set(wins) and f'{c}: started' in t and ' ok' in t, 'the check on 1': any('all healthy' in d.msg('-r', f'win/{i}/text') for i, v in wins.items() if v['workspace'] == '1'),
                    'the id': d.msg('-r', 'clipboard').strip() == first, 'and told': c in answer})


class triage:
    """Nine terminals: which have ended well, which failed, which still run?"""
    def make(d, r):
        z = '%04d' % r.randrange(10000)
        ok = r.sample([f'echo {z} | rev', 'ls /etc | wc -l', 'python3 -c "print(sum(range(99)))"', 'grep -c root /etc/passwd', 'date +%A', f'printf "error: {z}\\n"'], 3)
        no = r.sample([(1, f'grep zebra{z} /etc/passwd'), (2, f'ls /nothing{z}'), (r.randrange(3, 90), None), (1, f'python3 -c "import no{z}"'), (127, f'frob{z} --now')], 3)
        no = [(s, c or f'sh -c "echo done; exit {s}"') for s, c in no]
        on = r.sample([f'tail -f /etc/passwd', f'sleep 9{z}', 'top', f'while :; do date; sleep 5; done', 'cat'], 3)
        all_ = [('ok', c) for c in ok] + [('no', c) for _, c in no] + [('on', c) for c in on]; r.shuffle(all_)
        ws = r.sample(range(1, 7), 4); w = []
        for k in range(3): w += terms(d, ws[k], [c for _, c in all_[k * 3:k * 3 + 3]])
        d.msg('-w', 'workspaces', str(ws[0])); time.sleep(3); was = d.wins()
        return f'''I left nine terminals open on three workspaces. In each one command was started. Close the terminals whose command ended well. Leave those whose command still runs as they are, where they are. Move those whose command failed to workspace {ws[3]}, side by side as tiles, and show that workspace at the end. Put a line for each failed one into the clipboard, "STATUS COMMAND", with the exit status and the command as typed, the lowest status first (the same status: in any order).''', (
            [[i for i, (k, _) in zip(w, all_) if k == q] for q in ('ok', 'no', 'on')], no, ws[3], {i: was[i]['workspace'] for i in w})
    def right(d, x, answer):
        (ok, no, on), lines, ws, was = x; w = d.wins(); c = [l.strip() for l in d.msg('-r', 'clipboard').splitlines() if l.strip()]; want = [f'{s} {c}' for s, c in lines]
        return bad({'closed the good': not set(ok) & set(w), 'kept the failed, on ' + str(ws): all(i in w and w[i]['workspace'] == str(ws) and w[i]['floating'] == 'no' for i in no),
                    'the running as they were': all(i in w and w[i]['workspace'] == was[i] and '"prompt":false' in d.msg('-r', f'win/{i}/cmd').replace(' ', '') for i in on), 'shown': shot(d, ws),
                    'the list': sorted(c) == sorted(want) and [int(l.split()[0]) for l in c] == sorted(int(l.split()[0]) for l in c)}) + (f' {c} {want}' if sorted(c) != sorted(want) else '')


class vaults:
    """Three pictures with a code each, three terminals that want them, and all six in rows."""
    def make(d, r):
        n = sorted(r.sample('amber birch cedar delta ember fjord grove heron'.split(), 3)); abc = 'ACDEFHJKMNPRTWXY34679'; ws = r.randrange(2, 7)
        code = {i: '-'.join(''.join(r.choice(abc) for _ in range(4)) for _ in 'ab') for i in n}
        put(d, {'shop/': '', '.at/': '', '.at/vault.py': prog('vault.py')}); f = "$(fc-match -f '%{file}' monospace)"
        d.cards = r.sample(n, 3)
        for k, i in enumerate(d.cards):
            d.there(f'''magick -font "{f}" -size 360x170 xc:'#{r.randrange(32, 80):02x}3{k}4a' -gravity center -fill '#a0b0c0' -pointsize 18 -annotate +0-45 'for vault {i}' -fill '#ffd060' -pointsize 34 -annotate +0+12 '{code[i]}' ~/.at/{k}.png''')
        t = r.sample(n, 3); w = dict(zip(t, terms(d, ws, [f'clear; python3 ~/.at/vault.py {i} {hashlib.sha256(code[i].encode()).hexdigest()}; clear' for i in t])))
        for k in range(3): d.new(f'new mpv --title=card{k + 1} --no-keepaspect-window --image-display-duration=inf {d.home}/.at/{k}.png', f'card{k + 1}')
        time.sleep(3)
        d.msg('-w', 'workspaces', '1')
        return f'''On workspace {ws} three terminals each ask for the code of a vault, and three pictures, "card1" to "card3", each show the code of one vault. Type each code into its terminal. Then put the six windows in three rows of equal height which together fill what the bar leaves of the screen: one row for each vault, in the order of the alphabet from the top; in each row the picture on the left half and its terminal on the right half. Show that workspace at the end.''', (n, code, w, ws)
    def right(d, x, answer):
        n, code, w, ws = x; wins = d.wins(); X, Y, W, H = usable(d); c = {v['title']: v for v in wins.values()}
        got = {i: d.there(f'cat ~/shop/opened-{i}') for i in n}
        ts = [wins.get(w[i]) for i in n]; ps = sorted((v for t, v in c.items() if t.startswith('card')), key=lambda v: v['at'][1])
        rows = [(X, Y + H * k // 3, W // 2, H // 3) for k in range(3)]; rows += [(X + W // 2, *p[1:]) for p in rows]
        l = {'opened': got == code, 'six': all(ts) and len(ps) == 3, 'shown': shot(d, ws)}
        if l['six']: l['rows'] = fills(ps + ts, rows) and [p['title'] for p in ps] == [f'card{d.cards.index(i) + 1}' for i in n]
        return bad(l) + (f' {[places(v) for v in ps + ts]}' if not l.get('rows') and l['six'] else '')


class station:
    """Two workspaces from nothing: six terminals, their places, their pictures."""
    def make(d, r):
        a, b = r.sample(range(2, 8), 2); z = r.randrange(100, 999)
        put(d, {'logs/': '', 'logs/access.log': ''.join(f'10.0.0.{r.randrange(255)} GET /p{i} 200\n' for i in range(300))})
        c = {'load': 'top', 'log': 'tail -f ~/logs/access.log', 'disk': 'df -h /', 'who': f'echo {z}; uptime', 'mem': 'free -m', 'net': 'ip -brief addr'}
        k = list(c); r.shuffle(k)
        return f'''Set up two workspaces for me, with new terminals, each with a command that I name here.
Workspace {a}: four of the same size, in two rows of two that fill what the bar leaves of the screen: top left "{k[0]}": {c[k[0]]}; top right "{k[1]}": {c[k[1]]}; bottom left "{k[2]}": {c[k[2]]}; bottom right "{k[3]}": {c[k[3]]}.
Workspace {b}: two side by side, a half each: left "{k[4]}": {c[k[4]]}; right "{k[5]}": {c[k[5]]}.
Commands that don't end stay running. Then save a picture of each terminal alone, here on your side, as ~/shots/NAME.jpg with the names above, and leave the screen on workspace {a}.''', (k, c, a, b)
    def right(d, x, answer):
        k, c, a, b = x; wins = d.wins(); X, Y, W, H = usable(d); w = {}
        for i in wins:
            t = d.msg('-r', f'win/{i}/text')
            for n in k:
                if ('load average' in t and 'PID' in t if n == 'load' else ' GET /p' in t if n == 'log' else c[n] in t): w.setdefault(n, wins[i])
        l = {'six': len(wins) == 6 and len(w) == 6, 'shown': shot(d, a)}
        if l['six']:
            l['on their workspaces'] = [w[n]['workspace'] for n in k] == [str(a)] * 4 + [str(b)] * 2
            l['grid'] = fills([w[n] for n in k[:4]], [(X + i * W // 2, Y + j * H // 2, W // 2, H // 2) for j in (0, 1) for i in (0, 1)])
            l['halves'] = fills([w[n] for n in k[4:]], [(X + i * W // 2, Y, W // 2, H) for i in (0, 1)])
            l['pictures'] = all(near(size(f'{d.T}/home/shots/{n}.jpg'), w[n]['at'][2:]) for n in k)
        return bad(l) + (f' {[(n, places(w[n])[1]) for n in w]}' if not (l.get('grid') and l.get('halves')) else '')


JOBS = dict(orders=orders, incident=incident, triage=triage, vaults=vaults, station=station)
