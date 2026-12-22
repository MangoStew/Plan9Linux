#!/bin/sh
# Start the shell, unless this p9wm has it: init.lua runs this at every load.
here=$(cd "$(dirname "$0")" && pwd)
lock=${XDG_RUNTIME_DIR:-/tmp}/rice-${WAYLAND_DISPLAY:-none}.lock
if command -v flock >/dev/null; then
	exec 9>"$lock"
	flock -n 9 || exit 0
fi
export QT_QPA_PLATFORM=wayland QT_WAYLAND_DISABLE_WINDOWDECORATION=1
if command -v quickshell >/dev/null; then
	exec quickshell -p "$here/shell"
fi
exec guix shell quickshell qtwayland -- quickshell -p "$here/shell"
