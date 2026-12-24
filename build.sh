#!/bin/sh
# Build everything into bin/ and make the Plan 9 command links in bin/9/.
#   ./dev.sh ./build.sh
# The pure-Go tools build with CGO_ENABLED=0 (static). p9wm alone uses cgo:
# its C core (gui/p9wm/wm/) links plan9port's libmemdraw/libdraw/lib9 ($PLAN9) and
# pixman.
set -e
cd "$(dirname "$0")"
. ./cc.sh
go vet ./...
go build -o bin/ ./9p/... ./gui/...
mkdir -p bin/9
for c in rfork newns bind mount import rexport rcpu unmount ns; do
	ln -sf ../p9 "bin/9/$c"
done

# p9wm
: "${PLAN9:?PLAN9 unset: run inside ./dev.sh}"
export CGO_ENABLED=1 CGO_CFLAGS="-I$PLAN9/include -O2 -g" CGO_LDFLAGS="-L$PLAN9/lib"
go vet ./gui/p9wm/wm ./gui/p9wm
go build -o bin/ ./gui/p9wm
gui/p9wl/build.sh bin/p9wl
gui/ports/build.sh bin/p9way
9p/p9view/build.sh bin/p9view
gui/session/p9auth/build.sh bin/p9auth
echo "built: $(ls bin | tr '\n' ' ')"
