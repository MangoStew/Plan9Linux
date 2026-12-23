#!/bin/sh
# Step-16 test: rexport, rcpu, imports that outlive their connection, and
# the devices dev, proc, sd and /env. Like step9: two p9d's on this machine.
#   ./dev.sh ./build.sh
#   P9D=$(guix build -f guix-tools.scm)/bin/p9d sg p9 -c "./dev.sh test/step16-remote.sh"
# Sound and camera are programs that only pretend, so nothing is heard,
# recorded or filmed here.
cd "$(dirname "$0")/.." || exit 1
T=$(mktemp -d "${TMPDIR:-/tmp}/p9rem.XXXXXX")
export T PATH="$PWD/bin:$PATH" P9MOUNTD=${P9MOUNTD:-/run/p9mountd.sock}
P9D=${P9D:-bin/p9d}
F= N= P= P2= X=
trap 'kill $F $N $P $P2 $X 2>/dev/null; rm -rf "$T"' EXIT
waitfor() { for i in $(seq 50); do eval "$1" >/dev/null 2>&1 && return 0; sleep 0.1; done; return 1; }
pass=0 fail=0
check() { d=$1; shift; if out=$("$@" 2>&1); then pass=$((pass+1)); echo "PASS $d"; else fail=$((fail+1)); echo "FAIL $d: $out"; fi; }
t() { eval "$1"; }
[ -x "$P9D" ] || { echo "no p9d at $P9D"; exit 1; }
[ -w "$P9MOUNTD" ] || { echo "SKIP: no access to $P9MOUNTD"; exit 0; }

mkdir -p "$T/far/srv" "$T/far/conf" "$T/near/srv" "$T/near/conf" "$T/pub" "$T/m" "$T/fake"
umask 077
echo "key proto=dp9ik dom=test user=glenda !password='open sesame'" >"$T/far/conf/keys"
echo "key proto=dp9ik dom=test user=glenda !password='open sesame'" >"$T/near/conf/keys"
printf '%s rw glenda\n/dev rw glenda\n/proc rw glenda\n/sd ro glenda\n/res ro glenda\ncpu rw glenda\npost rw glenda\n' "$T/pub" >"$T/far/conf/exports"
cp "$T/far/conf/exports" "$T/exports"
rules() { printf '%s\n' "$@" >"$T/far/conf/exports"; } # read anew each time
all() { cp "$T/exports" "$T/far/conf/exports"; }
echo hello >"$T/pub/hello"

