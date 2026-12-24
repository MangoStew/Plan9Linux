#!/bin/sh
# Build everything into bin/ and make the Plan 9 command links in bin/9/.
#   ./dev.sh ./build.sh
# The pure-Go tools build with CGO_ENABLED=0 (static). p9wm alone uses cgo:
# its C core (gui/p9wm/wm/) links plan9port's libmemdraw/libdraw/lib9 ($PLAN9) and
# pixman; -tags nested adds the development Wayland backend.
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
proto=$($PKG_CONFIG --variable=pkgdatadir wayland-protocols)/stable/xdg-shell/xdg-shell.xml
if [ ! -f gui/p9wm/wm/xdg-shell-protocol.c ] || [ "$proto" -nt gui/p9wm/wm/xdg-shell-protocol.c ]; then
	wayland-scanner client-header "$proto" gui/p9wm/wm/xdg-shell-client-protocol.h
	# the build tag must come first; wayland-scanner truncates its output file
	wayland-scanner private-code "$proto" gui/p9wm/wm/xdg-shell-protocol.c.tmp
	{ printf '//go:build nested\n\n'; cat gui/p9wm/wm/xdg-shell-protocol.c.tmp; } >gui/p9wm/wm/xdg-shell-protocol.c
	rm gui/p9wm/wm/xdg-shell-protocol.c.tmp
fi
export CGO_ENABLED=1 CGO_CFLAGS="-I$PLAN9/include -O2 -g" CGO_LDFLAGS="-L$PLAN9/lib"
go vet -tags nested ./gui/p9wm/wm ./gui/p9wm
go build -tags nested -o bin/ ./gui/p9wm
gui/p9wl/build.sh bin/p9wl
gui/ports/build.sh bin/p9way
9p/p9view/build.sh bin/p9view
gui/session/p9auth/build.sh bin/p9auth
echo "built: $(ls bin | tr '\n' ' ')"
