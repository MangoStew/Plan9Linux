#!/bin/sh
# Install Plan9Linux on this machine. Run it as yourself, in the source
# directory; it uses sudo or doas for the steps that need root.
#
#   ./install.sh                 p9, p9d, p9mountd and the p9mountd service
#   ./install.sh --wm            and p9wm, p9wl, p9run (installs libraries)
#   ./install.sh --uninstall     remove what this script installed
#
#   --init NAME     systemd, openrc, runit, dinit, sysv or none
#                   (default: what is running)
#   --user NAME     who may mount (default: you)
#   --prefix DIR    default /usr/local
#   --build-only    build into out/ and stop, needing no root
#   --prebuilt      install what out/ holds (built on another machine)
#   --destdir DIR   only copy the files, under DIR, for making a package
#
# For --wm, CC and PKG_CONFIG choose the C compiler (cc, clang or gcc) and
# pkg-config.
#
# On Guix System it installs the Guix package and prints what to add to the
# system config. What each step does by hand: doc/INSTALL.md.
set -eu
umask 022

go_version=1.27.5
go_sum_amd64=174b28eaedab04ef98bf14ee72d24122d14f66fcde618c76028b61d9f88fff91
p9p_commit=b379c7cc9dd9a810a9873d444e9742fcad3f5997	# the one Guix has
wlr_commit=1106a4a1c57562ddd438c547da4c0d6dc150d624
links="rfork newns bind mount import rexport rcpu unmount ns"

say() { printf '%s\n' "$*"; }
step() { printf '\n== %s\n' "$*"; }
warn() { printf 'warning: %s\n' "$*" >&2; }
die() { printf 'install.sh: %s\n' "$*" >&2; exit 1; }
have() { command -v "$1" >/dev/null 2>&1; }

cd "$(dirname "$0")"
self=$PWD/install.sh
PATH=$PATH:/usr/local/sbin:/usr/sbin:/sbin

wm= init= user= prefix=/usr/local destdir= mode=install stage= prebuilt=
plan9=${PLAN9:-} p9src=	# plan9port: where it is or goes, and our build of it if any
while [ $# -gt 0 ]; do
	case $1 in
	--init|--user|--prefix|--destdir|--stage|--plan9|--p9src)
		[ $# -ge 2 ] || die "$1 needs a value"
		case $1 in
		--init) init=$2;; --user) user=$2;; --prefix) prefix=$2;;
		--destdir) destdir=$2;; 
		--stage) stage=$2;; --plan9) plan9=$2;; --p9src) p9src=$2;;	# from as_root
		esac
		shift;;
	--wm) wm=1;;
	--build-only) mode=build;;
	--prebuilt) prebuilt=1;;
	--uninstall) mode=uninstall;;
	-h|--help) sed -n '2,/^set -eu/{/^set -eu/d;s/^# \{0,1\}//;p;}' "$self"; exit 0;;
	*) die "unknown option $1 (see --help)";;
	esac
	shift
