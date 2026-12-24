# Plan9Linux: Linux devices as 9P files

## Idea

Linux resources (camera, mic, screen, network, files, processes) as plain
9P files, as on Plan 9: sharing between machines is mounting a file tree.
Three parts, all experimental:

- **p9d** and **p9**: `/net`, services and devices as files, a namespace for each
  process (`rfork`, `bind`, `mount`), other machines' trees (`import`, `rcpu`).
- **p9mountd**: the small root daemon that does the mounting.
- **p9wm**: a window system whose interface is files. It runs Plan 9 programs
  (acme, 9term), and Wayland and X ones.

## Start

On Linux, x86_64:

```
./install.sh          # p9d, p9, p9mountd; ./setup-wm.sh adds p9wm
p9d &                 # after logging in again
export PATH=/usr/local/bin/9:$PATH
rfork                 # a shell in a namespace of its own
mount /srv/net /net && ls /net
```

Guix System is what it is developed on; [INSTALL.org](doc/INSTALL.org) says what has been tried
elsewhere.

| | |
|---|---|
| [INSTALL.org](doc/INSTALL.org) | installing, by script or by hand; checking; setting up other machines |
| [POLICY.org](doc/POLICY.org) | configuring p9wm: keys, layouts, looks, in Lua |
| [PORTING.org](doc/PORTING.org) | making a Wayland program use p9wm's files; the XFCE desktop on p9wm |
| [DESIGN.org](doc/DESIGN.org) | design of the core: p9d, namespaces, import/export |
| [RENDER.org](doc/RENDER.org) | design of the renderer |
| [NEXT.org](NEXT.org) | state, open items, tests |
| [HACKING.org](doc/HACKING.org) | code map, pitfalls, decisions |
| [RESULTS.org](doc/RESULTS.org) | findings and test results, by step |

## Devices

The exporter serves a device as files; the importer turns them back into a
normal Linux device, so unmodified apps can use it.

| Resource | Importer turns it into | Via |
|---|---|---|
| camera, screen | webcam | v4l2loopback |
| microphone | input device | PipeWire module-pipe-source |
| speakers | output device | module-pipe-sink / pw-cat |
| files | files | mount -t 9p, 9pfuse |
| network | network | Plan 9 /net, or TUN/TAP |

- Plan 9 file formats where they exist (/net, /dev/audio PCM).
- Per device: `ctl` (`res 1280x720`, `fps 30`), `frame` (open = one
  snapshot), `stream` (blocking reads, length-prefixed frames, length 0).
- MJPEG first, H.264 later (raw 1080p30 is ~186 MB/s). For real-time A/V a
  ctl command may start an RTP/PipeWire stream; 9P stays for control.
- Screen capture: `/wm/screen` under p9wm; otherwise the xdg-desktop-portal.

Built so far: see "Devices as files" below.

## Other machines

`import` mounts a tree of another machine in this namespace, by 9front's
protocol (dp9ik, then TLS; port 17019):

```
import box /net                      # connections now leave from box
import -a box /home/glenda/lib $home/lib
import box /srv/wsyswin /wm new      # a window on box's screen
```

Or by ssh, with nothing listening there but sshd, and its logins:

```
import -ssh glenda@box /net          # the same as: import ssh!glenda@box /net
import -ssh -p /its/path/p9 box /home/glenda/lib /n/lib
```

- box needs our `p9` (with `exportfs`), and p9d for `/net`, `/dev`, `/srv/...`; directories need only `p9`.
- ssh can't ask anything here: use a key (or an agent), for a host that `ssh box` knows already.
- `exports` has no say: who can log in has all that this user has. To let a key have one
  tree only, in box's `~/.ssh/authorized_keys`:
  `restrict,command="p9 exportfs -r /home/glenda/pub" ssh-ed25519 AAAA...`
- `/net` this way has about 80% of the speed of a tunnel of ssh's, if p9d is as new at both
  ends; opening a connection takes longer, 60 ms against 8 by Wi-Fi (`doc/RESULTS.org`, step 35).

Without ssh, `-u user` picks a key; `box!port` another port. `p9d -listen ADDR` is the
other end. It offers only what `~/.config/p9/exports` lists:

```
# tree      access  users (* is anyone with a key)
/net        rw      glenda
/srv/wsyswin rw     glenda
~/pub       ro      *
```

- Keys: `~/.config/p9/keys` (see `doc/INSTALL.org`). The first is who p9d is.
- Without an authentication server both ends need the same user and
  password. With one, name it: `auth=host` in the key.
