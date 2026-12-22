# p9wm policy (Lua)

The C core does the mechanism: windows, drawing, input routing, and five
gestures. Lua decides the policy: what a click or a key does, what the
menu holds, where windows go. Lua 5.4 runs inside p9wm, on the core thread.

## Which file

1. `-init FILE` or `$P9WM_INIT` (`none`: no policy at all)
2. `~/.config/p9wm/init.lua` (`$XDG_CONFIG_HOME` is respected)
3. the built-in `dwl` with its keys (`require("dwl").keys()`)

`require` looks in `~/.config/p9wm/` first, then the built-in modules:
`rio`, `dwl`, `prelude`. `p9wm -module dwl` prints one, to copy and edit.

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

## The wm table

Requests (they return the reply, or nil and the error):

| | |
|---|---|
| `wm.new([x0, y0, x1, y1], [cmd])` | make a window and run `cmd` in it (nil: `-term`, false: nothing); returns its id |
| `wm.exec(id, [cmd])` | run a command in a window |
| `wm.focus(id)`, `wm.raise(id)`, `wm.lower(id)` | |
| `wm.hide(id)`, `wm.unhide(id)`, `wm.delete(id)` | |
| `wm.moveto(id, x, y)`, `wm.resize(id, x0, y0, x1, y1)` | outer rectangle |
| `wm.screen()` | x0, y0, x1, y1, current id |
| `wm.outputs()` | the monitors, left to right: `{name, x0, y0, x1, y1, current}` (`current`: has the pointer) |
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
| `wm.on(event, fn)` | `new id`, `close id`, `focus id`, `label id text`, `geom id x0 y0 x1 y1`, `hide id`, `unhide id`, `output add|change|del NAME WxH x y`; `"*"` gets them all as `(name, ...)` |
| `wm.onplace(fn)` | `fn(dx, dy)` returns the outer rectangle for a new window with no rectangle given |

Constants: `wm.B1 B2 B3`, `wm.SHIFT CTL ALT SUPER`.

## /wm/event

The same events, as lines, for programs outside p9wm. Each open gets the
events from then on; reads block.

```sh
9p read wsys/event        # or: cat /wm/event, in a window of p9wm -ns
```
