# Step 0 spike results (2026-12-17, Linux 7.3.8, Go 1.27.3, Guix)

The prototypes used here (`spikemount`, `hello9p`, `union9p`, `errmap`,
`step0-mount.sh`) were replaced by p9mountd and p9d and then deleted; they
are in the first git commit.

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

Design (reference: `doc/POLICY.md`):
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

## Step 9: import and export (2026-12-22)

`step9-import.sh`: 15/15 with the kernel mount, two p9d's on one machine:
files, a union, `/net` (a connection leaving from the far p9d), and a window
made on the far p9wm, drawn and read by files. **Not tried: a real 9front, or
two machines.**

What stands in for 9front so far:

| Part | Checked against |
|---|---|
| ChaCha20-Poly1305 | RFC 8439's vector; the MAC against math/big |
| dp9ik's key exchange (AuthPAK) | 9front's formulas written again with math/big, by the same author: a misreading would be in both |
| Tickets, p9any | itself, and a small authentication server in the test |
| TLS 1.2 PSK | OpenSSL, as client and as server (by hand, not in the tests) |

- All of it is our own Go, since the build uses the standard library only.
  The field arithmetic is constant-time by construction; not measured.
- Speed on this machine: 345 MB/s through TLS, 2.3 ms for a key exchange.
- The far side's refusals come as the answer to the attach, so the user
  sees "permission denied"; the reason is in its log.
- A failed login holds one of 32 places for a second, which limits guessing.
- `dev/ufs` follows links anywhere, right for unions but not for export:
  `dev/export` uses os.Root, and opens only plain files and directories.
- OpenSSL 3 wants RFC 5746's answer even from a server that never
  renegotiates.
- `unmount new old` doesn't take an import out of a union by its name yet.

## Step 10: shared-memory pictures, SDL, bars (2026-12-22)

`step8-files.sh` 55/55, `step10-sdl.sh` 32/32 (both with the kernel mount),
`step7-wayland.sh` 49/49 (also with sanitizers), `step6-outputs.sh` 32/32,
`step9-import.sh` 17/17. **All headless: nothing here was tried on a VT**,
where the pointer warp and the monitor placing have their own code (kms.c).

`/wm/shm`: a program names a memfd (`buf PID FD w h stride`) and writes
`show`; p9wm opens `/proc/PID/fd/FD` and copies the part shown.

- Still plain text in a file, no descriptor passing: it goes through v9fs
  and p9d's relay. One copy instead of `window`'s many, done during the
  write, so there is no "buffer released" to wait for.
- Only a memfd sealed against shrinking is opened: opening other files can
  do things, and a mapped file that shrinks would kill p9wm.
- A read after `show` returns when a frame had it: that is the vsync. A
  hidden window gets an answer after 0.1 s, or games would hang.
- From another machine `buf` fails, and programs fall back to `window`
  (the SDL driver does; not tried over an import).
- `examples/plasma.c`, 792x592, headless: 1295 frames a second, drawing
  included.

SDL (`sdl/`, `sdl/guix.scm`): a video driver of one C file that uses only the
window's files. chocolate-doom, an SDL 2 program from Guix, runs as it is:
`SDL_DYNAMIC_API` makes it load ours. OpenGL draws on the GPU off screen and
is read back (sdltest at 600x480: 280 to 1800 frames a second).

- **v9fs and files that are written too**: after writes the kernel takes the
  file for longer than it is, and a short read is followed by a second one
  for the rest, which blocks. Seen on Linux 7.3 with a test of just that.
  Read a record's exact size (`shm` 36, `mouse` 49).
- **A write waits for a blocked read of the same open file** (the kernel
  locks its position). Open `mouse` twice to read and to warp.
- A blocked v9fs read can't be interrupted, so the driver's two reading
  threads last until the process ends.
- `SDL_VIDEODRIVER=wayland,x11` from the desktop beats SDL's own choice:
  `p9wm -ns` puts `plan9` in front.
- Not there: a second window, the input focus (it always has it), Vulkan,
  left and right modifiers told apart.

