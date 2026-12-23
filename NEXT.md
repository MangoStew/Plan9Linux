# Next

What is being worked on, and what to know to work on it. Design:
`README.org`, `doc/PLAN.md`, `doc/RENDER.md`, `doc/POLICY.md`. Installing: `doc/INSTALL.md`,
`doc/BUILDING.md`. History and findings:
`spikes/RESULTS.md`. Tick items off; write findings there.

## State (2026-12-22)

| Area | State |
|---|---|
| 9P codec + server, `/net`, namespaces (`p9 rfork/bind/mount/...`), p9mountd | done (PLAN steps 0–2) |
| p9mountd Shepherd service, `p9` group, user glenda on tty2 | installed via `~/.config/guix/p9.scm` |
| p9wm stage 1: windows, rio UI, devdraw for plan9port programs, snarf | done; headless, nested, and KMS on tty2 (smooth) |
| p9wm stage 2: Lua policy (dwl default, rio), `/wm/event`, button bindings | done headless; tty2 untried |
| Per-window view of `/wm` (`p9wm -ns`, p9d relay) | done, mount tested as gunter; glenda reports errors (Open 2) |
| Several monitors, hotplug, dwl tags and layout per monitor | done headless; KMS untried with two |
| Each window as files: mouse, cons, consctl, kbd, cursor, draw/, window, winname; `/wm/screen`; attach `new` makes a window | done headless, on a kernel mount too; tty2 untried |
| p9wl: Wayland programs under `p9wm -wl`; foot and wmenu in dwl; labels start with "p9wl" | done headless and nested; on tty2 icecat got no clicks: fixed headless only, tty2 untried |
| p9mcp: an MCP server so Claude can see and drive p9wm | done; `.mcp.json` registers it |
| `p9 import`, `p9d -listen` (dp9ik, TLS-PSK, exports): `/net`, `/wm`, files | done Linux to Linux, between two machines too (step 18); 9front untried |
| `/wm/shm` (pictures in shared memory), SDL 3 and SDL 2 programs on it (`sdl/`), OpenGL without a copy in memory (read-back without a GPU) | done headless; tty2 untried |
| GPU: compositing with GLES into scanout buffers, p9wl dmabufs without a copy, explicit sync, fullscreen buffers straight to the display; falls back to the CPU (`-gpu auto\|on\|off`) | done headless, and on the KMS code with faked commits (steps 11, 12); tty2 untried |
| Wayland programs on `/wm` files: guide (`doc/PORTING.md`), mpv and kitty ports, `p9way` for the rest (foot, emacs), `/wm/clone` | done headless; tty2 untried |
| Effects (`wm.style`), the ember window manager, `p9msg`, and `rice/` with a Quickshell shell; `rice.scm` packages it as `p9rice`, which glenda's tty2 session runs, with gunter's Guix Home programs and configs (`p9.scm`) | done headless (`spikes/step15-ember.sh`, and `p9rice -ns` with an empty home); tty2 untried |
| Services: other programs' trees as `/wm/NAME` (`cmd/p9wm/services.go`, `wmsrv/`): `p9settings` (colours, wallpaper), `p9notify` (`/wm/notify`); the rice shows both | done headless (`spikes/step19-services.sh`, `step20-notify.sh`); settings on a kernel mount too; tty2 has run p9settings, looks unconfirmed; p9notify untried there |
| Screen lock in p9wm's core, password by PAM (`auth/p9auth.c`, `cmd/p9wm/lock.go`); `p9session` (`/wm/session`): lock, log out, keeps programs running; `p9run` restarts a p9wm that dies locked | headless only (`spikes/step22-lock.sh`), tty2 untried; a right password through the real `login` service untried |
| XFCE 4.20, unmodified, on p9wm: panel, desktop, taskbar, pager, settings, notifications, log out (`doc/XFCE.md`) | headless only (`spikes/step23-xfce.sh`), tty2 untried |
| X programs (`-wl`, through xwayland-satellite, started when first used) | done headless; tty2 untried |
| `rcpu`, `rexport`, imports that reconnect | done Linux to Linux, between two machines too (step 18); 9front untried |
| Devices: `/srv/{dev,proc,sd}`, `/env` | done; sound, camera and microphone tested only with pretend programs |

## Open

1. [ ] Try stage 2 on tty2 (needs you): dwl is the default. super-return
   foot, super-p wmenu (type `9term` or `acme` for Plan 9 ones), super-j/k focus, super-1..9 tags, super-t/m/f layouts,
   super-shift-q quit; button 3 on the background: New, Delete, layouts.
