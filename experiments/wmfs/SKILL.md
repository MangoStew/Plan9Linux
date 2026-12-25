---
name: wmfs
description: Drive a Hyprland desktop (Omarchy) by files - run commands in terminals the user sees, type, read windows, take pictures, arrange windows and workspaces; keep what works as scripts.
---

# The desktop, by p9msg

If the desktop is on another machine, its terminals and their files are there too: run commands there with
`p9msg run`. What p9msg saves (`shot`) and `~/.config/p9wm/scripts` are on your side.

## One command each; no `sleep`, no polling, few pictures

| | |
|---|---|
| `p9msg -r windows` | all windows: id, title, place, size, focus, workspace. Begin here |
| `p9msg run 'uname -r'` | opens a terminal, types it, waits for the end, prints output and window number; its exit status too. `-in N`: in window N |
| `p9msg run -b top` | the same for what doesn't end: prints only the window's number and leaves it running |
| `p9msg -r win/N/text` | what a terminal shows. For all: `for i in 1 2 3; do p9msg -r win/$i/text; done` |
| `p9msg -w win/N/type 'TEXT'` | type into window N, wherever the focus is; a line break is Return. `win/N/keys 'ctrl-c'` for keys |
| `p9msg wait windows 'title="Report'`, `p9msg wait win/N/text 'REGEXP'` | until it is there; `-t SECONDS` (10) |
| `p9msg -w win/N/ctl 'fit X Y W H'` | fills that, its title bar and border too; also `place`, without them; `focus hide show close float tile`, `workspace 4`, `click X Y` (`p9msg -r win/README`) |
| `p9msg -w workspaces 4` | show workspace 4; new windows open on the one that shows |
| `p9msg -r screens` | the monitors; `usable` is what the bar leaves |
| `p9msg shot -in N a.jpg` | a picture of window N alone, even if covered: for what isn't text. Without `-in N` the screen |
| `p9msg -r clipboard`, `p9msg -w clipboard 'TEXT'` | |

A window that you place floats; the others share the room anew. If a write fails, the message says why.
Long programs: `p9msg run "cat >~/bin/x <<'EOF'` ... `EOF"`, in one go.

## Scripts

`p9msg script` lists what others left; use one that fits. If a job took several commands and may come again, leave one:
`~/.config/p9wm/scripts/NAME`, `#!/bin/sh`, then `# NAME ARGS: what it does`, `set -e`, the commands; `chmod +x`, and do the
job with it (`p9msg script NAME ARGS`). Not for one command, secrets, or deleting without asking. Say which you left.
