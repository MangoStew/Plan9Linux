# Step 0 spike results (2026-12-17, Linux 7.3.8, Go 1.27.3, Guix)

Reproduce:
```
./dev.sh go test ./...                  # 9P codec round trips
sudo ./bin/spikemount serve             # other terminal (static binary)
./dev.sh spikes/step0-mount.sh          # 29 checks, all pass
```

## Results

| Question | Answer |
|---|---|
| Can an unprivileged user mount 9p inside its own user+mount ns? | **No** (EPERM; tmpfs works). The root helper is required, as expected. |
| Detached mount (`fsmount`) passed by fd, attached with `move_mount` in the caller's userns-owned mount ns (method a) | **Works.** |
| Helper `setns` into the caller's mount ns and attach there (method b) | Works, but hazardous (see below). |
| plan9port `9p` client against our server | Works (ls, read, write, stat, create, rm, errors). |
| Linux v9fs `version=9p2000` against our server | Works: ls, cat, `echo >`, `>>`, mkdir, mv, truncate, chmod, rm, rmdir, ENOTEMPTY. |
| Union semantics through v9fs | Works: merged and deduplicated listing, first member wins, creates go to the `-c` member, `cd` below the union, live changes visible (cache=none). |
| Mounts leak to the host? | No. |
| setuid binaries inside `rfork` | Neutralized: sudo refuses ("must be owned by uid 0"), because root is unmapped. |

## Findings that change the plan

1. **`rfork` needs ambient CAP_SYS_ADMIN.** In a user namespace where the
   uid is not 0, capabilities are lost on exec. Without an ambient
   capability, a later `bind` command could not mount anything. Raising
   CAP_SYS_ADMIN as an ambient capability (scoped to the new user
   namespace) gives Plan 9 behaviour: any process can bind or mount, and
   the uid stays the real one.
2. **Method a is chosen.** Method b made the helper enter user namespaces,
   and it broke:
   - Go cannot destroy the main thread. If the locked, namespace-switched
     thread happens to be the main thread, the thread is parked in the
     caller's namespace for good.
   - `/proc/self/ns/*` then reported the caller's namespace as the
     helper's own. The helper refused a legitimate caller and, worse,
     **accepted callers from the host namespace**.
   - Fixed in the spike (lock main thread in `init`, record namespaces at
     startup). But the design lesson stands: **p9mountd never enters a
     caller's namespace.** It only builds detached mounts and passes the fds.
3. **v9fs truncates with Twstat.** `open(O_TRUNC)` becomes Topen followed
   by Twstat(length=0). Synthetic files must accept that as a no-op, as
   Plan 9 devices do.
4. **v9fs 9p2000 attach**: it sends `uname` from the mount option and
   `afid=NOFID`; it never sends Tauth. That confirms remote auth must
   happen in p9d, never in the kernel.
5. **Policy checks that worked** (they carry over to p9mountd):
   - SO_PEERCRED on the request socket.
   - pidfd taken *before* reading `/proc/<pid>`, then checked alive after.
   - The caller's mnt and user namespaces differ from the helper's
     startup namespaces.
   - `NS_GET_OWNER_UID` of the caller's user namespace equals the caller's
     uid.
   - The 9P fd is a unix socket whose peer has the caller's uid.
   - Mounts are forced `nosuid,nodev`.

## Still open for step 1+

