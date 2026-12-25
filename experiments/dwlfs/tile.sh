#!/bin/sh
# Windows side by side on the first monitor, by /wm's files alone, whoever has
# them: p9wm, or dwl by dwlfs. Goes on as windows come and go; "once" doesn't.
#   tile.sh [once]
tile() {
	set -- $(p9msg -r outputs | head -n 1)
	x0=$2 y0=$3 x1=$4 y1=$5
	set --
	for i in $(p9msg -l win | sort -n); do
		case $(p9msg -r "win/$i/ctl") in *visible*) set -- "$@" "$i" ;; esac
	done
	[ $# -gt 0 ] || return 0
	w=$(((x1 - x0) / $#))
	for i; do
		p9msg -w "win/$i/ctl" resize $x0 $y0 $((x0 + w)) $y1
		x0=$((x0 + w))
	done
}

tile
[ "${1:-}" != once ] || exit 0
p9msg -f event | while read -r what _; do
	case $what in new | close | hide | unhide) tile ;; esac
done
