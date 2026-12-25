#!/bin/sh
# Step-36 test: experiments/vnet, a program's TCP and name lookups by /net's files.
#   ./dev.sh ./build.sh
#   P9D=$(guix build -f guix-tools.scm)/bin/p9d sg p9 -c "./dev.sh test/step36-vnet.sh"
# p9mountd takes only a store-built p9d (see step5-wsys.sh). P9: another p9.
# Needs python3, nf_tables, and an address besides 127.0.0.1 (nothing is sent out).
cd "$(dirname "$0")/.." || exit 1
P9=${P9:-$PWD/bin/p9} P9MOUNTD=${P9MOUNTD:-/run/p9mountd.sock} P9D=${P9D:-bin/p9d}
[ -w "$P9MOUNTD" ] || { echo "SKIP: no access to $P9MOUNTD"; exit 0; }
command -v python3 >/dev/null || { echo "SKIP: no python3"; exit 0; }
T=$(mktemp -d "${TMPDIR:-/tmp}/p9vnet.XXXXXX")
D= F=
trap 'kill $D $F 2>/dev/null; rm -rf "$T"' EXIT
export T P9 P9MOUNTD P9SRV="$T/srv"
mkdir "$T/srv"
go build -o "$T/vnet" ./experiments/vnet || exit 1
cat >"$T/far.py" <<'X'
# far end: takes "size", that many bytes, then answers in small pieces and
# waits until they are seen, as HTTP/2 does: a read stuck in the kernel shows
import hashlib, os, socket, threading, time
u = socket.socket(socket.AF_INET, socket.SOCK_DGRAM); u.connect(("192.0.2.1", 9))  # sends nothing
ip = u.getsockname()[0]
s = socket.create_server((ip, 0)); shut = socket.create_server((ip, 0)); no = shut.getsockname()[1]; shut.close()
def serve(c):
    with c, c.makefile("rb") as f:
        g = f.read(int(f.readline()))
        h = hashlib.sha256(g).hexdigest().encode()
        for i in range(0, 64, 16): c.sendall(h[i:i+16]); time.sleep(.03)
        f.readline()
        c.sendall(g)
open(os.environ["T"] + "/tmp", "w").write(f"{ip} {s.getsockname()[1]} {no}"); os.rename(os.environ["T"] + "/tmp", os.environ["T"] + "/addr")
while 1: threading.Thread(target=serve, args=(s.accept()[0],), daemon=True).start()
X
cat >"$T/near.py" <<'X'
import hashlib, os, random, socket, sys, threading
ip, port, no = open(os.environ["T"] + "/addr").read().split()
def trip(n):
    d = random.Random(n).randbytes(n)
    c = socket.create_connection((ip, int(port)), 5); c.settimeout(5)
    with c, c.makefile("rb") as f:
        threading.Thread(target=lambda: c.sendall(b"%d\n" % n + d), daemon=True).start()
        assert f.read(64) == hashlib.sha256(d).hexdigest().encode(), "far end got other bytes"
        c.sendall(b"seen\n")
        assert f.read() == d, "other bytes came back"
what = sys.argv[1]
if what == "trip": trip(int(sys.argv[2]))
elif what == "many":
    bad = []
    def one(n):
        try: trip(n)
        except Exception as e: bad.append(repr(e))
    ts = [threading.Thread(target=one, args=(100000 + n,)) for n in range(12)]
    [t.start() for t in ts]; [t.join() for t in ts]; assert not bad, bad
elif what == "refused":
    c = socket.create_connection((ip, int(no)), 5); c.settimeout(5)
    try: c.recv(1)
    except ConnectionResetError: sys.exit(0)
    sys.exit("no reset")
elif what == "own":
    s = socket.create_server(("127.0.0.1", 0)); socket.create_connection(s.getsockname(), 3).sendall(b"x"); assert s.accept()[0].recv(1) == b"x"
elif what == "files":  # /net without vnet: small answers after a large write, and a large buffer
    def rd(f, n): return os.read(f, n)
    for size in (4096, 131072, 1 << 20):
        ctl = os.open("/net/tcp/clone", os.O_RDWR); n = os.read(ctl, 32).decode().strip(); os.write(ctl, f"connect {ip}!{port}".encode())
        r = os.open(f"/net/tcp/{n}/data", os.O_RDONLY); w = os.open(f"/net/tcp/{n}/data", os.O_WRONLY)
        d = random.randbytes(300000); os.write(w, b"300000\n" + d); g = b""
        while len(g) < 64: g += rd(r, size)
        assert g == hashlib.sha256(d).hexdigest().encode(); os.write(w, b"seen\n"); g = b""
        while len(g) < len(d):  # exactly the rest: an empty read would be a false end
            b = rd(r, len(d) - len(g)); assert b, "a false end"; g += b
        assert g == d
elif what == "noname":
    try: socket.getaddrinfo("nosuch.invalid", 80)
    except socket.gaierror: sys.exit(0)
    sys.exit("found")
X
cat >"$T/in.sh" <<'X'
pass=0 fail=0
check() { d=$1; shift; if out=$("$@" 2>&1); then pass=$((pass+1)); echo "PASS $d"; else fail=$((fail+1)); echo "FAIL $d: $out"; fi; }
v() { timeout 20 "$T/vnet" "$@"; }
"$P9" mount /srv/net /net || exit 1
for n in 10 5000 100000 3000000; do check "$n bytes there and back" v python3 "$T/near.py" trip $n; done
check "12 connections at once" v python3 "$T/near.py" many
check "a refused connection is reset" v python3 "$T/near.py" refused
check "127.0.0.1 is its own" v python3 "$T/near.py" own
new() { case $(uname -r) in [0-6].*|7.[0-2].*|7.3.[0-6]|7.3.[0-6][!0-9]*) return 1;; esac; }
if new; then check "files without vnet: small answers after a large write" timeout 20 python3 "$T/near.py" files
else echo "SKIP files without vnet: needs Linux 7.3.7"; fi
check "a name there isn't" v python3 "$T/near.py" noname
check "lookups go to us" v sh -c '[ "$(cat /etc/resolv.conf)" = "nameserver 127.0.0.1" ]'
check "outside, resolv.conf is as it was" sh -c '[ "$(cat /etc/resolv.conf)" != "nameserver 127.0.0.1" ]'
v sh -c 'exit 7'; check "the exit status is the program's" [ $? = 7 ]
echo "$pass passed, $fail failed"; [ $fail = 0 ]
X
python3 "$T/far.py" 2>"$T/far.log" & F=$!
"$P9D" -srv "$T/srv" 2>"$T/p9d.log" & D=$!
for i in $(seq 50); do [ -s "$T/addr" ] && [ -S "$T/srv/net" ] && break; sleep 0.1; done
[ -s "$T/addr" ] || { echo "SKIP: no address besides 127.0.0.1"; exit 0; }
"$P9" rfork sh "$T/in.sh"
