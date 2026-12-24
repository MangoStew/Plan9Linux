#!/bin/sh
# Install Plan9Linux's 9P part on this machine: p9, p9d, p9mountd and the
# p9mountd service. Run it as yourself, in the source directory; it uses sudo
# or doas for the steps that need root.
#
#   ./install.sh                 that; it needs no compiler, and Go it can get itself
#   ./install.sh --wm            and then ./setup-wm.sh, which adds p9wm:
#                                it asks what you want, and gets what is missing
#   ./install.sh --reinstall     remove what is installed, and build and install
#                                it all again; with --wm p9wm too. Settings,
#                                packages and plan9port stay
#   ./install.sh --uninstall     remove what these two scripts installed
#
#   --init NAME     systemd, openrc, runit, dinit, sysv or none
#                   (default: what is running)
#   --user NAME     who may mount (default: you)
#   --prefix DIR    default /usr/local
#   --build-only    build into out/ and stop, needing no root
#   --prebuilt      install what out/ holds (built on another machine)
#   --destdir DIR   only copy the files, under DIR, for making a package
#   --yes, --parts LIST, --seat NAME, --no-udev
#                   with --wm: for setup-wm.sh, see its --help
#
# On Guix System it installs the Guix package and prints what to add to the
# system config. What each step does by hand: doc/INSTALL.org.
set -eu
umask 022

cd "$(dirname "$0")"
self=$PWD/install.sh
. ./install-lib.sh

wm= init= user= prefix=/usr/local destdir= mode=install stage= prebuilt= reinstall=
yes= parts= seat= noudev=
while [ $# -gt 0 ]; do
	case $1 in
	--init|--user|--prefix|--destdir|--stage|--parts|--seat)
		[ $# -ge 2 ] || die "$1 needs a value"
		case $1 in
		--init) init=$2;; --user) user=$2;; --prefix) prefix=$2;; --destdir) destdir=$2;;
		--parts) parts=$2;; --seat) seat=$2;;
		--stage) stage=$2;;	# from root_stage
		esac
		shift;;
	--wm) wm=1;;
	--yes|-y) yes=1;;
	--no-udev) noudev=1;;
	--build-only) mode=build;;
	--prebuilt) prebuilt=1;;
	--reinstall) reinstall=1;;
	--uninstall) mode=uninstall;;
	-h|--help) usage; exit 0;;
	*) die "unknown option $1 (see --help)";;
	esac
	shift
done
[ -n "$wm" ] || [ -z "$parts$seat$noudev" ] || die "--parts, --seat and --no-udev go with --wm"
check_options

root_stage() {	# run this script's root part
	as_root sh "$self" --stage "$1" --init "$init" --user "$user" --prefix "$prefix"
}

# ---- building, as the user ----

build_tools() {
	find_go
	step "Building p9, p9d, p9mountd"
	mkdir -p out
	[ -z "$reinstall" ] || rm -f out/p9 out/p9d out/p9mountd
	CGO_ENABLED=0 GOTOOLCHAIN=local "$go" build -trimpath -o out/ ./9p/p9 ./9p/p9d ./9p/p9mountd
}

# ---- root: files ----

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
}

has_rc_target() {	# dinit on eweOS: early boot is done, / is writable. Not all have it
	for d in /etc /run /usr/local/lib /lib /usr/lib; do
		[ ! -f $d/dinit.d/rc.target ] || return 0
	done
	return 1
}

service_files() {	# under $destdir
	case $init in
	systemd) put_etc 644 etc/p9mountd.service "$destdir/etc/systemd/system/p9mountd.service";;
	openrc) put_etc 755 etc/p9mountd.openrc "$destdir/etc/init.d/p9mountd";;
	sysv) put_etc 755 etc/p9mountd.sysv "$destdir/etc/init.d/p9mountd";;
	dinit)
		put_etc 644 etc/p9mountd.dinit "$destdir/etc/dinit.d/p9mountd"
		! has_rc_target || echo "depends-on = rc.target" >>"$destdir/etc/dinit.d/p9mountd";;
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
	else join_group "$user" p9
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
		# stopped first, or it may not take a changed service file
		dinitctl stop p9mountd >/dev/null 2>&1 || true
		dinitctl reload p9mountd >/dev/null 2>&1 || true
		dinit_enable p9mountd;;
	runit)
		runit_dirs
		ln -sfn "$sv/p9mountd" "$enabled/p9mountd"
		sleep 6		# runsvdir looks every 5 seconds
		sv restart p9mountd >/dev/null 2>&1 || true;;
	none)
		say "No init system that this script knows. Have yours run, as root, at boot:"
		say "  $bin/p9mountd -group p9 -share";;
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

remove_tools() {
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
	for f in p9 p9d p9mountd; do rm -f "$bin/$f"; done
}

uninstall() {
	remove_tools
	remove_wm
	say "Left in place: group p9, packages from your distribution, and $prefix/plan9 if setup-wm.sh built it."
}

# ---- the root parts, called back by root_stage ----

case $stage in
uninstall) uninstall; exit;;
install|reinstall)
	[ $stage = install ] || remove_tools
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

if on_guix && [ -z "$destdir" ] && [ $mode = install ]; then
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
check_machine

if [ $mode = uninstall ]; then root_stage uninstall; exit; fi

wm() {	# go on with setup-wm.sh, if asked for
	[ -n "$wm" ] || exit 0
	step "Now p9wm: setup-wm.sh"
	set -- --init "$init" --user "$user" --prefix "$prefix"
	[ $mode != build ] || set -- "$@" --build-only
	[ -z "$prebuilt" ] || set -- "$@" --prebuilt
	[ -z "$reinstall" ] || set -- "$@" --reinstall
	[ -z "$destdir" ] || set -- "$@" --destdir "$destdir"
	[ -z "$yes" ] || set -- "$@" --yes
	[ -z "$parts" ] || set -- "$@" --parts "$parts"
	[ -z "$seat" ] || set -- "$@" --seat "$seat"
	[ -z "$noudev" ] || set -- "$@" --no-udev
	exec sh ./setup-wm.sh "$@"
}

if [ -n "$prebuilt" ]; then
	for f in p9 p9d p9mountd; do [ -x out/$f ] || die "--prebuilt: no out/$f"; done
else build_tools
fi
if [ $mode = build ]; then say "Built in out/"; wm; fi
if [ -n "$destdir" ]; then install_files; service_files; wm; fi

root_stage ${reinstall:+re}install
cat <<-X

	Installed. Log out and in again (for group p9), then:

	  p9d &                          # once per login
	  export PATH="$bin/9:\$PATH"
	  rfork                          # a shell in its own namespace
	  mount /srv/net /net && ls /net
X
[ -n "$wm" ] || say '
For p9wm, the window system: ./setup-wm.sh'
wm