done
case $prefix in /*[!A-Za-z0-9/._-]*|[!/]*|/) die "--prefix must be a plain absolute path";; esac
case $destdir in ''|/*) ;; *) destdir=$PWD/$destdir;; esac
[ -n "$user" ] || user=${SUDO_USER:-${DOAS_USER:-$(id -un)}}
id "$user" >/dev/null 2>&1 || die "no user $user"
bin=$prefix/bin

# ---- what is this machine? ----

os= like=
if [ -r /etc/os-release ]; then
	os=$(. /etc/os-release; echo "${ID:-}")
	like=" $os $(. /etc/os-release; echo "${ID_LIKE:-}") "
fi

find_init() {
	pid1=$(cat /proc/1/comm 2>/dev/null || true)
	if [ -d /run/systemd/system ]; then echo systemd
	elif [ -d /run/openrc ]; then echo openrc
	elif [ "$pid1" = dinit ]; then echo dinit
	elif [ "$pid1" = runit ] || [ -d /run/runit ]; then echo runit
	elif [ "$pid1" = init ] && [ -d /etc/init.d ]; then echo sysv
	else echo none
	fi
}
[ -n "$init" ] || init=$(find_init)
case $init in systemd|openrc|runit|dinit|sysv|none) ;; *) die "unknown init system $init";; esac

# as_root STAGE: run this script's root part. One password for each.
as_root() {
	set -- sh "$self" --stage "$1" --init "$init" --user "$user" --prefix "$prefix" \
		--plan9 "$plan9" --p9src "$p9src" ${wm:+--wm}
	if [ "$(id -u)" = 0 ]; then "$@"
	elif have sudo; then sudo "$@"
	elif have doas; then doas "$@"
	else die "this part needs root, and there is no sudo or doas: run ./install.sh --user $user as root"
	fi
}

# ---- building, as the user ----

cache=${XDG_CACHE_HOME:-${HOME:-/root}/.cache}/plan9linux

fetch() {	# fetch URL FILE
	if have curl; then curl -fL --progress-bar -o "$2" "$1"
	elif have wget; then wget -O "$2" "$1"
	else die "need curl or wget to download $1"
	fi
}

find_go() {	# sets go: the system's if new enough, else go.dev's own build
	go=go
	if have go; then
		v=$(GOTOOLCHAIN=local go env GOVERSION 2>/dev/null | sed 's/^go//; s/[^0-9.].*//')
		major=${v%%.*} minor=${v#*.} minor=${minor%%.*}
		if [ "${major:-0}" -gt 1 ] || { [ "${major:-0}" = 1 ] && [ "${minor:-0}" -ge 27 ]; }; then return; fi
	fi
	go=$cache/go$go_version/go/bin/go
	[ ! -x "$go" ] || return 0
	step "Getting Go $go_version into $cache (no Go 1.27 or newer here)"
	mkdir -p "$cache"
	rm -rf "$cache/go.part"; mkdir "$cache/go.part"
	fetch "https://go.dev/dl/go$go_version.linux-amd64.tar.gz" "$cache/go.tar.gz"
	echo "$go_sum_amd64  $cache/go.tar.gz" | sha256sum -c - || die "bad checksum on the Go download"
	tar -C "$cache/go.part" -xzf "$cache/go.tar.gz"
	rm -rf "$cache/go$go_version" "$cache/go.tar.gz"
	mv "$cache/go.part" "$cache/go$go_version"
}

build_tools() {
	find_go
	step "Building p9, p9d, p9mountd"
	mkdir -p out
	CGO_ENABLED=0 GOTOOLCHAIN=local "$go" build -trimpath -o out/ ./cmd/p9 ./cmd/p9d ./cmd/p9mountd
}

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
	step "Building plan9port, for $plan9 (some minutes)"
	src=$cache/plan9port
	fetch_commit https://github.com/9fans/plan9port $p9p_commit "$src"
	# no X11 display driver: p9wm takes its place, and it needs X11's headers
	echo 'WSYSTYPE=nowsys' >"$src/LOCAL.config"
	(cd "$src" && env -u PLAN9 CC9="$CC" ./INSTALL -b -r "$plan9") >"$cache/plan9port.log" 2>&1 ||
		{ tail -n 20 "$cache/plan9port.log"; die "plan9port didn't build; see $cache/plan9port.log"; }
	# its INSTALL can stop half way and still report success
	for f in lib/libmemdraw.a bin/9term bin/acme; do
		[ -f "$src/$f" ] || die "plan9port's build made no $f; see $cache/plan9port.log"
	done
	p9src=$src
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

build_wm() {
	. ./cc.sh	# after install_deps: it may have installed them
	have "${CC%% *}" || die "no C compiler: install clang or gcc, or set CC"
	find_lua	# first: plan9port takes minutes
	if find_plan9; then
		[ -x "$plan9/bin/9term" ] || warn "the plan9port in $plan9 has no 9term"
	else build_plan9port
	fi
	find_wlr
	p9build=${p9src:-$plan9}
	step "Building p9wm and p9wl"
	CGO_ENABLED=1 CGO_CFLAGS="-I$p9build/include -O2" CGO_LDFLAGS="-L$p9build/lib" \
		GOTOOLCHAIN=local "$go" build -trimpath -o out/ ./cmd/p9wm
	sh p9wl/build.sh out/p9wl
	sh ports/build.sh out/p9way
	sed "s|@PLAN9@|$plan9|; s|@FOOT@|/usr|; s|@WLBIN@|/usr/bin|" etc/p9run >out/p9run
}

# ---- root: distribution packages for --wm ----

