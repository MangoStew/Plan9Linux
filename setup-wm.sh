#!/bin/sh
# Add p9wm, the window system, to a machine that has ./install.sh's tools.
# It looks at what is there, asks what you want, says which packages are
# missing, and then installs those, builds p9wm and sets up what it needs.
# Run it as yourself, in the source directory; again whenever you like.
#
#   ./setup-wm.sh                ask, then do it
#   ./setup-wm.sh --check        only say what is there and what is missing
#   ./setup-wm.sh --yes          don't ask: the defaults, and the options below
#   ./setup-wm.sh --reinstall    remove p9wm first, and build it all again
#   ./setup-wm.sh --uninstall    remove p9wm, leaving the tools
#
#   --parts LIST    terminal,x,lock,xfce,rice; or none
#                   (default: terminal,x,lock)
#   --seat NAME     seatd or elogind, if neither runs (default: seatd);
#                   none: leave that to me
#   --no-udev       leave the device manager alone
#   --init NAME, --user NAME, --prefix DIR, --build-only, --prebuilt,
#   --destdir DIR   as for install.sh
#
# CC and PKG_CONFIG choose the C compiler (cc, clang or gcc) and pkg-config.
# What it does, by hand: doc/INSTALL.org.
set -eu
umask 022

p9p_commit=b379c7cc9dd9a810a9873d444e9742fcad3f5997	# the one Guix has
wlr_commit=1106a4a1c57562ddd438c547da4c0d6dc150d624

cd "$(dirname "$0")"
self=$PWD/setup-wm.sh
. ./install-lib.sh

init= user= prefix=/usr/local destdir= mode=install stage= prebuilt= reinstall= yes=
parts= asked= seat= udev=ask pkgs= extra=
plan9=${PLAN9:-} p9src=	# plan9port: where it is or goes, and our build of it if any
while [ $# -gt 0 ]; do
	case $1 in
	--init|--user|--prefix|--destdir|--parts|--seat|--stage|--plan9|--p9src|--pkgs|--extra|--udev)
		[ $# -ge 2 ] || die "$1 needs a value"
		case $1 in
		--init) init=$2;; --user) user=$2;; --prefix) prefix=$2;; --destdir) destdir=$2;;
		--parts) parts=$2 asked=1;; --seat) seat=$2;;
		# from as_root
		--stage) stage=$2;; --plan9) plan9=$2;; --p9src) p9src=$2;;
		--pkgs) pkgs=$2;; --extra) extra=$2;; --udev) udev=$2;;
		esac
		shift;;
	--no-udev) udev=no;;
	--check) mode=check;;
	--yes|-y) yes=1;;
	--build-only) mode=build;;
	--prebuilt) prebuilt=1;;
	--reinstall) reinstall=1;;
	--uninstall) mode=uninstall;;
	-h|--help) usage; exit 0;;
	*) die "unknown option $1 (see --help)";;
	esac
	shift
done
check_options
[ -n "$asked" ] || parts=terminal,x,lock
[ "$parts" != none ] || parts=
parts=$(echo "$parts" | tr , ' ')
for p in $parts; do
	case $p in terminal|x|lock|xfce|rice) ;; *) die "no part $p (see --help)";; esac
done
case $seat in ''|seatd|elogind|none) ;; *) die "--seat is seatd, elogind or none";; esac
share=$prefix/share/plan9linux

wants() { case " $parts " in *" $1 "*) return 0;; esac; return 1; }

ask() {	# ask QUESTION y|n: the second is what return means
	if [ -n "$yes" ]; then [ "$2" = y ]; return; fi
	if [ "$2" = y ]; then printf '%s [Y/n] ' "$1"; else printf '%s [y/N] ' "$1"; fi
	read -r a || { echo; die "no answer: --yes takes the defaults"; }
	case ${a:-$2} in [Yy]*) return 0;; esac
	return 1
}

# ---- packages ----

