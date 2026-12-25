#!/bin/sh
# Once, as you: wmfs starts with Hyprland, and can read foot's text and bash's
# commands. Adds a few marked lines to files of yours; again, it changes nothing.
#	experiments/wmfs/setup.sh [-n]	(-n: not started with Hyprland)
# To undo: delete the lines from "wmfs:" to "wmfs." in each file it names.
set -eu
here=$(cd "$(dirname "$0")" && pwd)
wmfs=$(command -v wmfs) || { echo "setup.sh: no wmfs in PATH: go build -o ~/.local/bin/ ./experiments/wmfs" >&2; exit 1; }
conf=${XDG_CONFIG_HOME:-$HOME/.config}
add() {	# FILE COMMENT, the lines from standard input
	mkdir -p "$(dirname "$1")"
	if grep -qs 'wmfs:' "$1"; then echo "$1: there already"; cat >/dev/null; return; fi
	{ echo; echo "$2 wmfs: for the desktop as files"; cat; echo "$2 wmfs."; } >>"$1"
	echo "$1: added"
}
mkdir -p "$conf/wmfs"; cp "$here/shell.bash" "$conf/wmfs/"
add "$HOME/.bashrc" '#' <<X
. "$conf/wmfs/shell.bash"
X
add "$conf/foot/foot.ini" '#' <<X
[key-bindings]
pipe-scrollback=["$wmfs" -pipe text] XF86Launch7
pipe-visible=["$wmfs" -pipe view] XF86Launch8
pipe-command-output=["$wmfs" -pipe output] XF86Launch9
X
[ "${1-}" = -n ] || add "$conf/hypr/hyprland.lua" '--' <<X
hl.on("hyprland.start", function() hl.exec_cmd("$wmfs") end)
X
echo "New terminals have it; Hyprland starts wmfs when it starts next."
