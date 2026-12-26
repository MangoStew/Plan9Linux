#!/bin/sh
# A Hyprland without a screen, with wmfs, until it is stopped (ctrl-c): its files
# are $HD/srv/wsys, its home $HD/home (HD: /tmp/hd); yours is hidden from it. Needs
# what step 39 needs without Guix.
#	experiments/wmfs/headless.sh &	(by ssh: systemd-run --user, or it ends with ssh)
#	then P9SRV=/tmp/hd/srv p9msg -r README
set -eu
here=$(cd "$(dirname "$0")" && pwd) T=${HD:-/tmp/hd}
[ -n "${IN:-}" ] || {
	rm -rf $T; mkdir -m 700 $T; mkdir -m 700 $T/srv $T/home $T/bin
	cp "$(command -v wmfs)" "$(command -v p9msg)" "$here/setup.sh" "$here/shell.bash" $T/bin/; cp "$0" $T/run.sh
	exec bwrap --unshare-user --unshare-pid --unshare-ipc --unshare-net --ro-bind / / --dev /dev --dev-bind /dev/dri/renderD128 /dev/dri/renderD128 \
		--proc /proc --tmpfs /tmp --tmpfs /run --tmpfs "$HOME" --bind $T $T --setenv IN 1 --setenv HD $T sh $T/run.sh
}
unset HYPRLAND_INSTANCE_SIGNATURE WAYLAND_DISPLAY DISPLAY XDG_CONFIG_HOME XDG_DATA_HOME XDG_STATE_HOME
export HOME=$T/home P9SRV=$T/srv XDG_RUNTIME_DIR=/tmp/r PATH=$T/bin:$PATH LANG=C.UTF-8 SHELL=/bin/bash
mkdir -m 700 /tmp/r; cd $HOME; setup.sh -n >/dev/null
cat >$T/hyprland.lua <<L
hl.config({ misc = { disable_hyprland_logo = true, disable_splash_rendering = true }, animations = { enabled = false },
	ecosystem = { no_update_news = true, no_donation_nag = true } })
hl.monitor({ output = "", mode = "preferred", position = "0x0", scale = 1 })
hl.on("hyprland.start", function() hl.exec_cmd("wmfs -term foot 2>$T/wmfs.log") end)
L
WLR_BACKENDS=headless WLR_LIBINPUT_NO_DEVICES=1 labwc >$T/parent.log 2>&1 &
until ls /tmp/r | grep -qx 'wayland-[0-9]*'; do sleep 0.1; done
WAYLAND_DISPLAY=$(ls /tmp/r | grep -x 'wayland-[0-9]*') exec Hyprland -c $T/hyprland.lua >$T/hypr.log 2>&1
