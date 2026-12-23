#!/bin/sh
# Build p9auth: build.sh OUTPUT. Needs a C compiler and PAM's headers.
src=$(cd "$(dirname "$0")" && pwd)
. "$src/../../../cc.sh"
$CC -std=gnu11 -O2 -Wall -Wno-parentheses $P9AUTH_CFLAGS -o "$1" "$src/p9auth.c" $LDFLAGS -lpam