# Sets fam, and the packages: need (to build and run p9wm at all), nice (as
# need, but missing in some releases) and those of each part. An empty one: this
# distribution has no such package.
package_names() {
	fam= need= nice= terminal="foot" x= lock= rice=dbus seatd=seatd elogind= compiler=gcc
	xfce="xfce4-session xfce4-panel xfce4-settings xfce4-appfinder xfce4-notifyd xfce4-terminal adwaita-icon-theme"
	case $like in
	*" debian "*|*" ubuntu "*)
		fam=debian
		need="libc6-dev git ca-certificates pkg-config perl procps libpixman-1-dev liblua5.4-dev
			libdrm-dev libgbm-dev libegl-dev libgles-dev libgl1-mesa-dri libseat-dev libinput-dev libudev-dev
			libxkbcommon-dev libwayland-dev libwayland-bin wayland-protocols"
		nice="wlr-protocols fonts-dejavu-core"
		x="xwayland xwayland-satellite" lock=libpam0g-dev elogind="elogind libpam-elogind"
		xfce="$xfce xfdesktop4 thunar dbus";;
	*" fedora "*|*" rhel "*)
		fam=rpm
		need="git pkgconf-pkg-config perl procps-ng which pixman-devel libdrm-devel mesa-libgbm-devel libglvnd-devel
			mesa-dri-drivers libseat-devel libinput-devel systemd-devel libxkbcommon-devel wayland-devel
			wayland-protocols-devel"
		# not compat-lua-devel: that is 5.1
		if dnf -q list lua5.4-devel >/dev/null 2>&1; then need="$need lua5.4-devel"; else need="$need lua-devel"; fi
		nice="wlr-protocols-devel dejavu-sans-mono-fonts"
		x="xorg-x11-server-Xwayland xwayland-satellite" lock=pam-devel
		xfce="$xfce xfdesktop Thunar dbus-daemon";;
	*" arch "*)
		fam=arch
		need="git pkgconf perl procps-ng which pixman lua54 libdrm mesa libglvnd seatd libinput libxkbcommon
			wayland wayland-protocols wlr-protocols"
		nice="ttf-dejavu"
		x="xorg-xwayland xwayland-satellite" lock=pam elogind=elogind
		[ "$init" = systemd ] || { seatd="seatd seatd-$init"; elogind="elogind elogind-$init"; }	# Artix
		xfce="$xfce xfdesktop thunar dbus";;
	*" suse "*|*" opensuse "*)
		fam=suse
		need="git pkgconf perl procps which libpixman-1-0-devel lua54-devel libdrm-devel libgbm-devel
			Mesa-libEGL-devel Mesa-libGLESv3-devel Mesa-dri seatd-devel libinput-devel libudev-devel
			libxkbcommon-devel wayland-devel wayland-protocols-devel"
		nice="wlr-protocols-devel dejavu-fonts"
		x="xwayland xwayland-satellite" lock=pam-devel
		xfce="$xfce xfdesktop thunar dbus-1-daemon";;
	*" alpine "*)
		fam=alpine
		need="musl-dev linux-headers git perl pkgconf procps-ng pixman-dev lua5.4-dev libdrm-dev mesa-dev
			mesa-dri-gallium libseat-dev libinput-dev eudev-dev libxkbcommon-dev wayland-dev wayland-protocols"
		nice="wlr-protocols font-dejavu"
		x="xwayland xwayland-satellite" lock=linux-pam-dev
		seatd="seatd seatd-openrc"
		# busybox's login knows nothing of PAM, which is what starts a session
		elogind="elogind elogind-openrc dbus dbus-openrc util-linux-login"
		# no xfce4-notifyd: Alpine's has no Wayland in it, and says so at each start
		xfce="xfce4-session xfce4-panel xfce4-settings xfce4-appfinder xfce4-terminal adwaita-icon-theme
			xfdesktop thunar dbus";;
	*" void "*)
		fam=void
		need="git pkg-config perl procps-ng which pixman-devel lua54-devel libdrm-devel libgbm-devel
			libglvnd-devel mesa-dri libseat-devel libinput-devel eudev-libudev-devel libxkbcommon-devel
			wayland-devel wayland-protocols"
		nice="wlr-protocols dejavu-fonts-ttf"
		x="xorg-server-xwayland xwayland-satellite" lock=pam-devel elogind="elogind dbus"
		xfce="$xfce xfdesktop Thunar dbus";;
	*" ewe "*)	# eweOS: pacman, with names of its own; musl, clang and no gcc
		fam=arch
		# base-devel has the linker, which clang's package doesn't ask for
		compiler=
		need="base-devel git perl pkgconf pixman lua54 libdrm mesa libglvnd seatd libinput libxkbcommon
			wayland wayland-protocols linux-uapi-headers"
		nice="ttf-dejavu" lock=pam
		xfce=;;
	esac
	# a compiler, unless there is one already, or $CC names one
	if [ -z "${CC:-}" ] && ! have cc && ! have clang && ! have gcc; then need="$compiler $need"; fi
}

