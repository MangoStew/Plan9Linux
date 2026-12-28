#!/bin/sh
# Install Plan9Linux on this machine. Run it as yourself, in the source
# directory; it uses sudo or doas for the steps that need root, and says what
# it will do to your packages and services before it does it.
#
#   ./install.sh                 asks if you want the desktop (p9wm) too
#   ./install.sh --wm            with the desktop
#   ./install.sh --tools         only p9, p9d and p9mountd: /net, namespaces,
#                                other machines' files. No C compiler needed
#   ./install.sh --check         only say what the desktop needs and has here
#   ./install.sh --update        build and install this version over the one that is
#                                here, the desktop too if it is: no questions, no
#                                looking at packages and services, no trying out.
#                                Without options too, if all of it is installed
#   ./install.sh --reinstall     with all of that: remove what is installed, and build
#                                and install it again. Settings, packages and plan9port stay
#   ./install.sh --uninstall     remove all of it; with --wm only the desktop
#
#   --yes           don't ask: the desktop with the defaults, and the options below
#   --init NAME     systemd, openrc, runit, dinit, sysv or none
#                   (default: what is running)
#   --user NAME     who may use it (default: you)
#   --prefix DIR    default /usr/local
#   --build-only    build into out/ and stop, needing no root
#   --prebuilt      install what out/ holds (built on another machine)
#   --destdir DIR   only copy the files, under DIR, for making a package
#
# For the desktop:
#   --parts LIST    terminal,x,lock; or none (default: terminal,x,lock)
#   --seat NAME     seatd or elogind, if neither runs (default: seatd);
#                   none: leave that to me
#   --no-udev       leave the device manager alone
#   CC, PKG_CONFIG  in the environment: the C compiler (cc, clang or gcc), pkg-config
#
# On Guix System it installs the Guix package and prints what to add to the
# system config. What each step does by hand: doc/INSTALL.org.
set -eu
umask 022

cd "$(dirname "$0")"
self=$PWD/install.sh
. ./etc/install/lib.sh

wm= tools= setup= init= user= prefix=/usr/local destdir= mode=install stage= prebuilt= reinstall= update=
yes= parts= seat= noudev=
while [ $# -gt 0 ]; do
	case $1 in
	--init|--user|--prefix|--destdir|--stage|--parts|--seat)
		[ $# -ge 2 ] || die "$1 needs a value"
		case $1 in
		--init) init=$2 setup=1;; --user) user=$2 setup=1;; --prefix) prefix=$2;; --destdir) destdir=$2;;
		--parts) parts=$2;; --seat) seat=$2;;
		--stage) stage=$2;;	# from root_stage
		esac
		shift;;
	--wm) wm=1;;
	--tools) tools=1;;
	--check) mode=check;;
	--yes|-y) yes=1;;
	--no-udev) noudev=1;;
	--build-only) mode=build;;
	--prebuilt) prebuilt=1;;
	--reinstall) reinstall=1;;
	--update) update=1;;
	--uninstall) mode=uninstall;;
	-h|--help) usage; exit 0;;
	*) die "unknown option $1 (see --help)";;
	esac
	shift
done
[ -z "$tools" ] || [ -z "$wm$parts$seat$noudev" ] || die "--tools is without the desktop: --wm, --parts, --seat and --no-udev don't go with it"
[ -z "$parts$seat$noudev" ] || wm=1
if [ -n "$update" ]; then
	[ -z "$reinstall" ] || die "--update or --reinstall, not both"
	[ -z "$parts$seat$noudev" ] || die "--update asks and changes nothing: --parts, --seat and --no-udev don't go with it"
	[ $mode = install ] && [ -z "$destdir" ] || die "--update doesn't go with --check, --build-only, --destdir or --uninstall"
fi
check_options

has_tools() { [ -x "$bin/p9" ] && [ -x "$bin/p9d" ] && [ -x "$bin/p9mountd" ]; }
has_wm() { [ -x "$bin/p9wm" ]; }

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
	say "Left in place: group p9, packages from your distribution, and $prefix/plan9 if it was built here."
}

# ---- the root parts, called back by root_stage ----

case $stage in
uninstall) uninstall; exit;;
update)
	install_files
	service_files
	start_service
	exit;;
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

if [ $mode = check ]; then exec sh ./etc/install/wm.sh --check --init "$init" --user "$user" --prefix "$prefix"; fi

# What is installed already is only brought up to date. An option that says how
# to set up the desktop, or another init system or user, wants all of it.
if [ $mode = install ] && [ -z "$destdir$reinstall" ] && ! on_guix; then
	if [ -n "$update" ]; then
		has_tools || die "nothing to update in $bin: run ./install.sh"
		[ -z "$wm" ] || has_wm || die "no p9wm in $bin to update: run ./install.sh --wm"
		[ -n "$tools" ] || ! has_wm || wm=1
		[ -n "$wm" ] || tools=1
	elif [ -z "$parts$seat$noudev$setup" ] && has_tools; then
		if [ -n "$tools" ]; then update=1
		elif has_wm; then update=1 wm=1
		fi
	fi
	[ -z "$update" ] || say "Installed already: only updating it. For all the checks and questions: ./install.sh --reinstall"
fi

if [ $mode != uninstall ] && [ -z "$wm$tools" ]; then
	if [ -n "$yes" ]; then wm=1
	else
		printf 'The desktop (p9wm) too? Without it: /net, namespaces and other machines, by p9 and p9d. [Y/n] '
		read -r a || { echo; die "no answer: say --wm or --tools"; }
		case ${a:-y} in [Yy]*) wm=1;; esac
	fi
fi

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

if [ $mode = uninstall ]; then
	[ -z "$tools" ] || die "the desktop needs the tools: --uninstall removes both, --uninstall --wm only the desktop"
	[ -z "$wm" ] || exec sh ./etc/install/wm.sh --uninstall --init "$init" --user "$user" --prefix "$prefix"
	root_stage uninstall; exit
fi

wm() {	# go on with p9wm, if asked for
	[ -n "$wm" ] || exit 0
	step "Now the desktop, p9wm"
	set -- --init "$init" --user "$user" --prefix "$prefix"
	[ $mode != build ] || set -- "$@" --build-only
	[ -z "$prebuilt" ] || set -- "$@" --prebuilt
	[ -z "$reinstall" ] || set -- "$@" --reinstall
	[ -z "$update" ] || set -- "$@" --update
	[ -z "$destdir" ] || set -- "$@" --destdir "$destdir"
	[ -z "$yes" ] || set -- "$@" --yes
	[ -z "$parts" ] || set -- "$@" --parts "$parts"
	[ -z "$seat" ] || set -- "$@" --seat "$seat"
	[ -z "$noudev" ] || set -- "$@" --no-udev
	exec sh ./etc/install/wm.sh "$@"
}

if [ -n "$prebuilt" ]; then
	for f in p9 p9d p9mountd; do [ -x out/$f ] || die "--prebuilt: no out/$f"; done
else build_tools
fi
if [ $mode = build ]; then say "Built in out/"; wm; fi
if [ -n "$destdir" ]; then install_files; service_files; wm; fi

if [ -n "$update" ]; then
	root_stage update
	[ -n "$wm" ] || say "Updated."
	wm
fi

root_stage ${reinstall:+re}install
cat <<-X

	Installed. Log out and in again (for group p9), then:

	  p9d &                          # once per login
	  export PATH="$bin/9:\$PATH"
	  rfork                          # a shell in its own namespace
	  mount /srv/net /net && ls /net
X
[ -n "$wm" ] || say '
For the desktop: ./install.sh --wm'
wm