- Whoever is let in acts as the Linux user that runs p9d.
- `/srv/wsyswin` lets them make windows on your screen, and no more.
  `/srv/wsys` lets them see and drive all of it, and run commands as you.
  `/net` lets them use your
  network, localhost included. `ro` stops writing, not reading.
- Links leading out of an exported directory don't work, on purpose.
- If the connection is lost it is made again; open files go on, open
  devices (a `/net` connection, a window) give errors. A mount with an
  attach name (`/wm new`) isn't made again.

`rcpu` runs a command, or a shell, on the other machine with this one's
files on `/mnt/term`; `rexport` gives the other machine a tree of ours:

```
rcpu -h box                          # a shell there
rcpu -h box -c make                  # our terminal, its processor
rcpu -n -h box -c uptime             # without giving it our files
rcpu -h any -c make                  # on the least busy machine
rexport -s mine ~/src box            # there: mount /srv/mine /n/mine
```

From a window with `/wm` mounted, what runs there draws in that window. These
need lines of their own in the other end's `exports`:

```
cpu         rw      glenda           # may run any command as you
/res        ro      glenda           # how busy this machine is, for -h any
post        rw      glenda           # may post services in your /srv
```

- `rcpu` lets the other machine read and write all your files while it
  runs, as 9front's does. Not one you trust? `-n`.
- `any` is one of those in `~/.config/p9/cpus`, a line each: `host [user]`.
  It goes by load for each core, and counts what we have running there; one
  that is down is passed over. There is no limit on what a job uses there.
- To compile with all of them, `make -j16 CC=farcc`, where `farcc` is
  (each needs p9mountd, the compiler and its headers):

  ```
  #!/bin/sh
  exec rcpu -h any -c sh -c 'cd "/mnt/term$1" && shift && exec cc "$@"' sh "$PWD" "$@" </dev/null
  ```
- 9front's scripts are recognised and done in Go; none is ever run.

### A desktop of another machine

```
p9desk box                           # its desktop, in a window here
```

A new p9wm session on box, not what is on its screen. Programs in it are box's and
use its network; screen, keyboard, mouse, snarf buffer, speakers and microphone
are yours. The window has all the keys, super too: `super-escape` takes them back,
and gives them again. Closing the window ends the session.

- box needs p9wm, p9mountd, `p9d -listen` and the `cpu` line above. It is an `rcpu`:
  box can use your files while it runs.
- Sound is for programs that speak PulseAudio's protocol (`-sound=false`,
  `-mic=false`). The microphone is on only while one records.
- Pictures aren't compressed: fine for text, poor for films.
- By hand: `p9wm -b win` in a `p9wm -ns` window is a p9wm in that window.

### Devices as files

p9d posts `/srv/{net,dev,proc,sd,res}`; mount them where you like, or import them:

```
mount /srv/dev /n/dev; cat song.pcm >/n/dev/audio
import box /dev /n/box; mpv /n/box/cam/mjpeg
```

| | |
|---|---|
| `dev/audio`, `volume`, `audiostat` | Plan 9's audio(3): write to play, read to record |
| `dev/cam/`, `dev/screen/` | `ctl` (`fps 30`, `quality 80`, `res 1280x720`, `device /dev/video0`), `frame` (a JPEG), `stream` (each with its length), `mjpeg` |
| `proc/N/` | proc(3): `args ctl fd note noteid notepg status text` |
| `sd/` | sd(3): each disk's `ctl`, `data`, partitions; needs the rights to `/dev/sda` |
| `res/` | what the machine has and how busy it is: `sysname cpu mem gpu disk`, sizes in bytes |
| `/env` | in a namespace: a file for each variable; `p9 env cmd` runs cmd with them |

- They use pw-cat or pacat, pactl, ffmpeg, and grim if the screen isn't p9wm's.
  The camera is on only while someone reads.
- `/dev`, `/proc`, `/sd` and `/res` too need lines of their own in `exports`: `/` does not
  include them. `/dev` means microphone, camera and screen.
- As a webcam for other programs: `ffmpeg -f mjpeg -i /n/box/cam/mjpeg -f v4l2 /dev/video9`
  (v4l2loopback; untried).

## Graphics: p9wm

A rio-style window system: GPU-accelerated Plan 9 graphics at the core,
Wayland as an optional bridge (as Xwayland is for X11).

