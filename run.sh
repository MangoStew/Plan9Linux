#!/bin/sh
# Build this checkout's Guix package and run p9wm from it on a text VT.
#   ./run.sh [p9wm flags, e.g. -ns]
# On a VT, as yourself: builds, then runs.
# In the desktop: builds, then prints the command to type on tty2. glenda
# can't read this directory, so the build is linked where anyone can.
cd "$(dirname "$0")" || exit 1
link=/var/guix/profiles/per-user/$(id -un)/p9
new=$link.new.$$
guix build -f guix.scm -r "$new" >/dev/null || exit 1	# the root also stops guix gc
ln -sfn "$(readlink "$new")" "$link" && rm "$new"
[ -x "$link/bin/p9run" ] || { echo "run.sh: no $link/bin/p9run" >&2; exit 1; }
case $(tty) in
/dev/tty[0-9]*)
	exec "$link/bin/p9run" "$@";;
*)
	echo "Built. On tty2 (Ctrl-Alt-F2; quit a running p9wm with Ctrl-Alt-Backspace), type:"
	echo "  $link/bin/p9run $*";;
esac