- Require the 9P peer to be the user's own p9d (the spike only logs the exe).
- Socket permissions: use a group instead of 0666; ship as a Shepherd service.
- Per-namespace union state in p9d, and `bind -a/-b` with live re-binding
  (the spike's union is fixed at startup).
- ~~`Tflush` not yet exercised by a blocking file~~: done in step 1 (listen).

# Step 1 results (2026-12-17): /net

Reproduce: `./dev.sh go test ./...`, then with the helper running,
`./dev.sh spikes/step1-net.sh -i` (14 checks, all pass; `-i` adds DNS and a
real fetch of example.com).

What works, driven only by shell scripts (`examples/hget`, `examples/httpd-once`):
- `cs` → `clone` → `ctl connect` → `data`, as on 9front;
- `announce` plus a blocking open of `listen`;
- UDP (connect, announce, `headers` mode);
- `dns`;
- conversations listed, hung up when the last file closes, and reused;
- Ctrl-C on a blocked `listen` (Tflush);
- Linux errnos (`Connection refused`, `Invalid argument`).

## Findings

1. **Linux v9fs fills read buffers.** One `read()` becomes repeated
   Treads until the buffer is full or a read returns 0 (net/9p
   `p9_client_read`). Plan 9 returns after one Rread. On a socket this
   blocked both sides forever, which is how the first demo hung.
   - Fix (srv9p `Stream`): for kernel mounts only, the server answers the
     kernel's top-up request with 0. That request is recognisable: same
     fid, offset = previous + n, count = previous − n.
   - It only works when the program's buffer is ≤ iounit (128 KiB).
     Larger reads still fill up.
   - Plan 9 clients must not get this treatment (their `readn` would see
     EOF), so it is keyed on the attach name `v9fs`, which p9mountd sets.
2. **v9fs maps error strings by table** (measured with `spikes/errmap`).
   - It knows Plan 9's *file* errors and glibc's capitalised strerror
     texts.
   - It does not know 9front's *network* errors or Go's lowercase errno
     texts. Those become errno 526 ("Unknown error 526").
   - Fix: errors carry both texts. Kernel connections get the strerror
     text, other clients get 9front's (`srv9p.Error`, `errString`).
3. **`rfork` must build a root.** `/net` doesn't exist on Linux and the
   user can't create it.
   - `rfork` now makes a tmpfs root with the host's top-level dirs bound
     in, plus fresh `/net` and `/n`, and `/srv` bound to p9d's srv dir. It
     then does `pivot_root`.
   - It uses `pivot_root`, not chroot, so a nested `rfork` still works:
     the kernel refuses new user namespaces from inside a chroot.
4. **bash `read` on stream files can lose data.** v9fs files look
   seekable, so bash reads a chunk and seeks back what it didn't use,
   which a stream can't give back. Use `dd count=1` on `data` files. Reading
   `ctl`, `cs` and `dns` with `read` is fine.
5. `status` prints the 9front state name plus `qin 0 qout 0`. The rest of
   9front's per-connection TCP counters are not available from Linux sockets.

# Step 2 results (2026-12-17): namespace tools

Reproduce: `./dev.sh ./build.sh`, start p9mountd, then `./dev.sh spikes/step2-ns.sh`
(19 checks: 17 inside the namespace, 2 after it exits; all pass).
- Development mode: `sudo ./bin/p9mountd -p9d "$PWD/bin/p9d"`.
- Strict mode: run p9mountd from the store package (`guix build -f guix.scm`)
  and `P9D=/gnu/store/...-plan9linux-0.0.1/bin/p9d ./dev.sh spikes/step2-ns.sh`.
  This passes, and the dev `bin/p9d` is refused ("must be owned by root").

What works:
- `p9 rfork`, `bind` (plain, `-a`, `-b`, `-c`), `mount` (plain, `-a`/`-b`
  with `/srv` files), `unmount` (whole, or one member), `ns`, and `newns` with
  namespace(6) files;
- p9mountd's policy;
- unions released when unmounted;
- nothing leaks to the host.

## Design as built

- **Unions from fds.** `bind` opens the directories in its own namespace and
  passes the fds to p9d over `/srv/p9d`. p9d serves the union through
  `/proc/self/fd/N`, so it can read directories it could never reach by
  path. Each change creates a new union (copy-on-write), so a copied
  namespace never sees its child's changes. Mounts are labelled in
  mountinfo (`p9!/srv/net`, `p9union!N`) for `ns`, `bind` and `unmount`.
- **Plain binds** are logged in `/.p9ns/log`. mountinfo can't tell them apart
  from the copies `rfork` makes.
- **Packaging.** `guix.scm` builds the package; `etc/p9mountd-service.scm`
  is the Shepherd service. It is evaluated but **not installed**: that needs a
  system reconfigure plus a `p9` group.

## Findings

1. **Nested rfork must not create a new user namespace.** Mounts inherited
   into a less privileged user namespace are *locked* (the kernel forbids
   unmounting them), so a child couldn't replace an inherited union. Inside
   our namespaces we already hold CAP_SYS_ADMIN, so nested `rfork` only
   makes a new mount namespace. That is also closer to Plan 9: one user,
   many namespaces.
2. **Double close via an `os.File` finalizer.** Wrapping an fd in
   `os.NewFile`, then closing the raw fd, leaves the GC to close that number
   again later, after it had been reused for a union member. Close through
   the `*os.File`. The end-to-end test caught it; a unit test couldn't do so
   deterministically.
3. **Pinning by inode vs rebuilding.** p9mountd's `-p9d` pinned an inode at
   startup, which broke after every rebuild. Dev mode now re-checks the path
   on each request. That is no weaker: whoever can rebuild the file can also
   replace it.
4. **Running root daemons from $HOME is a privilege escalation.** Hence the
   Guix package: in the store, p9d and p9mountd are root-owned and immutable.

# Step 3 results (2026-12-21): p9wm stage 1 (CPU)

Reproduce: `./dev.sh ./build.sh && ./dev.sh spikes/step3-p9wm.sh` (headless,
no display needed; 31 checks, all pass). By hand:
`./dev.sh bin/p9wm` opens a nested window in the current Wayland desktop.

What works:
- 9term and acme (plan9port, unmodified) draw in p9wm windows through
  devdraw. They connect with `wsysid=p9wm/N`, which p9wm sets for the
  programs it starts.
- The rio menu (New, Resize, Move, Delete, Hide, plus hidden windows),
  sweeping, moving, resizing by dragging a border with button 1,
  click-to-focus, and rio's border colours.
- Takeover as under rio: acme started inside 9term gets 9term's window, and
  9term gets it back when acme exits.
- Files posted as `$P9SRV/wsys`: `ctl` (`new -r ... cmd`, plus `mouse`, `key`,
  `rune`, `dump`, `quit` for tests) and `win/N/{ctl,label}` with rio's
  wctl read format.
- A window closes when its last client exits. Deleting a window hangs up its
  clients and sends SIGHUP to the process group p9wm started.
- Nested backend: acme was shown in a nested window, resized by `wctl`, and
  redrawn. Input in the nested window has not been tried by hand yet.

## Design as built

- `wm/` is a cgo package. The C core runs on one OS-locked thread (`loop.c`
  polls on the backend fd, the devdraw sockets and an eventfd). Go sends
  synchronous text requests (`wm_request`) and reads event lines
  (`wm_event`: `new N`, `exec N`, `close N`). `cmd/p9wm` serves the files
  with srv9p and starts programs.
- devdraw is plan9port's own code, vendored as `wm/p9p-*`: `devdraw.c` (draw
  messages), `srv.c` (protocol, kbd/mouse queues; threads removed),
  `latin1.c`, `winsize.c`. It links `$PLAN9/lib`'s libmemdraw, libmemlayer,
  libdraw, libmux and lib9. p9wm implements devdraw's ClientImpl hooks
  (`draw.c`).
