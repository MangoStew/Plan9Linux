# Installing

Two parts, installable separately:

| Part | What | Package |
|---|---|---|
| Tools | `p9d`, `p9mountd`, `p9` (`rfork`, `bind`, `mount`, ...): `/net`, namespaces | `guix-tools.scm` (12 MB) |
| Everything | the tools plus `p9wm`, `p9wl`, `p9run`, `p9mcp` | `guix.scm` (2.2 GB with dependencies) |

Needs Linux on x86_64 (the only CPU tried) with 9p support (`9p`, `9pnet`,
`9pnet_fd`) and unprivileged user namespaces.

Guix System is in regular use. `install.sh --prebuilt` (install, reinstall,
mount `/net`, uninstall) passed in VMs of Ubuntu 24.04 (systemd) and Alpine
3.25 (OpenRC) on 2026-12-22. Not tried: runit, dinit, SysV, and `--wm` on any
other distribution, including its package names.

## The script

    ./install.sh              # the tools, and p9mountd as a service
    ./install.sh --wm         # and p9wm; installs the libraries it needs
    ./install.sh --uninstall

Run it as yourself; it asks for sudo or doas. It builds, installs in
`/usr/local`, makes the group `p9` with you in it, starts p9mountd, and mounts
`/net` once as a check. Without Go 1.27 it downloads Go into
`~/.cache/plan9linux`, and `--wm` builds plan9port if there is none.

| | Handles |
|---|---|
| Init | systemd, OpenRC, runit, dinit, SysV; for others it prints the command to run |
| Libraries for `--wm` | Debian, Ubuntu, Fedora, Arch, openSUSE, Alpine, Void and relatives |
| Guix System | installs the package, prints what the system config needs |
| Not | NixOS, CPUs other than x86_64 |

For a machine without Go or a network: `./install.sh --build-only` here, copy
the directory there, then `./install.sh --prebuilt`. `--help` lists the rest.

The sections below do the same by hand.

## Guix System

    git clone <this repo> && cd Plan9Linux
    guix package -f guix-tools.scm      # or guix.scm

The channels must be recent enough to have `go-1.27`; if not, `guix pull`.