have_package() {
	case $fam in
	debian) dpkg-query -W -f '${Status}' "$1" 2>/dev/null | grep -q 'ok installed';;
	rpm|suse) rpm -q --whatprovides "$1" >/dev/null 2>&1;;
	arch) pacman -T "$1" >/dev/null 2>&1;;
	alpine) apk info -e "$1" >/dev/null 2>&1;;
	void) xbps-query "$1" >/dev/null 2>&1;;
	esac
}

missing() {	# those of its arguments that aren't installed
	for p; do have_package "$p" || printf '%s ' "$p"; done
}

add_packages() {	# as root
	case $fam in
	debian) DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends "$@";;
	rpm) dnf install -y "$@";;
	suse) zypper --non-interactive install --no-recommends "$@";;
	arch) pacman -S --needed --noconfirm "$@";;
	alpine) apk add "$@";;
	void) xbps-install -Sy "$@";;
	esac
}

# ---- the rest of the machine ----

seat_now() {	# who gives programs the screen and the input devices
	if [ -d /run/systemd/seats ]; then echo logind	# systemd's or elogind
	elif [ -S /run/seatd.sock ]; then echo seatd
	fi
}

# libudev-zero (eweOS) reads /sys itself: there is no daemon to run
udev_zero() { have libudev-helper; }

has_udev() { [ -S /run/udev/control ] || udev_zero; }

no_x() { [ -n "$fam" ] && [ -z "$x" ] && ! have Xwayland; }

line() { printf '  %-10s %s\n' "$1" "$2"; }

part_line() {	# part_line NAME PACKAGES
	if [ -z "$2" ]; then line "$1" "no package of it in this distribution"; return; fi
	m=$(missing $2)
	if [ -z "$m" ]; then line "$1" "ok"; else line "$1" "missing: $m"; fi
}

report() {
	step "What is here ($os, $init)"
	if [ -x "$bin/p9d" ]; then line tools "ok, in $bin"; else line tools "missing: ./install.sh"; fi
	if [ -x "$bin/p9wm" ]; then line p9wm "installed"; else line p9wm "not installed yet"; fi
	if [ -n "$(seat_now)" ]; then line seat "ok, $(seat_now)"
	else line seat "missing: nothing here gives p9wm the screen (seatd or elogind)"; fi
	if udev_zero; then line udev "ok, libudev-zero (a monitor plugged in later may go unnoticed)"
	elif has_udev; then line udev "ok"; else line udev "missing: p9wm would have no keyboard or mouse"; fi
	set -- /dev/dri/card*
	if [ -e "$1" ]; then line screen "ok, $*"; else line screen "missing: no /dev/dri/card* (a driver, or its firmware)"; fi
	if find_plan9; then line plan9port "ok, $plan9"; else line plan9port "missing: will be built"; fi
	if [ -z "$fam" ]; then
		say "  I don't know this distribution's packages: doc/INSTALL.org lists what p9wm needs."
		return
	fi
	say ""
	say "Packages:"
	part_line p9wm "$need $nice"
	part_line terminal "$terminal"
	part_line x "$x"
	part_line lock "$lock"
	part_line xfce "$xfce"
	part_line rice "$rice"
}