- Each window has a stack of clients, each with an XRGB32 image whose origin
  is 0,0. Moving a window doesn't make the client redraw; resizing replaces
  the image and queues devdraw's "resized" mouse event. Compositing uses
  pixman. Damage is one bounding rectangle per frame.
- Backends: `headless` (optionally writes a PPM after each frame) and
  `nested` (build tag `nested`: xdg-shell, two wl_shm buffers, frame
  callbacks, xkbcommon keymaps, key repeat, the cursor as a cursor surface).
  KMS comes next (stage 1b).

## Findings

1. **plan9port devdraw already has a server mode** (`devdraw -s name`,
   clients use `wsysid=name/id`), so p9wm uses the same protocol, and
   libdraw needs no changes. Its Tctxt id is what lets a program take over
   the window it was started from.
2. **lib9 without libthread works single-threaded**: QLocks become plain
   flags. So devdraw's code runs on the core thread with no RPC thread.
   srv.c had to lose its threadmain, listenproc and serveproc.
3. **plan9port's server mode never frees a client** (it leaks in `-s` mode).
   Added `draw_freeclient` to the vendored devdraw.c.
4. **plan9port's headers rename libc and socket names** (`listen` becomes
   `p9listen`; `Menu`, `font` and `menuhit` are taken). Socket code lives in
   `sock.c` without them, and the Go-facing header `wm.h` is plain C.
