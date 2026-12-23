# Building on other distributions

For any Linux that isn't Guix System, on x86_64. `./install.sh` does all of
this for you (see `INSTALL.md`); this is the same by hand, for when it fails,
for packagers, and for distributions it doesn't know.

- **Tools only** (`/net`, namespaces, import and export): part 1. Needs Go and
  nothing else.
- **p9wm too** (the window system): parts 1 and 2. Needs a C compiler,
  plan9port and a dozen libraries.

How far this has been tried is at the end.

Get the source:

    git clone https://github.com/MangoStew/Plan9Linux && cd Plan9Linux

## Part 1: the tools

### Go 1.27 or newer

| Distribution | Go | |
|---|---|---|
| Arch, Alpine, Void, openSUSE Tumbleweed | 1.27 | package `go` |
| Fedora 44, Ubuntu 26.04 | 1.26 | too old |
| Debian 13 | 1.24 | too old |
| Ubuntu 24.04 | 1.22 | too old |

(As of 2026-12-22.) Where it is too old, take it from <https://go.dev/dl/>:

```sh
curl -LO https://go.dev/dl/go1.27.5.linux-amd64.tar.gz
echo "174b28eaedab04ef98bf14ee72d24122d14f66fcde618c76028b61d9f88fff91  go1.27.5.linux-amd64.tar.gz" | sha256sum -c
mkdir -p ~/.local && tar -C ~/.local -xzf go1.27.5.linux-amd64.tar.gz
export PATH="$HOME/.local/go/bin:$PATH"
```

### Build and install

In the source directory:

```sh
CGO_ENABLED=0 go build -trimpath -o out/ ./cmd/p9 ./cmd/p9d ./cmd/p9mountd

sudo install -d /usr/local/bin/9
sudo install -o root -g root -m 755 out/p9 out/p9d out/p9mountd /usr/local/bin/
for c in rfork newns bind mount import rexport rcpu unmount ns; do
	sudo ln -sf ../p9 /usr/local/bin/9/$c
done
```

The three programs are static: build them on one machine and copy them to
another if you like.

p9mountd accepts only a `p9d` that is owned by root, in directories that only
root can write to. One run from your home directory is refused.

### The group and the daemon

p9mountd runs as root and does the mounting, for members of the group `p9`.
Read "Who to put in group p9" in `INSTALL.md` before adding anyone.

```sh
sudo groupadd --system p9           # Alpine: addgroup -S p9
sudo usermod -aG p9 "$USER"         # Alpine: addgroup "$USER" p9
```

Log out and in again. Then start the daemon, by your init system:

**systemd**

```sh
sudo install -m 644 etc/p9mountd.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now p9mountd
```

**OpenRC** (Alpine, Gentoo)

```sh
sudo install -m 755 etc/p9mountd.openrc /etc/init.d/p9mountd
sudo rc-update add p9mountd default
sudo rc-service p9mountd start
```

**runit** (Void; Artix has `/etc/runit/sv` and `/etc/runit/runsvdir/default`)

```sh
sudo install -D -m 755 etc/p9mountd.runit /etc/sv/p9mountd/run
sudo ln -s /etc/sv/p9mountd /var/service/
```

**dinit**

```sh
sudo install -m 644 etc/p9mountd.dinit /etc/dinit.d/p9mountd
sudo dinitctl enable p9mountd
```

**SysV**: `etc/p9mountd.sysv` goes to `/etc/init.d/p9mountd`, mode 755; then
`update-rc.d p9mountd defaults` or `chkconfig --add p9mountd`.

**Any other**: have it run `/usr/local/bin/p9mountd -group p9` as root at boot.

### The kernel

- **9p**: `sudo modprobe -a 9p 9pnet_fd`. If there is no such module, the
  distribution's kernel was built without 9p, and mounts can't work.
