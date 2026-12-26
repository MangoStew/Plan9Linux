#!/usr/bin/env python3
"""How long does an agent take on a desktop, and do scripts left by one help the
next? Fresh `claude -p` sessions, each on a headless p9wm of its own with kitty.
    tasks.py OUT type REP          type a command into a new terminal
    tasks.py OUT desk REP          set up a workspace; the next agent, with the
                                   scripts of that one, another; and one without
    tasks.py -all OUT REPS [JOBS]
As run.py, whose environment it needs, and $KITTY: a kitty with our patch. $BIN:
other programs than ../../bin, say of an older commit ($OLD=1: no p9msg shot)."""
import json, os, re, shutil, signal, subprocess, sys, tempfile, threading, time
from concurrent.futures import ThreadPoolExecutor
sys.dont_write_bytecode = True
import run
BIN = os.path.abspath(os.environ.get('BIN', run.BIN))
KITTY, OLD, H = os.environ['KITTY'], bool(os.environ.get('OLD')), os.environ['HOME']
PLAIN = 'You are on a computer whose desktop is p9wm, a window system. It is running now. The command p9msg controls it, and types and reads for you; begin with p9msg -h and the pages it names. ' + ('"screenshot FILE.png" takes a picture of the screen, to look at with Read, if you need one. ' if OLD else '') + 'Do what is asked, check it, and answer briefly.'
SKILL = 'You are on a computer whose desktop is p9wm, a window system, with its default window manager, warren. It is running now. Read ~/doc/SKILL.md first. Do what is asked, check it, and answer briefly.'
TYPE = '''Open a new terminal on my desktop, and type this command into it, as if you sat at the keyboard, so that I can watch: uname -r | tee ~/typed.txt
Make sure that your keys go into that terminal, and that it worked. Then tell me what the terminal answered.'''
def desk(n): return f'''Set up workspace {n} for looking after this computer: the layout "master" there, and three new terminals on it. In the first one the command uname -r has run, in the second df -h /, in the third uptime. They stay open, and the screen shows workspace {n} at the end. Then tell me how full the disk is.'''

INSIDE = f'''set -e
mkdir -p "$1/k/c" "$1/k/s"
mount --bind {H}/.claude "$1/k/c"; mount --bind {H}/.local/share/claude "$1/k/s"
mount --rbind "$1" /mnt; mount --bind /mnt/tmp /tmp; mount --bind /mnt/home {H}
'''
AGENT = INSIDE + f'''mkdir -p {H}/.claude {H}/.local/share/claude
mount --bind /mnt/k/c {H}/.claude; mount --bind /mnt/k/s {H}/.local/share/claude
mount --bind /mnt/real {H}/.srv
mount -t tmpfs none /run/user/{os.getuid()} 2>/dev/null || :
mount -t tmpfs none /mnt
echo '{{}}' >{H}/.claude.json; cd {H}; shift
exec env -i HOME={H} USER=agent PATH={H}/.bin:{run.PROF}/bin SHELL={run.PROF}/bin/bash TERM=dumb LANG=C.UTF-8 P9SRV={H}/.srv "$@"
'''
# the desktop's terminals are shells: they see no more of the real home than the agent
DESK = f'''set -e
mount --rbind "$1" /mnt; mount --bind /mnt/tmp /tmp; mount --bind /mnt/home {H}
mount -t tmpfs none /run/user/{os.getuid()} 2>/dev/null || :
cd {H}; exec env -i HOME={H} USER=agent PATH=/mnt/bin:{os.path.dirname(KITTY)}:{run.PROF}/bin SHELL={run.PROF}/bin/bash LANG=C.UTF-8 \\
 P9SRV=/mnt/real NAMESPACE=/mnt/ns XDG_RUNTIME_DIR=/mnt/run P9MOUNTD=/run/p9mountd.sock /mnt/bin/p9wm -b headless -gpu=off -size 1366x768 -wl -ns
'''


class Desk(run.Desk):
    def __init__(s, scripts=None):
        s.T = tempfile.mkdtemp(prefix='agent.', dir=os.environ.get('TMPDIR', '/tmp'))
        for d in ('real', 'ns', 'tmp', 'run', 'bin', 'home', 'home/.bin', 'home/.srv', 'home/doc', 'home/.config', 'home/.config/p9wm', 'home/.local', 'home/.local/share'):
            os.mkdir(f'{s.T}/{d}', 0o700)
        s.procs, s.log = [], open(s.T + '/log', 'w')
        s.env = dict(os.environ, P9SRV=s.T + '/real', NAMESPACE=s.T + '/ns', PATH=f'{BIN}:{run.PROF}/bin', P9MOUNTD='/run/p9mountd.sock')
        for k in ('WAYLAND_DISPLAY', 'DISPLAY'):
            s.env.pop(k, None)
        for b in os.listdir(BIN):
            if os.path.isfile(f'{BIN}/{b}'):
                shutil.copy(f'{BIN}/{b}', s.T + '/bin')
        home = s.T + '/home'
        for b in ('p9msg', 'p9ui', 'p9check', 'p9wm', 'p9session'):
            if os.path.exists(f'{BIN}/{b}'):
                shutil.copy(f'{BIN}/{b}', home + '/.bin')
        if OLD:
            open(home + '/.bin/screenshot', 'w').write(f'#!/bin/sh\np9msg dump /tmp/s.ppm && exec {sys.executable} {H}/.bin/ppm.py /tmp/s.ppm "$1"\n')
            os.chmod(home + '/.bin/screenshot', 0o755)
            shutil.copy(os.environ['PPM'], home + '/.bin/ppm.py')
        here = run.HERE
        shutil.copy(here + '/SKILL.md', home + '/doc'); shutil.copy(here + '/../../doc/POLICY.org', home + '/doc')
        open(home + '/.config/p9wm/init.lua', 'w').write('local warren = require "warren"\nwarren.keys()\nwarren.start()\n')
        if scripts:
            shutil.copytree(scripts, home + '/.config/p9wm/scripts')
        try:
            s.bg('real/p9d', run.P9D, '-srv', s.T + '/real')
            s.bg('real/wsys', BIN + '/p9', 'rfork', 'sh', '-c', DESK, 'sh', s.T)
            time.sleep(4)  # the first kitty, which warren starts beforehand
        except BaseException:
            s.end()
            raise

    def text(s): return {i: s.msg('-r', f'win/{i}/text') for i in s.ids()}