5. **Link order**: libdraw.a also needs libmux (`drawclient.o` is pulled
   in). cgo refuses `-fsigned-char` in `#cgo CFLAGS` (x86 is signed anyway).
6. **Replies must not block.** srv.c wrote replies with blocking writes,
   so one client that stopped reading froze every window. Replies now go
   to a per-client queue that is written when the socket is writable; at
   16 MiB the client is hung up (checked with `spikes/stuckclient.py`).
7. **Clipboard**: nested mode bridges snarf to the desktop clipboard
   (wl_data_device). Wayland only gives the selection to the focused
   window, so this is untested by script. Nested Wayland has no pointer
   warp, so `moveto` is ignored there.

## Licences (the project is MIT / public domain)

| Used | How | Licence |
|---|---|---|
| plan9port devdraw (`wm/p9p-*`, `p9p-LICENSE`) | vendored, modified | MIT |
| plan9port lib9, libdraw, libmemdraw, libmemlayer, libmux | linked statically | MIT |
| pixman | linked | MIT |
| libwayland-client, xdg-shell.xml (generated code) | linked, nested only | MIT |
| libxkbcommon | linked, nested only | MIT |
| plan9port `font/fixed` (menu font, read at run time) | data | public domain (X fixed fonts) |

# Step 3b (2026-12-21): p9wm on KMS, written, partly tried

`wm/kms.c`, backend `-b kms`. Tried so far: `bin/p9wm -probe` (lists the
outputs without taking the display) finds card0's eDP panel at
2256x1504@60, a CRTC, a primary plane and every atomic property used.
Running it needs a free VT (see NEXT.md); from inside the Wayland session
p9wm refuses `-b kms`, because the compositor holds the display.

Design: libseat (logind here, seatd elsewhere) opens the DRM and input
devices; atomic commits, the first one with ALLOW_MODESET, the rest
NONBLOCK + PAGE_FLIP_EVENT; two dumb XRGB8888 buffers with per-buffer
damage (as nested); cursor through the legacy cursor ioctls; libinput
(relative and absolute pointers, wheel in v120 units, finger scroll)
and an xkbcommon keymap from the XKB_DEFAULT_* variables. libseat's
disable/enable stops rendering and redraws everything on return.

Licences added: libdrm, libseat, libinput, xkbcommon are MIT; libudev
(eudev) is LGPL-2.1+, linked dynamically, which an MIT project may do.

First run on tty2 (glenda, `~/.config/guix/p9.scm`):
- p9wm's `.bash_profile` hook never ran. Guix creates home directories
  after activation, so a file written there at activation time is missing
  on the first boot. Moved to `/etc/profile.d/p9-glenda.sh`.
- "no namespace dir: $NAMESPACE not set, $DISPLAY not set": plan9port's
  getns() needs one of them, and a VT has neither. p9wm now sets
  `NAMESPACE=$XDG_RUNTIME_DIR/ns` when both are missing; children inherit it.
