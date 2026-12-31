#!/bin/sh
# Run desktest.c with two p9wls and compare: desktest.sh P9WL P9WLR, in ./dev.sh.
cd "$(dirname "$0")/../.." || exit 1
. ./cc.sh
T=$(mktemp -d "${TMPDIR:-/tmp}/p9wl.XXXXXX")
trap 'rm -rf "$T"' EXIT
wp=$($PKG_CONFIG --variable=pkgdatadir wayland-protocols) wlr=$($PKG_CONFIG --variable=pkgdatadir wlr-protocols)
for i in "xdg $wp/stable/xdg-shell/xdg-shell.xml" "deco $wp/unstable/xdg-decoration/xdg-decoration-unstable-v1.xml" \
	"task $wlr/unstable/wlr-foreign-toplevel-management-unstable-v1.xml" "space $wp/staging/ext-workspace/ext-workspace-v1.xml" \
	"shape $wp/staging/cursor-shape/cursor-shape-v1.xml" "tablet $wp/stable/tablet/tablet-v2.xml"; do
	wayland-scanner client-header ${i#* } "$T/${i% *}.h"
	wayland-scanner private-code ${i#* } "$T/${i% *}.c"
done
$CC -g -w -I"$T" -o "$T/desktest" experiments/p9wl-wlroots/desktest.c "$T"/*.c $($PKG_CONFIG --cflags --libs wayland-client) || exit 1
mkdir -m 700 "$T/a" "$T/b"
XDG_RUNTIME_DIR=$T/a "$T/desktest" "$1" "$T/a" >"$T/a.out" 2>&1 & A=$!
XDG_RUNTIME_DIR=$T/b "$T/desktest" "$2" "$T/b" >"$T/b.out" 2>&1; echo "exit $?" >>"$T/b.out"
wait $A; echo "exit $?" >>"$T/a.out"
# what p9wm hears, step by step, in whatever order; cursors by name are new
heard() { awk '/^== /{exit} /^-- /{n++; print n, "0", $0} /^p9wm hears|is gone/{print n, "1", $0}' "$1" | sort -n; }
heard "$T/a.out" >"$T/a.p9wm"; heard "$T/b.out" >"$T/b.p9wm"
if diff -u "$T/a.p9wm" "$T/b.p9wm"; then echo "PASS p9wm hears the same"; r=0; else echo "FAIL p9wm hears something else"; r=1; fi
[ "$(tail -n 1 "$T/b.out")" = "exit 0" ] || { echo "FAIL it didn't end well: $(tail -n 3 "$T/b.out")"; r=1; }
echo "--- and what the program hears:"
diff -U 1 "$T/a.out" "$T/b.out"
exit $r
