#!/bin/sh
# Build p9wl: build.sh OUTPUT. Needs a C compiler, pkg-config, wayland-scanner,
# wayland-protocols and wlr-protocols (in ./dev.sh, or guix.scm).
set -e
src=$(cd "$(dirname "$0")" && pwd)
. "$src/../../cc.sh"
out=$1 gen=$(mktemp -d)
trap 'rm -r "$gen"' EXIT
wp=$($PKG_CONFIG --variable=pkgdatadir wayland-protocols)
wlr=$($PKG_CONFIG --variable=pkgdatadir wlr-protocols)
g() { wayland-scanner server-header "$2" "$gen/$1.h"; wayland-scanner private-code "$2" "$gen/$1.c"; }
g xdg-shell "$wp/stable/xdg-shell/xdg-shell.xml"
g linux-dmabuf "$(ls "$wp"/stable/linux-dmabuf/linux-dmabuf-v1.xml "$wp"/unstable/linux-dmabuf/linux-dmabuf-unstable-v1.xml 2>/dev/null | head -n 1)"
g xdg-output "$wp/unstable/xdg-output/xdg-output-unstable-v1.xml"
g ext-workspace "$wp/staging/ext-workspace/ext-workspace-v1.xml"
g foreign-toplevel "$wlr/unstable/wlr-foreign-toplevel-management-unstable-v1.xml"
g viewporter "$wp/stable/viewporter/viewporter.xml"
# explicit sync: wayland-protocols 1.34; without it p9wl does without
syncobj="$wp/staging/linux-drm-syncobj/linux-drm-syncobj-v1.xml"
if [ -f "$syncobj" ]; then g syncobj "$syncobj"; P9WL_CFLAGS="$P9WL_CFLAGS -DSYNCOBJ"; fi
g xdg-decoration "$wp/unstable/xdg-decoration/xdg-decoration-unstable-v1.xml"
g idle-inhibit "$wp/unstable/idle-inhibit/idle-inhibit-unstable-v1.xml"
g fractional-scale "$wp/staging/fractional-scale/fractional-scale-v1.xml"
g xdg-activation "$wp/staging/xdg-activation/xdg-activation-v1.xml"
g primary-selection "$wp/unstable/primary-selection/primary-selection-unstable-v1.xml"
g pointer-constraints "$wp/unstable/pointer-constraints/pointer-constraints-unstable-v1.xml"
g relative-pointer "$wp/unstable/relative-pointer/relative-pointer-unstable-v1.xml"
g layer-shell "$wlr/unstable/wlr-layer-shell-unstable-v1.xml"
$CC -std=gnu11 -O2 -g -Wall -Wno-parentheses $P9WL_CFLAGS -I"$gen" -o "$out" "$src"/*.c "$gen"/*.c \
	$LDFLAGS $($PKG_CONFIG --cflags --libs wayland-server xkbcommon pixman-1 libdrm)
