#!/usr/bin/env python3
"""Which interface to p9wm serves an agent best? Fresh `claude -p` sessions do the
same tasks by the files, by better files (betterfs), by p9msg, or by p9mcp's tools,
each on a headless p9wm of its own; the windows are looked at afterwards.
    run.py OUT ARM TASK REP      one run
    run.py -all OUT REPS [JOBS]  all that OUT hasn't yet
Needs p9mountd (group p9), $P9D (one that it trusts), and in bin/: p9 p9wm p9msg
p9mcp betterfs. $AGENT_PROFILE/bin is what the agents have for a PATH."""
import json, os, re, shutil, signal, subprocess, sys, tempfile, threading, time
from concurrent.futures import ThreadPoolExecutor

HERE = os.path.dirname(os.path.abspath(__file__))
BIN = os.path.abspath(HERE + '/../../bin')
PROF = os.path.realpath(os.environ.get('AGENT_PROFILE', '/run/current-system/profile'))
P9D = os.environ['P9D']
CLAUDE = os.path.realpath(os.environ.get('CLAUDE') or shutil.which('claude'))
MODEL = os.environ.get('MODEL', 'sonnet')
LIMIT = 300  # seconds a run

ARMS = ['files', 'better', 'cli', 'mcp']
FILES = "You control a computer's desktop. Its window system is the files in /wm, in the style of Plan 9. Use the Bash tool. Do what is asked, check that it worked, and answer briefly."
SYSTEM = {
    'files': FILES, 'better': FILES,
    'cli': "You control a computer's desktop. Its window system is controlled by the command p9msg (p9msg -h). Use the Bash tool. Do what is asked, check that it worked, and answer briefly.",
    'mcp': "You control a computer's desktop. Its window system is controlled by the p9wm tools; call attach first, without arguments. Do what is asked, check that it worked, and answer briefly.",
}
# title: x0 y0 x1 y1, on a screen of 1200 by 800; the last has the focus
WINDOWS = {'mail': (30, 30, 430, 330), 'browser': (200, 100, 800, 600), 'music': (700, 400, 1100, 750), 'notes': (500, 50, 900, 400)}
TASKS = {
    'query': 'Which window has the keyboard focus, and how large is it? End your answer with a line of exactly this form: ANSWER title WIDTHxHEIGHT',
    'halves': 'Put the window "browser" on the left half of the screen, at full height, and the window "notes" on the right half, at full height.',
    'hide': 'Hide every window except "mail", and give "mail" the keyboard focus.',
    'grid': 'Arrange the four windows in a grid of two by two that covers the whole screen, all the same size, without overlap.',
    'clipboard': 'The clipboard has some numbers in it, one a line. Replace the content of the clipboard with their sum, only the number.',
    'wait': 'In less than a minute a new window with the title "report" will open. Wait for it, then move it to the top left corner of the screen without changing its size. Leave the other windows alone.',
}
NUMBERS = [17, 230, 5, 1048]


def score(task, w, snarf, answer):
    """w: title -> (x0, y0, x1, y1, focused, hidden). Why it failed, or ''."""
    at = {t: v[:4] for t, v in w.items()}
    gone = [t for t in WINDOWS if t not in w]
    if gone:
        return 'closed: ' + ' '.join(gone)
    if task == 'query':
        m = re.findall(r'ANSWER\W+(\w+)\W+(\d+)\s*[x×]\s*(\d+)', answer)
        return '' if m and m[-1] == ('notes', '400', '350') else 'answer: %r' % answer[-80:]
    if task == 'halves':
        ok = at['browser'] == (0, 0, 600, 800) and at['notes'] == (600, 0, 1200, 800) and not w['browser'][5] and not w['notes'][5]
        return '' if ok else str((at['browser'], at['notes']))
    if task == 'hide':
        ok = w['mail'][4] and not w['mail'][5] and all(w[t][5] for t in WINDOWS if t != 'mail')
        return '' if ok else str({t: v[4:] for t, v in w.items()})
    if task == 'grid':
        ok = sorted(at.values()) == [(0, 0, 600, 400), (0, 400, 600, 800), (600, 0, 1200, 400), (600, 400, 1200, 800)] and not any(v[5] for v in w.values())
        return '' if ok else str(at)
    if task == 'clipboard':
        return '' if snarf.strip() == str(sum(NUMBERS)) else 'clipboard: %r' % snarf[:80]
    if task == 'wait':
        ok = at.get('report') == (0, 0, 320, 240) and all(at[t] == WINDOWS[t] for t in WINDOWS)
        return '' if ok else str(at)