install_deps() {
	step "Installing libraries for p9wm with the package manager"
	# extra: nice to have, or missing in some releases; tried one by one
	extra="foot wmenu xwayland xorg-x11-server-Xwayland xorg-xwayland xwayland-satellite"
	cc=gcc		# unless there is a compiler already, or $CC names one
	if [ -n "${CC:-}" ] || have cc || have clang || have gcc; then cc=; fi
	case $like in
	*" debian "*|*" ubuntu "*)
		export DEBIAN_FRONTEND=noninteractive
		apt-get update
		pkg="apt-get install -y --no-install-recommends"
		$pkg $cc libc6-dev git ca-certificates pkg-config perl procps libpixman-1-dev liblua5.4-dev \
			libdrm-dev libgbm-dev libegl-dev libgles-dev libseat-dev libinput-dev libudev-dev libxkbcommon-dev \
			libwayland-dev libwayland-bin wayland-protocols
		extra="wlr-protocols $extra";;
	*" fedora "*|*" rhel "*)
		pkg="dnf install -y"
		$pkg $cc git pkgconf-pkg-config perl procps-ng pixman-devel libdrm-devel mesa-libgbm-devel libglvnd-devel libseat-devel \
			libinput-devel systemd-devel libxkbcommon-devel wayland-devel wayland-protocols-devel
		$pkg lua5.4-devel || $pkg lua-devel	# not compat-lua-devel: that is 5.1
		extra="wlr-protocols-devel $extra";;
	*" arch "*)
		pkg="pacman -S --needed --noconfirm"
		$pkg $cc git pkgconf perl procps-ng pixman lua54 libdrm mesa libglvnd seatd libinput systemd-libs \
			libxkbcommon wayland wayland-protocols wlr-protocols;;
	*" suse "*|*" opensuse "*)
		pkg="zypper --non-interactive install --no-recommends"
		$pkg $cc git pkgconf perl procps libpixman-1-0-devel lua54-devel libdrm-devel libgbm-devel Mesa-libEGL-devel Mesa-libGLESv3-devel seatd-devel \
			libinput-devel libudev-devel libxkbcommon-devel wayland-devel wayland-protocols-devel
		extra="wlr-protocols-devel $extra";;
	*" alpine "*)
		pkg="apk add"
		$pkg $cc musl-dev linux-headers git perl pkgconf procps pixman-dev lua5.4-dev libdrm-dev mesa-dev libseat-dev \
			libinput-dev eudev-dev libxkbcommon-dev wayland-dev wayland-protocols
		extra="wlr-protocols $extra";;
	*" void "*)
		pkg="xbps-install -Sy"
		$pkg $cc git pkg-config perl procps-ng pixman-devel lua54-devel libdrm-devel libgbm-devel libglvnd-devel libseat-devel \
			libinput-devel eudev-libudev-devel libxkbcommon-devel wayland-devel wayland-protocols
		extra="wlr-protocols $extra";;
	*)
		warn "don't know this distribution's packages; doc/INSTALL.md lists what p9wm needs"
		return 0;;
	esac
	for p in $extra; do $pkg "$p" || warn "no package $p"; done
}

# ---- root: files ----

put() {	# put MODE FILE DEST: replace DEST at once, even if it is running
	mkdir -p "$(dirname "$3")"
	cp "$2" "$3.new"
	chmod "$1" "$3.new"
	[ "$(id -u)" != 0 ] || chown 0:0 "$3.new"
	mv -f "$3.new" "$3"
}

put_etc() {	# put_etc MODE FILE DEST: the same, with the real path of p9mountd
	t=$(mktemp)
	sed "s|/usr/local/bin/|$bin/|g" "$2" >"$t"
	put "$1" "$t" "$3"
	rm -f "$t"
}

install_files() {	# under $destdir
	step "Installing in $destdir$bin"
	for f in p9 p9d p9mountd; do put 755 out/$f "$destdir$bin/$f"; done
	mkdir -p "$destdir$bin/9"
	for l in $links; do ln -sf ../p9 "$destdir$bin/9/$l"; done
	if [ -n "$wm" ]; then
		for f in p9wm p9wl p9way p9run; do put 755 out/$f "$destdir$bin/$f"; done
		if [ -n "$p9src" ]; then
			step "Installing plan9port in $destdir$plan9"
			new=$destdir$plan9.new
			rm -rf "$new"; mkdir -p "$new"
			(cd "$p9src" && tar -cf - --exclude=.git --exclude='*.o' .) | (cd "$new" && tar -xf -)
			[ "$(id -u)" != 0 ] || chown -R 0:0 "$new"
			mv "$new" "$destdir$plan9"
		fi
	fi
}

