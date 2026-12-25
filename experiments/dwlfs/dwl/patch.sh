#!/bin/sh
# Put wmsock.c into a dwl source tree, for dwlfs. For a dwl on wlroots 0.20:
# dwl's own, or one with patches, in either style of braces.
#   experiments/dwlfs/dwl/patch.sh ~/src/dwl-copy
# Then build it as ever. Run it again after a change to wmsock.c.
set -eu
here=$(cd "$(dirname "$0")" && pwd)
cd "${1:?usage: patch.sh dwl-source-directory}"
[ -f dwl.c ] && [ -f client.h ] || { echo "patch.sh: no dwl here: $1" >&2; exit 1; }

if ! grep -q wmsock.c dwl.c; then
	# after: what goes after a line, wherever it is indented; once each
	# inside: what goes first in a function
	awk '
	BEGIN {
		after["struct wlr_scene_tree *scene_surface;"] = "\tint wmid;\t/* wmsock.c */"
		after["#include \"client.h\""] = "#include \"wmsock.c\""
		after["setenv(\"WAYLAND_DISPLAY\", socket, 1);"] = "\twm_start();"
		n = split("printstatus resize updatetitle updatemons arrange", f, " ")
		for (i = 1; i <= n; i++)
			inside[f[i]] = "\tWMCHANGED"
	}
	{
		line = $0
		if (line ~ /^[ \t]*cleanuplisteners\(\);/) {
			print "\twm_stop();"
			stop++
		}
		print line
		sub(/^[ \t]+/, "", line)
		if (line in after) {
			print after[line]
			delete after[line]
		}
		# "name(args)" or "type name(args) {" at the margin; a prototype ends in ;
		if ($0 ~ /^[a-z].*\)( \{)?$/) {
			name = $0
			sub(/\(.*/, "", name)
			sub(/.*[ *]/, "", name)
			if (name in inside)
				want = name
		}
		if (want != "" && $0 ~ /\{$/) {
			print inside[want]
			delete inside[want]
			want = ""
		}
	}
	END {
		bad = stop != 1
		for (l in after) { print "patch.sh: dwl.c: no line: " l >"/dev/stderr"; bad = 1 }
		for (l in inside) { print "patch.sh: dwl.c: no function: " l >"/dev/stderr"; bad = 1 }
		if (stop != 1) print "patch.sh: dwl.c: cleanuplisteners() is called " stop+0 " times" >"/dev/stderr"
		exit bad
	}' dwl.c >dwl.c.wm || { rm -f dwl.c.wm; exit 1; }
	cat dwl.c.wm >dwl.c
	rm dwl.c.wm
fi
cp "$here/wmsock.c" .
touch dwl.c	# the Makefile knows nothing of wmsock.c
echo "patched: $PWD"
