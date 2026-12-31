#!/bin/sh
# Step-30 test, headless: p9wm in a window (-b win), and p9desk, by a real sshd of
# ours on this machine: "far" has the desktop, "near" the window. Run as step 9:
#   ./dev.sh ./build.sh
#   P9D=$(guix build -f guix-tools.scm)/bin/p9d sg p9 -c "./dev.sh test/step30-desk.sh"
# BIN=.../bin: a package's programs instead of bin/.
# The sound server only pretends: nothing is heard or recorded here.
cd "$(dirname "$0")/.." || exit 1
T=$(mktemp -d "${TMPDIR:-/tmp}/p9desk-test.XXXXXX")
export T BIN=${BIN:-$PWD/bin}; export PATH="$BIN:$PATH" P9MOUNTD=${P9MOUNTD:-/run/p9mountd.sock} P9D=${P9D:-$PWD/bin/p9d}
N= P= X= S=
trap 'kill $X $P 2>/dev/null; sleep 0.3; kill $S $N 2>/dev/null; rm -rf "$T"' EXIT
waitfor() { for i in $(seq 120); do eval "$1" >/dev/null 2>&1 && return 0; sleep 0.05; done; return 1; }
pass=0 fail=0
check() { d=$1; shift; if out=$("$@" 2>&1); then pass=$((pass+1)); echo "PASS $d"; else fail=$((fail+1)); echo "FAIL $d: $out"; fi; }
t() { eval "$1"; }
[ -w "$P9MOUNTD" ] || { echo "SKIP: no access to $P9MOUNTD"; exit 0; }
unset DISPLAY WAYLAND_DISPLAY winid wsysid
export XDG_CONFIG_HOME=$T/cfg XDG_CACHE_HOME=$T/cache

mkdir -p "$T/far/run" "$T/near/srv" "$T/near/conf" "$T/near/ns" "$T/near/run" "$T/fake" "$T/cfg"
chmod 700 "$T/far/run" "$T/near/run"
umask 077

# far's sound server: a module is a fifo; use and unuse say that a program came or went
cat >"$T/fake/pactl" <<'X'
#!/bin/sh
S=$T/pulse; mkdir -p "$S"; echo "$*" >>"$T/pactl.log"
case $1 in
load-module) k=${2#module-pipe-}; for a; do case $a in file=*) mkfifo "${a#file=}"; echo "${a#file=}" >"$S/$k.fifo";; ${k}_name=*) echo "7 ${a#*=} x" >"$S/${k}s";; esac; done; echo "${#k}";;
unload-module) :;;
subscribe) while :; do for k in sink-input source-output; do [ -e "$S/$k.ev" ] && rm "$S/$k.ev" && echo "Event 'new' on $k #1"; done; sleep 0.1; done;;
list) cat "$S/$3" 2>/dev/null; :;;
esac
X
cat >"$T/fake/pw-cat" <<'X'
#!/bin/sh
case $1 in -p) cat >>"$T/played";; -r) echo on >>"$T/mic"; while printf recorded; do sleep 0.05; done;; esac
X
chmod +x "$T/fake/"*
use() { echo "1 7 x" >"$T/pulse/$1s"; : >"$T/pulse/$1.ev"; }
unuse() { rm -f "$T/pulse/$1s"; : >"$T/pulse/$1.ev"; }

SSHD=$(command -v sshd) && SSH=$(command -v ssh) || { echo "SKIP: no sshd or ssh"; exit 0; }
SPORT=$((10000 + $$ % 10000)); A="127.0.0.1!$SPORT"
DESK="p9desk -p $BIN/p9desk"
mkdir "$T/home" "$T/ssh"
echo "PATH=$T/fake:$PATH" >"$T/home/.bashrc"	# a login shell sets its own
for k in host key only; do ssh-keygen -q -t ed25519 -N '' -f "$T/$k"; done
{ cat "$T/key.pub"; echo "restrict,command=\"$BIN/p9desk -there\" $(cat "$T/only.pub")"; } >"$T/auth"
cat >"$T/sshd.conf" <<X
Port $SPORT
ListenAddress 127.0.0.1
HostKey $T/host
AuthorizedKeysFile $T/auth
PidFile none
StrictModes no
PasswordAuthentication no
KbdInteractiveAuthentication no
SetEnv HOME=$T/home T=$T XDG_RUNTIME_DIR=$T/far/run P9D=$P9D P9MOUNTD=$P9MOUNTD
X
"$SSHD" -D -e -f "$T/sshd.conf" 2>"$T/sshd.log" & S=$!
echo "[127.0.0.1]:$SPORT $(cat "$T/host.pub")" >"$T/known"; echo "$T/key" >"$T/use"
printf '#!%s\nexec %s -F none -o BatchMode=yes -o IdentitiesOnly=yes -o IdentityFile=$(cat %s) -o UserKnownHostsFile=%s "$@"\n' \
	"$(command -v sh)" "$SSH" "$T/use" "$T/known" >"$T/ssh/ssh"; chmod +x "$T/ssh/ssh"