runit_dirs() {	# sets sv, enabled
	sv=/etc/sv
	[ ! -d /etc/runit/sv ] || sv=/etc/runit/sv	# Artix
	enabled=/var/service
	for d in /etc/runit/runsvdir/default /etc/service; do
		if [ -d $d ]; then enabled=$d; break; fi
	done
}

service_files() {	# under $destdir
	case $init in
	systemd) put_etc 644 etc/p9mountd.service "$destdir/etc/systemd/system/p9mountd.service";;
	openrc) put_etc 755 etc/p9mountd.openrc "$destdir/etc/init.d/p9mountd";;
	sysv) put_etc 755 etc/p9mountd.sysv "$destdir/etc/init.d/p9mountd";;
	dinit) put_etc 644 etc/p9mountd.dinit "$destdir/etc/dinit.d/p9mountd";;
	runit) runit_dirs; put_etc 755 etc/p9mountd.runit "$destdir$sv/p9mountd/run";;
	esac
}

# ---- root: the group, the service, the kernel ----

add_group() {
	step "Group p9"
	if ! grep -q '^p9:' /etc/group; then
		if have groupadd; then groupadd --system p9; else addgroup -S p9; fi
	fi
	if [ "$user" = root ]; then
		warn "p9mountd serves ordinary users, not root: add one with --user NAME"
	elif ! id -nG "$user" | tr ' ' '\n' | grep -qx p9; then
		if have usermod; then usermod -aG p9 "$user"; else addgroup "$user" p9; fi
		say "$user is now in group p9"
	fi
}

start_service() {
	step "Starting p9mountd ($init)"
	case $init in
	systemd)
		systemctl daemon-reload
		systemctl enable p9mountd
		systemctl restart p9mountd;;
	openrc)
		rc-update add p9mountd default
		rc-service p9mountd restart;;
	sysv)
		if have update-rc.d; then update-rc.d p9mountd defaults
		elif have chkconfig; then chkconfig --add p9mountd
		else warn "start /etc/init.d/p9mountd at boot yourself, e.g. from rc.local"
		fi
		/etc/init.d/p9mountd restart;;
	dinit)
		dinitctl enable p9mountd
		dinitctl restart p9mountd 2>/dev/null || dinitctl start p9mountd;;
	runit)
		runit_dirs
		ln -sfn "$sv/p9mountd" "$enabled/p9mountd"
		sleep 6		# runsvdir looks every 5 seconds
		sv restart p9mountd >/dev/null 2>&1 || true;;
	none)
		say "No init system that this script knows. Have yours run, as root, at boot:"
		say "  $bin/p9mountd -group p9";;
	esac
}

sysctl_is() { [ "$(cat "/proc/sys/$1" 2>/dev/null)" = "$2" ]; }

kernel() {
	step "Kernel"
	if ! grep -qw 9p /proc/filesystems; then
		if modprobe 9p 2>/dev/null; then modprobe 9pnet_fd 2>/dev/null || true
		else warn "this kernel ($(uname -r)) has no 9p file system: mounts will fail"
		fi
	fi
	if sysctl_is kernel/apparmor_restrict_unprivileged_userns 1; then
		# Ubuntu: a program may use user namespaces if a profile says so
		cat >/etc/apparmor.d/plan9linux-p9 <<-X
			# Lets p9 (rfork) make user namespaces. Installed by Plan9Linux's install.sh.
			abi <abi/4.0>,
			include <tunables/global>
			profile plan9linux-p9 $bin/p9 flags=(unconfined) {
			  userns,
			}
		X
		if apparmor_parser -r /etc/apparmor.d/plan9linux-p9; then say "AppArmor: $bin/p9 may use user namespaces"
		else warn "AppArmor refused the profile: rfork will fail"
		fi
	fi
	if sysctl_is kernel/unprivileged_userns_clone 0 || sysctl_is user/max_user_namespaces 0; then
		warn "user namespaces are off here: rfork will fail. To allow them:"
		warn "  sysctl kernel.unprivileged_userns_clone=1 user.max_user_namespaces=10000"
	fi
}