def agent(d, out, name, task, system, budget=1):
    t0 = time.time()
    p = subprocess.Popen(['p9', 'rfork', 'sh', '-c', AGENT, 'sh', d.T, run.CLAUDE, '-p', task, '--model', run.MODEL, '--tools', 'Bash,Read,Edit,Write',
                          '--allowedTools', 'Bash', 'Read', 'Edit', 'Write', '--setting-sources', '', '--strict-mcp-config', '--no-session-persistence',
                          '--disable-slash-commands', '--system-prompt', system, '--output-format', 'stream-json', '--verbose', '--max-budget-usd', str(budget)],
                         env=d.env, stdout=subprocess.PIPE, stderr=d.log, stdin=subprocess.DEVNULL, cwd='/', start_new_session=True)
    late = threading.Timer(run.LIMIT, os.killpg, (p.pid, signal.SIGKILL)); late.start()
    res, calls = {}, 0
    with open(f'{out}/{name}.trace', 'wb') as tr:
        for l in p.stdout:
            j = json.loads(l) if l.startswith(b'{') else {}
            tr.write(json.dumps(dict(j, t=round(time.time() - t0, 1))).encode() + b'\n' if j else l)
            c = j['message'].get('content') if isinstance(j.get('message'), dict) else None
            calls += sum(b.get('type') == 'tool_use' for b in c if isinstance(b, dict)) if isinstance(c, list) else 0
            if j.get('type') == 'result':
                res = j
                break
    secs = time.time() - t0
    late.cancel()
    try:
        os.killpg(p.pid, signal.SIGKILL)
    except ProcessLookupError:
        pass
    p.wait()
    return dict(name=name, secs=round(secs, 1), api=round(res.get('duration_api_ms', 0) / 1000, 1), calls=calls, out=(res.get('usage') or {}).get('output_tokens', 0),
                usd=round(res.get('total_cost_usd', 0), 3), result=res.get('result') or 'no result')


def one(out, name, n, scripts=None):
    d = Desk(scripts)
    try:
        r = agent(d, out, name, desk(n) if n else TYPE, SKILL if n else PLAIN)
        t = d.text()
        if n:
            st = json.loads(d.msg('-r', 'status'))
            m = list(st['monitors'].values())[0]
            here = [t.get(w.split()[0], '') for w in st['where'] if w.split()[1] == str(n)]
            have = [sum(c in x for x in here) for c in ('uname -r', 'df -h /', 'uptime')]
            r['ok'] = m['workspace'] == n and m['layout'] == 'master' and len(here) == 3 and min(have) >= 1
            r['why'] = '' if r['ok'] else str((m, have, st['where']))
            s = d.T + '/home/.config/p9wm/scripts'
            r['scripts'] = sorted(os.listdir(s)) if os.path.isdir(s) else []
            if r['scripts']:
                shutil.copytree(s, f'{out}/{name}.scripts', dirs_exist_ok=True)
        else:
            f = d.T + '/home/typed.txt'
            got = open(f).read().strip() if os.path.exists(f) else ''
            r['ok'] = got == os.uname().release and any('tee ~/typed.txt' in x for x in t.values())
            r['why'] = '' if r['ok'] else str((got, t))[:400]
    finally:
        d.end()
    json.dump(r, open(f'{out}/{name}.json', 'w'))
    print(json.dumps(r), flush=True)
    return r


def go(out, what, rep):
    if what == 'type':
        one(out, f'type-{rep}', 0)
    elif what == 'alone':
        one(out, f'desk-alone-{rep}', 5)
    else:
        one(out, f'desk-first-{rep}', 3)
        s = f'{out}/desk-first-{rep}.scripts'
        one(out, f'desk-next-{rep}', 5, s if os.path.isdir(s) else None)


if __name__ == '__main__':
    if len(sys.argv) < 4:
        sys.exit(__doc__)
    if sys.argv[1] == '-all':
        out = sys.argv[2]; os.makedirs(out, exist_ok=True)
        todo = [(w, i) for i in range(1, int(sys.argv[3]) + 1) for w in (os.environ.get('WHAT') or 'type desk alone').split()]
        with ThreadPoolExecutor(int((sys.argv[4:] or ['6'])[0])) as ex:
            for f in [ex.submit(go, out, *x) for x in todo]:
                try:
                    f.result()
                except Exception as e:
                    print('HARNESS', repr(e)[:800], flush=True)
    else:
        os.makedirs(sys.argv[1], exist_ok=True)
        go(sys.argv[1], sys.argv[2], sys.argv[3])