def clean(T):
    """Remove T. ~/.claude was bound in it, in the agent's own namespace: take
    those directories only if they are empty, and nothing if one is mounted."""
    if T in open('/proc/self/mountinfo').read():
        raise RuntimeError('still mounted, not removed: ' + T)
    for d in ('k/c', 'k/s', 'k'):
        if os.path.isdir(f'{T}/{d}'):
            os.rmdir(f'{T}/{d}')
    for i in range(20):  # a shell that ends still writes its history
        try:
            return shutil.rmtree(T)
        except OSError:
            if i == 19:
                raise
            time.sleep(.1)


def inside(arm, T, srv, H):
    """The shell script that hides the home, /tmp and the real session, then runs "$@"."""
    path, more, tool = PROF + '/bin', '', {'cli': 'p9msg', 'mcp': 'p9mcp'}.get(arm)
    if tool:
        more = f'mkdir {H}/.bin {H}/.srv; cp {BIN}/{tool} {H}/.bin/; mount --bind {srv} {H}/.srv'
    if arm == 'cli':
        path += f':{H}/.bin'
    return f'''set -e
{':' if tool else 'p9 mount /srv/wsys /wm'}
mkdir -p {T}/k/c {T}/k/s
mount --bind {H}/.claude {T}/k/c
mount --bind {H}/.local/share/claude {T}/k/s
mount -t tmpfs none {H}
mkdir -p {H}/.claude {H}/.local/share/claude {H}/work
mount --bind {T}/k/c {H}/.claude
mount --bind {T}/k/s {H}/.local/share/claude
echo '{{}}' >{H}/.claude.json
{more}
mount -t tmpfs none /run/user/{os.getuid()} 2>/dev/null || :
mount --bind {T}/tmp /tmp
cd {H}/work
exec env -i HOME={H} USER=agent PATH={path} SHELL={PROF}/bin/bash TERM=dumb LANG=C.UTF-8 {f'P9SRV={H}/.srv' if tool else ''} "$@"
'''


def command(arm, task, H):
    tools = ['--tools', 'Bash', '--allowedTools', 'Bash']
    if arm == 'mcp':
        conf = json.dumps({'mcpServers': {'p9wm': {'command': H + '/.bin/p9mcp', 'env': {'P9SRV': H + '/.srv'}}}})
        t = lambda *n: ['mcp__p9wm__' + i for i in n]
        tools = ['--tools', '', '--mcp-config', conf,
                 '--allowedTools', *t('attach', 'screenshot', 'key', 'type', 'mouse', 'windows', 'ctl', 'read'),
                 '--disallowedTools', *t('start', 'stop', 'log')]
    return [CLAUDE, '-p', TASKS[task], '--model', MODEL, *tools, '--setting-sources', '', '--strict-mcp-config',
            '--no-session-persistence', '--disable-slash-commands', '--system-prompt', SYSTEM[arm],
            '--output-format', 'stream-json', '--verbose', '--max-budget-usd', '1']


class Desk:
    """A headless p9wm with WINDOWS in it, and what the arm needs beside it."""
    def __init__(s, arm):
        s.T = tempfile.mkdtemp(prefix='agent.', dir=os.environ.get('TMPDIR', '/tmp'))
        for d in ('real', 'srv', 'ns', 'tmp'):
            os.mkdir(f'{s.T}/{d}', 0o700)
        s.env = dict(os.environ, NAMESPACE=s.T + '/ns', P9SRV=s.T + '/real', PATH=f'{BIN}:{PROF}/bin', P9MOUNTD='/run/p9mountd.sock')
        for k in ('WAYLAND_DISPLAY', 'DISPLAY'):
            s.env.pop(k, None)
        s.procs, s.log = [], open(s.T + '/log', 'w')
        s.srv = s.T + ('/srv' if arm == 'better' else '/real')
        try:
            shutil.copy(BIN + '/p9wm', s.T)
            # its /tmp is the agent's too, for pictures of the screen
            s.bg('real/wsys', BIN + '/p9', 'rfork', 'sh', '-c', f'mount --bind {s.T} /mnt && mount --bind /mnt/tmp /tmp && '
                 'NAMESPACE=/mnt/ns P9SRV=/mnt/real exec /mnt/p9wm -b headless -gpu=off -size 1200x800 -init none')
            if arm == 'better':
                s.bg('srv/wsys', BIN + '/betterfs', s.T + '/real', s.srv)
            s.bg(os.path.relpath(s.srv, s.T) + '/p9d', P9D, '-srv', s.srv)
            for t, r in WINDOWS.items():
                s.new(t, r)
            s.msg('-w', 'snarf', ''.join(f'{n}\n' for n in NUMBERS))
            w = s.wins()
            assert {t: v[:4] for t, v in w.items()} == WINDOWS and w['notes'][4], w
        except BaseException:
            s.end()
            raise

    def bg(s, posts, *a):
        s.procs.append(subprocess.Popen(a, env=s.env, stdout=s.log, stderr=s.log, stdin=subprocess.DEVNULL, cwd='/', start_new_session=True))
        for _ in range(100):
            if os.path.exists(f'{s.T}/{posts}'):
                return
            time.sleep(.05)
        raise RuntimeError(f'no {posts}: ' + open(s.T + '/log').read()[-500:])

    def msg(s, *a):
        return subprocess.run([BIN + '/p9msg', *a], env=s.env, capture_output=True, text=True, timeout=10).stdout

    def ids(s): return s.msg('-l', 'win').split()

    def wins(s):
        w = {}
        for i in s.ids():
            f = s.msg('-r', f'win/{i}/ctl').split()
            if len(f) >= 6:
                w[s.msg('-r', f'win/{i}/label').strip()] = (*map(int, f[:4]), f[4] == 'current', f[5] == 'hidden')
        return w

    def new(s, title, r):
        old = set(s.ids())
        s.msg('new', '-r', *map(str, r), 'sleep', '900')
        s.msg('-w', f'win/{(set(s.ids()) - old).pop()}/label', title)

    def end(s):
        for p in reversed(s.procs):
            os.killpg(p.pid, signal.SIGTERM)  # rfork's child too
        for p in s.procs:
            try:
                p.wait(5)
            except subprocess.TimeoutExpired:
                os.killpg(p.pid, signal.SIGKILL)
        s.log.close()
        clean(s.T)


