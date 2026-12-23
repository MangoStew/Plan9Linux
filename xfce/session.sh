#!/bin/sh
# XFCE's session in p9wm: what startxfce4 and its xinitrc would set, but for
# another compositor. Logging out quits p9wm. It runs itself again inside a D-Bus session.
if [ "$1" != bus ]; then
	export XDG_MENU_PREFIX=xfce- DESKTOP_SESSION=xfce XDG_CURRENT_DESKTOP=XFCE
	export GDK_BACKEND=wayland,x11 MOZ_ENABLE_WAYLAND=1
	# Without this, logging out runs `loginctl terminate-session`. With it,
	# the session just ends, and leaves the rest to us.
	export XFCE4_SESSION_COMPOSITOR="p9wm, like labwc --session"
	exec dbus-run-session -- sh "$0" bus
fi
# "Lock screen" is p9wm's lock, unless you chose another
lock="-c xfce4-session -p /general/LockCommand"
[ -n "$(xfconf-query $lock 2>/dev/null)" ] || xfconf-query $lock -n -t string -s "p9msg lock"
xfce4-session && exec p9msg quit
