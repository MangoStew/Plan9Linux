# Next

What is being worked on, and what to know to work on it. Design:
`README.org`, `PLAN.md`, `RENDER.md`, `POLICY.md`. History and findings:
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
| p9wl: Wayland programs under `p9wm -wl`; foot and wmenu in dwl | done headless and nested; tty2 untried |
| p9mcp: an MCP server so Claude can see and drive p9wm | done; `.mcp.json` registers it |
| Distribution (dp9ik, TLS-PSK, import/export), devices | not started |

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
3a. [x] kbd (keys down and up), and a window by attaching (`new`).
   [ ] Still missing: text, cons writes (a window has no text of its own).
   A Plan 9 or 9front program has not been run on draw/ yet, only
   messages made by hand.
4. [ ] Nested window by hand: typing, repeat, Alt compose, wheel, cursors,
   clipboard both ways (Wayland input is untested by scripts).
5. [ ] KMS with a second monitor (needs you; only the panel has been
   plugged in here): start with it plugged in, plug and unplug while
   running, and while on another VT. Written, and tested headless above
   the driver (step 6). super-comma/period choose the monitor, with shift
   they send the window. Also check the VT comes back after `kill -9`.
5a. [ ] Monitor arrangement is fixed: side by side, panel first, preferred
   mode. Position, mode and scale from init.lua.
5b. [ ] p9wl, missing: dmabuf (GPU clients draw in software), exclusive
   zones (bars), drag and drop, primary selection, cursor-shape, scaling,
   synchronized subsurfaces, popup repositioning at screen edges.
6. [ ] p9d at login for gunter (glenda's session already starts it).

## Order (goal, 2026-12-22: compete with Wayland, as a normal 9P file system)

1. Each window as files: done but for text (3a).
2. import/export between computers (dp9ik/TLS): remote `/net` and `/wm`.
3. Pixels for modern programs: `window` takes whole frames now, by copy;
   next a shared-memory way for local ones, then an SDL backend on it.
4. GPU. 5. Daily use: Xwayland, bars, scaling, screen lock.

## Then (stages as first numbered)

| Stage | Work |
|---|---|
| 3 | GLES backend (RENDER.md), pixel tests against memdraw |
| 4 | p9wl: xdg-shell, wl_shm (done); dmabuf; direct scanout, explicit sync |
| 5 | Desktop protocols (rest of layer-shell, foreign-toplevel, ...): XFCE/LXQt; Mango-style effects |
| 6 | PLAN step 3 (dp9ik, import/export), then /dev/draw over 9P = remote display |
| 7 | Devices MVP (README) |

## Build, run, test

Everything runs inside `./dev.sh` (Guix shell from `manifest.scm`, PLAN9 set).

- Build: `./dev.sh ./build.sh` (go vet, static tools, then p9wm with cgo
  and `-tags nested`). Packages: `guix build -f guix.scm`
  (all) or `guix-tools.scm` (p9, p9d, p9mountd only). See `INSTALL.md`.
- Run this checkout on tty2: `./run.sh` in the desktop builds the package
  and prints the command to type there (`etc/p9run`, linked in
  `/var/guix/profiles/per-user/gunter/p9`). Flags go to p9wm: with `-ns`,
  glenda gets `/wm` through the installed p9mountd, no sudo needed.
- Run nested in the desktop: `./dev.sh bin/p9wm`. Headless:
  `bin/p9wm -b headless -o frame.ppm`. KMS (a free VT only):
  `bin/p9wm -b kms`; `bin/p9wm -probe` lists outputs without touching them.
- Tests: `spikes/step3-p9wm.sh` (stage 1 under rio, 33 checks),
  `spikes/step4-policy.sh` (policy and events, 36), `spikes/step5-wsys.sh`
  (window views, `-ns`; 18 with p9mountd, see its top; 13 without), `spikes/step6-outputs.sh`
  (monitors, 29; fakes them with `ctl outputs A 800x600 B 1000x700`),
  `spikes/step7-wayland.sh` (real foot and wmenu, 42; `P9WL_ASAN=1` for
  the sanitizers), `spikes/step8-files.sh` (window files, 42 with p9mountd, run as step 5),
  `go test ./...`. The scripts are independent (run them in parallel), headless and drive p9wm through `/wm/ctl`
  (`mouse x y b [mods]`, `key text`, `rune N mods`, `press N`, `release N`, `dump file.ppm`, `redraw`).
- By Claude: `.mcp.json` runs `bin/p9mcp` (build first): tools start,
  attach, screenshot, key, type, mouse, windows, ctl, read, log, stop.
- Policy: `-init file` or `$P9WM_INIT` (`none`: no policy);
  `p9wm -module dwl` prints a built-in module.

## Code map

- `cmd/p9wm/main.go`: flags, the 9P tree (`ctl`, `snarf`, `event`,
  `win/N/{ctl,label}`), starting programs (`sh -c "exec CMD"` with
  `wsysid=p9wm/N`, own process group, SIGHUP on close), NAMESPACE. Attach
  name N: window N's view (`winView`); `-ns` mounts it on `/wm`.
- `cmd/p9wm/files.go`: a window's devices, over a devdraw connection of
  their own (`devdraw.go`); sessions, and who gets the window back.
- `dev/remote`, p9d's `serve` op (`cmd/p9d/ctl.go`): p9d re-serves another
  program's socket, since p9mountd mounts only what p9d serves; `p9 mount`
  asks for it when the service isn't p9d's (`viaP9d`).
- `wm/wm.go`, `wm.h`: Go API (Run, Request, Event); embeds `wm/lua/*.lua`.
- `wm/loop.c`: the core thread's poll loop; requests in by eventfd, event
  lines out; picks the backend; runs the policy between rounds.
- `wm/core.c`: windows, compositing (pixman), menu, gestures, requests.
- `wm/lua.c`, `policy.h`: Lua host; `wm/lua/{prelude,rio,dwl}.lua`.
- `wm/ext.c`: the socket to p9wl (`$NAMESPACE/p9wm.wl`) and its messages;
  `core.c` "p9wl's surfaces" shows them (`Ext`: window or overlay).
- `p9wl/p9wl.c`: the Wayland server. `cmd/p9wm/wayland.go` keeps it
  running, gives programs WAYLAND_DISPLAY, runs `wm.spawn` commands.
- `cmd/p9mcp`: the MCP server, a client of the `/wm` files.
- `wm/draw.c`, `sock.c`, `p9p-*`: devdraw server; plan9port's devdraw
  vendored (MIT), single-threaded, replies queued per client.
- Backends: `headless.c`, `nested.c` (tag `nested`; Wayland, xdg-shell
  files generated by build.sh), `kms.c` (libseat, atomic KMS; per output:
  dumb buffers, damage, flips; udev hotplug; libinput, xkbcommon).

## tty2 setup

`~/.config/guix/p9.scm`, loaded by `config.scm`: user glenda, auto-login
on tty2; `/etc/profile.d/p9-glenda.sh` runs the session (`p9run -ns`: p9d, then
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
- 9term sometimes segfaults at startup (about 1 in 40 on a loaded machine):
  (also seen: exit status 255) a plan9port bug, a signal handled in a new thread before libthread has
  set it up. The window closes; p9wm logs it. It can fail step 3: run that
  again, without a build alongside. Fix: patch plan9port (block signals
  around pthread_create).
- plan9port's rectclip passes empty rectangles; pixman reads negative
  sizes as huge. `fill`/`blit` drop them (the tty2 crash).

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
