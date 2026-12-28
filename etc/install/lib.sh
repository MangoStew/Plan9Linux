# What install.sh and wm.sh, here, share; they source it, at the top of the source.

go_version=1.27.5
go_sum_amd64=174b28eaedab04ef98bf14ee72d24122d14f66fcde618c76028b61d9f88fff91
links="rfork newns bind mount import rexport rcpu unmount ns"
wm_programs="p9wm p9wl p9way p9view p9run p9msg p9panel p9menu p9ui p9desk p9session p9settings p9notify p9greet p9mcp p9auth p9login p9xfce p9rice"
session_file=/usr/share/wayland-sessions/p9wm.desktop

say() { printf '%s\n' "$*"; }
step() { printf '\n== %s\n' "$*"; }
warn() { printf 'warning: %s\n' "$*" >&2; }
die() { printf '%s: %s\n' "install.sh" "$*" >&2; trap - EXIT; exit 1; }
# set -e ends a script without a word. (With $stage, who called says it.)
trap 'r=$?; [ $r = 0 ] || [ -n "$stage" ] || printf "%s: stopped by the error above; what comes after it was not done\n" "install.sh" >&2
	[ $r = 0 ] || [ -n "$stage" ] || [ -z "$update" ] || printf "If it lacks a package: ./install.sh --reinstall looks for those.\n" >&2' EXIT
have() { command -v "$1" >/dev/null 2>&1; }
usage() { sed -n '2,/^set -eu/{/^set -eu/d;s/^# \{0,1\}//;p;}' "$self"; }

PATH=$PATH:/usr/local/sbin:/usr/sbin:/sbin
cache=${XDG_CACHE_HOME:-${HOME:-/root}/.cache}/plan9linux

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
	elif [ "$pid1" = init ] && [ "$(basename "$(readlink -f /sbin/init)")" = dinit ]; then
		echo dinit	# eweOS starts it by a link called init
	elif [ "$pid1" = runit ] || [ -d /run/runit ]; then echo runit
	elif [ "$pid1" = init ] && [ -d /etc/init.d ]; then echo sysv
	else echo none
	fi
}

check_options() {	# prefix, destdir, user, init: the ones both scripts take
	case $prefix in /*[!A-Za-z0-9/._-]*|[!/]*|/) die "--prefix must be a plain absolute path";; esac
	case $destdir in ''|/*) ;; *) destdir=$PWD/$destdir;; esac
	[ -n "$user" ] || user=${SUDO_USER:-${DOAS_USER:-$(id -un)}}
	id "$user" >/dev/null 2>&1 || die "no user $user"
	[ -n "$init" ] || init=$(find_init)
	case $init in systemd|openrc|runit|dinit|sysv|none) ;; *) die "unknown init system $init";; esac
	bin=$prefix/bin
}

check_machine() {
	[ "$os" != nixos ] || [ -n "$destdir" ] || die "NixOS has no $prefix or writable /etc; this script can't install there"
	[ "$(uname -s) $(uname -m)" = "Linux x86_64" ] || die "only Linux on x86_64 is supported"
}

on_guix() { [ -e /run/current-system ] && have guix; }

as_root() {	# as_root COMMAND...
	if [ "$(id -u)" = 0 ]; then "$@"
	elif have sudo; then sudo "$@"
	elif have doas; then doas "$@"
	else die "this part needs root, and there is no sudo or doas: run it as root, with --user $user"
	fi
}

# ---- building, as the user ----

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

# ---- root: files, groups, services ----

put() {	# put MODE FILE DEST: replace DEST at once, even if it is running
	mkdir -p "$(dirname "$3")"
	cp "$2" "$3.new"
	[ "$(id -u)" != 0 ] || chown 0:0 "$3.new"
	chmod "$1" "$3.new"	# last: chown clears setuid
	mv -f "$3.new" "$3"
}

join_group() {	# join_group USER GROUP
	! id -nG "$1" | tr ' ' '\n' | grep -qx "$2" || return 0
	if have usermod; then usermod -aG "$2" "$1"; else addgroup "$1" "$2"; fi
	say "$1 is now in group $2"
}

dinit_enable() {	# start NAME now and at boot. dinitctl fails if it is enabled already
	if out=$(LC_ALL=C dinitctl enable "$1" 2>&1); then say "$out"; return; fi
	case $out in *"already enabled"*) dinitctl start "$1";; *) say "$out" >&2; return 1;; esac
}

runit_dirs() {	# sets sv, enabled
	sv=/etc/sv
	[ ! -d /etc/runit/sv ] || sv=/etc/runit/sv	# Artix
	enabled=/var/service
	for d in /etc/runit/runsvdir/default /etc/service; do
		if [ -d $d ]; then enabled=$d; break; fi
	done
}

remove_wm() {	# as root
	for f in $wm_programs; do rm -f "$bin/$f"; done
	rm -rf "$prefix/share/plan9linux"
	rm -f "$session_file"
}
