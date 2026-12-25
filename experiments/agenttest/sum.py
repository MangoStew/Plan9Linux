#!/usr/bin/env python3
"""sum.py [OUT]: what run.py's runs came to, by model and interface, then by task.
Without OUT, results.jsonl: the 96 runs of doc/RESULTS.org."""
import glob, json, os, statistics as st, sys
F = glob.glob(sys.argv[1] + '/*.json') if sys.argv[1:] else [os.path.dirname(os.path.abspath(__file__)) + '/results.jsonl']
R = [json.loads(l) for f in F for l in open(f)]
ARMS = ['files', 'better', 'cli', 'mcp']
print(f"{'model':7} {'arm':7} {'right':>7} {'broken':>6} {'calls':>6} {'failed':>6} {'out tok':>7} {'in tok':>7} {'usd':>7} {'median s':>8} {'max s':>6}")
for m in sorted({r['model'] for r in R}):
    for a in ARMS:
        x = [r for r in R if (r['model'], r['arm']) == (m, a)]
        if x:
            av = lambda k: st.mean(r[k] for r in x)
            print(f"{m:7} {a:7} {sum(r['ok'] for r in x):4}/{len(x):<2} {sum(bool(r['broken']) for r in x):6} {av('calls'):6.1f} {av('bad'):6.1f} {av('out'):7.0f} {av('inp'):7.0f} {av('usd'):7.4f} {st.median(r['secs'] for r in x):8.1f} {max(r['secs'] for r in x):6.0f}")
print('\nright, of all models; seconds of each run')
for t in sorted({r['task'] for r in R}):
    for a in ARMS:
        x = [r for r in R if (r['task'], r['arm']) == (t, a)]
        print(f"{t:10} {a:7} {sum(r['ok'] for r in x)}/{len(x)}  {' '.join(str(round(r['secs'])) for r in x)}")
for r in R:
    if not r['ok'] or r['broken']:
        print('WRONG', r['model'], r['arm'], r['task'], r['rep'], r['why'], '|', r['broken'][:150])
