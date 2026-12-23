#!/bin/sh
# Start the shell, unless this p9wm has it: init.lua runs this at every load.
here=$(cd "$(dirname "$0")" && pwd)
lock=${XDG_RUNTIME_DIR:-/tmp}/rice-${WAYLAND_DISPLAY:-none}.lock
if command -v flock >/dev/null; then
	exec 9>"$lock"
	flock -n 9 || exit 0
fi
export QT_QPA_PLATFORM=wayland QT_WAYLAND_DISABLE_WINDOWDECORATION=1
shell="quickshell -p '$here/shell'"
command -v quickshell >/dev/null || shell="guix shell quickshell qtwayland -- $shell"
# /wm/session keeps them running, and what is in ~/.config/p9wm/session/run
exec p9session p9settings p9notify "$shell"