check() {	# as the user, with the new group: mount /net and list it
	[ "$user" != root ] && [ "$init" != none ] || return 0
	step "Checking, as $user"
	i=0
	until [ -S /run/p9mountd.sock ] || [ $i = 10 ]; do sleep 1; i=$((i+1)); done
	got=$(su -s /bin/sh "$user" -c '
		cd /; d=$(mktemp -d); export P9SRV=$d/srv
		"$0/p9d" -srv "$P9SRV" 2>"$d/log" & p=$!
		i=0; until [ -S "$P9SRV/p9d" ] || [ $i = 20 ]; do sleep 1; i=$((i+1)); done
		"$0/p9" rfork sh -c "\"$0/p9\" mount /srv/net /net && ls /net" 2>&1
		kill $p; rm -rf "$d"' "$bin" </dev/null | tr '\n' ' ') || true
	if [ "$got" = "cs dns tcp udp " ]; then say "works: /net has $got"
	else warn "mounting /net failed: $got"; return 1
	fi
}

uninstall() {
	step "Removing Plan9Linux from $bin"
	case $init in
	systemd) systemctl disable --now p9mountd 2>/dev/null || true;;
	openrc) rc-service p9mountd stop || true; rc-update del p9mountd default || true;;
	sysv) [ ! -x /etc/init.d/p9mountd ] || /etc/init.d/p9mountd stop || true;;
	dinit) dinitctl stop p9mountd || true; dinitctl disable p9mountd || true;;
	runit) runit_dirs; sv down p9mountd || true; rm -f "$enabled/p9mountd"; rm -rf "$sv/p9mountd";;
	esac
	rm -f /etc/systemd/system/p9mountd.service /etc/init.d/p9mountd /etc/dinit.d/p9mountd /run/p9mountd.sock
	if [ -f /etc/apparmor.d/plan9linux-p9 ]; then
		apparmor_parser -R /etc/apparmor.d/plan9linux-p9 || true
		rm -f /etc/apparmor.d/plan9linux-p9
	fi
	[ "$init" != systemd ] || systemctl daemon-reload
	[ "$init" != sysv ] || ! have update-rc.d || update-rc.d p9mountd remove
	for l in $links; do rm -f "$bin/9/$l"; done
	rmdir "$bin/9" 2>/dev/null || true
	for f in p9 p9d p9mountd p9wm p9wl p9way p9run; do rm -f "$bin/$f"; done
	say "Left in place: group p9, packages from your distribution, and $prefix/plan9 if --wm built it."
}

# ---- the root parts, called back by as_root ----

case $stage in
deps) install_deps; exit;;
uninstall) uninstall; exit;;
install)
	install_files
	service_files
	add_group
	kernel
	start_service
	check
	exit;;
'') ;;
*) die "unknown stage $stage";;
esac

# ---- main ----

if [ -e /run/current-system ] && have guix && [ -z "$destdir" ] && [ $mode = install ]; then
	f=guix-tools.scm
	[ -z "$wm" ] || f=guix.scm
	step "Guix System: installing $f in your profile"
	guix package -f $f
	cat <<-X

		For mounting, p9mountd must be in your system config:

		  (load "$PWD/etc/p9mountd-service.scm")
		  groups:    (user-group (name "p9") (system? #t))
		  $user:  add "p9" to supplementary-groups
		  services:  add p9mountd-service

		Then: sudo guix system reconfigure YOUR-CONFIG.scm, and log in again.
	X
	exit
fi
[ "$os" != nixos ] || die "NixOS has no $prefix or writable /etc; this script can't install there"
[ "$(uname -s) $(uname -m)" = "Linux x86_64" ] || die "only Linux on x86_64 is supported"

if [ $mode = uninstall ]; then as_root uninstall; exit; fi

if [ -n "$prebuilt" ]; then
	for f in p9 p9d p9mountd ${wm:+p9wm p9wl p9way p9run}; do
		[ -x out/$f ] || [ $f = p9run ] || die "--prebuilt: no out/$f"
	done
	[ -z "$wm" ] || find_plan9 || die "--prebuilt --wm: no plan9port here; set PLAN9 or build without --prebuilt"
else
	if [ -n "$wm" ] && [ $mode = install ] && [ -z "$destdir" ]; then as_root deps; fi
	build_tools
	[ -z "$wm" ] || build_wm
fi
if [ $mode = build ]; then say "Built in out/"; exit; fi
if [ -n "$destdir" ]; then install_files; service_files; exit; fi

as_root install
cat <<-X

	Installed. Log out and in again (for group p9), then:

	  p9d &                          # once per login
	  export PATH="$bin/9:\$PATH"
	  rfork                          # a shell in its own namespace
	  mount /srv/net /net && ls /net
X
[ -z "$wm" ] || say '
p9wm: on a text console (Ctrl-Alt-F2), run p9run. Ctrl-Alt-Backspace quits.'
