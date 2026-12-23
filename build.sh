#!/bin/sh
# Build everything into bin/ and make the Plan 9 command links in bin/9/.
#   ./dev.sh ./build.sh
# The pure-Go tools build with CGO_ENABLED=0 (static). p9wm alone uses cgo:
# its C core (wm/) links plan9port's libmemdraw/libdraw/lib9 ($PLAN9) and
# pixman; -tags nested adds the development Wayland backend.
set -e
cd "$(dirname "$0")"
. ./cc.sh
go vet ./...
go build -o bin/ ./cmd/...
mkdir -p bin/9
for c in rfork newns bind mount import rexport rcpu unmount ns; do
	ln -sf ../p9 "bin/9/$c"
done
ln -sf p9 bin/rfork # used by the spike scripts

# p9wm
: "${PLAN9:?PLAN9 unset: run inside ./dev.sh}"
proto=$($PKG_CONFIG --variable=pkgdatadir wayland-protocols)/stable/xdg-shell/xdg-shell.xml
if [ ! -f wm/xdg-shell-protocol.c ] || [ "$proto" -nt wm/xdg-shell-protocol.c ]; then
	wayland-scanner client-header "$proto" wm/xdg-shell-client-protocol.h
	# the build tag must come first; wayland-scanner truncates its output file
	wayland-scanner private-code "$proto" wm/xdg-shell-protocol.c.tmp
	{ printf '//go:build nested\n\n'; cat wm/xdg-shell-protocol.c.tmp; } >wm/xdg-shell-protocol.c
	rm wm/xdg-shell-protocol.c.tmp
fi
export CGO_ENABLED=1 CGO_CFLAGS="-I$PLAN9/include -O2 -g" CGO_LDFLAGS="-L$PLAN9/lib"
go vet -tags nested ./wm ./cmd/p9wm
go build -tags nested -o bin/ ./cmd/p9wm
p9wl/build.sh bin/p9wl
contrib/ports/build.sh bin/p9way
auth/build.sh bin/p9auth
echo "built: $(ls bin | tr '\n' ' ')"