questions() {
	if [ -z "$asked" ] && [ -z "$yes" ]; then
		step "What do you want with p9wm?"
		parts=
		! ask "A terminal (foot)?" y || parts="$parts terminal"
		no_x || ! ask "X programs (Xwayland)?" y || parts="$parts x"
		! ask "A screen lock, with your password (PAM)?" y || parts="$parts lock"
		! ask "The XFCE desktop (starts with p9xfce)?" n || parts="$parts xfce"
		! ask "The honeycomb rice, a finished look (starts with p9rice)?" n || parts="$parts rice"
	fi
	if wants x && no_x; then
		[ -z "$asked" ] || warn "no X programs: this distribution doesn't package Xwayland"
		parts=$(for p in $parts; do [ $p = x ] || printf '%s ' $p; done)
	fi

	if [ -n "$(seat_now)" ]; then seat=none
	elif [ "$init" = none ] && [ "$seat" != none ]; then
		warn "I can't start seatd without knowing your init system: have it run seatd -g GROUP, with you in that group"
		seat=none
	elif [ -z "$seat" ]; then
		seat=seatd
		if [ -n "$elogind" ] && [ -z "$yes" ]; then
			step "Who gives p9wm the screen and the keyboard?"
			say "  1  seatd: small, does only that"
			say "  2  elogind: login sessions as with systemd; also locks before the machine sleeps"
			[ "$fam" != alpine ] || say "     (replaces busybox's login by util-linux's, which it needs)"
			while :; do
				printf '1 or 2? [1] '
				read -r a || { echo; die "no answer: --yes takes the defaults"; }
				case ${a:-1} in 1) break;; 2) seat=elogind; break;; esac
			done
		fi
	elif [ "$seat" = elogind ] && [ -z "$elogind" ]; then
		die "I know of no elogind package here"
	fi

	if has_udev; then udev=no
	elif [ "$udev" = ask ]; then
		udev=no
		if [ "$init" != openrc ]; then warn "no udev is running: p9wm will have no keyboard or mouse"
		elif ask "Use udev for devices? Without it p9wm has no keyboard or mouse." y; then udev=yes
		fi
	fi
}

plan() {	# what will be done; sets pkgs, extra
	optional=$nice
	! wants terminal || optional="$optional $terminal"
	! wants x || optional="$optional $x"
	! wants lock || optional="$optional $lock"
	! wants xfce || optional="$optional $xfce"
	! wants rice || optional="$optional $rice"
	required=$need
	case $seat in seatd) required="$required $seatd";; elogind) required="$required $elogind";; esac
	if [ -n "$fam" ]; then pkgs=$(missing $required) extra=$(missing $optional); fi

	step "This will"
	if [ -n "$pkgs$extra" ]; then
		say "- install these packages:"
		echo $pkgs $extra | fold -s -w 70 | sed 's/^/    /'
	elif [ -n "$fam" ]; then say "- install no packages: none are missing"
	fi
	if [ -z "$prebuilt" ]; then
		find_plan9 || say "- build plan9port, for $plan9 (some minutes)"
		say "- build p9wm"
	fi
	say "- install p9wm in $bin, with:${parts:+ }$(echo ${parts:-nothing more} | sed 's/ /, /g')"
	[ "$seat" = none ] || say "- start $seat now and at boot"
	[ "$udev" != yes ] || say "- make udev the device manager"
	ask "Go ahead?" y || { say "Nothing was changed."; exit 0; }
}

# ---- building, as the user ----

find_plan9() {	# sets plan9 to an existing plan9port, or where ours will go
	for d in "$plan9" "$prefix/plan9" /usr/local/plan9 /usr/lib/plan9 /opt/plan9; do
		if [ -n "$d" ] && [ -f "$d/include/memdraw.h" ] && [ -f "$d/lib/libmemdraw.a" ]; then
			plan9=$d; return 0
		fi
	done
	plan9=$prefix/plan9
	return 1
}

