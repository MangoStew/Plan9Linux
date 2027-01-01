-- warren: a tiling window manager with workspaces; the p9wm default.
--
-- Each monitor has workspaces 1-9 of its own, and each workspace its own
-- layout: dwindle (every window halves what is left), master (one large, the
-- rest stacked), monocle, float. It tells bars what it does in /wm/status,
-- and does what they say: p9msg do view 3.
-- Keys (mod is super; warren.mod, or $P9WM_MOD: alt, ctl):
--	mod-return	terminal	mod-shift-c	close the window
--	mod-p	launcher	mod-s	scratchpad: a terminal that comes and goes
--	mod-shift-p	lock, log out, shut down
--	mod-j, mod-k	focus next/previous	mod-arrows	focus that way
--	mod-shift-j, -k	move it along the order	mod-shift-arrows	swap that way
--	mod-shift-return	to the front	mod-h, mod-l	first split smaller/larger
--	mod-1..9	workspace	mod-shift-1..9	send the window there
--	mod-tab	the last workspace	mod-[, mod-]	previous/next one
--	mod-space	next layout	mod-t, mod-w, mod-m, mod-f	dwindle, master, monocle, float
--	mod-shift-space	float or tile the window	mod-e	fullscreen
--	mod-minus, mod-equal	gaps smaller/larger
--	mod-comma, mod-period	focus the monitor left/right (shift: send)
--	volume and brightness keys; three fingers left/right: next/previous workspace
--	alt-tab	the window before this one, and so on while alt is held (shift: back)
--	mod-o	all windows, small	mod-v	what was copied before
--	mod-a	volume, Wi-Fi...	mod-n	notifications	mod-d	the month
--	mod-i	settings	print, mod-shift-s	a picture of the screen
--	play, next and previous song keys
--	mod-shift-l	lock	mod-shift-r	reload	mod-shift-q	quit
-- mod-button1 moves, mod-button3 resizes (they float it), mod-button2 tiles.
--
-- In ~/.config/p9wm/init.lua (p9run makes one with all of it: gui/lua/init.lua):
--	local warren = require "warren"
--	warren.gap = 12		-- and so on, then
--	warren.keys()
--	warren.start()

-- $P9WM_MOD chooses the modifier without an init.lua
local mod = os.getenv("P9WM_MOD")
if mod ~= "alt" and mod ~= "ctl" then
	if mod and mod ~= "" and mod ~= "super" then wm.log("P9WM_MOD is alt, ctl or super, not " .. mod) end
	mod = "super"
end

local warren = {
	mod = mod,
	gap = 7,		-- between windows, at the monitor's edges, and round the bar
	edge = nil,		-- another room at the edges and round the bar: this, and half of gap
	radius = 9,		-- of the windows' corners and the bar's
	split = 0.5,		-- the first window's share
	layout = "dwindle",
	slide = 0.12,		-- how far workspaces slide, of the monitor's width
	term = nil,		-- a Wayland program with p9wm -wl, else p9wm's -term; nil: kitty, in our colours
	scratch = nil,		-- nil: term
	menu = nil,		-- a command or a function; nil: p9ui :menu, in our colours
	font = "sans",		-- the bar's and the launcher's
	-- p9ui :bar, floating: what it has where; or your arguments for it; or false. They are
	-- workspaces, layout, title, clock, modules (those below), one of these modules, or a
	-- function that gets the monitor's name and returns text as bar.lua has it.
	bar = { left = { "workspaces", "layout", "title" }, middle = { "clock" }, right = { "modules" }, height = 32 },
	osd = true,		-- by p9ui: notifications, and the volume as it changes; or false
	lock = ":lock",		-- the lock screen's looks, a script for p9ui; false: p9wm's own plain one
	notify = true,		-- /wm/notify, by p9session, if nobody has it
	-- in the bar, in this order, those that the machine has: gui/lua/modules.lua; or false
	modules = { "media", "cpu", "mem", "temp", "wired", "wifi", "bt", "light", "vol", "mic", "bat", "bell", "quick" },
	clock = "%d %b  %H:%M  %A",	-- in the middle of the bar, as strftime has it; or false
	tray = true,		-- icons of programs in the bar (/wm/tray, by p9session)
	autostart = {},		-- commands or functions, run once: not again in a reload
	follow = false,		-- true: the window the pointer goes into is the current one
	session = true,		-- under p9run: p9session is also /wm/session (idle and sleep lock, your programs) and /wm/settings
	bus = false,		-- true: p9session is the D-Bus session bus too, if there is none: no dbus-daemon
	-- A burrow under the pines. The blue only says "you are here". The
	-- windows', the menus' and the bar's; what wm.style is told in init.lua wins.
	colors = {
		bg = "1b1916", raised = "292520", border = "3d372f",	-- raised: menus
		dim = "948a7b", fg = "e8e4d0", accent = "336b78",
		ok = "99b86a", warn = "e0b45c", urgent = "d9705f",	-- for a bartext of yours
	},
	wallpaper = ":pines",	-- a png, jpeg or gif; :pines is p9ui's own; false: none
	layouts = { "dwindle", "master", "monocle", "float" },
}

local default = {}	-- the colours as they are above
for k, v in pairs(warren.colors) do default[k] = v end

local order = {}	-- tiling order
local win = {}		-- id -> { mon, ws, float, full, w, h (as last placed) }
local mons = {}		-- monitor name -> { ws, last, layout = { ws -> name }, sel = { ws -> id } }
local outs = {}		-- plugged in
local selmon, sel
local scratch		-- the scratchpad's window; its ws is 0 when put away
local wantscratch	-- the next window is it
local started

local function out(name)
	for i, o in ipairs(outs) do
		if o.name == name then return o, i end
	end
end

local function mon(name)
	if not mons[name] then mons[name] = { ws = 1, last = 1, layout = {}, sel = {} } end
	return mons[name]
end

local function layoutof(name)
	local m = mon(name)
	return m.layout[m.ws] or warren.layout
end

