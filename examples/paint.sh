#!/bin/sh
# Paint with files: a window program in shell. Hold button 1 to paint, 2 to
# erase; button 3 quits. It uses nothing but the window's files in /wm:
# mouse to read, window to write pictures to, label.
#   in a terminal of p9wm -ns:  echo new $PWD/examples/paint.sh >/wm/ctl
wm=${WM:-/wm}

# box x y w h pixels: pixels are printf escapes, blue green red x each
box() {
	{ printf '%11s %11d %11d %11d %11d ' x8r8g8b8 $1 $2 $(($1+$3)) $(($2+$4)); printf "$5"; } >$wm/window
}
square() {	# 256 pixels of one colour
	p=$1
	for i in 1 2 3 4 5 6 7 8; do p=$p$p; done
	echo "$p"
}
ink=$(square '\040\040\300\000') paper=$(square '\377\377\377\000')

echo paint >$wm/label
exec 3<$wm/mouse
while e=$(head -c 49 <&3) && [ -n "$e" ]; do
	set -- $e	# m x y buttons msec; r instead of m: resized
	case $4 in
	1) box $(($2-8)) $(($3-8)) 16 16 "$ink";;
	2) box $(($2-8)) $(($3-8)) 16 16 "$paper";;
	4) exit;;
	esac
done
