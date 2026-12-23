# p9wm policy (Lua)

The C core does the mechanism: windows, drawing, input routing, and five
gestures. Lua decides the policy: what a click or a key does, what the
menu holds, where windows go. Lua 5.4 runs inside p9wm, on the core thread.

## Which file

1. `-init FILE` or `$P9WM_INIT` (`none`: no policy at all)
2. `~/.config/p9wm/init.lua` (`$XDG_CONFIG_HOME` is respected)
3. the built-in `dwl` with its keys (`require("dwl").keys()`)

`require` looks in `~/.config/p9wm/` first, then the built-in modules:
`rio`, `dwl`, `ember`, `xfwm`, `prelude`. `p9wm -module dwl` prints one, to copy and edit.

If `init.lua` fails at startup, p9wm logs the error and runs the built-in
dwl. `echo reload > /wm/ctl` (or `wm.reload()`) loads it again; when the
new one fails, the old one stays and the write returns the error.

Without a policy, windows open centred and a click focuses; there is no
menu and there are no key bindings.

## Examples

```lua
-- rio (Plan 9's overlapping windows and menu), plus two keys
require "rio"
wm.bind("super-return", function() wm.new() end)        -- centred terminal
wm.bind("super-a", function() wm.new(0, 0, 900, 700, "acme") end)
```

```lua
-- tiling
local dwl = require "dwl"
dwl.mfact = 0.6
dwl.keys()                       -- super-j/k, super-1..9, ... (see dwl.lua)
```

```lua
-- ember: workspaces, dwindle/master/monocle/float, a scratchpad
local ember = require "ember"
ember.gap = 12
ember.keys()                     -- see ember.lua
ember.start()                    -- after the settings
```

`rice/` is ember with a look and a Quickshell shell: see `rice/README.md`.

## The look

`wm.style{ name = value, ... }`; what isn't named stays. By itself p9wm looks
like rio. Only `border` and the colours work without a GPU.

| | |
|---|---|
| `border = 4` | width, 0 to 32 |
| `active`, `inactive` | the border of the current window and the others: `"RRGGBB"` or `"RRGGBBAA"`, or two of them, from the top left to the bottom right |
| `background`, `menu = {back, chosen, border}` | |
| `radius = 0` | of windows' corners |
| `shadow = {size, colour, dx, dy}` | |
| `opacity = {1, 1}` | the current window's, and the others' |
| `alpha = false` | programs' own transparency shows |
| `blur = 0` | 1 to 5: behind windows, bars and menus that show it |
| `anim = 0` | ms for windows to open, close, move, come and go |
| `live = false` | drags move the window, not an outline |

`wm.slide(dx, dy)`: windows hidden and shown from now on move by that; 0, 0:
they just fade.

## Bars and scripts

| | |
|---|---|
| `wm.status(text)` | one line for `/wm/status`, and the event `status TEXT` |
| `wm.tell(text)` | the event `tell TEXT` in `/wm/event` |
| `wm.on("do", fn)` | `fn(text)` for each `do TEXT` written to `/wm/ctl` |

`p9msg do view 3`, `p9msg -r status` and `p9msg -f event` do the other end.
ember's status is JSON; what it does on request is at `ember.commands`.

## Services: more in /wm

A program that serves 9P on the socket `$P9SRV/wm/NAME` (`/srv/wm/NAME`) has
its tree in `/wm/NAME`. If it dies the name goes, and nothing else; the next
one to take the socket replaces it. p9wm attaches with the name `""` for the
full tree, and `view` for the `/wm` of a window (`p9wm -ns`): refuse names you
don't know, and give `view` only what any program may have. That is a default,
not a wall: a program that can open `/srv/wsys` has it all.

`p9settings` is one: `/wm/settings/colors`, `wallpaper` and `event`.

    p9msg -w settings/colors accent=5891d5
    cat palette.sh >/wm/settings/colors     # with the full tree mounted
    p9msg -w settings/colors reset

It tells the policy with `do settings KEY=RRGGBB ...`; `rice/init.lua` shows
what to do with that.

`p9notify` is another: `/wm/notify`. A write to `send` is a notification, its
first line the heading; one to `urgent` stays until it is dismissed.

    make; echo make is done >/wm/notify/send
    p9msg -r notify/log                     # what you missed

To show them, read `event` and write `dismiss ID` to `ctl`, as
`rice/shell/Notifications.qml` does. The `/wm` of a window has `send` and
`urgent` only. What programs send by D-Bus is shown, but isn't in `log`.
A new service in Go: package `wmsrv` does all but the files.

`p9session` is `/wm/session`: it keeps the desktop's programs running (its
arguments, and the lines of `~/.config/p9wm/session/run`), and

    p9msg -w session/ctl lock               # or logout, restart NAME, ...
    p9msg -r session/programs
    p9msg -f session/event                  # locked, unlocked

The `/wm` of a window has `state` and `event` only.

### The lock

`wm.lock()` (ember: super-shift-l), or `lock` to `/wm/ctl`. p9wm itself covers
the screen and keeps all keys and the mouse, so no program that dies opens
it, and no file unlocks. The password is the user's own, by PAM (service
`p9wm` if `/etc/pam.d` has it, else `login`) through `p9auth`; run `p9auth;
echo $?` to try yours. A user without one can't lock. Esc or ctrl-u clears
what was typed.