2. [ ] `/wm` under glenda on tty2: the user got "file does not exist" /
   "permission denied" reading `winid` and writing `label` (2026-12-21).
   Not reproduced as gunter: `spikes/step5-wsys.sh` passes 18/18 with the
   real mount, and so do typed commands in 9term. Need the exact output.
   glenda's session runs `p9run -ns` (no setuid programs, so no sudo).
3. [x] Modifier + button bindings: `wm.bind("super-button1", fn)`; dwl has
   super-drag (1 move, 3 resize, 2 float/tile) and floating windows.
   By hand on tty2, with item 1.
3a. [x] kbd (keys down and up), a window by attaching (`new`),
   text (a 9term's) and cons writes too (`cmd/p9wm/text.go`).
   [x] rio(4)'s files as in rio's source: `cmd/p9wm/wctl.go`, step 21;
   what still differs is in README.org, "A window as files".
   [x] 9front's additions: `kbdtap`, attach `none`, nested raw and hold.
   Headless only, tty2 untried.
   [x] 9front's own programs in p9wm windows, over 9P from a virtual
   machine: rio, acme, sam, mothra, page, colors, ktrans. What it took is in
   `spikes/RESULTS.md`, "9front in a virtual machine". Headless only, tty2
   untried; no script does it (it needs 9front's ISO).
4. [ ] Nested window by hand: typing, repeat, Alt compose, wheel, cursors,
   clipboard both ways (Wayland input is untested by scripts).
5. [ ] KMS with a second monitor (needs you; only the panel has been
   plugged in here): start with it plugged in, plug and unplug while
   running, and while on another VT. Written, and tested headless above
   the driver (step 6). super-comma/period choose the monitor, with shift
   they send the window. Also check the VT comes back after `kill -9`.
5a. [ ] Monitors: `wm.arrange` in init.lua sets their places (tested
   headless; try with item 5). Mode and scale still fixed: preferred, 1.
5b. [ ] p9wl, missing: frame callbacks from
   the real vblank (a 16 ms timer now), drag and drop, primary selection,
   cursor-shape, output scales, input regions of overlays,
   synchronized subsurfaces, popup repositioning at screen edges.
5b'. [x] `/wm/session`: lock, log out. Left: lock when idle and before
   suspend; `install.sh` doesn't build p9auth and the services; D-Bus
   notifications in `/wm/notify/log`; a nicer lock screen.
5c. [x] Import/export between two real machines (`spikes/step18-two.sh`).
   [ ] With p9mountd on both (step 18 skips one check without it).
   [ ] With 9front (needs you, or a VM): `rimport linuxbox /net` from 9front; `p9 import 9frontbox /`;
   `rcpu` and `rexport` both ways: 9front's scripts are as of 2023, and its
   client was not run. Missing: `rexport -m`, aan (`-p`).
5d. [ ] SDL on tty2 (needs you): doc/INSTALL.md "SDL programs"; mouse-look and
   vsync there, a game with OpenGL. acme now moves the pointer: see if it is
   right. Missing: more than one window, focus, Vulkan; SDL over an import.
5e. [ ] GPU on tty2 (needs you): `./run.sh`; the log says "drawing on the
   GPU", and "showing dumb buffers instead" if the display refused. Then an
   OpenGL program (kitty), `mpv --fs` (its buffers go straight to the
   display), super-e on a window, a VT switch, a second monitor. If the
   screen is wrong: `p9run -gpu off`.
   Missing: overlay planes; NVIDIA untried; devdraw drawing on the GPU (doc/RENDER.md says
   why not); nested reads the GPU's picture back.
5f. [ ] Ports on tty2 (needs you): `p9way foot`, `p9way emacs`, mpv and kitty
   from `ports/guix.scm`; then over an import between two machines. Missing:
   menus taller than their window. `ctl key` with more than
   about 80 characters at once loses some (the 256-rune ring, `p9p-devdraw.h`).
5g. [ ] X on tty2 (needs you). xwayland-satellite notes: xdg_wm_base 2 (menus aren't
   moved at screen edges), no fractional scale, no primary selection.
5h. [ ] Devices for real (needs you): `cat /n/dev/cam/frame`, `/n/dev/audio`,
   a disk. Missing: v4l2loopback and pipe-source on the importing side tried
   out, H.264, X screens.
5i. [ ] XFCE on tty2 (needs you): `xfce/start`; menus, taskbar, pager, title bars,
   ctl-alt-l, log out. Missing: `doc/XFCE.md`.
6. [ ] p9d at login for gunter (glenda's session already starts it).

## Order (goal, 2026-12-22: compete with Wayland, as a normal 9P file system)

1. Each window as files: done (3a).
2. import/export between computers: done Linux to Linux (5c).
3. Pixels for modern programs: done headless (`/wm/shm`, `sdl/`; 5d).
4. GPU: done but for tty2 (5e).
5. **Next: daily use**: Xwayland (done, 5g), bars, scaling, screen lock.

## Then (stages as first numbered)

| Stage | Work |
|---|---|
| 3 | GLES compositing (doc/RENDER.md), pixel tests against the CPU's (done) |
| 4 | p9wl: xdg-shell, wl_shm (done); dmabuf, direct scanout, explicit sync (done) |
| 5 | Desktop protocols (rest of layer-shell, foreign-toplevel, ...): XFCE (done headless, 5i); LXQt; Mango-style effects |
| 6 | PLAN step 3 (done but for 9front), then /dev/draw over 9P = remote display |
| 7 | Devices MVP (README): done (5h) |

## Build, run, test

Everything runs inside `./dev.sh` (Guix shell from `manifest.scm`, PLAN9 set).

- Build: `./dev.sh ./build.sh` (go vet, static tools, then p9wm with cgo
  and `-tags nested`). Packages: `guix build -f guix.scm`
  (all) or `guix-tools.scm` (p9, p9d, p9mountd only). See `doc/INSTALL.md`.
- Compiler: `cc.sh` picks `$CC` (else cc, clang, gcc) and `$PKG_CONFIG`; every
  build script, and test that compiles, sources it. `Makefile`: the same as targets, for GNU
  make or bmake. gcc or clang, glibc or musl; clang and musl headless only,
  tty2 untried.
- Run this checkout on tty2: `./run.sh` in the desktop builds the package
  and prints the command to type there (`etc/p9run`, linked in
  `/var/guix/profiles/per-user/gunter/p9`). Flags go to p9wm: with `-ns`,
  glenda gets `/wm` through the installed p9mountd, no sudo needed.
- Run nested in the desktop: `./dev.sh bin/p9wm`. Headless:
  `bin/p9wm -b headless -o frame.ppm`. KMS (a free VT only):
  `bin/p9wm -b kms`; `bin/p9wm -probe` lists outputs and tries GPU buffers, showing nothing.
- Tests: `go test ./...`, and the scripts below: headless, and independent
  (run them in parallel, but not 9 with 16: the ports may clash). They drive
  p9wm through `/wm/ctl` (`mouse x y b [mods]`, `key text`, `rune N mods`,
  `press N`, `release N`, `dump file.ppm`, `redraw`). `P9WM_GPU=on` runs any of
  them on the GPU, `P9WL_ASAN=1` 7 and 11 with the sanitizers.
- By Claude: `.mcp.json` runs `bin/p9mcp` (build first): tools start,
  attach, screenshot, key, type, mouse, windows, ctl, read, log, stop.
- Policy: `-init file` or `$P9WM_INIT` (`none`: no policy);
  `p9wm -module dwl` prints a built-in module.

| `spikes/` | Covers | Checks |
|---|---|---|
| `step3-p9wm.sh` | stage 1 under rio | 33 |
| `step4-policy.sh` | policy and events | 41 |
| `step5-wsys.sh` | window views, `-ns`; see its top for p9mountd | 18 with p9mountd, 13 without |
| `step6-outputs.sh` | monitors, faked with `ctl outputs A 800x600 B 1000x700` | 32 |
| `step7-wayland.sh` | real foot and wmenu, bars | 49 |
| `step8-files.sh` | window files; run as step 5 | 55 with p9mountd |
| `step9-import.sh` | import/export between two p9d; run as step 5. `P9D` from `guix build -f guix-tools.scm` if the installed one is older | 17 |
| `step10-sdl.sh` | SDL, OpenGL, chocolate-doom; run as step 5 | 33, on the GPU 35 |
| `step11-gpu.sh` | GPU against CPU pixels with `ctl gpucheck`, OpenGL clients, viewports, explicit sync, input regions | 50 |
| `step12-kms.sh` | kms.c with a faked seat and commits | 85 |
| `step13-ports.sh` | foot, emacs, mpv, kitty by window files, kitty on the GPU too; run as step 5 | 79 |
| `step14-views.sh` | wsyswin: a program sees only its own windows; run as step 5 | |
| `step15-ember.sh` | ember and the effects; needs a GPU or llvmpipe | |
| `step16-remote.sh` | rcpu, rexport, reconnecting, devices, `/env`; run as step 9 | 37 |
| `step17-x.sh` | X programs, a window's text; see its top | 19 |
| `step21-rio.sh` | a window's files against rio(4), raw 9P | 66 |
| `step18-two.sh` | step 9 and 16's main parts between two machines, by ssh to `FAR=user@host`; see its top | 30, without p9mountd there |
| `step19-services.sh` | services in `/wm`, and p9settings | 23 |
| `step20-notify.sh` | p9notify | 14 |
| `step22-lock.sh` | the lock, p9auth, p9session, p9run's restarts | 29 |
| `step23-xfce.sh` | XFCE's programs on p9wm | 27 |

## Code map

- `cmd/p9wm/main.go`: flags, the 9P tree (`ctl`, `snarf`, `event`,
  `win/N/{ctl,label}`), starting programs (`sh -c "exec CMD"` with
  `wsysid=p9wm/N`, own process group, SIGHUP on close), NAMESPACE. Attach
  name N: window N's view (`winView`); `-ns` mounts it on `/wm`.
- `cmd/p9wm/wctl.go`: rio's `wctl` messages and file, `wdir`, `kbdin`, `kbdtap`
  (the core's half: `tapkey` in `wm/core.c`).
- `wm/warp.c`: draw(3)'s `w` (scaled and rotated pictures), as in 9front.
- `cmd/p9wm/files.go`: a window's devices, over a devdraw connection of
  their own (`devdraw.go`); sessions, and who gets the window back.
- `dev/remote`, p9d's `serve` op (`cmd/p9d/ctl.go`): p9d re-serves another
  program's socket, since p9mountd mounts only what p9d serves; `p9 mount`
  asks for it when the service isn't p9d's (`viaP9d`).
- `cmd/p9d/net.go`: both ends of import: dialing, the listener, the
  exports file. `internal/dp9ik` (p9any, tickets, keys file) over
  `internal/ed448pak` (its key exchange); `internal/tlspsk` over
  `internal/ccpoly`. `dev/export`: a directory that can't be left (unlike
  `dev/ufs`), and `ReadOnly`. `cmd/p9/import.go`: the command.
- `cmd/p9d/cpu.go`: what rcpu's and rexport's scripts ask for (`internal/rcscript`
  reads them); `cmd/p9/rcpu.go`: the sending side, which serves our tree.
  `dev/remote` `Link`: reconnecting. `dev/{media,proc,sd}`: the devices.
- `cmd/p9wm/xwayland.go`: holds the X sockets, starts xwayland-satellite.
- `wm/wm.go`, `wm.h`: Go API (Run, Request, Event); embeds `wm/lua/*.lua`.
- `wm/loop.c`: the core thread's poll loop; requests in by eventfd, event
  lines out; picks the backend; runs the policy between rounds.
- `wm/core.c`: windows, compositing (pixman), menu, gestures, requests.
- `wm/lua.c`, `policy.h`: Lua host; `wm/lua/{prelude,rio,dwl}.lua`.
- `wm/ext.c`: the socket to p9wl (`$NAMESPACE/p9wm.wl`) and its messages;
  `core.c` "p9wl's surfaces" shows them (`Ext`: window or overlay).
- `xfce/`, `wm/lua/xfwm.lua`, `p9wl/desktop.c`: XFCE; see `doc/XFCE.md`.
- `p9wl/p9wl.c`: the Wayland server. `cmd/p9wm/wayland.go` keeps it
  running, gives programs WAYLAND_DISPLAY, runs `wm.spawn` commands.
- `sdl/SDL_plan9video.c`: SDL's driver; `sdl/patch.sh` puts it in an SDL 3
  tree, `sdl/guix.scm` builds that and sdl2-compat on it.
- `ports/p9win.c`: a window by its files, for C programs; `p9gl.c`: OpenGL in
  one. `p9way.c`: p9wm's side of p9wl's socket on top of p9win, so changes to
  the messages in `wm/ext.c` concern it too. `mpv/`, `kitty/`: back ends and
  `patch.sh`; `ports/guix.scm` builds them. `cmd/p9wm/clone.go`: `/wm/clone`.
- `cmd/p9mcp`: the MCP server, a client of the `/wm` files.
- `wm/draw.c`, `sock.c`, `p9p-*`: devdraw server; plan9port's devdraw
  vendored (MIT), single-threaded, replies queued per client.
- `wm/gpu.c`: GBM, EGL, GLES 3: textures, targets, drawing. `core.c`'s `fill`,
  `blitpix`, `blittex` go there or to pixman (`ongpu`); `core_paint` draws into
  a KMS buffer, other backends read the picture back (`paintback`).
  p9wl's "Trees" (p9wl.c) and `Buf`/`Part` (core.c): dmabufs and who has them.
- Backends: `headless.c`, `nested.c` (tag `nested`; Wayland, xdg-shell
  files generated by build.sh), `kms.c` (libseat, atomic KMS; per output:
  GPU or dumb buffers, damage, flips; udev hotplug; libinput, xkbcommon).

## tty2 setup

`~/.config/guix/p9.scm`, loaded by `config.scm`: user glenda, auto-login
on tty2; `/etc/profile.d/p9-glenda.sh` runs the session (`p9rice -ns`, from `rice.scm`: p9d, then
`p9wm -b kms -wl` once tty2 is in front). Apply: `sudo guix system reconfigure
~/.config/guix/config.scm` and `sudo herd restart term-tty2`. Logs:
`~glenda/.local/state/p9/{p9wm,p9d}.log` (group-readable for gunter).
Ctrl-Alt-Backspace quits to a shell; `sh $P9_SESSION` restarts. rio
instead of dwl: glenda's `~/.config/p9wm/init.lua` with `require "rio"`.

## Pitfalls

- plan9port headers rename libc names (listen, bind, ...) and clash with
  `Menu`, `font`, `menuhit`: socket code lives in `sock.c`; core names
  are `winraise`, `Menumode`, `menufont`, `itemat`. Link `-lmux`.
- cgo rejects `-fsigned-char`.
- wayland-scanner output must go to a temp file before the `//go:build
  nested` line is prepended (writing to /dev/stdout truncated it).
- Guix: homes are made after activation (session hook goes in
  `/etc/profile.d`); `herd` for system services needs sudo; the `lua`
  variable isn't 5.4, use `lua-5.4`.
- No DISPLAY on a VT: p9wm sets NAMESPACE ($XDG_RUNTIME_DIR/ns) itself.
- 9term sometimes segfaults at startup (about 1 in 40 on a loaded machine;
  also seen: exit status 255): a plan9port bug, a signal handled in a new thread before libthread has
  set it up. The window closes; p9wm logs it. It can fail step 3: run that
  again, without a build alongside. Fix: patch plan9port (block signals
  around pthread_create).
- plan9port's rectclip passes empty rectangles; pixman reads negative
  sizes as huge. `fill`/`blit` drop them (the tty2 crash).
- `wctl` is rio's: a second read waits for a change, so `cat /wm/wctl` never
  ends. Read it once (`dd count=1`), or read `win/N/ctl`.
- v9fs: read a record's exact size from files that are also written, and
  open twice to read and write at once (RESULTS.md, step 10).
- `$` has two keys in newer keymaps, one above 255, which X programs never see:
  p9wl types with the others (`onrune`).
- A program from `&` or nohup ignores signals, and so do its children: p9d
  catches them for rcpu's sake.
- An import waits for the far machine at each step, so count the round trips
  (`p9d -v`), not the bytes: `dev/remote` clunks its own fids without waiting
  (`Forget`) and passes on a walk's qid (`srv9p.Qider`).
- rcpu: a read of a device of ours (`/mnt/term/wm/mouse`) that is given up there
  stays here until something comes.

## Decisions

- 2026-12-21: dwl is the default policy; rio stays built in.
- 2026-12-21: policy language is Lua 5.4, embedded (not a separate
  process on /wm/event): gestures need answers within one mouse event.
- 2026-12-21: licence is MIT or public domain; reuse permissive open-source
  code only (plan9port, pixman, wayland, xkbcommon, libdrm, libseat,
  libinput, Lua: MIT; eudev's libudev LGPL, linked dynamically).
- 2026-12-21: devdraw reuses plan9port's own code, vendored in `wm/p9p-*`.
- 2026-12-21: p9wm is the priority, ahead of PLAN step 3.
- 2026-12-21: develop nested in the Wayland desktop first, KMS after.
