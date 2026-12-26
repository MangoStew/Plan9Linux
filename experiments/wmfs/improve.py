#!/usr/bin/env python3
"""An agent betters the tools of the next ones: it reads what others did with a
kit (SKILL.md, scripts/), and writes a better kit, trying it on a desktop.
    improve.py KIT NEWKIT live|headless RUNS...   RUNS: directories tasks.py made
Then measure: KIT=NEWKIT tasks.py OUT ARM JOB:SEEDS, with seeds it hasn't seen.
Environment as for tasks.py; $IMPROVER: the model (opus);
$NOTE: more to tell it."""
import glob, json, os, shutil, sys
if len(sys.argv) < 5:
    sys.exit(__doc__)
KIT, NEW, ARM, RUNS = os.path.abspath(sys.argv[1]), os.path.abspath(sys.argv[2]), sys.argv[3], sys.argv[4:]
os.environ['KIT'] = KIT; sys.argv = ['tasks.py', NEW, ARM, '-']
import importlib.util
spec = importlib.util.spec_from_file_location('wmfstasks', os.path.dirname(os.path.abspath(__file__)) + '/tasks.py')
T = importlib.util.module_from_spec(spec); spec.loader.exec_module(T)
WHO = 'You make the tools of other agents better. They look after a computer whose desktop is Omarchy (Hyprland), "omarchy-vm", which they reach only by the command p9msg from another machine; you have the same. '
ASK = '''Fresh agents, who remember nothing, do jobs on that desktop with ~/doc/SKILL.md, which they read first, and the scripts in ~/.config/p9wm/scripts (p9msg script). ~/runs has what some did: NAME.txt is one job, every command with the second it began, and what came back; ~/runs/summary has the time, turns and tokens of each.

Make the next agents much faster: fewer turns, fewer tokens to write and read, less waiting, and still right. Every turn costs them 2 to 3 seconds whatever it does. Find where turns, tokens and seconds went. Then rewrite SKILL.md and write scripts, in sh or bash (their PATH is yours; on the desktop's side there are python3 and lua too, by p9msg run), so that a job takes two or three turns: say, one command that shows all that one needs to know of a desktop at once, and commands that take a whole list of things to do, do them at once, wait for them and check them, and print what tells the agent that it needn't look again.

The next jobs are like these with other names, numbers, places and faults, and some are quite others: so scripts for whole classes of work, no answers and nothing that fits only these runs. Few and strong ones; each line of SKILL.md is read each time, so keep it short, exact, and with an example per script that can be used as it is. Errors must say what to do. The scripts must never hide a failure: what they say is done they have checked.

Try each script on the desktop until it works: open terminals, windows and programs of your own, close them when done. The terminals there are slow to open, some seconds. Quoting and special characters, many at once, a window that isn't there: try those. When you are done, write ~/WISHES: at most ten lines on what p9msg or the desktop's files themselves should do better, which no script can. Leave the scripts working at every step: your time ends after 40 minutes. Then answer with what you changed and what you expect it to save, in ten lines.'''


def digest(trace):
    out = []
    for l in open(trace):
        j = json.loads(l) if l.startswith('{') else {}
        c = j['message'].get('content') if isinstance(j.get('message'), dict) else None
        for b in c if isinstance(c, list) else []:
            if b.get('type') == 'tool_use':
                out.append(f'[{j.get("t", 0)} s] $ ' + (b['input'].get('command') or json.dumps(b['input'])))
            elif b.get('type') == 'tool_result':
                x = b.get('content'); x = x if isinstance(x, str) else '\n'.join(i.get('text', '(a picture)') for i in x or [])
                out.append(f'[{j.get("t", 0)} s] -> ' + (x if len(x) < 2500 else x[:1800] + f'\n... {len(x)} characters in all ...\n' + x[-500:]))
            elif b.get('type') == 'text':
                out.append('SAYS ' + b['text'][:600])
    return '\n'.join(out)


os.makedirs(NEW, exist_ok=True)
ASK += '\n\n' + os.environ['NOTE'] if os.environ.get('NOTE') else ''
d = T.Desk()
try:
    H = d.T + '/home'; os.mkdir(H + '/runs'); os.makedirs(H + '/.config/p9wm/scripts', exist_ok=True); lines = []
    for r in RUNS:
        for f in sorted(glob.glob(r + '/*.json')):
            j = json.load(open(f)); n = j['name']
            lines.append(f'{n}: {"right" if j["ok"] else "WRONG: " + j["why"][:300]}, {j["secs"]} s ({j["api"]} s of it the model), {j["calls"]} turns with a command, {j["out"]} tokens written')
            open(f'{H}/runs/{n}.txt', 'w').write('THE JOB: ' + j.get('task', '') + '\n' + digest(f'{r}/{n}.trace') + '\nANSWER: ' + j['result'])
            if os.path.isdir(f'{r}/{n}.scripts'):
                shutil.copytree(f'{r}/{n}.scripts', f'{H}/runs/{n}.scripts-it-left', dirs_exist_ok=True)
    open(H + '/runs/summary', 'w').write('\n'.join(lines) + '\n')
    T.run.MODEL, T.run.LIMIT = os.environ.get('IMPROVER', 'opus'), 2400
    r = T.tasks.agent(d, NEW, 'improver', ASK, WHO, budget=12)
    json.dump(r, open(NEW + '/improver.json', 'w')); print(json.dumps(r, indent=1))
finally:
    shutil.copy(H + '/doc/SKILL.md', NEW)
    shutil.rmtree(NEW + '/scripts', True); shutil.copytree(H + '/.config/p9wm/scripts', NEW + '/scripts')
    if os.path.exists(H + '/WISHES'):
        shutil.copy(H + '/WISHES', NEW)
    d.end()