```
p9wm (core, no Wayland linked)                p9wl (optional, on demand)
├ DRM/KMS + GBM/EGL/GLES (Mesa), libinput     ├ libwayland-server
├ devdraw: plan9port socket, /dev/draw (9P)   ├ one wsys window per toplevel
├ policy: Lua (warren.lua, xfwm.lua)   ◄─wsys─►├ desktop protocols (panels, taskbar)
└ /wm + per-window wsys files                 └ Xwayland on top, if wanted
```

### Core

- **Display**: libseat, KMS page flips; GPU via GBM + EGL/GLES, else dumb
  buffers + memdraw. Each window is a texture; only damage is redrawn.
- **devdraw**: one per session (one GPU context). plan9port socket protocol
  first (acme, sam, 9term), then /dev/draw over 9P (9front, remote).
  GPU mapping in `doc/RENDER.org`.
- **Files** (srv9p):
  - `/wm/ctl`, `/wm/event`, `/wm/snarf`, `/wm/screen`,
    `/wm/win/N/{ctl,label,screen}`.
  - Per-window wsys: mouse, cons, kbd (raw keys), cursor, winname, wctl,
    label, snarf, text. "New" (`p9wm -ns`) = `p9 rfork` +
    `mount /srv/wsyswin /wm <pass>`. Not bound over
    `/dev` as under rio: a 9P union there would break `/dev/null` and ttys.

### A window as files

In `/wm/win/N/`, and in `/wm` itself for a window's own program:

| | |
|---|---|
| `mouse` | read events, 49 bytes each, as in Plan 9 |
| `cons`, `consctl` | read what is typed; `rawon` for key by key, `holdon` |
| `wctl` | rio(4)'s: `resize -dx 300`, `top -id 2`, `new -cd /tmp cmd`; a second read waits for a change |
| `wdir`, `winid` | the window's directory; its number |
| `draw/` | draw(3): `new`, `N/{ctl,data,refresh}` |
| `window` | read the picture; write pictures (image(6)) to show |
| `kbd` | read keys down (`k`), up (`K`), typed (`c`), as 9front |
| `cursor`, `winname`, `label`, `ctl` | as named |
| `text` | read the text in it, if a 9term is |

Writing `cons` puts text in the terminal in the window, as on Plan 9.
Attaching to wsys as `new` makes a window: `p9 mount /srv/wsys /wm new`. It
lasts as long as the mount. Attaching as `none` gives rio's view without a window:
its `wctl` makes them.

These are rio(4)'s files, checked against rio's source (`test/step21-rio.sh`).
What differs: `wsys/` is there, and `win/` too, with `ctl` for `wctl`, which can be
read to its end; `mouse` and `winname` count from the window's corner, not the
screen's; `text` needs a 9term; `wctl`'s `scroll`, `noscroll` and `set` do nothing;
`window` can be written; `wctl`'s `current` shows a hidden window, and `resize` doesn't
need the focus. `kbdin`, `screen` and `kbdtap` are in `/srv/wsys` only. `kbdtap` (what
is typed, for input methods) gets keys after p9wm's own bindings, and none of a
Wayland window's.

### Two trees

| | |
|---|---|
| `/srv/wsys` | the whole session, `/wm` as above: window managers; and `panel/`, for bars, wallpapers, launchers (`doc/POLICY.org`) |
| `/srv/wsyswin` | one program's windows (`gui/p9wm/view.go`) |

`p9wm -ns` and other machines get the second: no `ctl`, no `screen`, only
their own windows in `win/` and `event`, `snarf` only while they have the
focus. For the full tree in a `-ns` terminal: `p9 mount /srv/wsys /wm $winid`.
This is no sandbox yet: a program that can open `/srv/wsys`, or devdraw's
socket, still has it all.

`/wm/screen` is the whole screen. `gui/examples/paint.sh` uses only these.

### Mechanism vs policy

The core only does mechanism; where windows go is policy, replaceable
without touching the core. "Being warren" or "being XFCE's" is a policy choice.

| Core (mechanism) | Policy (replaceable) |
|---|---|
| outputs, rendering, damage, planes | layout: tiled (warren), floating (xfwm) |
| create, move, resize, stack, hide | workspaces, rules (app id -> workspace) |
| input routing to the focused window | focus model, keys, mouse gestures |
| /wm and wsys files, events | menus, borders, effects (Mango-style) |

- **Events out**: `/wm/event`, blocking read, one line each: `new N`,
  `close N`, `focus N`, `label N TEXT`, `geom N x0 y0 x1 y1`,
  `output add|change|del NAME WxH x y`, ... (the top of `gui/p9wm/main.go`).
