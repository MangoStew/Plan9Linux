---
name: p9wm
description: Drive, change or extend the p9wm desktop - run commands in terminals, type, read windows; keys, window rules, layouts, panels in Lua; and keep what works as scripts for next time.
---

# p9wm

Two kinds of Lua files, in `~/.config/p9wm/`:

- `init.lua`: the policy (keys, layouts, rules). Lua 5.4 inside p9wm. It extends `warren`, the window manager.
- any other `.lua`: a panel or window, a program of its own, run by `p9ui FILE`. Lua 5.1.

## First: is it done already?

`p9msg script` lists scripts that you or others wrote here before, with what each does; `p9msg script NAME ARGS` runs
one. Use one that fits, rather than do it by hand.

## Do things on the desktop

One command each; no `sleep`, no polling, few pictures:

| | |
|---|---|
| `p9msg run 'uname -r'` | opens a terminal, types it, waits for the end, prints the output; its exit status too. `-in N`: in window N |
| `p9msg run -b top` | the same for what doesn't end: prints the window's number and leaves it running |
| `p9msg wait win/N/text 'REGEXP'` | until window N shows that; also `win/N/label`, `status`. `-t SECONDS` |
| `p9msg -w win/N/type 'TEXT'`, `p9msg -r win/N/text` | type into window N, read it. A line break is Return |
| `p9msg shot -in N /tmp/a.jpg` | a picture of window N alone, even if covered. For what isn't text: words are cheaper by `win/N/text` |
| `p9msg shot -r X0,Y0,X1,Y1 /tmp/a.jpg` | that part of the screen, as a bar or a panel; without `-r` all of it. `p9msg -r win/N/ctl`: where window N is |
| `p9msg do terminal`, `p9msg do -h` | what warren does; `p9msg -h` has the rest |

## Leave a script behind

If a job took several commands and may come again, make them one script before you finish:

1. Write `~/.config/p9wm/scripts/NAME`: `#!/bin/sh`, then a comment `# NAME ARGS: what it does`, then `set -e` and the
   commands, chained; or `NAME.lua` for p9ui. What will differ next time is an argument. It may call other scripts.
2. `chmod +x` it, and do the job, or a harmless one like it, with `p9msg script NAME ARGS`. Keep it only if that works.
3. If one there nearly does it, or is wrong, mend that one: no second.

Not for: what one command does already, passwords or other secrets, and deleting things or sending them away without
asking. Say in your answer which script you added or changed.

## Change the desktop: the loop

1. Edit the file.
2. `p9check new new key:super-t shot:/tmp/a.png` tries it on a private screen of 1200x800: it opens windows, presses
   keys, clicks, prints where windows are and all Lua errors. Look at the PNG when you draw something. `p9check -h`.
3. When it says `no errors` and the windows are where they should be: `p9msg reload`, for the running desktop.

## init.lua

```lua
local warren = require "warren"
warren.gap = 14                     -- settings; edge, split, layout = "dwindle", follow, bar...

function warren.arrangers.centre(ids, r)      -- a layout: ids in order, r = {x0, y0, x1, y1}
	local w = (r[3] - r[1]) / 4
	for _, id in ipairs(ids) do warren.place(id, { r[1] + w, r[2], r[3] - w, r[4] }) end
end
table.insert(warren.layouts, "centre")        -- super-space comes by it

warren.keys()
warren.start()                                -- after the settings and layouts
wm.bind("super-y", function() warren.setlayout("centre") end)
wm.on("label", function(id, title) wm.log(id .. " is " .. title) end)
wm.spawn("p9ui ~/.config/p9wm/clock.lua")     -- by a shell; again at each reload, see below
```

| | |
|---|---|
| `wm.bind("super-shift-j", fn)` | `shift ctl alt super`, a character or `return space tab esc left right up down f1`. After `warren.keys()` yours win |
| `wm.on(event, fn)` | `new id`, `close id`, `focus id`, `label id text`, `output`. warren's own handlers run too, first |
| `wm.windows()` | list of `{id, x0, y0, x1, y1, current, hidden, label}`; `wm.window(id)`: one |
| `wm.outputs()` | list of `{name, x0, y0, x1, y1, use = {x0, y0, x1, y1}}`; `use`: what bars leave |
| `wm.resize(id, x0, y0, x1, y1)`, `wm.moveto(id, x, y)` | corners, not sizes. Only for floating windows: warren places the tiled |
| `warren.setfloating(id, true)` | warren leaves its place alone from then on |
| `warren.arrange()` | place all again, after you changed `warren.gap`, `edge` or `split` |
| `wm.new(nil, nil, nil, nil, cmd)`, `wm.focus(id)`, `wm.hide(id)`, `wm.delete(id)`, `wm.after(ms, fn)`, `wm.every(ms, fn)` | |

## A panel

```lua
-- clock.lua
local p = panel{ size = { 120, 32 }, anchor = "top left", margin = { 8, 0, 0, 8 }, layer = "top" }
function p.draw(c)                  -- called for each picture; draw all of it
	c:rect(0, 0, p.w, p.h, { radius = 8, color = theme.bg, click = "all" })
	c:text(p.w / 2, p.h / 2, os.date("%H:%M"), { size = 16, align = "center", color = theme.fg })
end
function p.click(name, x, y, button) wm.write("ctl", "do view 1") end   -- what p9msg takes
wm.on(function(line)                -- each event, as a line: "new 3", "close 3", "tell TEXT"
	if line == "tell clock quit" then quit() end
	p:redraw()
end)
every(60000, function() p:redraw() end)
```

A panel outlives a reload: in `init.lua`, before `wm.spawn`, say `wm.tell("clock quit")`.
`anchor`: the edges it is at. `wm.read(file)`: `"win/3/label"`, `"status"` (warren's state, as JSON: `json(text)`).
A window instead: `window{ title = "Name", size = {W, H} }`. Buttons, lists, text fields: `require "widgets"`.

## Write this, not that

| Write | Not |
|---|---|
| extend `warren.arrangers` | a copy of warren.lua |
| `wm.on("label", ...)` to know a title | the title in `new`: it has none yet |
| `wm.bind` after `warren.keys()` | before: warren's key replaces yours |
| `wm.log(text)` | `print` |
| `/wm` files through `p9msg -r FILE` | `cat` of `event` or `wctl`: they wait forever |

More: `p9ui -lib` (all of a panel's functions), `~/doc/POLICY.org` (everything), `p9wm -module warren` (its source).