- **User namespaces**: `unshare -Ur true` should print nothing. If it is
  refused:
  - Ubuntu 24.04 and later: AppArmor allows them only to programs with a
    profile. Make `/etc/apparmor.d/plan9linux-p9`, then
    `sudo apparmor_parser -r /etc/apparmor.d/plan9linux-p9`. (`unshare` itself
    is still refused after this; `rfork` isn't.)

    ```
    abi <abi/4.0>,
    include <tunables/global>
    profile plan9linux-p9 /usr/local/bin/p9 flags=(unconfined) {
      userns,
    }
    ```

  - Elsewhere, whichever of these exists:
    `sudo sysctl kernel.unprivileged_userns_clone=1 user.max_user_namespaces=10000`

Now see "Check it" in `INSTALL.md`.

## Part 2: p9wm

p9wm links to the system's libraries, so build it on the machine that will run
it, or on one with the same release of the same distribution.

### Libraries

**Debian 13, Ubuntu 24.04 and later**

```sh
sudo apt install gcc libc6-dev git ca-certificates pkg-config perl procps \
	libpixman-1-dev liblua5.4-dev libdrm-dev libgbm-dev libegl-dev libgles-dev \
	libseat-dev libinput-dev libudev-dev libxkbcommon-dev libwayland-dev \
	libwayland-bin wayland-protocols foot wmenu xwayland
```

**Fedora**

```sh
sudo dnf install gcc git pkgconf-pkg-config perl procps-ng which \
	pixman-devel lua-devel libdrm-devel mesa-libgbm-devel libglvnd-devel \
	libseat-devel libinput-devel systemd-devel libxkbcommon-devel wayland-devel \
	wayland-protocols-devel wlr-protocols-devel \
	foot wmenu xorg-x11-server-Xwayland xwayland-satellite
```

**Arch**

```sh
sudo pacman -S --needed go gcc git pkgconf perl procps-ng which \
	pixman lua54 libdrm mesa libglvnd seatd libinput systemd-libs libxkbcommon \
	wayland wayland-protocols wlr-protocols \
	foot wmenu xorg-xwayland xwayland-satellite
```

**openSUSE Tumbleweed**

```sh
sudo zypper install go gcc git pkgconf-pkg-config perl procps which \
	libpixman-1-0-devel lua54-devel libdrm-devel libgbm-devel Mesa-libEGL-devel \
	Mesa-libGLESv3-devel seatd-devel libinput-devel systemd-devel \
	libxkbcommon-devel wayland-devel wayland-protocols-devel \
	foot wmenu xwayland xwayland-satellite
```

**Alpine**

```sh
doas apk add go clang musl-dev linux-headers git perl pkgconf procps-ng \
	pixman-dev lua5.4-dev libdrm-dev mesa-dev libseat-dev libinput-dev eudev-dev \
	libxkbcommon-dev wayland-dev wayland-protocols wlr-protocols \
	foot wmenu xwayland xwayland-satellite
```

**Void**

```sh
sudo xbps-install -S go gcc git pkg-config perl procps-ng which \
	pixman-devel lua54-devel libdrm-devel libgbm-devel libglvnd-devel MesaLib-devel \
	libseat-devel libinput-devel eudev-libudev-devel libxkbcommon-devel \
	wayland-devel wayland-protocols \
	foot wmenu xorg-server-xwayland xwayland-satellite
```

**Another one**: a C compiler, git, perl, `which`, `wayland-scanner`, and
whatever has these pkg-config files:

    pixman-1 lua-5.4 libdrm gbm egl glesv2 libseat libinput libudev
    xkbcommon wayland-server wayland-protocols wlr-protocols

The last line of each list is for running, not building: `foot` is the
terminal, `wmenu` the launcher, the other two are for X programs. Debian and
Ubuntu have no `xwayland-satellite`: without it X programs don't work, the
rest does. p9wm also needs logind (any systemd distribution, or elogind) or a
running `seatd`.

### Compiler, make, libc

- **Compiler**: gcc or clang. The lists above say `gcc`; `clang` instead does
  as well. The scripts take the first of `cc`, `clang` and `gcc`; to choose,
  set `CC` (and `PKG_CONFIG` for the other tool):
  `CC=clang ./install.sh --wm`. `LDFLAGS` is passed on too.
- **make**: not needed. For those who like it there is a `Makefile` that any
  make reads (GNU make, bmake): `all`, `tools`, `p9wl`, `p9way`, `p9auth`,
  `test`. It builds into `bin/`; `all` wants `PLAN9` set.
- **libc**: glibc or musl.

### Two pkg-config files you may have to make

```sh
mkdir -p ~/.local/share/pkgconfig
export PKG_CONFIG_PATH="$HOME/.local/share/pkgconfig"
```

**wlr-protocols**: Debian, Ubuntu, Void and openSUSE don't have it. It is only
some XML files:

```sh
git clone --depth 1 https://gitlab.freedesktop.org/wlroots/wlr-protocols.git ~/.local/share/wlr-protocols
cat >"$PKG_CONFIG_PATH/wlr-protocols.pc" <<X
Name: wlr-protocols
Description: wlroots protocol files
Version: 0
pkgdatadir=$HOME/.local/share/wlr-protocols
X
```

**lua-5.4**: the build asks for that name. Fedora calls it `lua`, Void
and openSUSE `lua5.4`. If `pkg-config --modversion lua-5.4` fails:

```sh
l=lua           # or lua5.4: the name that yours has. It must be version 5.4
cat >"$PKG_CONFIG_PATH/lua-5.4.pc" <<X
Name: lua-5.4
Description: Lua
Version: 5.4
Cflags: $(pkg-config --cflags $l)
Libs: $(pkg-config --libs $l)
X
```

### plan9port

p9wm uses its drawing libraries, fonts and programs. Distributions' packages
often lack the static libraries, so build it, where it will stay (about five
minutes). This is the version we use:

```sh
export PLAN9=/usr/local/plan9
sudo install -d -o "$USER" $PLAN9
git clone https://github.com/9fans/plan9port $PLAN9
git -C $PLAN9 checkout b379c7cc9dd9a810a9873d444e9742fcad3f5997
echo 'WSYSTYPE=nowsys' >$PLAN9/LOCAL.config
(cd $PLAN9 && CC9=${CC:-cc} ./INSTALL)
ls $PLAN9/lib/libmemdraw.a $PLAN9/bin/9term     # both must be there
```

`nowsys` leaves out plan9port's own X11 display driver, whose place p9wm takes.
Without that line and without the X11 headers, the build stops half way, with
no `9term` or `acme`, and `INSTALL` still reports success. If you also want to
use this plan9port under X, install the headers (libX11, libXext, libXt)
instead.

### Build and install

In the source directory, with `PLAN9` and `PKG_CONFIG_PATH` set as above:

```sh
export CGO_ENABLED=1 CGO_CFLAGS="-I$PLAN9/include -O2" CGO_LDFLAGS="-L$PLAN9/lib"
go build -trimpath -o out/ ./cmd/p9wm
sh p9wl/build.sh out/p9wl
sh ports/build.sh out/p9way
sed "s|@PLAN9@|$PLAN9|; s|@FOOT@|/usr|; s|@WLBIN@|/usr/bin|" etc/p9run >out/p9run

sudo install -m 755 out/p9wm out/p9wl out/p9way out/p9run /usr/local/bin/
```

### Run it

`p9wm -probe` lists the monitors and tries the GPU, changing nothing on the
screen. Then go to a text console (Ctrl-Alt-F2), log in, and:

    p9run           # or p9run -ns: each window gets its own /wm

Ctrl-Alt-Backspace quits. The logs are in `~/.local/state/p9/`.

## When it goes wrong

| | |
|---|---|
| `Package lua-5.4 was not found`, or `wlr-protocols` | make the file, above; is `PKG_CONFIG_PATH` set in this shell? |
| `cannot find -lmemdraw`, `draw.h: No such file` | `PLAN9` isn't set, or plan9port didn't finish building |
| `go.mod requires go >= 1.27` | an older Go comes first in `PATH` |
| `rfork`: operation not permitted | user namespaces, under "The kernel" |
| no `9term` or `acme` | plan9port without `WSYSTYPE=nowsys`, above |
| p9wm can't open the seat | no logind session: start `seatd`, and join its group (`seat`, `video` or `_seatd`) |
| wrong picture | `p9run -gpu off`, and tell us |
| p9mountd's messages | the table in `INSTALL.md`, "Check it" |

## What has been tried

- The tools, built elsewhere and installed by `install.sh --prebuilt`: Ubuntu
  24.04 (systemd) and Alpine 3.25 (OpenRC), in VMs.
- Part 2's steps, in a container with an ordinary `/usr` but Guix's libraries:
  all of it builds, and p9wm runs 9term and acme (headless, 2026-12-22).
  `install.sh --wm --destdir` builds and installs there too.
- The package names: looked up in each distribution's index on 2026-12-22, not
  installed.
- Alpine 3.25 (musl), in a container, with clang and no gcc:
  `install.sh --wm --build-only` builds everything, plan9port too, and p9wm
  passes the headless tests of steps 3, 4, 6 and 21 (2026-12-23). Nothing was
  shown on a real screen.
- **Not tried**: part 2 on the other distributions; the runit, dinit and SysV files.

If you get one working, or not, please open an issue with the distribution,
its version and the message.