Mounting needs the root daemon p9mountd. In the system config:

    (load "/path/to/Plan9Linux/etc/p9mountd-service.scm")
    ;; groups:   (user-group (name "p9") (system? #t))
    ;; you:      add "p9" to supplementary-groups
    ;; services: add p9mountd-service

Then `sudo guix system reconfigure ...` and log in again, for the group.

## Another distribution, tools only

With Go 1.27, in this directory:

    CGO_ENABLED=0 go build -trimpath -o out/ ./cmd/p9 ./cmd/p9d ./cmd/p9mountd
    sudo install -d /usr/local/bin/9
    sudo install -o root -g root -m 755 out/* /usr/local/bin/
    for c in rfork newns bind mount import rexport rcpu unmount ns; do
        sudo ln -sf ../p9 /usr/local/bin/9/$c
    done

The three programs are static, so they can also be built on one machine and
copied to another.

The daemon (systemd):

    sudo groupadd --system p9
    sudo usermod -aG p9 "$USER"         # then log in again
    sudo install -m 644 etc/p9mountd.service /etc/systemd/system/
    sudo systemctl daemon-reload
    sudo systemctl enable --now p9mountd

p9mountd accepts only a program named `p9d` that is owned by root, in
directories that only root can write to. It refuses a `p9d` run from your
home directory.

If Guix is installed on the distribution, `guix package -f guix-tools.scm`
works in place of the build. Then change `ExecStart=` to the path printed by
`readlink -f ~/.guix-profile/bin/p9mountd`.

## Another distribution, p9wm too

Install the tools as above. p9wm and p9wl link to the system's libraries, so
build them on the machine that runs them. They need:

- plan9port, built from source; `PLAN9` set to its directory
- gcc, pkg-config, and the development files of pixman, Lua 5.4, libdrm,
  Mesa (gbm, egl, glesv2), libseat, libinput, libudev, libxkbcommon and wayland
- wayland-protocols, wlr-protocols
- to run: foot and wmenu, and seatd or logind

Then:

    export CGO_ENABLED=1 CGO_CFLAGS="-I$PLAN9/include -O2" CGO_LDFLAGS="-L$PLAN9/lib"
    go build -trimpath -o out/ ./cmd/p9wm
    p9wl/build.sh out/p9wl
    ports/build.sh out/p9way
    sed "s|@PLAN9@|$PLAN9|; s|@FOOT@|/usr|; s|@WLBIN@|/usr/bin|" etc/p9run >out/p9run
    sudo install -m 755 out/p9wm out/p9wl out/p9way out/p9run /usr/local/bin/

The build asks pkg-config for `lua-5.4`. Where the distribution calls it
something else, change that name in `wm/wm.go`.

## SDL programs

Games and other SDL programs can use their p9wm window directly (`p9wm -ns`),
without Wayland. They need an SDL with our driver, but no rebuilding: SDL
loads another copy of itself when told to. On Guix:

```sh
for d in $(guix build -f sdl.scm | grep -v -e -debug); do
	[ -e $d/lib/libSDL3.so.0 ] && export SDL3_DYNAMIC_API=$d/lib/libSDL3.so.0
	[ -e $d/lib/libSDL2-2.0.so.0 ] && export SDL_DYNAMIC_API=$d/lib/libSDL2-2.0.so.0
done
chocolate-doom          # it takes over the window it is started in
```

Elsewhere: unpack SDL 3.4's source, run `sdl/patch.sh` on it, build it as its
own INSTALL.md says and set `SDL3_DYNAMIC_API` to the library; for SDL 2
programs build sdl2-compat too. Outside p9wm the same library uses Wayland or
X as usual.

## Wayland programs without Wayland

`p9way foot` runs a Wayland program through the files of the window it is
started in (`p9wm -ns`). mpv and kitty have ports that need no p9way:
`guix build -f ports.scm`. See `PORTING.md`.

## Check it

    p9d &                               # once per login; p9run starts its own
    export PATH="/usr/local/bin/9:$PATH"    # Guix: ~/.guix-profile/bin/9
    rfork sh -c 'mount /srv/net /net && ls /net'

prints `cs dns tcp udp`. If not:

| Message | Cause |
|---|---|
| `p9mountd.sock: connect: permission denied` | not in group `p9`, or not logged in again |
| `p9mountd.sock: connect: no such file` | p9mountd isn't running |
| `... must be owned by root` / `must be root-owned` | `p9d` isn't installed as above |
| `rfork` fails: operation not permitted | user namespaces are restricted (Ubuntu 24.04: the `kernel.apparmor_restrict_unprivileged_userns` sysctl) |

## Other machines

To use another machine's trees, or offer yours (README.org, "Other
machines"), make `~/.config/p9/keys`, mode 600, the same on both:

    key proto=dp9ik dom=home user=glenda !password='a long one'

On the machine that offers, `~/.config/p9/exports` says what and to whom;
then start `p9d -listen 'tcp!*!17019'` (open that port in the firewall).
`p9run` starts its p9d without `-listen`.

p9wm: on a text console (Ctrl-Alt-F2), run `p9run`, or `p9run -ns` to give
each window its own namespace with `/wm`. Ctrl-Alt-Backspace quits. Logs are in
`~/.local/state/p9/`.

`cpu rw USER` there lets that user run commands (`rcpu`), `post rw USER`
post services (`rexport`), and `/dev`, `/proc`, `/sd` give sound, camera and
screen, processes, disks. None of these is on unless listed; README.org,
"Other machines".

X programs under p9wm need `xwayland-satellite` (0.7 or newer) and `Xwayland` in
PATH; guix.scm brings them. Sound and camera files need PipeWire's `pw-cat`
and `pactl`, and `ffmpeg`, in p9d's PATH.

## Who to put in group p9

Treat the group as the security boundary: add only users you would trust to
make the kernel mount a 9P server of their own. p9mountd's check that the
server is the real `p9d` looks avoidable by a user's own program (found by
reading the code, not tested): the check looks at what the socket's creator is
running now, and that process can hand the socket on and then run `p9d`.
