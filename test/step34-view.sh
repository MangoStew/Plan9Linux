#!/bin/sh
# Step-34 test: p9view, setuid root, in a VM: windows of p9wm -ns with /wm and
# sudo, and what a user may try with a setuid program; and p9greet under the
# real greetd; and p9invite with a real sshd. It needs QEMU, and
# Guix: the VM runs the host's kernel and /gnu/store. Nothing here is root.
#   ./dev.sh ./build.sh && ./dev.sh test/step34-view.sh [windows|hand|without|greetd|guest|guestbb ...]
# Each part has a VM of its own; they run at the same time.
cd "$(dirname "$0")/.." || exit 1
. ./cc.sh
T=$(mktemp -d "${TMPDIR:-/tmp}/p9wm.XXXXXX") || exit 1
trap 'kill $(jobs -p) 2>/dev/null; rm -rf "$T"' EXIT
qemu=$(command -v qemu-system-x86_64) || qemu=$(guix build qemu-minimal | head -n 1)/bin/qemu-system-x86_64
k=/run/booted-system/kernel
mkdir -p "$T/i/mod" "$T/t/bin" || exit 1
n=10
for m in $(for m in virtio_pci 9pnet_virtio 9p 9pnet_fd; do
	/run/current-system/profile/bin/modprobe -d $k --show-depends $m; done | awk '$1 == "insmod" && !had[$2]++ { print $2 }'); do
	n=$((n+1)); b=${m##*/}
	case $b in *.zst) zstd -dcq <"$m";; *.gz) gzip -dc "$m";; *) cat "$m";; esac >"$T/i/mod/$n-${b%%.ko*}.ko"
done
go build -o "$T/i/init" ./test/vminit || exit 1
(cd "$T/i" && find . | "$(guix build cpio | head -n 1)/bin/cpio" -o -H newc --quiet) >"$T/initrd" || exit 1

real() { readlink -f "$(command -v "$1")"; }
python=$(command -v python3 >/dev/null && real python3 || echo "$(guix build python-minimal | tail -n 1)/bin/python3")
sudo=$(guix build sudo | tail -n 1)
pam=$($PKG_CONFIG --variable=libdir pam)/security
ln -s "$(real bash)" "$T/t/bash"
cp bin/p9 bin/p9d bin/p9mountd bin/p9view bin/p9wm bin/p9greet bin/p9ui bin/p9msg bin/p9desk gui/session/p9run experiments/p9invite etc/p9wm.desktop "$T/t/bin/"
cp test/step34-inside.sh "$T/t/inside.sh"
cat >"$T/t/env" <<X
export PATH=/usr/local/bin:$GUIX_ENVIRONMENT/bin:$PLAN9/bin:$(dirname "$python")
export SHADOW=$(guix build shadow | tail -n 1) BUSYBOX=$(guix build busybox | tail -n 1)/bin/busybox
PATH=\$PATH:$(dirname "$(real ssh)"):$(dirname "$(real sshd)")
export GUIX_ENVIRONMENT=$GUIX_ENVIRONMENT PLAN9=$PLAN9 CC= SUDO=$sudo/bin/sudo GREETD=$(guix build greetd | tail -n 1)/sbin/greetd PAM=$pam UTIL=$(guix build util-linux | while read -r d; do [ -x "$d/bin/unshare" ] && echo "$d"; done)
X
kvm=; [ ! -w /dev/kvm ] || kvm="-accel kvm -cpu host"
vm() {	# PART: its console goes to $T/PART
	mkdir "$T/$1.t" && cp -a "$T/t/." "$T/$1.t" && echo "PART=$1" >>"$T/$1.t/env"
	timeout 120 "$qemu" $kvm -m 1024 -smp 2 -nographic -no-reboot -nic none \
		-kernel $k/bzImage -initrd "$T/initrd" -append "console=ttyS0 loglevel=4 panic=-1" \
		-virtfs local,path=/gnu/store,mount_tag=store,security_model=none,readonly=on,multidevs=remap \
		-virtfs local,path="$T/$1.t",mount_tag=t,security_model=none,readonly=on \
		</dev/null 2>&1 | tr -d '\r' >"$T/$1"
}
parts=${*:-windows hand without greetd guest guestbb}
for p in $parts; do vm $p & done
wait
r=0
for p in $parts; do
	echo "== $p"
	grep -aE '^(PASS|FAIL)|^[0-9]+ passed' "$T/$p"
	grep -aqE '^[1-9][0-9]* passed, 0 failed$' "$T/$p" || { r=1; echo "--- the VM's console"; grep -avE '^(PASS|FAIL)' "$T/$p" | tail -n 60; }
done
exit $r