fetch_commit() {	# fetch_commit URL COMMIT DIR
	[ "$(git -C "$3" rev-parse HEAD 2>/dev/null)" != "$2" ] || return 0
	rm -rf "$3"; mkdir -p "$3"
	git -C "$3" init -q
	git -C "$3" fetch -q --depth 1 "$1" "$2"
	git -C "$3" -c advice.detachedHead=false checkout -q FETCH_HEAD
}

find_wlr() {	# Debian, Ubuntu, Void and openSUSE have no wlr-protocols: XML files
	! $PKG_CONFIG --exists wlr-protocols || return 0
	step "Getting wlr-protocols into $cache"
	fetch_commit https://gitlab.freedesktop.org/wlroots/wlr-protocols.git $wlr_commit "$cache/wlr-protocols"
	mkdir -p out/pkgconfig
	printf 'Name: wlr-protocols\nDescription: wlroots protocol files\nVersion: 0\npkgdatadir=%s\n' \
		"$cache/wlr-protocols" >out/pkgconfig/wlr-protocols.pc
	export PKG_CONFIG_PATH="$PWD/out/pkgconfig${PKG_CONFIG_PATH:+:$PKG_CONFIG_PATH}"
}

build_plan9port() {
	src=$cache/plan9port
	p9src=$src
	# ours from an earlier run that got no further
	[ "$(cat "$src/.built" 2>/dev/null)" != "$p9p_commit $plan9" ] || return 0
	step "Building plan9port, for $plan9 (some minutes)"
	fetch_commit https://github.com/9fans/plan9port $p9p_commit "$src"
	rm -f "$src/.built"
	# no X11 display driver: p9wm takes its place, and it needs X11's headers
	echo 'WSYSTYPE=nowsys' >"$src/LOCAL.config"
	(cd "$src" && env -u PLAN9 CC9="$CC" ./INSTALL -b -r "$plan9") >"$cache/plan9port.log" 2>&1 ||
		{ tail -n 20 "$cache/plan9port.log"; die "plan9port didn't build; see $cache/plan9port.log"; }
	# its INSTALL can stop half way and still report success
	for f in lib/libmemdraw.a bin/9term bin/acme; do
		[ -f "$src/$f" ] || die "plan9port's build made no $f; see $cache/plan9port.log"
	done
	echo "$p9p_commit $plan9" >"$src/.built"
}

find_lua() {	# distributions name Lua 5.4's pkg-config file differently
	! $PKG_CONFIG --exists lua-5.4 || return 0
	for l in lua5.4 lua54 lua; do
		case $($PKG_CONFIG --modversion $l 2>/dev/null) in 5.4*)
			mkdir -p out/pkgconfig
			printf 'Name: lua-5.4\nDescription: Lua\nVersion: 5.4\nCflags: %s\nLibs: %s\n' \
				"$($PKG_CONFIG --cflags $l)" "$($PKG_CONFIG --libs $l)" >out/pkgconfig/lua-5.4.pc
			export PKG_CONFIG_PATH="$PWD/out/pkgconfig${PKG_CONFIG_PATH:+:$PKG_CONFIG_PATH}"
			break;;
		esac
	done
	$PKG_CONFIG --exists lua-5.4 || die "no Lua 5.4 development files"
}

