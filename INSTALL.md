# Installing

Two parts, installable separately:

| Part | What | Package |
|---|---|---|
| Tools | `p9d`, `p9mountd`, `p9` (`rfork`, `bind`, `mount`, ...): `/net`, namespaces | `guix-tools.scm` (12 MB) |
| Everything | the tools plus `p9wm`, `p9wl`, `p9run`, `p9mcp` | `guix.scm` (2.2 GB with dependencies) |

Needs Linux on x86_64 (the only CPU tried) with 9p support (`9p`, `9pnet`,
`9pnet_fd`) and unprivileged user namespaces.

Only the Guix System route is in regular use. The others follow from the code
and have not been tried on another distribution.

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
    for c in rfork newns bind mount unmount ns; do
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
  libseat, libinput, libudev, libxkbcommon and wayland
- wayland-protocols, wlr-protocols
- to run: foot and wmenu, and seatd or logind

Then:

    export CGO_ENABLED=1 CGO_CFLAGS="-I$PLAN9/include -O2" CGO_LDFLAGS="-L$PLAN9/lib"
    go build -trimpath -o out/ ./cmd/p9wm
    p9wl/build.sh out/p9wl
    sed "s|@PLAN9@|$PLAN9|; s|@FOOT@|/usr|; s|@WLBIN@|/usr/bin|" etc/p9run >out/p9run
    sudo install -m 755 out/p9wm out/p9wl out/p9run /usr/local/bin/

The build asks pkg-config for `lua-5.4`. Where the distribution calls it
something else, change that name in `wm/wm.go`.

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

p9wm: on a text console (Ctrl-Alt-F2), run `p9run`, or `p9run -ns` to give
each window its own namespace with `/wm`. Ctrl-Alt-Backspace quits. Logs are in
`~/.local/state/p9/`.

## Who to put in group p9

Treat the group as the security boundary: add only users you would trust to
make the kernel mount a 9P server of their own. p9mountd's check that the
server is the real `p9d` looks avoidable by a user's own program (found by
reading the code, not tested): the check looks at what the socket's creator is
running now, and that process can hand the socket on and then run `p9d`.
