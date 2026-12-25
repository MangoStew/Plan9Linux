#!/bin/sh
# Hyprland with wmfs, to try on a free tty (Ctrl-Alt-F3, log in, run this). Its
# programs come from Guix for the time it runs; your own Hyprland configuration,
# if any, isn't read. Super-Return a terminal, Super-Shift-E ends it.
cd "$(dirname "$0")/../.." || exit 1
if [ -n "${WAYLAND_DISPLAY:-}${DISPLAY:-}" ]; then
	echo "This is a desktop already: log in on a free tty (Ctrl-Alt-F3) and run it there." >&2
	exit 1
fi
./dev.sh go build -o bin/ ./experiments/wmfs ./gui/tools/p9msg || exit 1
export P9SRV="${XDG_RUNTIME_DIR:?no XDG_RUNTIME_DIR: log in by a login screen or logind}/p9-hyprland"
mkdir -p -m 700 "$P9SRV"
export PATH="$PWD/bin:$PATH"
echo "from another terminal: P9SRV=$P9SRV $PWD/bin/p9msg -r windows"
exec guix shell hyprland grim wl-clipboard foot font-dejavu -- \
	start-hyprland -- -c "$PWD/experiments/wmfs/hyprland.lua" >"$P9SRV/hyprland.log" 2>&1