- SIGSEGV in pixman while sweeping a New window. A sweep starts as a 1x1
  outline drawn with 4-pixel strips, so two strips have min > max.
  plan9port's rectclip lets such rectangles through, and pixman_fill took
  the negative height as a huge one. Headless runs repainted only a tiny
  region, which clipped the bad strips away; KMS repainted more. fill and
  blit now drop empty rectangles; the test (`ctl redraw` during a 1x1
  sweep) crashes without the fix and passes with it.

Result (2026-12-21, after the fixes above): p9wm on KMS on tty2 works;
the user reports it smooth with no lag. The log shows clean startups since,
with no errors. Still untried: multiple outputs and hotplug, and whether a
crash gives the VT back cleanly (the SIGSEGV above did leave a working
tty2).

## Step 4: p9wm stage 2, policy in Lua (2026-12-21)

`spikes/step4-policy.sh`: 28/28; `step3-p9wm.sh`: 33/33 with the stage-1
behaviour now in `rio.lua`. Guix package builds (lua-5.4 input).

Design (reference: `POLICY.md`):
- The core offers gestures with a callback (menu, sweep, pick) or that
  follow the held buttons (move, edge), and reports events. The policy
  starts them from `wm.onbutton`, key bindings or event hooks.
- Lua runs in the core thread, so a button press is answered before the
  next mouse event; events are queued and run between poll rounds, which
  stops hooks from re-entering (a hook may cause events of its own).
- Reload builds a new Lua state and swaps it in only when init.lua ran;
  the pending gesture is dropped (its callback lived in the old state).
- Keys: backends give the typed rune, the level-0 key and the modifiers;
  bindings match the level-0 key, so super-shift-1 is "1", not "!".
- `/wm/event` is a Stream handle (v9fs short reads), one queue per open,
  oldest dropped past 4096 lines.

Findings:
1. Guix's `lua` variable is not 5.4 (5.3 in one checkout, `guix show`
   says 5.5): guix.scm names `lua-5.4`.
2. No mouse modifiers yet: dwl's super-drag isn't possible; dwl moves and
   resizes by borders in its float layout.

## Step 5: button bindings and per-window views (2026-12-21)

`step4-policy.sh`: 36/36; `step5-wsys.sh`: 18/18, including the kernel
mount (winid, label, wctl, win/, event and errors through v9fs), with the
installed p9mountd and a store-built p9d; 13/13 without p9mountd.

- Presses carry the modifiers; `wm.bind("super-button1", fn)` is tried
  before `wm.onbutton`. An Alt-click no longer starts compose when Alt
  comes up. dwl has floating windows (kept above the tiled ones), needed
  because dragging a tiled window floats it.
- p9mountd refuses p9wm's socket (its peer isn't p9d), rightly: the kernel
  should only parse p9d's output. So p9d relays (`dev/remote`), decoding
  and encoding every message. Its nodes are paths, not fids, because
  srv9p doesn't say when a node is let go; each walk costs a few more
  round trips, on a local socket.
- The view is on `/wm`, not bound over `/dev` as rio does: a union on
  `/dev` would be a nodev 9P mount, and would break `/dev/null` and ttys.
- `-ns` is off by default: rfork sets no_new_privs, so sudo fails inside.

## Step 6: several monitors and hotplug (2026-12-22)

`step6-outputs.sh`: 29/29, headless. **Not run on KMS with two monitors**:
only the panel was connected. `p9wm -probe` finds it with the new code.

- The core keeps one image, the bounding box of the outputs; each KMS
  output copies its part and flips on its own vblank, so a slow monitor
  doesn't hold back a fast one. Areas no monitor shows are drawn for nothing.
- A modeset sets all outputs in one commit and turns off everything else
  (the console may drive a monitor with the CRTC wanted for another), then
  retries without the turning off. If the hardware can't drive them all,
  the last one is dropped.