build() {
	. ./cc.sh	# after the packages: they may have brought them
	have "${CC%% *}" || die "no C compiler: install clang or gcc, or set CC"
	have "$PKG_CONFIG" || die "no pkg-config"
	find_go
	find_lua	# first: plan9port takes minutes
	if find_plan9; then
		[ -x "$plan9/bin/9term" ] || warn "the plan9port in $plan9 has no 9term"
	else build_plan9port
	fi
	find_wlr
	p9build=${p9src:-$plan9}
	step "Building p9wm and what goes with it"
	mkdir -p out
	[ -z "$reinstall" ] || (cd out && rm -f $wm_programs)
	CGO_ENABLED=0 GOTOOLCHAIN=local "$go" build -trimpath -o out/ \
		./gui/tools/p9msg ./gui/panel/p9panel ./gui/panel/p9menu ./gui/panel/p9ui ./gui/session/p9session ./gui/session/p9desk ./gui/session/p9settings ./gui/session/p9notify ./gui/tools/p9mcp
	CGO_ENABLED=1 CGO_CFLAGS="-I$p9build/include -O2" CGO_LDFLAGS="-L$p9build/lib" \
		GOTOOLCHAIN=local "$go" build -trimpath -o out/ ./gui/p9wm
	sh gui/p9wl/build.sh out/p9wl
	sh gui/ports/build.sh out/p9way
	rm -f out/p9auth
	if wants lock; then
		sh gui/session/p9auth/build.sh out/p9auth || die "no screen lock: it needs PAM's development files. Or leave out the part lock"
	fi
	sed "s|@PLAN9@|$plan9|; s|@FOOT@|/usr|; s|@WLBIN@|/usr/bin|" gui/session/p9run >out/p9run
}

# ---- root ----

install_files() {	# under $destdir
	step "Installing in $destdir$bin"
	for f in p9wm p9wl p9way p9run p9msg p9panel p9menu p9ui p9desk p9session p9settings p9notify p9mcp; do put 755 out/$f "$destdir$bin/$f"; done
	rm -f "$destdir$bin/p9auth" "$destdir$bin/p9xfce" "$destdir$bin/p9rice"
	rm -rf "$destdir$share"
	! wants lock || put 755 out/p9auth "$destdir$bin/p9auth"
	if wants xfce; then
		for f in init.lua session.sh; do put 644 gui/desktops/xfce/$f "$destdir$share/xfce/$f"; done
		command_file p9xfce "p9run with the XFCE desktop" "" xfce
	fi
	if wants rice; then
		put 644 gui/desktops/rice/init.lua "$destdir$share/rice/init.lua"
		command_file p9rice "p9run with the honeycomb rice" \
			'[ -n "$DBUS_SESSION_BUS_ADDRESS" ] || ! command -v dbus-run-session >/dev/null || bus="dbus-run-session --"' rice
	fi
	if [ -n "$p9src" ]; then
		step "Installing plan9port in $destdir$plan9"
		new=$destdir$plan9.new
		rm -rf "$new"; mkdir -p "$new"
		(cd "$p9src" && tar -cf - --exclude=.git --exclude='*.o' .) | (cd "$new" && tar -xf -)
		[ "$(id -u)" != 0 ] || chown -R 0:0 "$new"
		mv "$new" "$destdir$plan9"
	fi
}

command_file() {	# command_file NAME WHAT LINE DIR
	t=$(mktemp)
	cat >"$t" <<-X
		#!/bin/sh
		# $2; the arguments are p9run's. Made by setup-wm.sh.
		bus=
		$3
		exec \$bus $bin/p9run -init $share/$4/init.lua "\$@"
	X
	put 755 "$t" "$destdir$bin/$1"
	rm -f "$t"
}

enable_service() {	# start NAME now and at boot
	case $init in
	systemd) systemctl enable --now "$1";;
	openrc) rc-update add "$1" default; rc-service "$1" start;;
	sysv)
		! have update-rc.d || update-rc.d "$1" defaults
		"/etc/init.d/$1" start;;
	dinit) dinit_enable "$1";;
	runit) runit_dirs; ln -sfn "$sv/$1" "$enabled/$1";;
	esac
}

