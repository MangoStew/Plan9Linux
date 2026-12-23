# Plan9Linux

Plan 9 for Linux: 9P servers, namespaces, and `p9wm`, a window system whose
interface is files. Read `NEXT.org` first (state, open items, test list), then
`doc/HACKING.org` (code map, pitfalls, decisions). Design is in `README.md`, `doc/DESIGN.org`, `doc/RENDER.org`,
`doc/POLICY.org`; findings are in `doc/RESULTS.org`.

## Folders

- `9p/`: p9, p9d, p9mountd and their packages. No graphics; never imports `gui/`.
- `gui/`: all that needs the window system: `p9wm/` (C core in `p9wm/wm/`),
  `p9wl/`, `panel/`, `session/`, `tools/`, `ports/`, `desktops/`.
- `etc/`: p9mountd's service files. `test/`, `doc/`: for both.

## Build

Everything runs inside `./dev.sh` (Guix shell; there is no /usr/bin here).

    ./dev.sh ./build.sh         # vet, then build all into bin/
    ./dev.sh go test ./...

No gcc, glibc or GNU make assumed: scripts source `cc.sh` and use `$CC` and
`$PKG_CONFIG`; the `Makefile` stays POSIX (bmake too).

## See it and drive it: the p9wm MCP server

`.mcp.json` registers `bin/p9mcp` as the server `p9wm`. Use its tools to look
at a change to p9wm yourself, instead of asking the user what is on screen.

- Build first: `start` runs what is in `bin/`. If the tools are missing,
  `bin/p9mcp` was probably not built when the session began: build, then ask
  the user to reconnect it with `/mcp`.
- `start` runs a private headless p9wm (warren policy). Then `key`
  (`super-return`), `type`, `mouse`, `windows`, `ctl`, `read`, `screenshot`
  (give it a `wait` so programs can draw), `log`; `stop` when done.
- After a rebuild, `start` again to get the new p9wm.
- `attach` goes to a running p9wm, and input then lands on that real screen:
  only when the user asks. It can't reach glenda's session on tty2 from
  gunter's account (the socket directory is 0700).

## Test

1. **Headless**, by you: the `test/step*.sh` that cover the change
   (`./dev.sh test/step4-policy.sh`); `NEXT.org` lists them all. Some need
   p9mountd; the top of each script says how to run it.
2. **On tty2**, by the user: the real test. Headless doesn't cover real
   display output, input devices, VT switching or monitors, so anything
   touching those (`gui/p9wm/wm/kms.c`, `gui/p9wm/wm/gpu.c`, input) isn't done until it has run
   there.
   - Run `./run.sh [p9wm flags]` in the desktop. It builds the Guix package
     and prints the command to type on tty2 (Ctrl-Alt-F2, user glenda;
     Ctrl-Alt-Backspace quits a running p9wm).
   - Give the user that command and a short list of what to try.
   - Then read the logs: `~glenda/.local/state/p9/{p9wm,p9d}.log`.
   - Don't start `p9wm -b kms` or switch VTs yourself: it takes over the
     user's screen.

Until the user confirms it on tty2, say "headless only, tty2 untried", and
write it so in `NEXT.org`.

## Conventions

- Tick off items in `NEXT.org`; write findings in `doc/RESULTS.org`.
- Licence is MIT or public domain: reuse permissively licensed code only.
- `sudo`, `herd` and `guix system reconfigure` are for the user to run.