Also: writing `m x y` to `mouse` moves the pointer, as on Plan 9, and acme's
own warps now work (not nested: Wayland can't). dwl floats a tiled window
whose program resizes it. Bars keep their room and wallpapers go below the
windows (layer-shell's exclusive zones and layers). `wm.arrange` places
monitors. `p9 unmount host!tree old` undoes an import.

## Step 11: the GPU (2026-12-22)

`step11-gpu.sh` 37/37 (also with sanitizers in p9wl), `step12-kms.sh` 44/44;
steps 3, 4, 6, 7, 8 pass with `P9WM_GPU=on` and without. On an AMD 840M,
Mesa 26.2. **Not yet shown on a real VT**: step 12 fakes the commits.

- p9wm composites with GLES 3 straight into the KMS buffers. Drawing by
  devdraw stays in memory (memdraw); what a program flushes is uploaded to
  its window's texture. So the pixels are Plan 9's own, reads cost nothing,
  and a lost GPU loses no picture but those of dmabufs.
- `texelFetch` and whole-pixel scissors: the GPU's screen equals pixman's
  exactly, blends within 1. `ctl gpucheck` compares them, on the screen as it
  was drawn piece by piece, so it finds missing damage too (tried with a
  bug put in: it did).
- dmabufs: p9wl offers what the GPU reads (zwp_linux_dmabuf 4, with
  feedback) and passes the descriptors on. A surface tree with a dmabuf in it
  is composed by p9wm, others by p9wl as before. A client gets its buffer
  back when p9wm says that no tree has it. kitty runs.
- Clients without explicit sync rely on the kernel's implicit sync: right for
  AMD and Intel, not for NVIDIA.
- Refused buffers: modifiers, then the driver's default layout, then dumb
  buffers and the CPU. All three tried in step 12.
- Step 12 (`kmsfake.c`, preloaded) replaces libseat and the atomic commits
  only. It reads the buffer "on screen", tiled as it is, through GBM, and
  compares it with a full redraw. It can't tell whether the display
  controller would take the commit.
- libdrm's `drmModeAddFB2` calls `drmModeAddFB2WithModifiers` with NULL.
- foot scrolling at 2256x1504, 26 frames a second: p9wm took 2% of a core
  with the GPU, 3% without. The gain is for OpenGL programs, not for text.

### Viewports, explicit sync, fullscreen, SDL (2026-12-22)

`step11-gpu.sh` 49/49 (also with sanitizers in p9wl), `step12-kms.sh` 85/85,
`step10-sdl.sh` 34/34 with `P9WM_GPU=on`, 32/32 without; steps 3 to 9 pass as
before. Still **not shown on a real VT**, and NVIDIA is untried.

- **mpv runs**: OpenGL, Vulkan (`gpu-next`, which uses the explicit sync),
  `dmabuf-wayland`, `wlshm`. With `-gpu off` use `--vo=wlshm`: mpv refuses
  software OpenGL, and 0.41 then crashes in its own X11 code.
- wp_viewporter: a part of a tree has a source and a size. Only the part's
  own pixels are mixed when scaling, on the CPU too (it took the neighbours'
  at first; `gpucheck` compares the two).
- linux-drm-syncobj: p9wl holds a commit until an eventfd says its picture is
  drawn, and offers this only where the kernel has such eventfds. `rel` brings p9wm's last
  fence, which becomes the client's release point.
- Direct scanout: one opaque buffer the size of the monitor and nothing on
  top. A TEST_ONLY commit asks first; a refusal means composing. The buffer
  is held until the flip after it.
- Clients choose layouts for drawing, which the display often can't show (an
  AMD one with 10 bits here). So a fullscreen surface gets other dmabuf
  feedback, with the display's layouts first; Mesa then changes buffers.
- Fullscreen is now a state (`wctl full`, `xdg_toplevel.set_fullscreen`,
  super-e in dwl): the borders are off the monitor and bars give way.
- `/wm/shm` takes `dmabuf SLOT PID w h format modifier N FD offset stride...`
  and `show SLOT`. A dmabuf can't be opened through `/proc`, so p9wm uses
  `pidfd_getfd`; with Yama's `ptrace_scope` 1 or more that fails, and SDL
  reads back as before. SDL's buffers have the layout Mesa picks, so a
  fullscreen game may still be composed.
- Found by step 12, and older: a flip refused with EINVAL ended the session.
  Now it steps down to simpler buffers, as a refused modeset does.

### Wayland programs on window files (2026-12-22)

`step13-ports.sh` 79/79 (foot 18, emacs 10, mpv 12, kitty 18, and 21 with
p9wm on the GPU), headless, with
the kernel mount. `p9way` also ran foot and emacs with the address and
undefined-behaviour sanitizers: no reports. **Not tried on a VT, nor
between two machines**; `P9NOSHM=1` tests the way without shared memory.

- mpv 0.41 and kitty 0.48.2 took a back end of their own (`ports/`). foot
  and pgtk Emacs are Wayland throughout, so `p9way` runs them as they are.
- p9wl needed no change to serve p9way: its protocol is text on a socket.
- Text that no key of the layout types needs a key all the same: p9way adds
  it to the keymap (é on a US keyboard).
- Mesa has no sRGB surfaces off screen (EGL_BAD_MATCH); kitty is told so.
- `mp_sws_scale` changes the context's `dst`: keep the window's size apart.
- p9wm keeps the window of a program that ends without having drawn.
- p9gl gives p9wm its frames as dmabufs, blitted right way up. A clear and a
  show at 2248x1496 (AMD 840M): 361 frames a second and 0.17 ms of CPU each;
  read back, 162 and 3.1 ms. The same picture both ways.
- mpv: 1920x1080 scaled in software into 592x392, 800 frames a second.

## Interrupted reads on /net

`TestKernelShortReads` failed about once in 15 to 20 runs, and with it the package
and `guix system reconfigure`: Rflush doesn't wait for the cancelled read to
end, so the next read on the connection could get its past deadline ("i/o
timeout"). A connection now lets one read and one write at a time touch the
socket (`turn`, `dev/ipnet/conv.go`), and `srv9p.Interruptible` does a call
again that got another's deadline. 160 runs: no failure.

## X programs, rcpu, rexport, devices (2026-12-22)

`step17-x.sh` 19/19, `step16-remote.sh` 37/37 with the kernel mounts, two p9d's
on one machine. **Not tried**: 9front's own rcpu and rexport, two machines,
X on a VT, a real microphone, camera or disk.

- xwayland-satellite 0.8.3 works on p9wl unchanged, and takes the display's
  sockets with `-listenfd`, so nothing of X runs until a program connects.
- 9front sends a function as `whatis` prints it, not as its source has it:
  `rcscript` was tried on what plan9port's rc prints.
- 9term leaves its parent, so a window's programs are found by `wsysid` in
  their environment.
- After the far p9d is killed and started, an open file on the import is read
  on from where it was. Files are told from devices by their qid version, 0
  for devices.
- Another fid's operation may have made the new connection first: whether to
  try again depends on the fid's own connection, not the link's.
- SDL hides its window and shows it again to set up a renderer. A view may not
  take the focus with `unhide`, so such a window stayed hidden (step 10): the
  wctl message `show` brings a window back without the focus, and only one
  that its own program hid.

## Step 18: two machines (2026-12-22)

`step18-two.sh` 30/30, this machine (Guix) and a Fedora 44 one on the same
network, which had nothing installed: `p9` and `p9d` are copied there. Files,
`/net` (the connection comes from the other machine's address), `/proc`, `/sd`,
rcpu and rexport each way, a window on a headless p9wm there, a restart of its
p9d, and 3 seconds in which it didn't answer. **Not tried**: p9mountd on both
machines (so rcpu's `/mnt/term` was seen on this one only), 9front.

- The network there carries about 1 MB/s, for ssh too, so it says nothing of our
  top speed; imports reach the same.
- Small files were slow: about 22 exchanges with the far machine to make one,
  since `dev/remote` walks for each operation and waited for each clunk, and
  `srv9p` asked for a stat to get a qid that the walk had returned. Now the
  clunks aren't waited for and the qid is used: 50 files made and read
  in 1.6 s, before 2.6 s.
  What is left is v9fs, which looks a name up several times to make a file (it
  caches nothing here, as devices need), and a stat before each open.
- `install.sh --wm` failed on Fedora 44, after 6 minutes of plan9port: it took
  `compat-lua-devel`, which is Lua 5.1, for 5.4. It takes `lua-devel` now, and
  looks for Lua first. Built there with `--build-only`; the installing part
  (root) hasn't been run there since.
- The race detector found `client9p` reading its error without the lock.

## Clicks in icecat (2026-12-22)

- Firefox and icecat draw the page in a subsurface over all of their window,
  with an empty input region, and drop any click that comes on it. p9wl ignored
  input regions, so every click went there. It keeps them now (`s_input`,
  `pick`). Reproduced, then fixed, with the real icecat: page and menu. By
  script: `wltest input` in step 11 (with the sanitizers too).
  Not done: a click on an overlay (a menu, a bar) outside its input region
  doesn't pass to what is below, since p9wm finds overlays by rectangle.
- p9wl puts "p9wl " before a window's title, so labels tell which programs
  aren't native: Wayland and X ones, and those under `p9way`.

## Services in /wm (2026-12-22)

- p9wm shows the tree on the socket `wm/NAME` as `/wm/NAME`, through
  `dev/remote`. A service numbers its files as it likes, so their qid paths are
  moved out of the way of p9wm's.
- One that doesn't answer is left out after 2 s, and `ls /wm` waits for all at
  once, so any number of them costs 2 s.
- One write to `/wm/settings/colors` recolours borders, bar and new terminals;
  terminals that are open keep theirs.

## Step 21: a window's files against rio's source (2026-12-22)

`step21-rio.sh` 42/42, headless. The reference is the 4th edition's
`rio/{xfid,wctl,fsys}.c` and `libdraw/init.c`. Found:

- libdraw opens `cursor` to read and write; ours refused that, so no Plan 9
  program could have changed the pointer.
- libdraw keeps 4 pixels off each side of the image in `winname`, rio's border,
  unless its name starts with "noborder". Ours does now: our borders are outside.
- `mouse` kept its events for the next program that opened it.
- rio lets one program open `mouse`. We let others open it just to write: on
  Linux a write waits for a blocked read of the same open file, so SDL has two.

Then against 9front's own source (release 11952: `rio/{xfid,wctl,rio}.c`,
`libdraw`), now 56/56, headless. It has more than the 4th edition's; added:

- `kbdtap`: what is typed goes to its reader, and what is written is typed;
  "z" and an id when the window changes. Like rio, 32 messages nobody reads
  and the keys go to the window again.
- Attach `none`: `wctl` says "nowindow", takes `new`, and others with `-id`.
- `rawon` and `holdon` nest; `rawon` ends hold. `-cd 'a b'` takes quotes.
- `hide` when hidden and `unhide` when not are errors. An attach's `-hide` and
  `-cd` were ignored.
- Not copied: `rawoff` without `rawon` is an error there; "window not current"
  for `resize`.

## 9front in a virtual machine (2026-12-23)

9front 11952, unmodified, in QEMU without a network but for one address that
led to p9wm's `/srv/wsys`:

    srv tcp!10.0.2.100!564 wm
    rfork n; mount /srv/wm /mnt/wsys new; bind -b /mnt/wsys /dev; acme

acme, sam, rio with windows in it, mothra, page and colors draw, take the mouse
and keys, follow resizes, and end when their window is closed. The snarf buffer
is shared. ktrans on `kbdtap` types Japanese into acme. Only a real Plan 9
showed these, all fixed:

- Plan 9 has all its mounts on one connection, so a window made by an attach
  must go with the last file of that attach, not with the connection.
- Where a button went down was lost if the pointer moved on before the program
  read it: the move replaced the press.
- At a resize we took the old image's name away at once. Drawing still on its
  way there was then refused, and with it the rest of that write. The name now
  goes when the program lets go of the image.
- A quick run of resizes gave an `r` each. libdraw then attached several times
  to the same image, and rio's old windows painted over the new when freed. Now
  there is one `r`, and another only if the program attached to an old image.
- draw(3)'s `w` was missing (plan9port has none): page stayed blank.

Not tried: audio, `/dev/kbdtap` with several programs, a slow network.

## Step 22: the screen lock (headless; tty2 untried)

- The core has few doors: `core_mouse`, `core_key`, `core_keycode`,
  `injectkey`, `render`, `core_scanout`, and `kbdext`/`kbdconn` for the focus.
  Shut there, no window, overlay, binding or kbdtap has anything while locked.
- `passwd -S` tells a user, without root, if they have a password at all.
  Without that check, locking would be for good.
- pam_exec gives a script no PATH, and takes any failure for a system error.
- `guix shell -m` went on using its cached profile just after manifest.scm
  changed; `--rebuild-cache` once.

## Step 23: XFCE (headless; tty2 untried)

`doc/XFCE.md`. XFCE's programs are unmodified. Found on the way:

- libxfce4windowing needs `xdg-output` for a monitor's size: without it the
  panel makes no surface.
- xfdesktop 4.20.2 crashes (strlen of NULL) if `wl_output` has a name and no
  description.
- xfce4-session on Wayland logs out with `loginctl terminate-session ''`: the
  session it runs in, whichever that is. Tests need a stub `loginctl`.
- foot's title bar is a subsurface above its main one: the window geometry may
  reach outside the surface, and has to be held to all of the tree.
- foot loses a click that comes in the same millisecond as the pointer.

## Clang, bmake, musl (headless; tty2 untried)

The C needed no change; the scripts named gcc. With `gcc` and `cc` replaced by
stubs that fail:

- Guix, clang 23, `bmake`: steps 3 to 8, 10, 11, 12, 21, 22 pass.
- Alpine 3.25, clang 23, musl: `install.sh --wm --build-only`, plan9port
  included; steps 3, 4, 6, 21 pass. Run all at once, 3 and 21 each failed a
  time (quit; a read timing out) and then passed every time alone.
- plan9port takes its compiler from `CC9`, and calls gcc without it.
- clang doesn't search `LIBRARY_PATH` for `-print-file-name`; ask pkg-config.
