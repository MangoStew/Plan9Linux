#!/bin/sh
# Step-28 test, headless: the launcher, p9ui :menu.
#   ./dev.sh ./build.sh && ./dev.sh test/step28-menu.sh
cd "$(dirname "$0")/.." || exit 1
command -v python3 >/dev/null || { echo "SKIP: no python3"; exit 0; }
T=$(mktemp -d "${TMPDIR:-/tmp}/p9wm.XXXXXX")
mkdir -p "$T/ns" "$T/srv" "$T/data/applications" "$T/bin"
export T NAMESPACE=$T/ns P9SRV=$T/srv XDG_DATA_HOME=$T/data XDG_DATA_DIRS=$T/none XDG_CACHE_HOME=$T/cache XDG_CONFIG_HOME=$T/cfg
export PATH="$PWD/bin:$PATH"
unset DISPLAY WAYLAND_DISPLAY
P=
trap 'kill $P 2>/dev/null; rm -rf "$T"' EXIT
pass=0 fail=0
t() { eval "$1"; }
waitfor() { for i in $(seq 60); do eval "$1" >/dev/null 2>&1 && return 0; sleep 0.05; done; return 1; }
check() { d=$1; shift; if out=$("$@" 2>&1); then pass=$((pass+1)); echo "PASS $d"; else fail=$((fail+1)); echo "FAIL $d: $out"; fi; }
panels() { 9p -a "unix!$T/srv/wsys" ls panel | grep -v clone; }
shown() { waitfor '[ -n "$(panels)" ] && [ "$(px 200 105)" != "$bare" ]'; }	# drawn: it has the keyboard
gone() { waitfor '[ -z "$(panels)" ]'; }
px() { p9msg -r screen | python3 -c "
import sys; d = sys.stdin.buffer.read(); w = int(d[36:48]); o = 60 + 4*($2*w + $1); print('%02x%02x%02x' % (d[o+2], d[o+1], d[o]))"; }
typ() { p9msg key "$1"; }
enter() { p9msg rune 0x0A; }

for n in Alpha Beta; do
	printf '[Desktop Entry]\nType=Application\nName=%s Tool\nGenericName=%s things\nExec=%s one "two words" %%U\n' $n $n "$T/bin/tool$n" >"$T/data/applications/$n.desktop"
	printf '#!/bin/sh\nprintf "%%s|" "$0" "$@" >>"$T/ran"\n' >"$T/bin/tool$n"; chmod +x "$T/bin/tool$n"
done
printf '[Desktop Entry]\nType=Application\nName=Ttytool\nTerminal=true\nExec=inside it\n' >"$T/data/applications/tty.desktop"
printf '#!/bin/sh\nprintf "%%s|" term "$@" >>"$T/ran"\n' >"$T/bin/myterm"; chmod +x "$T/bin/myterm"

cat >"$T/init.lua" <<'X'
local w = require "warren"
w.bar, w.wallpaper, w.lock = false, false, false
w.term = os.getenv("T") .. "/bin/myterm -x 'a b'"
w.keys() w.start()
X
p9wm -b headless -gpu off -size 800x600 -init "$T/init.lua" -term "sleep 600" 2>"$T/log" & P=$!
waitfor 'p9msg -r status | grep -q monitor'

bare=$(px 200 105)
# by itself: a choice for scripts
dm() { printf 'one\ntwo\nthree\nthirty three\n' | p9ui :menu -dmenu "$@" >"$T/out" 2>"$T/err"; echo $? >"$T/status"; }
said() { waitfor '[ -s "$T/status" ]' && [ "$(cat "$T/out")" = "$1" ] && [ "$(cat "$T/status")" = "$2" ] || { cat "$T/out" "$T/err" "$T/status"; return 1; }; }
ask() { rm -f "$T/status"; dm "$@" & shown; }
ask;	check "it is there, in the middle" t "p9msg -r panel/\$(panels)/ctl | awk 'NR == 1 {exit !(\$1 == 120 && \$3 == 680 && \$2 + \$4 == 600)}'"
check "the first is chosen"     waitfor '[ $(px 660 169) = 336b78 ]'
typ thr
check "letters"                 waitfor '[ $(px 660 169) = 336b78 ] && [ $(px 660 233) != 336b78 ]'
enter;	check "return: the best"        said three 0
gone
ask; p9msg rune 0xF800; p9msg rune 0xF800; p9msg rune 0xF00E; enter;	check "down, down, up"          said two 0
gone; ask; typ zz; enter;	check "nothing like it: what was typed" said zz 0
gone; ask; typ two; p9msg rune 0x15; typ thx; p9msg rune 8; p9msg rune 0x14
check "ctrl-u, backspace, ctrl-t" said th 0
gone; ask; p9msg rune 0x1B
check "escape: status 1"        said "" 1
gone; ask; p9msg mouse 300 230 0; p9msg mouse 300 230 1; p9msg mouse 300 230 0
check "a click on the third"    said three 0
gone; ask; p9msg mouse 10 10 0; p9msg mouse 10 10 1; p9msg mouse 10 10 0
check "a click elsewhere: no"   said "" 1
gone

# warren's
p9msg rune 0x70 8; shown
typ alto; enter
check "super-p, letters, return: it runs" waitfor '[ "$(cat "$T/ran")" = "$T/bin/toolAlpha|one|two words|" ]'
check "and is remembered"       waitfor 'grep -qx "1 Alpha.desktop" "$T/cache/p9menu"'
gone; rm "$T/ran"
p9msg rune 0x70 8; shown; typ ttyt; enter
check "in a terminal, with the command's quotes" waitfor '[ "$(cat "$T/ran")" = "term|-x|a b|inside|it|" ]'
gone; rm "$T/ran"
p9msg rune 0x70 8; shown; typ 'echo hi >$T/ran; true'; enter
check "a command line"          waitfor '[ "$(cat "$T/ran")" = hi ]'
gone
p9msg rune 0x70 8; shown; a=$(panels); p9msg rune 0x70 8
check "super-p again: one, not two" waitfor '[ "$(panels | wc -l)" = 1 ] && [ "$(panels)" != "$a" ]'
p9msg rune 0x1B
check "escape"                  gone
p9msg do terminal; p9msg key x
check "the keyboard is the windows' again" waitfor '[ -z "$(panels)" ] && kill -0 $P'
check "no lua errors"           t "! grep -i 'lua:\|on [a-z]*: \|key: \|panic' $T/log"
echo "$pass passed, $fail failed"
[ $fail = 0 ]
