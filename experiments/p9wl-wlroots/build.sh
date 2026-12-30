#!/bin/sh
# Build p9wlr: build.sh WLROOTS OUTPUT, in ./dev.sh. WLROOTS is wlroots 0.20's
# source. Only its protocols are built, as a static library, into OUTPUT.wlroots:
# it needs meson, ninja and hwdata, and at run time only libwayland-client more than p9wl.
set -e
here=$(cd "$(dirname "$0")" && pwd)
. "$here/../../cc.sh"
src=$1 out=$2 b=$2.wlroots
[ -f "$b/build.ninja" ] || CC=$CC PKG_CONFIG=$PKG_CONFIG meson setup "$b" "$src" --default-library=static --buildtype=release \
	-Dbackends= -Drenderers= -Dallocators= -Dexamples=false -Dxwayland=disabled -Dsession=disabled \
	-Dcolor-management=disabled -Dlibliftoff=disabled -Dxcb-errors=disabled
ninja -C "$b"
$CC -std=gnu11 -O2 -g -Wall -Wno-parentheses $P9WL_CFLAGS -DWLR_USE_UNSTABLE -I"$src/include" -I"$b/include" -I"$b/protocol" \
	-o "$out" "$here/p9wlr.c" "$b"/libwlroots-*.a $LDFLAGS \
	$($PKG_CONFIG --cflags --libs wayland-server wayland-client xkbcommon pixman-1 libdrm) -lm