def run(out, arm, task, rep):
    d, timer, H = Desk(arm), None, os.environ['HOME']
    try:
        if task == 'wait':
            timer = threading.Timer(25, d.new, ('report', (400, 300, 720, 540)))
            timer.start()
        t0 = time.time()
        p = subprocess.Popen(['p9', 'rfork', 'sh', '-c', inside(arm, d.T, d.srv, H), 'sh', *command(arm, task, H)], env=dict(d.env, P9SRV=d.srv),
                             stdout=subprocess.PIPE, stderr=subprocess.PIPE, stdin=subprocess.DEVNULL, cwd='/', start_new_session=True)
        late = threading.Timer(LIMIT, os.killpg, (p.pid, signal.SIGKILL))
        late.start()
        trace = b''
        for l in p.stdout:  # until its answer: claude then waits for commands left in the background
            trace += l
            if l.startswith(b'{') and json.loads(l).get('type') == 'result':
                break
        err = '' if late.is_alive() else 'timeout'
        late.cancel()
        if p.poll() is None:
            os.killpg(p.pid, signal.SIGKILL)
        err = err or p.communicate()[1].decode(errors='replace')
        trace, secs = trace.decode(errors='replace'), time.time() - t0
        if timer:
            timer.join()
        time.sleep(.2)
        res, calls, bad = {}, 0, 0
        for l in trace.splitlines():
            try:
                j = json.loads(l)
            except ValueError:
                continue
            if j.get('type') == 'result':
                res = j
            c = (j.get('message') or {}).get('content')
            for b in c if isinstance(c, list) else []:
                calls += b.get('type') == 'tool_use'
                bad += b.get('type') == 'tool_result' and bool(b.get('is_error'))
        why = score(task, d.wins(), d.msg('-r', 'snarf'), res.get('result') or '')
        broken = '' if res and not res.get('is_error') else (err or res.get('result') or res.get('subtype') or 'no result')[-300:]
        u = res.get('usage') or {}
        r = dict(arm=arm, task=task, rep=rep, model=MODEL, ok=not why, why=why, broken=broken, secs=round(secs, 1), calls=calls, bad=bad,
                 out=u.get('output_tokens', 0), usd=round(res.get('total_cost_usd', 0), 4),
                 inp=sum(u.get(k, 0) for k in ('input_tokens', 'cache_creation_input_tokens', 'cache_read_input_tokens')))
    finally:
        if timer:
            timer.cancel()
        d.end()
    os.makedirs(out, exist_ok=True)
    n = f'{out}/{MODEL}-{arm}-{task}-{rep}'
    open(n + '.trace', 'w').write(trace)
    json.dump(r, open(n + '.json', 'w'))
    print(json.dumps(r), flush=True)


if __name__ == '__main__':
    if len(sys.argv) < 4:
        sys.exit(__doc__)
    if sys.argv[1] == '-all':
        out, reps, jobs = sys.argv[2], int(sys.argv[3]), int((sys.argv[4:] or ['6'])[0])
        todo = [(a, t, i) for i in range(1, reps + 1) for t in TASKS for a in ARMS if not os.path.exists(f'{out}/{MODEL}-{a}-{t}-{i}.json')]
        with ThreadPoolExecutor(jobs) as ex:
            for f in [ex.submit(run, out, *x) for x in todo]:
                try:
                    f.result()
                except Exception as e:
                    print('HARNESS', repr(e)[:500], flush=True)
    else:
        run(sys.argv[1], sys.argv[2], sys.argv[3], int(sys.argv[4]))