export PATH="$T/ssh:$PATH"
export XDG_RUNTIME_DIR=$T/near/run P9SRV=$T/near/srv
PATH=$T/fake:$PATH $P9D -srv "$P9SRV" -conf "$T/near/conf" 2>"$T/near/log" & N=$!
waitfor '[ -S $T/near/srv/p9d ] && grep -q listening $T/sshd.log'
cat >"$T/near.lua" <<'X'
wm.bind("super-x", function() wm.log("near-has-super-x") end)
wm.bind("super-button1", function() wm.log("near-has-super-button1") end)
X
NAMESPACE=$T/near/ns p9wm -b headless -size 1000x700 -init "$T/near.lua" 2>"$T/wm.log" & P=$!
waitfor '[ -S $T/near/srv/wsys ]'
W="9p -a unix!$T/near/srv/wsys"
c() { echo "$*" | $W write ctl; }
win() { $W ls win | sort -n | tail -n 1; }
fsrv() { ls -d "$T"/far/run/p9desk.*/srv 2>/dev/null | head -n 1; }
V() { 9p -a "unix!$(fsrv)/wsys" "$@"; }
fc() { echo "$*" | V write ctl; }
size() { V read ctl | head -n 1 | awk '{print $3-$1 "x" $4-$2}'; }
# are the pictures the same: the window's here, the screen's there? The 4th byte of a pixel says nothing
rgb() { tail -c +61 | od -An -v -tx4 -w4 | cut -c 4- | cksum; }
same() { $W read "win/$(win)/window" | rgb >"$T/a"; V read screen | rgb >"$T/b"; [ "$(cut -d" " -f2 "$T/a")" -gt 0 ] && cmp "$T/a" "$T/b"; }

cat >"$T/far.lua" <<'X'
wm.bind("super-x", function() wm.log("far-has-super-x") end)
wm.bind("super-button1", function() wm.log("far-has-super-button1") end)
X
$DESK "$A" -init "$T/far.lua" -term "sleep 600" 2>"$T/desk.log" & X=$!
check "a window here"               waitfor '[ -n "$(win)" ]'
check "with the machine's name"     waitfor '$W read win/$(win)/label | grep -qF "$A"'
check "a desktop there"             waitfor '[ -S "$(fsrv)/wsys" ]'
check "as large as the window"      waitfor '[ "$(size)" = "$($W read win/$(win)/window | head -c 60 | awk "{print \$4-\$2 \"x\" \$5-\$3}")" ]'
check "its picture is here"         waitfor same

I=$(win)
c new -r 700 500 990 690 "sleep 600"	# another window here
$W ls win | grep -qx $((I+1)) || echo "(no second window)"
echo delete | $W write "win/$((I+1))/ctl"
echo "resize 50 40 750 540" | $W write "win/$I/ctl"
check "resized with the window"     waitfor '[ "$(size)" = 692x492 ]'
check "and drawn again"             waitfor same
echo current | $W write "win/$I/ctl"

typed() { tr '\0' '\n' <"$T/kbd" | grep -qx "$1"; }
# a window there, whose program says what reaches it
cat >"$T/prog" <<'X'
#!/bin/sh
ls /mnt/term >$T/given 2>&1; cat /mnt/term/audio/ctl /mnt/term/wm/../../etc/passwd >$T/more 2>/dev/null
echo "$P9SRV $PULSE_SINK $PULSE_SOURCE" >$T/env
cat /wm/label >$T/label
cat /wm/kbd >$T/kbd &
dd bs=49 count=400 </wm/mouse >$T/mouse 2>/dev/null
X
chmod +x "$T/prog"
fc new -r 20 20 420 320 "$T/prog"
check "a program there, its own /wm" waitfor '[ -s "$T/env" ] && ! grep -qF "$A" "$T/label"'
check "it has no more of ours"      t '[ "$(sort "$T/given" | tr "\n" " ")" = "audio desk wm " ]'
check "new things are shown"        waitfor same
echo current | V write win/1/ctl; sleep 0.3
x0=54 y0=44	# the inside of the window: 50 40 and its border
c mouse $((x0+100)) $((y0+100)) 0; c mouse $((x0+110)) $((y0+105)) 0
check "the mouse gets there"        waitfor 'grep -aq "^m *86 *81 *0 " "$T/mouse" || grep -aqE "m +(8|9)[0-9] +8[0-9] +0 " "$T/mouse"'
c key hé@
check "typing gets there"           waitfor 'typed ch && typed cé && typed c@'
c press 0x71; sleep 0.2; c release 0x71
check "keys down and up"            waitfor 'typed kq && typed K'