cat >"$T/fake/pw-cat" <<'X'
#!/bin/sh
case $1 in -p) cat >"$T/played";; -r) printf recorded; exec sleep 5;; esac
X
cat >"$T/fake/pactl" <<'X'
#!/bin/sh
case $1 in get-sink-volume) echo "Volume: front-left: 1 / $(cat "$T/vol")% / x, front-right: 1 / $(cat "$T/vol")% / x";;
set-sink-volume) echo "${3%\%}" >"$T/vol";; *) exit 1;; esac
X
cat >"$T/fake/ffmpeg" <<'X'
#!/bin/sh
echo on >>"$T/camera"
while printf -- '--ffmpeg\r\nContent-type: image/jpeg\r\nContent-length: 6\r\n\r\npic%03d\r\n' $((i=i+1)); do sleep 0.02; done
X
chmod +x "$T"/fake/*; echo 30 >"$T/vol"

PORT=$((20000 + $$ % 20000))
farup() {
	env -u WAYLAND_DISPLAY SHELL="$(command -v bash)" PATH="$T/fake:$PATH" $P9D -srv "$T/far/srv" -conf "$T/far/conf" -listen "tcp!127.0.0.1!$PORT" 2>>"$T/far/log" & F=$!
	n=$((n+1)); waitfor "[ \$(grep -c listening $T/far/log) = $n ]"
}
n=0; farup
$P9D -srv "$T/near/srv" -conf "$T/near/conf" 2>"$T/near/log" & N=$!
waitfor '[ -S "$T/near/srv/p9d" ]'
export A="127.0.0.1!$PORT"
near() { P9SRV=$T/near/srv p9 rfork sh -c "$1"; }
cpu() { P9SRV=$T/near/srv p9 rcpu -h "$A" "$@" </dev/null; }

# ---- rcpu
check "rcpu: a command"            t '[ "$(cpu -c echo "it'"'"'s" "a  b")" = "it'"'"'s a  b" ]'
check "rcpu: a command line"       t '[ "$(cpu -c "echo a; echo \$service")" = "a
cpu" ]'
check "rcpu: exit status"          t 'cpu -c exit 7; [ $? = 7 ]'
check "rcpu: input and output"     t '[ "$(seq 100000 | P9SRV=$T/near/srv p9 rcpu -h "$A" -c "sort -n | md5sum")" = "$(seq 100000 | md5sum)" ]'
check "rcpu: standard error"       t '[ "$(cpu -c "echo e >&2" 2>&1 >/dev/null)" = e ]'
check "rcpu: our files there"      t '[ "$(cpu -c cat "/mnt/term$T/pub/hello")" = hello ]'
check "rcpu: writes them"          t 'cpu -c "echo new >/mnt/term$T/pub/new" && [ "$(cat "$T/pub/new")" = new ]'
check "rcpu: in our directory"     t '[ "$(cd "$T/pub" && P9SRV=$T/near/srv '"$PWD"'/bin/p9 rcpu -h "$A" -c pwd </dev/null)" = "$T/pub" ]'
check "rcpu -n: none of them"      t '! cpu -n -c "ls /mnt/term/tmp" 2>/dev/null && [ "$(cpu -n -c echo x)" = x ]'
rules "/ rw glenda" "post rw glenda" "cpu ro glenda"
check "rcpu: refused, and told"    t '! cpu -c touch "$T/bad" 2>"$T/err" && grep -q "permission denied" "$T/err" && [ ! -e "$T/bad" ]'
all
cat >"$T/term.py" <<'X'
import fcntl, os, pty, struct, sys, termios, time, select, signal
pid, fd = pty.fork()
if pid == 0:
    time.sleep(0.3)
    os.environ["TERM"] = "xterm"
    os.execvp("p9", ["p9", "rcpu", "-h", os.environ["A"]] + sys.argv[1:])
size = lambda r, c: fcntl.ioctl(fd, termios.TIOCSWINSZ, struct.pack("4H", r, c, 0, 0))
size(33, 99)
out = b""
def until(s, secs=8):
    global out
    end = time.time() + secs
    while s not in out:
        if time.time() > end: sys.exit("no %r in %r" % (s, out))
        if select.select([fd], [], [], 0.1)[0]:
            try: out += os.read(fd, 4096)
            except OSError: sys.exit("ended: %r" % out)
os.write(fd, b"tty; echo $TERM $(stty size) mark$((1+1))\n"); until(b"xterm 33 99 mark2"); until(b"/dev/pts/")
size(40, 80); time.sleep(0.5)
os.write(fd, b"echo $(stty size) mark$((1+2))\n"); until(b"40 80 mark3")
os.write(fd, b"sleep 60\n"); time.sleep(0.5); os.write(fd, b"\x03"); os.write(fd, b"echo mark$((2+2))\n"); until(b"mark4")
os.write(fd, b"exit 5\n")
sys.exit(0 if os.waitstatus_to_exitcode(os.waitpid(pid, 0)[1]) == 5 else "exit status")
X
check "rcpu: a terminal"           env P9SRV="$T/near/srv" python3 "$T/term.py"
P9SRV=$T/near/srv p9 rcpu -h "$A" -c "echo \$\$ >$T/pid; exec sleep 61" </dev/null 2>/dev/null & X=$!
check "rcpu: a long command"       waitfor '[ -s "$T/pid" ]'; kill -INT $X
check "rcpu: an interrupt"         waitfor '! kill -0 $(cat "$T/pid")'
rm -f "$T/pid"; P9SRV=$T/near/srv p9 rcpu -h "$A" -c "echo \$\$ >$T/pid; exec sleep 62" </dev/null 2>/dev/null & X=$!
waitfor '[ -s "$T/pid" ]'; kill -KILL $X
check "rcpu: gone with the client" waitfor '! kill -0 $(cat "$T/pid")'
check "rcpu: nothing left in srv"  waitfor '! ls "$T/far/srv" | grep cpu'

# there, with its window here
NAMESPACE=$T/near bin/p9wm -b headless -size 320x200 -init none -srv "$T/near/srv" 2>"$T/wmlog2" & P2=$!
waitfor '[ -S "$T/near/srv/wsyswin" ]'
W="9p -a unix!$T/near/srv/wsys"
near 'p9 mount /srv/wsyswin /wm new:-r:0:0:200:100 && p9 rcpu -h $A -c "echo far >/wm/label; dd bs=4096 count=1 </wm/mouse >$T/mouse; echo from there >$T/done"' </dev/null 2>"$T/rw" & X=$!
check "rcpu: its window is here"   waitfor '[ "$($W read win/1/label)" = far ]'
sleep 0.5; echo mouse 50 60 0 | $W write ctl; echo mouse 51 61 0 | $W write ctl
check "rcpu: and our mouse there"  waitfor '[ "$(wc -c <"$T/mouse")" = 49 ] && [ -e "$T/done" ]'
kill $P2

# ---- rexport
P9SRV=$T/near/srv p9 rexport -s mine "$T/pub" "$A" 2>/dev/null & X=$!
waitfor '[ -S "$T/far/srv/mine" ]'
check "rexport"                    env P9SRV="$T/far/srv" p9 rfork sh -c 'p9 mount /srv/mine $T/m && [ "$(cat $T/m/hello)" = hello ] && echo back >$T/m/back && [ "$(cat $T/pub/back)" = back ]'
check "rexport: a name in use"     t '! P9SRV=$T/near/srv timeout 5 p9 rexport -s net "$T/pub" "$A" 2>/dev/null && grep -q "service of that name" "$T/far/log"'
rules "/ rw glenda" "cpu rw glenda"
check "rexport: refused"           t '! P9SRV=$T/near/srv timeout 5 p9 rexport -s theirs "$T/pub" "$A" 2>/dev/null && [ ! -e "$T/far/srv/theirs" ] && grep -q "rexport as .theirs.: permission denied" "$T/far/log"'
all
[ -S "$T/far/srv/mine" ] || echo "(it never began)"
kill $X; check "rexport: ends"     waitfor '[ ! -e "$T/far/srv/mine" ]'

# ---- reconnecting
near 'p9 import $A $T/pub $T/m && exec 3<$T/m/hello && head -c 2 <&3 >$T/r1 && : >$T/go && while [ ! -e $T/back ]; do sleep 0.1; done; cat <&3 >$T/r2; cat $T/m/hello >$T/r3; : >$T/end' & X=$!
waitfor '[ -e "$T/go" ]'; kill $F; wait $F 2>/dev/null; farup; : >"$T/back"
check "import: goes on after the far p9d started again" waitfor '[ -e "$T/end" ] && [ "$(cat "$T/r1" "$T/r2")" = hello ] && [ "$(cat "$T/r3")" = hello ]'

# ---- devices
check "sound: play and record"     near 'p9 import $A /dev $T/m && printf sound >$T/m/audio && [ "$(head -c 8 $T/m/audio)" = recorded ] && sleep 0.2 && [ "$(cat $T/played)" = sound ]'
check "sound: volume"              near 'p9 import $A /dev $T/m && grep -qx "audio 30 30" $T/m/volume && echo audio 40 >$T/m/volume && [ "$(cat $T/vol)" = 40 ] && [ "$(wc -c <$T/m/audiostat)" = 32 ]'
check "camera: a picture"          near 'p9 import $A /dev $T/m && [ "$(cat $T/m/cam/frame)" = pic009 ]'
check "camera: the stream"         near 'p9 import $A /dev $T/m && [ "$(head -c 7 $T/m/cam/stream | od -An -tu1 -N4 | tr -d " ")" = 6000 ] && head -c 60 $T/m/cam/mjpeg | grep -q "^pic0"'
sleep 0.3
check "camera: off when unused"    t '! pgrep -f "$T/fake/ffmpeg"'
check "camera: ctl"                near 'p9 import $A /dev $T/m && echo res 640x480 >$T/m/cam/ctl && grep -qx "res 640x480" $T/m/cam/ctl && ! (echo device /etc/passwd >$T/m/cam/ctl) 2>/dev/null'
NAMESPACE=$T bin/p9wm -b headless -size 320x200 -init none -srv "$T/far/srv" 2>"$T/wmlog" & P=$!
waitfor '[ -S "$T/far/srv/wsys" ]'
check "screen: a picture"          near 'p9 import $A /dev $T/m && cat $T/m/screen/frame >$T/s.jpg && head -c 3 $T/s.jpg | od -An -tx1 | grep -q "ff d8 ff"'
sleep 60 & Z=$!
check "proc: read"                 near 'p9 import $A /proc $T/m && [ "$(cat $T/m/'$Z'/args)" = "sleep 60" ] && [ "$(wc -w <$T/m/'$Z'/status)" = 12 ]'
check "proc: kill"                 near 'p9 import $A /proc $T/m && echo kill >$T/m/'$Z'/ctl'
check "proc: killed"               waitfor '! kill -0 '$Z
check "sd: the list"               near 'p9 import $A /sd $T/m && cat $T/m/sdctl && for d in $(cut -d" " -f1 $T/m/sdctl); do grep -q "^geometry" $T/m/$d/ctl || exit 1; done'
check "res: what it has"           near 'p9 import $A /res $T/m && grep -q "^cores [1-9]" $T/m/cpu && grep -q "^total [1-9]" $T/m/mem && [ "$(cat $T/m/sysname)" = "$(uname -n)" ] && cat $T/m/gpu $T/m/disk >/dev/null'
rules "/ rw glenda"
check "/ includes none of these"   near 'p9 import $A $T/pub $T/m && p9 unmount $T/m && for t in /dev /proc /sd /res /proc/self; do ! p9 import $A $t $T/m 2>/dev/null || exit 1; done'
all

# ---- /env
check "/env"                       t '[ "$(FOO="a b" p9 rfork sh -c "cat /env/FOO; echo new >/env/BAR; p9 env sh -c \"echo \\\$BAR\"")" = "a bnew" ]'
check "/env: private"              p9 rfork sh -c 'echo 1 >/env/A1; p9 rfork sh -c "[ ! -e /env/A1 ] && echo 2 >/env/A2"; [ ! -e /env/A2 ] && [ "$(stat -c %a /env)" = 700 ]'
check "nothing left mounted"       t '! grep -q "$T" /proc/self/mountinfo'
[ $fail = 0 ] || { echo "--- far"; tail -40 "$T/far/log"; echo "--- near"; tail "$T/near/log"; }
echo "$pass passed, $fail failed"
[ $fail = 0 ]