setup_system() {
	if [ "$udev" = yes ]; then
		step "udev"
		if have setup-devd; then setup-devd udev	# Alpine's own
		else
			for s in udev udev-trigger; do rc-update add $s sysinit && rc-service $s start || true; done
		fi
		has_udev || warn "udev isn't running yet; it should after a reboot"
	fi
	case $seat in
	seatd)
		step "seatd"
		enable_service seatd
		i=0
		until [ -S /run/seatd.sock ] || [ $i = 10 ]; do sleep 1; i=$((i+1)); done;;
	elogind)
		step "elogind"
		enable_service dbus
		enable_service elogind;;
	esac
	# without a logind, it is groups that say who may use the screen and the GPU
	if [ "$user" != root ] && [ ! -d /run/systemd/seats ] && [ "$seat" != elogind ]; then
		for f in /run/seatd.sock /dev/dri/renderD*; do
			[ -e "$f" ] || continue
			g=$(stat -c %G "$f")
			case $g in root|UNKNOWN) ;; *) join_group "$user" "$g";; esac
		done
	fi
}

# ---- the root parts, called back by root_stage ----

package_names

case $stage in
packages)
	step "Installing packages"
	[ $fam != debian ] || apt-get update
	# a package manager may fail for some older trouble: what counts is what is there
	if [ -n "$pkgs" ] && ! add_packages $pkgs; then
		m=$(missing $pkgs)
		[ -z "$m" ] || die "not installed: $m"
	fi
	for p in $extra; do add_packages "$p" || have_package "$p" || warn "no package $p"; done
	exit;;
install) install_files; setup_system; exit;;
reinstall) step "Removing p9wm from $bin"; remove_wm; install_files; setup_system; exit;;
uninstall) step "Removing p9wm from $bin"; remove_wm; exit;;
'') ;;
*) die "unknown stage $stage";;
esac

root_stage() {	# run this script's root part
	as_root sh "$self" --stage "$1" --init "$init" --user "$user" --prefix "$prefix" \
		--plan9 "$plan9" --p9src "$p9src" --parts "$(echo ${parts:-none} | tr ' ' ,)" \
		--seat "${seat:-none}" --udev "$udev" --pkgs "$pkgs" --extra "$extra"
}

# ---- main ----

if on_guix && [ -z "$destdir" ] && [ $mode != build ]; then
	die "on Guix System the package has it all: ./install.sh --wm, or rice.scm and gui/desktops/xfce/guix.scm for the desktops"
fi
check_machine

case $mode in
check) report; exit;;
uninstall) root_stage uninstall; say "Left in place: the tools, your packages, their services, and plan9port."; exit;;
esac

if [ $mode = install ] && [ -z "$destdir" ]; then
	[ -x "$bin/p9d" ] || die "no tools in $bin: run ./install.sh first (./install.sh --wm does both)"
	report
	questions
	plan
	[ -z "$pkgs$extra" ] || root_stage packages
fi

if [ -n "$prebuilt" ]; then
	for f in p9wm p9wl p9way p9run p9msg p9panel p9menu p9ui p9desk p9session p9settings p9notify p9mcp; do
		[ -x out/$f ] || [ $f = p9run ] || die "--prebuilt: no out/$f"
	done
	[ -x out/p9auth ] || ! wants lock || die "--prebuilt: no out/p9auth; build it, or leave out the part lock"
	find_plan9 || die "--prebuilt: no plan9port here; set PLAN9 or build without --prebuilt"
	sed "s|@PLAN9@|$plan9|; s|@FOOT@|/usr|; s|@WLBIN@|/usr/bin|" gui/session/p9run >out/p9run
else build
fi
if [ $mode = build ]; then say "Built in out/"; exit; fi
if [ -n "$destdir" ]; then install_files; exit; fi

root_stage ${reinstall:+re}install
step "Done"
! pgrep -x p9wm >/dev/null 2>&1 || say "The p9wm that is running is still the old one: quit it (Ctrl-Alt-Backspace) and start it again."
[ "$seat$udev" = noneno ] || say "Log out and in again first (if it doesn't start then: reboot)."
say "On a text console (Ctrl-Alt-F2), run p9run. Ctrl-Alt-Backspace quits."
! wants xfce || say "With XFCE: p9xfce"
! wants rice || say "With the rice: p9rice"
say "What is missing, if anything: ./setup-wm.sh --check"