local function monof(id) return out(win[id].mon) and win[id].mon or outs[1].name end

local function visible(id)
	return win[id] and win[id].ws == mon(monof(id)).ws
end

local function shown(name)
	local t = {}
	for _, id in ipairs(order) do
		if visible(id) and monof(id) == name then t[#t+1] = id end
	end
	return t
end

local function tiled(name)
	local t = {}
	if layoutof(name) == "float" then return t end
	for _, id in ipairs(shown(name)) do
		if not win[id].float and not win[id].full then t[#t+1] = id end
	end
	return t
end

local function index(id)
	for i, x in ipairs(order) do if x == id then return i end end
end

local function outat(x, y)
	for _, o in ipairs(outs) do
		if x >= o.x0 and x < o.x1 and y >= o.y0 and y < o.y1 then return o.name end
	end
end

local function place(id, r)
	local g = warren.gap / 2
	local x0, y0 = math.floor(r[1] + g), math.floor(r[2] + g)
	local x1, y1 = math.floor(r[3] - g), math.floor(r[4] - g)
	win[id].w, win[id].h = x1 - x0, y1 - y0
	wm.resize(id, x0, y0, x1, y1)
end

local arrangers = {}

function arrangers.dwindle(ids, r)
	for i, id in ipairs(ids) do
		if i == #ids then return place(id, r) end
		local a, b = { table.unpack(r) }, { table.unpack(r) }
		local share = i == 1 and warren.split or 0.5
		if r[3] - r[1] >= r[4] - r[2] then
			a[3] = r[1] + (r[3] - r[1]) * share
			b[1] = a[3]
		else
			a[4] = r[2] + (r[4] - r[2]) * share
			b[2] = a[4]
		end
		place(id, a)
		r = b
	end
end

function arrangers.master(ids, r)
	if #ids == 0 then return end
	if #ids == 1 then return place(ids[1], r) end
	local x = r[1] + (r[3] - r[1]) * warren.split
	place(ids[1], { r[1], r[2], x, r[4] })
	local h = (r[4] - r[2]) / (#ids - 1)
	for i = 2, #ids do
		place(ids[i], { x, r[2] + (i-2)*h, r[3], r[2] + (i-1)*h })
	end
end

function arrangers.monocle(ids, r)
	for _, id in ipairs(ids) do place(id, r) end
	if sel and visible(sel) and not win[sel].float then wm.raise(sel) end
end

function arrangers.float() end

-- status: one line of JSON for bars

local function quote(s)
	return '"' .. s:gsub('[%c"\\]', function(c) return string.format("\\u%04x", c:byte()) end) .. '"'
end

local recent = {}	-- windows, the last one that was current first
local function used(id)
	if recent[1] == id then return end
	for i, x in ipairs(recent) do if x == id then table.remove(recent, i) break end end
	table.insert(recent, 1, id)
end

local laststatus, bar
local function status()
	if sel then used(sel) end
	local ms = {}
	for _, o in ipairs(outs) do
		local m = mon(o.name)
		local n = { 0, 0, 0, 0, 0, 0, 0, 0, 0 }
		for id, w in pairs(win) do
			if monof(id) == o.name and w.ws > 0 then n[w.ws] = n[w.ws] + 1 end
		end
		ms[#ms+1] = string.format('%s:{"workspace":%d,"layout":%s,"windows":[%s]}',
			quote(o.name), m.ws, quote(layoutof(o.name)), table.concat(n, ","))
	end
	local w = sel and wm.window(sel)
	local where = {}	-- for ourselves, after a reload
	for _, id in ipairs(order) do
		where[#where+1] = string.format('"%d %d%s"', id, win[id].ws, win[id].float and " float" or "")
	end
	local s = string.format('{"monitor":%s,"window":%d,"title":%s,"monitors":{%s},"where":[%s]}',
		quote(selmon), w and w.id or 0, quote(w and w.label or ""), table.concat(ms, ","), table.concat(where, ","))
	if s ~= laststatus then
		laststatus = s
		wm.status(s)
		bar()
	end
end

-- The bar: a line for p9ui :bar, which has the language. Set warren.bartext to
-- say something else; it gets the monitor's name. Ours has the burrow's map:
-- rooms joined by tunnels, full if there are windows, and where you are.

-- What shows on colour k: our text's, or the background's.
local function light(k)
	local r, g, b = k:gsub("^#", ""):match("^(%x%x)(%x%x)(%x%x)")
	return r and (299*tonumber(r, 16) + 587*tonumber(g, 16) + 114*tonumber(b, 16)) / 1000 or 0
end
local function ink(k)
	local c = warren.colors
	local fg, bg = light(c.fg), light(c.bg)
	return (math.abs(light(k) - fg) > math.abs(light(k) - bg) and c.fg or c.bg):gsub("^#", ""):sub(1, 6)
end

-- What the clicks and the wheel do on the modules; wifi and bt have menus of their own.
local onmodule = {
	vol = "%{A:volume mute}%{A4:volume up}%{A5:volume down}", mic = "%{A:mic mute}",
	light = "%{A4:brightness up}%{A5:brightness down}",
	bell = "%{A:notes}%{A3:quiet}", quick = "%{A:quick}", media = "%{A:media toggle}%{A3:media next}%{A4:media previous}%{A5:media next}",
}
local function module(name)
	local on = onmodule[name] or ""
	return on .. "%{M:" .. name .. "}" .. ("%{A}"):rep(select(2, on:gsub("%%{A", "")))
end

local function plaintext(s) return (s:gsub("%%", "%%%%")) end

local items = {}
function items.workspaces(name)
	local m, c, n, t = mon(name), warren.colors, {}, {}
	for id, w in pairs(win) do
		if monof(id) == name then n[w.ws] = true end
	end
	local last = m.ws	-- one room past those in use: the next to dig
	for i = 1, 9 do if n[i] then last = math.max(last, i) end end
	for i = 1, math.min(last + 1, 9) do
		local room
		if i == m.ws then
			local here = name == selmon and c.accent or c.dim
			room = string.format("%%{F%s}%%{P%s}%d%%{P-}", ink(here), here, i)
		else
			room = string.format("%%{F%s}%%{G:%s}", n[i] and c.fg or c.dim, n[i] and "dot" or "ring")
		end
		t[#t+1] = string.format("%%{A:on %s view %d}%s%s%%{F-}%%{A}", name, i,
			i > 1 and "%{F" .. c.border .. "}%{G:line}" or "", room)
	end
	return table.concat(t)
end
function items.layout(name)
	return string.format("%%{A:on %s layout}%%{F%s}%s%%{F-}%%{A}", name, warren.colors.dim, layoutof(name))
end
function items.title(name)
	local w = sel and name == selmon and wm.window(sel)
	return w and w.label ~= "" and "%{E}" .. plaintext(w.label) or ""
end
function items.clock() return warren.clock and "%{A:calendar}%{D:" .. warren.clock .. "}%{A}" or "" end
function items.modules()
	local t = {}
	for _, name in ipairs(warren.modules or {}) do t[#t+1] = module(name) end
	return table.concat(t)
end

-- What is between two items: 14, of which a module has 7 itself.
local function between(a, b)
	local n = 14
	if a:gsub("%%{A}", ""):find("%%{M:[^}]*}$") then n = n - 7 end
	if b:gsub("%%{A%d?:[^}]*}", ""):find("^%%{M:") then n = n - 7 end
	return n > 0 and "%{O:" .. n .. "}" or ""
end

local wholebar = warren.bar
function warren.bartext(name)
	local all = type(warren.bar) == "table" and warren.bar or wholebar
	local s = ""
	for _, side in ipairs{ { "%{l}", all.left }, { "%{c}", all.middle }, { "%{r}", all.right } } do
		s = s .. side[1]
		local last
		for _, x in ipairs(side[2] or {}) do
			local fn = type(x) == "function" and x or items[x]
			local text = fn and tostring(fn(name) or "") or module(tostring(x))
			if text ~= "" then
				s = s .. (last and between(last, text) or "") .. text
				last = text
			end
		end
	end
	return s
end

local lastbar
function bar(again)
	if not warren.bar then return end
	local s = "bar "
	for _, o in ipairs(outs) do s = s .. "%{S:" .. o.name .. "}%{l}" .. warren.bartext(o.name) end
	if again or s ~= lastbar then
		lastbar = s
		wm.tell(s)
	end
end

local function quoted(s) return "'" .. s:gsub("'", "'\\''") .. "'" end

-- Those of before a reload go; the new ones ask for what to show (commands).
local haswall, choosewall
local function startwall()
	wm.tell("wallpaper quit")
	haswall = warren.wallpaper and true or false
	if haswall then wm.spawn("p9ui :wall -tell wallpaper " .. quoted(warren.wallpaper)) end
end
-- The bar is as far from the edges as windows are, and they from it.
local function edge() return warren.edge or warren.gap / 2 end
local function barmargin()
	local out = math.max(0, math.floor(edge() + warren.gap / 2))
	return string.format("%d,%d,0,%d", out, out, out)
end
local theme
local function startbar()
	wm.tell("bar quit")
	if warren.bar then
		local more = type(warren.bar) == "string" and warren.bar
			or string.format("-size 0x%d -margin %s -radius %d -pad 8 -bg ", type(warren.bar) == "table" and warren.bar.height or wholebar.height, barmargin(), math.floor(tonumber(wm.styled("radius")) or warren.radius)) .. warren.colors.bg:gsub("^#", ""):sub(1, 6) .. "d0"
		wm.spawn(string.format("p9ui :bar -tell bar -do %s -font %s -fg %s -bg %s %s %s", warren.tray and "-tray" or "",
			quoted(warren.font), warren.colors.fg, warren.colors.bg, more, theme()))
	end
end

function theme()
	local c = warren.colors
	return string.format("theme.bg=%sd8 theme.fg=%s theme.dim=%s theme.border=%s theme.accent=%s theme.ink=%s theme.urgent=%s theme.font=%s",
		c.bg:gsub("^#", ""):sub(1, 6), c.fg, c.dim, c.border, c.accent, ink(c.accent), c.urgent, quoted(warren.font))
end

local function startosd()
	wm.tell("osd quit")
	if warren.osd then wm.spawn("p9ui :osd " .. theme()) end
end

local function startlock()
	wm.tell("lock quit")
	if warren.lock then wm.spawn("p9ui " .. quoted(warren.lock) .. " " .. theme()) end
end

local function raisefloating()
	for _, id in ipairs(order) do
		if visible(id) and win[id].float and id ~= sel then wm.raise(id) end
	end
	for _, id in ipairs(order) do
		if visible(id) and win[id].full and id ~= sel then wm.raise(id) end
	end
	if sel and visible(sel) and (win[sel].float or win[sel].full or layoutof(selmon) == "float") then
		wm.raise(sel)
	end
end

function warren.arrange()
	if #outs == 0 then return end
	local now = {}
	for _, w in ipairs(wm.windows()) do now[w.id] = w end
	for _, id in ipairs(order) do
		local w = now[id]
		if w and w.hidden and visible(id) then wm.unhide(id)
		elseif w and not w.hidden and not visible(id) then wm.hide(id) end
		-- what no layout places still belongs on its monitor
		local o = out(monof(id))
		if w and visible(id) and not win[id].full and (win[id].float or layoutof(o.name) == "float")
		and outat((w.x0 + w.x1) // 2, (w.y0 + w.y1) // 2) ~= o.name then
			wm.moveto(id, math.max(o.x0, (o.x0 + o.x1 - (w.x1 - w.x0)) // 2),
				math.max(o.y0, (o.y0 + o.y1 - (w.y1 - w.y0)) // 2))
		end
	end
	if not (sel and visible(sel) and monof(sel) == selmon) then
		sel = nil
		for _, w in ipairs(wm.windows()) do	-- the topmost there
			if visible(w.id) and monof(w.id) == selmon then sel = w.id end
		end
	end
	for _, o in ipairs(outs) do
		local e = edge()
		arrangers[layoutof(o.name)](tiled(o.name),
			{ o.use.x0 + e, o.use.y0 + e, o.use.x1 - e, o.use.y1 - e })
	end
	if sel then wm.focus(sel) else wm.unfocus() end
	raisefloating()
	status()
end

local function select(id)
	sel = id
	selmon = monof(id)
end

local function focus(id)
	select(id)
	wm.focus(id)
	if layoutof(selmon) == "monocle" then wm.raise(id) end
	raisefloating()
	status()
end

-- workspaces

function warren.view(n)
	local m = mon(selmon)
	n = math.tointeger(n)
	if not n or n < 1 or n > 9 or n == m.ws then return end
	local o = out(selmon)
	wm.slide(math.floor((o.x1 - o.x0) * warren.slide) * (n > m.ws and 1 or -1), 0)
	m.sel[m.ws] = sel
	m.last, m.ws = m.ws, n
	sel = m.sel[n]	-- arrange finds another if it is gone
	warren.arrange()
	wm.slide(0, 0)
end

function warren.viewlast() warren.view(mon(selmon).last) end
function warren.viewby(d) warren.view(mon(selmon).ws + d) end	-- as if they lay side by side; none before the first
function warren.cycle(d) warren.view((mon(selmon).ws - 1 + d) % 9 + 1) end

function warren.send(n)
	n = math.tointeger(n)
	if not sel or not n or n < 1 or n > 9 or win[sel].ws == n then return end
	if sel == scratch then scratch = nil end
	win[sel].ws = n
	sel = nil
	warren.arrange()
end

-- the windows of a workspace

function warren.focusnext(d)
	local ids = shown(selmon)
	for i, id in ipairs(ids) do
		if id == sel then return focus(ids[(i - 1 + d) % #ids + 1]) end
	end
	if ids[1] then focus(ids[1]) end
end

-- The nearest window to that side of the current one.
local function toward(dir)
	local me = sel and wm.window(sel)
	if not me then return end
	local best, bestd
	for _, w in ipairs(wm.windows()) do
		if w.id ~= sel and visible(w.id) then
			local dx = (w.x0 + w.x1 - me.x0 - me.x1) / 2
			local dy = (w.y0 + w.y1 - me.y0 - me.y1) / 2
			local along = ({ left = -dx, right = dx, up = -dy, down = dy })[dir]
			local across = (dir == "left" or dir == "right") and math.abs(dy) or math.abs(dx)
			if along > 0 and (not bestd or along + 2*across < bestd) then
				best, bestd = w.id, along + 2*across
			end
		end
	end
	return best
end

function warren.focusto(dir)
	local id = toward(dir)
	if id then focus(id) end
end

function warren.swapto(dir)
	local id = toward(dir)
	if not id or win[id].float or win[sel].float or monof(id) ~= monof(sel) then return end
	local i, j = index(sel), index(id)
	order[i], order[j] = order[j], order[i]
	warren.arrange()
end

function warren.shift(d)
	local ids = tiled(selmon)
	for i, id in ipairs(ids) do
		if id == sel and #ids > 1 then
			local a, b = index(id), index(ids[(i - 1 + d) % #ids + 1])
			order[a], order[b] = order[b], order[a]
			return warren.arrange()
		end
	end
end

function warren.zoom()
	if not sel or win[sel].float then return end
	table.insert(order, 1, table.remove(order, index(sel)))
	warren.arrange()
end

function warren.setsplit(d)
	warren.split = math.min(0.85, math.max(0.15, warren.split + d))
	warren.arrange()
end

function warren.setgap(d)
	warren.gap = math.min(80, math.max(0, warren.gap + d))
	if warren.bar and type(warren.bar) ~= "string" then wm.tell("bar margin " .. barmargin()) end
	warren.arrange()
end

function warren.setlayout(name)
	if not arrangers[name] then return end
	local m = mon(selmon)
	m.layout[m.ws] = name
	warren.arrange()
end

function warren.nextlayout()
	for i, l in ipairs(warren.layouts) do
		if l == layoutof(selmon) then return warren.setlayout(warren.layouts[i % #warren.layouts + 1]) end
	end
	warren.setlayout(warren.layouts[1])
end

function warren.setfloating(id, on)
	if not win[id] or win[id].float == on then return end
	win[id].float = on
	warren.arrange()
end

function warren.togglefloating(id)
	id = id or sel
	if win[id] then warren.setfloating(id, not win[id].float) end
end

function warren.full() if sel then wm.full(sel) end end
function warren.close() if sel then wm.delete(sel) end end

function warren.drag(b, gesture)
	local id = b.id
	if not win[id] or win[id].full then return end
	focus(id)
	if layoutof(selmon) ~= "float" then warren.setfloating(id, true) end
	wm.raise(id)
	gesture(id)
end

-- monitors

local function nextmon(d)
	local _, i = out(selmon)
	return outs[(i - 1 + d) % #outs + 1].name
end

function warren.focusmon(d)
	selmon, sel = nextmon(d), nil
	warren.arrange()
end

function warren.sendmon(d)
	if not sel or #outs < 2 then return end
	win[sel].mon = nextmon(d)
	win[sel].ws = mon(win[sel].mon).ws
	sel = nil
	warren.arrange()
end

-- programs

local function run(cmd)
	if wm.wayland and cmd then return wm.spawn(cmd) end
	wm.new()
end

-- kitty in our colours, or 9term where there is no kitty. All windows are one
-- kitty's (-1), as the first takes long to start; one for this p9wm and these colours.
local pid = io.open("/proc/self/stat")
pid = pid and pid:read("n") or 0
local function term()
	if warren.term then return warren.term end
	local c = warren.colors
	local bg, fg = c.bg:gsub("^#", ""):sub(1, 6), c.fg:gsub("^#", ""):sub(1, 6)
	local o = string.format("-1 --instance-group p9wm-%d-%s-%s -o background_opacity=0.82 -o background=#%s -o foreground=#%s",
		pid, bg, fg, bg, fg)
	return "sh -c 'command -v kitty >/dev/null && exec kitty " .. o .. " \"$@\"; exec 9term \"$@\"' kitty"	-- and a command after it
end

function warren.terminal() run(term()) end

-- Start that kitty before it is wanted, with a window that never shows. It ends
-- with p9wm, and at once where there is no /wm (without -ns).
local warmed
function warren.warmterminal()
	if warren.term or not wm.wayland or warmed == term() then return end
	warmed = term()
	wm.spawn("sh -c 'command -v kitty >/dev/null && [ -e /wm/clone ] || exit 0; exec " .. warmed:match("exec (kitty .-) \"%$@\"")
		.. " --start-as=hidden sh -c \"exec cat /wm/event >/dev/null\"'")
end

function warren.launcher()
	if type(warren.menu) == "function" then return warren.menu() end
	if warren.menu then return wm.spawn(warren.menu) end
	wm.tell("menu quit")	-- one that is open
	wm.spawn("p9ui :menu -output " .. quoted(selmon) .. " -terminal " .. quoted(term()) .. " " .. theme())
end

-- The power menu: a script of p9ui's (p9ui :power), in our colours.
function warren.powermenu()
	wm.tell("power quit")	-- one that is open
	wm.spawn("p9ui :power " .. theme())
end

-- Panels that come and go: p9ui's scripts of these names. They say when they are
-- there: do popup NAME open|closed.
local clicked	-- it is a click on the bar that is being done
local popups = {}	-- name -> { open, wanted, gone = when it closed }
local function popup(name)
	popups[name] = popups[name] or {}
	return popups[name]
end
local function closepopup(name)
	local s = popup(name)
	s.open, s.wanted = false, false
	wm.tell(name .. " quit")
end
function warren.popup(name, args)
	local s = popup(name)
	if s.open or s.wanted then return closepopup(name) end
	-- the click on the bar that closed it isn't one to open it
	if clicked and s.gone and wm.msec() - s.gone < 300 then return end
	for other, o in pairs(popups) do
		if o.open or o.wanted then closepopup(other) end
	end
	s.wanted = true
	wm.spawn("p9ui :" .. name .. " " .. (args or "") .. " " .. theme())
	wm.after(3000, function() if not s.open then s.wanted = nil end end)	-- it didn't start
end
local function atbar(where) return "-anchor " .. quoted(where) .. " -output " .. quoted(selmon) .. " -margin " .. math.max(4, math.floor(warren.gap)) end

function warren.notes() warren.popup("notes", atbar("top right")) end
function warren.quick() warren.popup("quick", atbar("top right")) end
function warren.calendar() warren.popup("calendar", atbar("top")) end
function warren.clipboard() warren.popup("clip") end
function warren.settings(tab) wm.spawn("p9ui :settings " .. (tab and quoted(tab) .. " " or "") .. theme()) end
-- screen, window, or nil: it asks
function warren.shot(what)
	wm.tell("shot quit")	-- one that still asks which part
	wm.spawn("p9ui :shot " .. (what and quoted(what) .. " " or "") .. theme())
end
-- toggle, play, pause, stop, next, previous
function warren.media(what) wm.spawn("p9msg -w media/ctl " .. quoted(what or "toggle")) end

function warren.scratchpad()
	if not scratch then
		wantscratch = true
		return run(warren.scratch or term())
	end
	local w = win[scratch]
	if visible(scratch) and sel == scratch then
		w.ws, sel = 0, nil
	else
		w.mon, w.ws = selmon, mon(selmon).ws
		sel = scratch
	end
	local o = out(selmon)
	wm.slide(0, -(o.y1 - o.y0) // 6 * (w.ws == 0 and -1 or 1))
	warren.arrange()
	wm.slide(0, 0)
end

-- A window comes to the front, wherever it is.
function warren.show(id)
	local w = win[id]
	if not w then return end
	if id == scratch and not visible(id) then return warren.scratchpad() end
	selmon = monof(id)
	local m = mon(selmon)
	if w.ws == m.ws then return focus(id) end
	m.sel[w.ws] = id
	warren.view(w.ws)
end

-- The windows, those that were current last first, then the others.
local function byuse()
	local t, seen = {}, {}
	for _, l in ipairs{ recent, order } do
		for _, id in ipairs(l) do
			if win[id] and not seen[id] then
				seen[id] = true
				t[#t+1] = id
			end
		end
	end
	return t
end

-- All of them, small: p9ui :switch.
function warren.overview()
	local ids = byuse()
	popup("switch").held = false
	if #ids > 0 then warren.popup("switch", "-output " .. quoted(selmon) .. " " .. table.concat(ids, " ")) end
end

-- alt-tab: the same, but it is over when alt is let go. d: 1, or -1 for back
local tabbing	-- { ids, at }
function warren.switch(d)
	if not tabbing then
		local ids = byuse()
		if #ids == 0 then return end
		local t = { ids = ids, at = ids[1] == sel and 1 or 0 }
		tabbing = t
		wm.after(120, function()	-- who only taps it needn't see them
			if tabbing ~= t then return end
			if popup("switch").open then closepopup("switch") end
			popup("switch").held = true
			warren.popup("switch", "-hold " .. t.ids[t.at] .. " -output " .. quoted(selmon) .. " " .. table.concat(t.ids, " "))
		end)
	end
	local t = tabbing
	t.at = (t.at - 1 + d) % #t.ids + 1
	wm.tell("switch at " .. t.ids[t.at])
end
local function switched(id)
	if not tabbing then return end
	tabbing = nil
	if popup("switch").open or popup("switch").wanted then closepopup("switch") end
	if id then warren.show(id) end
end
wm.on("released", function() if tabbing then switched(tabbing.ids[tabbing.at]) end end)
wm.on("locked", function(on) if on == 1 then switched() end end)	-- nobody hears alt go up then

-- volume or brightness, up or down; volume or mic, mute. warren.osd does it, and
-- shows it.
function warren.level(what, way) wm.tell("level " .. what .. " " .. (way or "up")) end

-- What bars may ask: do NAME [ARG]

local commands = {
	view = warren.view, send = warren.send, last = warren.viewlast,
	cycle = function(d) warren.cycle(tonumber(d) or 1) end,
	layout = function(l) if l then warren.setlayout(l) else warren.nextlayout() end end,
	close = warren.close, terminal = warren.terminal, scratchpad = warren.scratchpad,
	full = warren.full, float = function() warren.togglefloating() end,
	gap = function(n) warren.setgap((tonumber(n) or warren.gap) - warren.gap) end,
	volume = function(way) warren.level("volume", way) end,
	mic = function(way) warren.level("mic", way or "mute") end,
	brightness = function(way) warren.level("brightness", way) end,
	reload = function() wm.reload() end, quit = function() wm.quit() end,
	bar = function() bar(true) end,
	focus = function(id)
		id = math.tointeger(tonumber(id))
		switched()
		if id then warren.show(id) end
	end,
	notes = warren.notes, quick = warren.quick, calendar = warren.calendar, clipboard = warren.clipboard,
	overview = warren.overview, shot = warren.shot, media = warren.media, preferences = warren.settings,
	lock = function() wm.lock() end, power = warren.powermenu,
	quiet = function()
		wm.spawn([[sh -c 'case $(p9msg -r notify/state) in *true*) q=0;; *) q=1;; esac; exec p9msg -w notify/ctl quiet $q']])
	end,
	arrange = function(text)	-- NAME X Y ...
		local t = {}
		for name, x, y in (text or ""):gmatch("(%S+) (%-?%d+) (%-?%d+)") do t[name] = { tonumber(x), tonumber(y) } end
		if next(t) then wm.arrange(t) end
	end,
	popup = function(text)	-- from the panels themselves
		local name, what = (text or ""):match("^(%S+) (%a+)$")
		if not name then return end
		local s = popup(name)
		if what == "open" then
			-- it was called off before it came, or alt is up already
			if s.wanted == false or name == "switch" and s.held and not tabbing then return closepopup(name) end
			s.open = true
			if name == "switch" and tabbing then wm.tell("switch at " .. tabbing.ids[tabbing.at]) end
		else
			s.open, s.wanted, s.gone = false, nil, wm.msec()
		end
	end,
	wallpaper = function(f)	-- none: as it is without what was chosen before
		if f then warren.wallpaper = f else choosewall() end
		if haswall and warren.wallpaper then wm.tell("wallpaper " .. warren.wallpaper) else startwall() end
	end,
	monitor = function(name)
		if out(name) and name ~= selmon then selmon, sel = name, nil; warren.arrange() end
	end,
}
warren.commands = commands
function commands.on(text)	-- on MONITOR COMMAND [ARG]
	local name, cmd, arg = (text or ""):match("^(%S+)%s+(%S+)%s*(.*)$")
	if not commands[cmd] then return wm.log("do: on what?") end
	commands.monitor(name)
	clicked = true
	local ok, err = pcall(commands[cmd], arg ~= "" and arg or nil)
	clicked = false
	if not ok then error(err, 0) end
end

wm.on("do", function(text)
	local name, arg = text:match("^(%S+)%s*(.-)%s*$")
	local fn = commands[name]
	if not fn then return wm.log("do: no command " .. tostring(name)) end
	fn(arg ~= "" and arg or nil)
end)

-- events

local function add(id, w)
	win[id] = { mon = w and outat((w.x0 + w.x1) // 2, (w.y0 + w.y1) // 2) or selmon, ws = 1, float = false, full = false }
	table.insert(order, id)
end

wm.on("new", function(id)
	if win[id] then return end
	add(id)
	win[id].mon, win[id].ws = selmon, mon(selmon).ws
	-- next to the current one, which it halves
	local i = sel and index(sel)
	if i then table.insert(order, i + 1, table.remove(order)) end
	if wantscratch then
		wantscratch, scratch = nil, id
		win[id].float = true
		local o = out(selmon).use
		local w, h = (o.x1 - o.x0) * 0.62 // 1, (o.y1 - o.y0) * 0.6 // 1
		local x, y = (o.x0 + o.x1 - w) // 2, o.y0 + (o.y1 - o.y0) * 0.12 // 1
		wm.resize(id, x, y, x + w, y + h)
	end
	sel = id
	warren.arrange()
end)

wm.on("close", function(id)
	if not win[id] then return end
	table.remove(order, index(id))
	win[id] = nil
	if id == scratch then scratch = nil end
	if id == sel then sel = nil end
	for i, x in ipairs(recent) do if x == id then table.remove(recent, i) break end end
	if tabbing then
		for i, x in ipairs(tabbing.ids) do
			if x == id then
				table.remove(tabbing.ids, i)
				if i < tabbing.at or tabbing.at > #tabbing.ids then tabbing.at = tabbing.at - 1 end
				break
			end
		end
		if #tabbing.ids == 0 then switched() end
	end
	warren.arrange()
end)

wm.on("focus", function(id)
	if id ~= 0 and win[id] and id == wm.current() and id ~= sel then
		select(id)
		raisefloating()
		status()
	end
end)

-- a program's window is to come to the front, wherever it is: after a click on its
-- notification, say (p9wl sees to it that the user wanted it)
wm.on("ask", function(id, what)
	if what == "activate" then warren.show(id) end
end)

wm.on("label", function() status() end)

wm.on("full", function(id, on)
	if not win[id] then return end
	win[id].full = on == 1
	warren.arrange()
end)

wm.on("output", function()
	outs = wm.outputs()
	if not out(selmon) then selmon = sel and monof(sel) or outs[1].name end
	warren.arrange()
end)

wm.on("geom", function(id, x0, y0, x1, y1)
	local w = win[id]
	if not w or w.full then return end
	if not w.float and layoutof(monof(id)) ~= "float" then
		-- a tiled window that its program resized floats
		local now = w.w and wm.window(id)
		if now and (now.x1 - now.x0 ~= w.w or now.y1 - now.y0 ~= w.h) then
			w.float = true
			warren.arrange()
		end
		return
	end
	local name = outat((x0 + x1) // 2, (y0 + y1) // 2)
	if name and name ~= w.mon and visible(id) then	-- dragged to another monitor
		w.mon, w.ws = name, mon(name).ws
		if id == sel then selmon = name end
		status()
	end
end)

-- One that a title bar of its own moved (p:movewindow): tiled, it changes
-- places with the window it was let go on.
wm.on("dragend", function(id, how, x, y)
	local w = win[id]
	if not w or w.float or w.full or layoutof(monof(id)) == "float" then return end
	x, y = tonumber(x), tonumber(y)
	for _, o in ipairs(wm.windows()) do
		if o.id ~= id and win[o.id] and visible(o.id) and not win[o.id].float and x >= o.x0 and x < o.x1 and y >= o.y0 and y < o.y1 then
			local i, j = index(id), index(o.id)
			order[i], order[j] = order[j], order[i]
			w.mon, win[o.id].mon = win[o.id].mon, w.mon
			w.ws, win[o.id].ws = win[o.id].ws, w.ws
			break
		end
	end
	warren.arrange()
end)

wm.on("enter", function(id)
	if warren.follow and id ~= 0 and win[id] and id ~= sel then
		select(id)
		wm.focus(id, true)	-- not on top of others for that
		status()
	end
end)

wm.onplace(function()
	local o = (out(selmon) or outs[1]).use
	local w, h = o.x1 - o.x0, o.y1 - o.y0
	return o.x0 + w // 5, o.y0 + h // 6, o.x1 - w // 5, o.y1 - h // 6
end)

wm.onbutton(function(b)
	if b.where == "background" then
		local name = outat(b.x, b.y)
		if name and name ~= selmon then
			selmon, sel = name, nil
			warren.arrange()
		end
		if b.buttons & wm.B3 ~= 0 then
			wm.menu({ "terminal", "next layout", "reload", "quit" }, function(i)
				if i then ({ warren.terminal, warren.nextlayout, wm.reload, wm.quit })[i]() end
			end)
		end
		return true
	end
	if b.where == "border" then
		focus(b.id)
		if win[b.id].float or layoutof(monof(b.id)) == "float" then
			if b.buttons & wm.B1 ~= 0 then wm.edge(b.id) else wm.move(b.id) end
		end
		return true
	end
	if b.id ~= sel and win[b.id] then	-- the click goes on to focus it
		focus(b.id)
	end
	return false
end)

-- The same as in init.lua beside this file; step 15 compares them.
function warren.keys()
	local function bind(k, fn) wm.bind(warren.mod .. "-" .. k, fn) end
	bind("return", warren.terminal)
	bind("p", warren.launcher)
	bind("shift-p", warren.powermenu)
	bind("s", warren.scratchpad)
	bind("shift-c", warren.close)
	bind("j", function() warren.focusnext(1) end)
	bind("k", function() warren.focusnext(-1) end)
	bind("shift-j", function() warren.shift(1) end)
	bind("shift-k", function() warren.shift(-1) end)
	for _, d in ipairs{ "left", "right", "up", "down" } do
		bind(d, function() warren.focusto(d) end)
		bind("shift-" .. d, function() warren.swapto(d) end)
	end
	bind("shift-return", warren.zoom)
	bind("h", function() warren.setsplit(-0.05) end)
	bind("l", function() warren.setsplit(0.05) end)
	for i = 1, 9 do
		bind(tostring(i), function() warren.view(i) end)
		bind("shift-" .. i, function() warren.send(i) end)
	end
	bind("tab", warren.viewlast)
	bind("[", function() warren.cycle(-1) end)
	bind("]", function() warren.cycle(1) end)
	bind("space", warren.nextlayout)
	bind("t", function() warren.setlayout("dwindle") end)
	bind("w", function() warren.setlayout("master") end)
	bind("m", function() warren.setlayout("monocle") end)
	bind("f", function() warren.setlayout("float") end)
	bind("shift-space", function() warren.togglefloating() end)
	bind("e", warren.full)
	bind("=", function() warren.setgap(4) end)
	wm.bind(warren.mod .. "-minus", function() warren.setgap(-4) end)
	bind(",", function() warren.focusmon(-1) end)
	bind(".", function() warren.focusmon(1) end)
	bind("shift-,", function() warren.sendmon(-1) end)
	bind("shift-.", function() warren.sendmon(1) end)
	bind("button1", function(b) warren.drag(b, wm.move) end)
	bind("button2", function(b) warren.togglefloating(b.id) end)
	bind("button3", function(b) warren.drag(b, wm.edge) end)
	for key, l in pairs{ volumeup = { "volume", "up" }, volumedown = { "volume", "down" }, mute = { "volume", "mute" },
		micmute = { "mic", "mute" }, brightnessup = { "brightness", "up" }, brightnessdown = { "brightness", "down" } } do
		wm.bind(key, function() warren.level(l[1], l[2]) end)
	end
	wm.bind("swipe3-left", function() warren.viewby(1) end)
	wm.bind("swipe3-right", function() warren.viewby(-1) end)
	wm.bind("play", function() warren.media("toggle") end)
	wm.bind("next", function() warren.media("next") end)
	wm.bind("prev", function() warren.media("previous") end)
	if warren.mod ~= "alt" then
		wm.bind("alt-tab", function() warren.switch(1) end)
		wm.bind("alt-shift-tab", function() warren.switch(-1) end)
	end
	bind("o", warren.overview)
	bind("v", warren.clipboard)
	bind("a", warren.quick)
	bind("n", warren.notes)
	bind("d", warren.calendar)
	bind("i", function() warren.settings() end)
	bind("shift-s", function() warren.shot() end)
	wm.bind("print", function() warren.shot() end)
	bind("shift-r", wm.reload)
	bind("shift-l", wm.lock)
	bind("shift-q", wm.quit)
end

local function look()
	local c = warren.colors
	wm.defaultstyle{ border = 2, radius = warren.radius, anim = 120, alpha = true, blur = 2,
		shadow = { 26, "00000090", 0, 8 }, opacity = { 1, 0.95 }, active = c.accent, inactive = c.border,
		background = c.bg, menu = { c.raised, c.accent, c.border, c.fg } }
end

-- After a change of warren.colors or warren.bar.
function warren.restyle()
	if not started then return end
	look()
	startbar()
	startosd()
	startlock()
end

-- Colours and wallpaper: those of ~/.config/theme (current.sh, KEY=RRGGBB lines;
-- wallpaper) for what init.lua leaves alone, then what /wm/settings keeps.
local conf = os.getenv("XDG_CONFIG_HOME") or (os.getenv("HOME") or "") .. "/.config"
local names = { bg_alt = "raised", fg_dim = "dim" }	-- a theme's, and ours

local function readfile(name)
	local f = io.open(conf .. name)
	local s = f and f:read("a")
	if f then f:close() end
	return s or ""
end

local function palette(name)
	local t = {}
	for k, v in readfile(name):gmatch("([%w_]+)=#?(%x%x%x%x%x%x)") do
		k = names[k] or k
		if default[k] then t[k] = v end
	end
	return t
end

local function exists(name)
	local f = name and io.open(name)
	if f then f:close() return name end
end

local mine	-- without what /wm/settings keeps
local function colours()
	if not mine then
		local theme = palette("/theme/current.sh")
		mine = {}
		for k, v in pairs(warren.colors) do
			mine[k] = v == default[k] and theme[k] or v
		end
	end
	local set = palette("/p9wm/settings/colors")
	for k, v in pairs(mine) do warren.colors[k] = set[k] or v end
end

local ownwall	-- init.lua's
function choosewall()
	if ownwall == nil then ownwall = warren.wallpaper or false end
	if not ownwall then warren.wallpaper = false return end
	local own = ownwall ~= ":pines" and ownwall
	warren.wallpaper = exists(readfile("/p9wm/settings/wallpaper"):match("[^\n]+"))
		or own or exists(conf .. "/theme/wallpaper") or ownwall
end

-- What p9ui :settings keeps of the monitors and the mouse; it goes before init.lua.
local function devices()
	local scale, places, input = {}, {}, {}
	for name, k in readfile("/p9wm/settings/scale"):gmatch("(%S+) ([%d.]+)") do scale[name] = tonumber(k) end
	for name, x, y in readfile("/p9wm/settings/arrange"):gmatch("(%S+) (%-?%d+) (%-?%d+)") do places[name] = { tonumber(x), tonumber(y) } end
	for kind, k, v in readfile("/p9wm/settings/input"):gmatch("(%a+) (%a+) (%-?[%d.]+)") do
		input[kind] = input[kind] or {}
		input[kind][k] = v
	end
	if next(scale) then
		local ok, err = wm.scale(scale)
		if not ok then wm.log("settings/scale: " .. tostring(err)) end
	end
	for kind, set in pairs(input) do	-- one by one: a bad one is refused with all that came with it
		for k, v in pairs(set) do wm.input{ [kind] = { [k] = v } } end
	end
	if next(places) then wm.arrange(places) end
end

function commands.choose(id)	-- p9session: a program asks which file
	id = tostring(id):match("^%d+$")
	if id then wm.spawn("p9ui :choose " .. id .. " " .. theme()) end
end

function commands.settings()	-- p9session, after it wrote the file
	colours()
	warren.restyle()
end

-- After the settings. Windows that exist (a reload) come back as they were.
function warren.start()
	if started then return end
	started = true
	colours()
	choosewall()
	look()
	-- a file that nobody can read must not leave us without a window manager
	local ok, err = pcall(devices)
	if not ok then wm.log("settings: " .. tostring(err)) end
	outs = wm.outputs()
	selmon = outs[1].name
	local old = wm.req("status") or ""
	for name, ws in old:gmatch('"([^"]-)":{"workspace":(%d)') do mon(name).ws = tonumber(ws) end
	for _, w in ipairs(wm.windows()) do
		add(w.id, w)
		win[w.id].ws = mon(win[w.id].mon).ws
		if w.current then select(w.id) end
	end
	local was = {}
	local seen = {}
	for id, ws, float in (old:match('"where":(%b[])') or ""):gmatch('"(%d+) (%d)( ?%a*)"') do	-- not in a title
		id = tonumber(id)
		if win[id] and not seen[id] then
			seen[id] = true
			win[id].ws, win[id].float = tonumber(ws), float ~= ""
			if ws == "0" then scratch = id end
			was[#was+1] = id
		end
	end
	for _, id in ipairs(order) do	-- in their old order, then any others
		local known
		for _, x in ipairs(was) do known = known or x == id end
		if not known then was[#was+1] = id end
	end
	order = was
	startwall()
	startbar()
	startosd()
	startlock()
	-- p9run's own p9wm, not one inside it or for a test: those needn't lock
	local srv = os.getenv("P9SRV")
	local function services(is, args)
		wm.spawn("sh -c 'p9msg -r " .. is .. " >/dev/null 2>&1 || exec p9session" .. args .. "'")
	end
	if warren.session and srv and os.getenv("P9WM_SESSION") == srv then
		services("session/state", (warren.bus and " -bus" or "") .. (warren.notify and "" or " -only session,settings,tray,dbus,media,clip,choose,portal"))
	elseif warren.notify then
		services("notify/log", " -only notify")
	end
	warren.arrange()
	warren.warmterminal()
	if old == "" then	-- nobody was here before: not a reload
		for _, x in ipairs(warren.autostart or {}) do
			-- once init.lua is read: of windows made before that nobody hears
			wm.after(1, type(x) == "function" and x or function() wm.spawn(x) end)
		end
	end
end

return warren