# what moves and looks like a photograph is a JPEG, until it is still. Its colours are all
# multiples of 4, which a JPEG's aren't
cat >"$T/film" <<'X'
import time
W, H = 320, 256
for n in range(90):
    rows = [bytes(v for x in range(W) for v in ((x*4+n*8)%200, (y*4+n*4)%200, ((x+y)*4)%200//4*4, 0)) for y in range(0, H, 16)]
    with open("/wm/window", "wb") as f:
        f.write(b"%11s %11d %11d %11d %11d " % (b"x8r8g8b8", 0, 0, W, H) + b"".join(r*16 for r in rows))
    time.sleep(0.02)
open("%s/filmed" % __import__("os").environ["T"], "w").close()
time.sleep(600)
X
odd() { $W read "win/$(win)/window" | tail -c +61 | od -An -v -tx4 -w4 | cut -c 4- | grep -c '[^048c]$\|[^048c]..$\|[^048c]....$'; }
fc new -r 250 100 578 364 "$(command -v python3) $T/film"
check "a film is sent as JPEGs"     waitfor '[ $(odd) -gt 20000 ]'
check "still, it is exact again"    waitfor '[ -e "$T/filmed" ] && same'
echo delete | V write win/2/ctl
check "and so is what was under it" waitfor same

# whose shortcuts
chord() { c press 0xF868; c press $1 8; c release $1; c release 0xF868; }
chord 0x78
check "a shortcut goes there"       waitfor 'grep -q far-has-super-x "$T/desk.log"'
check "and not to the desktop here" t '! grep -q near-has-super-x "$T/wm.log"'
c press 0xF868; c mouse $((x0+500)) $((y0+400)) 1 8; c mouse $((x0+500)) $((y0+400)) 0; c release 0xF868
check "so does super-button1"       waitfor 'grep -q far-has-super-button1 "$T/desk.log"'
check "and not here either"         t '! grep -q near-has-super-button1 "$T/wm.log"'
chord 0x1b; chord 0x78
check "super-escape: here again"    waitfor 'grep -q near-has-super-x "$T/wm.log"'
sleep 0.3
check "and not there"               t '[ $(grep -c far-has-super-x "$T/desk.log") = 1 ]'
chord 0x1b; chord 0x78
check "super-escape: there again"   waitfor '[ $(grep -c far-has-super-x "$T/desk.log") = 2 ]'

# snarf, both ways
printf 'from here' | $W write snarf
check "snarf: ours is there"        waitfor '[ "$(V read snarf)" = "from here" ]'
printf 'from there' | V write snarf
check "snarf: its is here"          waitfor '[ "$($W read snarf)" = "from there" ]'

# sound
check "programs are told of a sink" t 'grep -q " p9desk.*-sink p9desk.*-source" "$T/env"'
check "the microphone is off"       t '[ ! -e "$T/mic" ]'
[ -d "$T/pulse" ] || mkdir "$T/pulse"
use sink-input; sleep 0.5
timeout 2 sh -c 'printf "la la la" >"$(cat "$T/pulse/sink.fifo")"'
check "sound there plays here"      waitfor 'grep -q "la la la" "$T/played"'
unuse sink-input
check "still no microphone"         t '[ ! -e "$T/mic" ]'
use source-output
check "used, it records from here"  waitfor '[ -s "$T/mic" ] && timeout 2 head -c 16 "$(cat "$T/pulse/source.fifo")" | grep -q recorded'
unuse source-output
check "and then stops"              waitfor '! pgrep -f "$T/fake/pw-cat -r"'

# the end
echo delete | $W write "win/$I/ctl"
check "closed: p9desk ends"         waitfor '! kill -0 $X'
# (p9wl never removes its display's socket)
check "nothing is left there"       t 'waitfor "[ -z \"\$(ls -A $T/far/run | grep -v ^wayland-)\" ] && ! pgrep -f $T/far/run/p9desk" || { ls -AR "$T/far/run"; pgrep -af "$T/far/run/p9desk"; false; }'
check "nor here"                    waitfor '! ls "$T/near/run" | grep p9desk'
check "its sound modules too"       t '[ $(grep -c unload-module "$T/pactl.log") = 2 ]'
echo "$T/only" >"$T/use"	# a key that is good for this and no more
$DESK -sound=false -mic=false "$A" -init "$T/far.lua" 2>"$T/desk2.log" & X=$!
waitfor '[ -S "$(fsrv)/wsys" ]'; waitfor same
fc quit
check "quit there: p9desk ends"     waitfor '! kill -0 $X'
check "and its window"              waitfor '[ -z "$($W ls win)" ]'
$DESK -sound=false -mic=false "$A" -init "$T/far.lua" 2>"$T/desk3.log" & X=$!
waitfor '[ -S "$(fsrv)/wsys" ]'; waitfor same; kill $X
check "killed: p9desk ends"         waitfor '! kill -0 $X'
check "and nothing is left"         waitfor '[ -z "$($W ls win)" ] && ! pgrep -f "$T/far/run/p9desk"'
check "that key runs nothing else"  t '! timeout 10 ssh -p $SPORT 127.0.0.1 "echo a shell" </dev/null 2>&1 | grep -q "a shell"'
: >"$T/auth"
check "refused, and told"           t '! $DESK "$A" 2>"$T/err" && grep -qi "permission denied" "$T/err"'
[ $fail = 0 ] || for i in sshd.log desk.log desk2.log wm.log near/log; do echo "--- $i"; tail -n 15 "$T/$i" 2>/dev/null; done
echo "$pass passed, $fail failed"
[ $fail = 0 ]
