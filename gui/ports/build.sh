#!/bin/sh
# Build p9way: build.sh OUTPUT. Needs a C compiler, pkg-config and libxkbcommon.
# (mpv/ and kitty/ are patches for those programs' own builds: contrib/ports/guix.scm)
set -e
src=$(cd "$(dirname "$0")" && pwd)
. "$src/../../cc.sh"
$CC -std=gnu11 -O2 -g -Wall -Wno-parentheses $P9WAY_CFLAGS -o "$1" "$src/p9way.c" "$src/p9win.c" \
	$LDFLAGS $($PKG_CONFIG --cflags --libs xkbcommon) -pthread