- **Commands in**: `/wm/ctl`, `/wm/win/N/ctl` (`move`, `resize`, `top`,
  `bottom`, `current`, `hide`, `unhide`, `delete`).
- **Lua** (`~/.config/p9wm/init.lua`, default): runs in-process on every
  event: layouts, rules, keys, hooks, such as
  `wm.bind("super-n", function() wm.new() end)`. Reload with
  `echo reload > /wm/ctl`; on error the old config stays.
- **External programs**, any language, via `/wm/event` + `/wm/ctl`: slower
  but restartable; for taskbars, pagers, rule daemons.
- Shipped: `warren.lua` (the default: workspaces, dwindle, master, monocle,
  scratchpad, a bar) and `xfwm.lua` (for XFCE). With no policy: windows open centred, click to focus.

### Wayland bridge (p9wl)

`p9wm -wl` starts it: a C process of its own, so if it dies its programs go
and the session stays. Each toplevel is a window like any other; popups and
layer-shell surfaces are overlays. It talks to p9wm by text messages on a
socket (the top of `gui/p9wm/wm/ext.c`).

- **Pixels**: wl_shm is copied at the commit into memory shared with p9wm. With
  a GPU, OpenGL clients' dmabufs are used where they are, with explicit sync if
  they ask for it, and a fullscreen one goes straight to the display.
- **Input, size, clipboard**: keyboard and pointer, scales, text shared with
  snarf.
- Drag and drop and the primary selection (button 2 pastes) work between Wayland
  programs; Plan 9 ones have the snarf buffer.
- Missing: what `NEXT.org` lists (5b).

### Desktops

Desktop protocols in p9wl map onto `/wm`:

| Protocol | For | Maps onto |
|---|---|---|
| wlr-layer-shell | panels, wallpaper | core layers |
| foreign-toplevel (wlr, ext) | taskbar | `/wm/event`, win ctl |
| xdg-output, wlr-output-management | monitors; their settings (not built) | `/wm/outputs`, `/wm/scale`, `wm.arrange` |
| xdg-activation | focus on launch | `focus N` |
| ext-session-lock, ext-idle-notify | lock, screensaver | core lock, idle |
| wlr-screencopy, ext-image-copy-capture | screenshots | `/wm/screen` |

- XFCE 4.20 runs unmodified (`doc/PORTING.org`): panels via layer-shell, a p9wm
  policy replaces its WM.
- Viable: LXQt 2.x the same way, Waybar/fuzzel/swaylock/mako, KDE and GNOME apps.
- Not viable: KDE Plasma shell (needs KWin), GNOME Shell (part of Mutter).
- Plan 9 way: a taskbar is a small program reading `/wm/event`, in a panel
  (`/wm/panel`, `p9panel`, the Go package `panel`): no Wayland.

### Games and video

Through p9wl or Xwayland; native Plan 9 apps have no GPU API.

- Game/VA-API video renders into a dmabuf → texture, no copy.
- Fullscreen: buffer goes straight to a KMS plane (direct scanout).
- Explicit sync, frame timing from vblank, tearing control, VRR.
- Mouse-look needs a relative mode in the mouse file; gamepads go to the
  game directly; audio is PipeWire.
- CPU-only core: works, every frame copied; poor for games.

### Build

`9p/` is the 9P half (no graphics), `gui/` the window system; without p9wm you
need only the first.

- p9d, p9mountd, p9: pure Go, `CGO_ENABLED=0`, static (p9mountd is root).
- p9wm: Go + cgo. C core (DRM, EGL/GLES, libinput, Lua) on one OS-locked
  thread; Go serves the files (srv9p) and passes ctl strings. Own package.
- p9wl: C, separate binary (`gui/p9wl/build.sh`). `p9wm -wl` runs it.
- p9way: runs a Wayland program through `/wm` alone; `gui/ports/` also has mpv and
  kitty as native programs, and the C library they use. See `doc/PORTING.org`.

## Ideas

- GPU as files (/dev/gpu: ctl, buf, SPIR-V, fence), a remote GPU over 9P;
  only for compute-heavy, data-light work (cf. virglrenderer, rCUDA).

## Prior art

Inferno hosted mode, drawterm, u-root cpu, wio (rio-style Wayland
compositor), 9P in WSL2 / QEMU / Crostini / gVisor.

## Licence

MIT, see [LICENSE](LICENSE). `gui/p9wm/wm/p9p-*` is plan9port's devdraw, modified, also MIT:
`gui/p9wm/wm/p9p-LICENSE`.