`p9run` keeps `~/.local/state/p9/locked` while it is locked. p9wm starts
locked if that is there: after a crash, and after a reboot with an automatic
login. Ctrl-Alt-Backspace does nothing meanwhile; Ctrl-Alt-Fn still works, so
other VTs need logins of their own. If p9wm can't start any more, remove the
file as root. The lock is against who is at the keyboard, not against the
user's own programs. Dead keys and Compose don't work in the password.

## The wm table

Requests (they return the reply, or nil and the error):

| | |
|---|---|
| `wm.new([x0, y0, x1, y1], [cmd])` | make a window and run `cmd` in it (nil: `-term`, false: nothing); returns its id |
| `wm.exec(id, [cmd])` | run a command in a window |
| `wm.focus(id)`, `wm.raise(id)`, `wm.lower(id)` | |
| `wm.hide(id)`, `wm.unhide(id)`, `wm.delete(id)` | |
| `wm.full(id, on)` | fullscreen, or back; without `on`, the other. Programs ask for it too |
| `wm.moveto(id, x, y)`, `wm.resize(id, x0, y0, x1, y1)` | outer rectangle |
| `wm.screen()` | x0, y0, x1, y1, current id |
| `wm.outputs()` | the monitors, left to right: `{name, x0, y0, x1, y1, current, use}` (`current`: has the pointer; `use`: `{x0, y0, x1, y1}`, what bars leave for windows; the `output change` event tells when it changes) |
| `wm.arrange{[name] = {x, y}, ...}` | where monitors go, also those plugged in later; the others go to the right. The same place twice shows the same thing twice |
| `wm.unfocus()` | no window gets the keys |
| `wm.current()` | current id, 0 for none |
| `wm.windows()` | bottom to top: `{id, x0, y0, x1, y1, current, hidden, label}` |
| `wm.window(id)` | one of those |
| `wm.req(s)`, `wm.ctl(s)`, `wm.wctl(id, s)` | raw core requests (as the /wm files) |
| `wm.reload()`, `wm.quit()`, `wm.log(s)` | |

Gestures: they start now and call back when done (nil: cancelled):

| | |
|---|---|
| `wm.menu(items, fn)` | menu under the pointer while the pressed button is held; `fn(i)` |
| `wm.sweep(fn, [box])` | the next press sweeps a rectangle; `fn(x0, y0, x1, y1)` |
| `wm.pick(fn, [onpress])` | the next press chooses a window; `fn(id)` at the release (or at the press) |
| `wm.move(id)`, `wm.edge(id)` | drag-move or drag-resize while the buttons stay down |

Hooks:

| | |
|---|---|
| `wm.onbutton(fn)` | `fn{id, where, buttons, mods, x, y}` for each press outside a grab; `where` is `window`, `border` or `background`; return true when handled. Unhandled: focus the window, or give the click to its program if it is current |
| `wm.spawn("foot")` | run a program that opens its own window (Wayland, needs `p9wm -wl`; `wm.wayland` tells); in dwl set `dwl.wlterm`, `dwl.menu` |
| `wm.bind("super-shift-j", fn)` | modifiers `shift ctl alt super`; keys are characters or `return tab space esc backspace delete up down left right home end pgup pgdown f1`..`f12`. A bound key does not reach the program |
| `wm.bind("super-button1", fn)` | the same for a button press (`button1`..`button3`), before `onbutton`; `fn` gets the same table and may start a gesture (`wm.move(b.id)`); returning false passes the press on |
| `wm.on(event, fn)` | `new id`, `close id`, `focus id`, `label id text`, `geom id x0 y0 x1 y1`, `hide id`, `unhide id`, `full id 0|1`, `output add|change|del NAME WxH x y`; `"*"` gets them all as `(name, ...)` |
| `wm.onplace(fn)` | `fn(dx, dy)` returns the outer rectangle for a new window with no rectangle given |

Constants: `wm.B1 B2 B3`, `wm.SHIFT CTL ALT SUPER`.

### A desktop

For taskbars, pagers and programs with their own title bars (`xfwm.lua` does
all of this). It starts with the first `desk`, and lasts until p9wm ends, even
if another policy is loaded:

- `wm.req("desk N I")`: there are N workspaces and I is shown. From then on
  programs draw their own title bars and choose their own size.
- `wm.req("task ID MAX MIN")`: a window's state, 0 or 1. Send it for each
  window, and again when it changes.
- `wm.on("bridge", f)`: p9wl started again and knows nothing; send both again.
- `wm.on("ask", function(id, what, a, b) end)`: a program, taskbar or pager
  wants something, and nothing happens unless the policy does it. `what` is
  `max`, `min`, `full` (a is 0 or 1), `move`, `resize`, `size` (a by b, without
  the border), `activate`, `close`, or, with id 0, `workspace` (a).

## /wm/event

The same events, as lines, for programs outside p9wm. Each open gets the
events from then on; reads block.

```sh
9p read wsys/event        # or: cat /wm/event, in a window of p9wm -ns
```
