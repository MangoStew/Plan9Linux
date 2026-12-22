#!/bin/sh
# Build p9way: build.sh OUTPUT. Needs gcc, pkg-config and libxkbcommon.
# (mpv/ and kitty/ are patches for those programs' own builds: ports.scm)
set -e
src=$(cd "$(dirname "$0")" && pwd)
gcc -std=gnu11 -O2 -g -Wall -Wno-parentheses $P9WAY_CFLAGS -o "$1" "$src/p9way.c" "$src/p9win.c" \
	$(pkg-config --cflags --libs xkbcommon) -pthread