- A flip refused with EACCES (the VT is being taken away) no longer quits
  p9wm; EBUSY is tried again 10 ms later.
- Windows keep a home monitor in dwl, so replugging restores them; the core
  itself only moves windows that no output shows. dwl ignores a focus event
  that is no longer true: hiding a window makes the core focus another, and
  the late event would have switched monitors.
- Found on the way, older than this step: 9term segfaults at startup about
  once in 40 on a loaded machine (7 of 250 runs). The core dump shows
  plan9port's signal handler running in a thread that has only just been
  cloned. p9wm now logs a window's program that exits with an error.

## Step 7: Wayland programs, p9wl (2026-12-22)

`step7-wayland.sh`: 41/41 headless, with real foot 1.28 and wmenu 0.2, also
with p9wl built with the address and undefined sanitizers. The Guix package
was run in an empty environment with `-ns -wl` and the kernel mount: foot,
wmenu-run and 9term together. **Not run on a VT.**

- p9wl is a process of its own: p9wm links no Wayland server, and p9wl
  crashing costs its clients, not the session. p9wm starts it again.
- By hand on libwayland-server, not wlroots: there is no output or GPU to
  drive, and p9wm decides about windows. About 1900 lines.
- Pixels: copied from the client's buffer at the commit (it is released at
  once), composed with subsurfaces into a memfd that p9wm maps. The memfd
  is sealed against shrinking, so p9wl can't make p9wm fault.
- p9wl gets every key, also those p9wm's bindings or a Plan 9 window took
  (marked), to keep modifiers right; clients see only their own. On a VT
  switch all keys are released.
- Headless input goes in as runes, which p9wl turns into key presses; the
  physical key path is tested by p9wm nested in p9wm.
- Overlays (menus, popups) aren't windows: the policy doesn't see them.

## Step 8: a window as files (2026-12-22)

`step8-files.sh`: 30/30 with the kernel mount. `examples/paint.sh` is a
paint program in shell: it reads `/wm/mouse` and writes pictures to
`/wm/window`.

- The files are a devdraw client inside p9wm's Go side: the core already
  spoke draw(3) messages, mouse and keyboard to plan9port programs, so it
  gained only `image` (read pixels) and `clients`.
- `draw/new` answers with the 144 bytes Plan 9's does; image 0 is the
  window, and `winname` names it for the 'n' message, anew at each resize.
- Differences from Plan 9: `window` can be written (images, one after
  another, shown whole: a frame file); image names are per window; cooked
  `cons` doesn't echo, as a window has no text of its own; writing `mouse`
  doesn't move the pointer; a cursor stays after `cursor` is closed.
- Opening another program's window files takes the window over until they
  are closed, input too.
- Fixed in the vendored devdraw: an image got by name kept its screen
  image alive for ever. 180 resizes of a large window now stay level.

## Step 8b: kbd, and windows by attaching (2026-12-22)

`step8-files.sh`: 42/42 with the kernel mount; `step7-wayland.sh`: 42/42,
where p9wm nested in p9wm checks `kbd` with physical keys. **`kbd` not
tried on a VT.**

- `kbd` speaks 9front's format, one message a read. The keys are unshifted,
  modifiers included (Kshift ...); Kdown is plan9port's 0x80, as in `cons`,
  not 9front's. Open once at a time; `cons` gets nothing meanwhile.
- Key states travel among the runes of the devdraw connection (bits above
  24), so they stay in order with typed ones. Only our own Go side asks.
- When the keyboard goes elsewhere (focus, a menu, another VT) the reader is
  told all keys are up; their later releases are not its business.
- A key a binding took is not reported; the modifiers held for it are.
- Attach name `new` makes a window that lasts as long as the connection:
  srv9p tells an attach root when its connection ends (`Detacher`). Through
  p9d's relay that is when the mount goes.
- p9mountd (root) refuses spaces in a spec, so `new:-r:0:0:400:300` works too.
