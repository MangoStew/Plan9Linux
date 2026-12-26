"""One of a shop's services: svc.py NAME   It reads ~/svc/NAME.conf when it starts."""
import json, os, random, sys, time
name, home = sys.argv[1], os.path.expanduser('~/svc')
conf = lambda n: dict((x.strip() for x in l.split('=', 1)) for l in open(f'{home}/{n}.conf') if '=' in l and l[0] != '#')
c = conf(name); os.makedirs(home + '/run', exist_ok=True)
json.dump(dict(pid=os.getpid(), conf=c), open(f'{home}/run/{name}', 'w'))
print(f'{name}: started, port {c["port"]}, pool {c["pool"]}', flush=True)
def up(n):
    try: r = json.load(open(f'{home}/run/{n}')); os.kill(r['pid'], 0); return r['conf']
    except (OSError, ValueError): return None
while True:
    time.sleep(random.uniform(1.5, 3)); q = '%06x' % random.randrange(1 << 24); said = ''
    if int(c['pool']) < 1: said = f'req={q} refused: no free connection in the pool'
    for k, v in c.items():
        if k.endswith('_port') and not said:
            u = k[:-5]; o = up(u)
            if not o or o['port'] != v: said = f'req={q} 502: {u} does not answer at port {v}'
            elif int(o['pool']) < 1 or any(b.endswith('_port') and (up(b[:-5]) or {}).get('port') != w for b, w in o.items()): said = f'req={q} 502: {u} answered with an error'
    print(time.strftime('%H:%M:%S ') + (said or f'req={q} ok'), flush=True)
