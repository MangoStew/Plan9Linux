#!/bin/sh
# Build p9view: build.sh OUTPUT. Needs a C compiler. To work it must then be
# installed setuid root: install -o root -g root -m 4755.
src=$(cd "$(dirname "$0")" && pwd)
. "$src/../../cc.sh"
$CC -std=gnu11 -O2 -Wall -Wextra -Wno-parentheses -fstack-protector-strong -D_FORTIFY_SOURCE=2 \
	-o "$1" "$src/p9view.c" $LDFLAGS
