-- dwl: a tiling policy after dwl/dwm's defaults; the p9wm default.
--
-- Tags 1-9, layouts tile (master and stack), monocle and float. New
-- windows go on top of the stack in the current tags and take the focus.
-- Each monitor has its own tags in view and its own layout. When one is
-- unplugged its windows move to the first; they go back when it returns.
-- Keys (mod is super; set dwl.mod before calling dwl.keys to change it):
--	mod-return	new terminal	mod-shift-c	delete the window
--	mod-p	launcher (wmenu-run; needs p9wm -wl)
--	mod-j, mod-k	focus next/previous	mod-shift-return	to master
--	mod-h, mod-l	master smaller/larger	mod-i, mod-d	more/fewer masters
--	mod-t, mod-m, mod-f	tile, monocle, float
--	mod-1..9	view a tag	mod-shift-1..9	send the window there
--	mod-comma, mod-period	focus the monitor left/right
--	mod-shift-comma, mod-shift-period	send the window there
--	mod-0	view all	mod-shift-0	window on all tags
--	mod-shift-space	float or tile the window	mod-e	fullscreen
--	mod-shift-r	reload the config	mod-shift-q	quit p9wm
-- mod-button1 moves a window and mod-button3 resizes it (either floats a
-- tiled one); mod-button2 floats or tiles it.
-- Button 3 on the background: New, Delete, the layouts.
--
-- In ~/.config/p9wm/init.lua:
--	local dwl = require "dwl"
--	dwl.mfact = 0.6		-- and so on, then
--	dwl.keys()		-- unless you bind your own

local dwl = {
	mod = "super",
	mfact = 0.55,		-- master area share
	nmaster = 1,
	gap = 0,		-- pixels between windows
	layout = "tile",	-- a new monitor's layout
	term = nil,		-- nil: p9wm's -term
	-- with p9wm -wl, Wayland programs:
	wlterm = "foot",	-- false: use term there too
	menu = "wmenu-run",
}

local order = {}	-- window ids, master first
local tags = {}		-- id -> bitmask
local floating = {}	-- id -> true: kept out of the tiling, above it
local full = {}		-- id -> true: fullscreen, above the others
local placed = {}	-- id -> { width, height } the layout last gave it
local home = {}		-- id -> the name of its monitor, plugged in or not
local mons = {}		-- monitor name -> { view = tags on screen, layout = }
local outs = wm.outputs()	-- plugged in, left to right
local selmon = outs[1].name	-- the monitor that gets new windows and keys
local sel		-- focused window, as we last set or saw it

local function out(name)
	for i, o in ipairs(outs) do
		if o.name == name then return o, i end
	end
end

local function mon(name)
	if not mons[name] then mons[name] = { view = 1, layout = dwl.layout } end
	return mons[name]
end

-- The monitor showing window id: its home, or the first while that is away.
local function monof(id)
	return out(home[id]) and home[id] or outs[1].name
end

local function outat(x, y)
	for _, o in ipairs(outs) do
		if x >= o.x0 and x < o.x1 and y >= o.y0 and y < o.y1 then return o.name end
	end
end

local function outof(w) return outat((w.x0 + w.x1) // 2, (w.y0 + w.y1) // 2) end

local function visible(id) return tags[id] and tags[id] & mon(monof(id)).view ~= 0 end

-- The windows on screen on a monitor (default: the selected one).
local function shown(name)
	local t = {}
	name = name or selmon
	for _, id in ipairs(order) do
		if visible(id) and monof(id) == name then t[#t+1] = id end
	end
	return t
end

local function tiled(name)
	local t = {}
	for _, id in ipairs(shown(name)) do
		if not floating[id] and not full[id] then t[#t+1] = id end
	end
	return t
end

-- Floating windows stay above the tiled ones, the focused one on top.
local function raisefloating()
	for _, o in ipairs(outs) do
		if mon(o.name).layout ~= "float" then
			for _, id in ipairs(shown(o.name)) do
				if floating[id] and id ~= sel then wm.raise(id) end
			end
		end
	end
	for id in pairs(full) do
		if visible(id) then wm.raise(id) end
	end
	if sel and visible(sel) and (floating[sel] or next(full)) then wm.raise(sel) end
end

local function index(id)
	for i, x in ipairs(order) do
		if x == id then return i end
	end
end

local function place(id, x0, y0, x1, y1)
	local g = dwl.gap
	x0, y0, x1, y1 = math.floor(x0 + g), math.floor(y0 + g), math.floor(x1 - g), math.floor(y1 - g)
	placed[id] = { x1 - x0, y1 - y0 }
	wm.resize(id, x0, y0, x1, y1)
end

local layouts = {}

function layouts.tile(ids, x0, y0, x1, y1)
	local n = #ids
	local nm = math.min(dwl.nmaster, n)
	local mx = (n > nm and nm > 0) and x0 + (x1 - x0) * dwl.mfact or x1
	if nm == 0 then mx = x0 end
	for i, id in ipairs(ids) do
		if i <= nm then
			local h = (y1 - y0) / nm
			place(id, x0, y0 + (i-1)*h, mx, y0 + i*h)
		else
			local h = (y1 - y0) / (n - nm)
			local k = i - nm
			place(id, mx, y0 + (k-1)*h, x1, y0 + k*h)
		end
	end
end

function layouts.monocle(ids, x0, y0, x1, y1)
	for _, id in ipairs(ids) do place(id, x0, y0, x1, y1) end
	if sel and visible(sel) then wm.raise(sel) end
end

function layouts.float() end

function dwl.arrange()
	local wins = {}
	for _, w in ipairs(wm.windows()) do wins[w.id] = w end
	for _, id in ipairs(order) do
		local w = wins[id]
		if w and w.hidden and visible(id) then wm.unhide(id)
		elseif w and not w.hidden and not visible(id) then wm.hide(id) end
		-- a window the layout doesn't place still belongs on its monitor
		local o = out(monof(id))
		if w and visible(id) and not full[id] and (floating[id] or mon(o.name).layout == "float") and outof(w) ~= o.name then
			wm.moveto(id, math.max(o.x0, (o.x0 + o.x1 - (w.x1 - w.x0)) // 2),
				math.max(o.y0, (o.y0 + o.y1 - (w.y1 - w.y0)) // 2))
		end
	end
	for _, o in ipairs(outs) do
		layouts[mon(o.name).layout](tiled(o.name), o.use.x0, o.use.y0, o.use.x1, o.use.y1)
	end
	if not (sel and visible(sel) and monof(sel) == selmon) then sel = shown()[1] end
	if sel then wm.focus(sel) else wm.unfocus() end
	raisefloating()
end

local function select(id)
	sel = id
	selmon = monof(id)
end

-- The monitor d places to the right of the selected one, wrapping round.
local function nextmon(d)
	local _, i = out(selmon)
	return outs[(i - 1 + d) % #outs + 1].name
end

function dwl.focusmon(d)
	selmon = nextmon(d)
	sel = nil
	for _, w in ipairs(wm.windows()) do	-- its topmost window
		if visible(w.id) and monof(w.id) == selmon then sel = w.id end
	end
	dwl.arrange()
end

-- Send the focused window to another monitor, onto the tags shown there.
function dwl.tagmon(d)
	if not sel or #outs < 2 then return end
	home[sel] = nextmon(d)
	tags[sel] = mon(home[sel]).view
	sel = nil
	dwl.arrange()
end

function dwl.setfloating(id, on)
	if not tags[id] or (floating[id] or false) == on then return end
	floating[id] = on or nil
	dwl.arrange()
end

function dwl.togglefloating(id)
	id = id or sel
	if id then dwl.setfloating(id, not floating[id]) end
end

-- Move or resize a window with the button now down.
function dwl.drag(id, gesture)
	if not tags[id] then return end
	wm.focus(id)
	select(id)
	if mon(selmon).layout ~= "float" then dwl.setfloating(id, true) end
	raisefloating()
	gesture(id)
end

function dwl.setlayout(name)
	assert(layouts[name], "no layout " .. name)
	mon(selmon).layout = name
	dwl.arrange()
end

function dwl.focusstack(d)
	local ids = shown()
	if #ids == 0 then return end
	local k = 1
	for i, id in ipairs(ids) do
		if id == sel then k = i end
	end
	sel = ids[(k - 1 + d) % #ids + 1]
	wm.focus(sel)
	raisefloating()
end

function dwl.zoom()
	local i = sel and not floating[sel] and index(sel)
	if not i then return end
	local ids = tiled()
	if ids[1] == sel then	-- already master: swap with the next shown
		if #ids < 2 then return end
		i = index(ids[2])
	end
	local id = table.remove(order, i)
	table.insert(order, 1, id)
	sel = id
	dwl.arrange()
end

function dwl.view(mask)
	if mask == 0 then return end
	mon(selmon).view = mask
	dwl.arrange()
end

function dwl.tag(mask)
	if sel and mask ~= 0 then
		tags[sel] = mask
		dwl.arrange()
	end
end

function dwl.setmfact(d)
	dwl.mfact = math.min(0.95, math.max(0.05, dwl.mfact + d))
	dwl.arrange()
end

function dwl.incnmaster(d)
	dwl.nmaster = math.max(0, dwl.nmaster + d)
	dwl.arrange()
end

function dwl.spawn()
	if wm.wayland and dwl.wlterm then return wm.spawn(dwl.wlterm) end
	wm.new(nil, nil, nil, nil, dwl.term)
end

function dwl.runmenu()
	if wm.wayland then wm.spawn(dwl.menu) end
end

function dwl.killclient()
	if sel then wm.delete(sel) end
end

wm.on("new", function(id)
	if tags[id] then return end
	home[id] = selmon
	tags[id] = mon(selmon).view
	table.insert(order, 1, id)
	sel = id
	dwl.arrange()
end)

wm.on("close", function(id)
	local i = index(id)
	if not i then return end
	table.remove(order, i)
	tags[id] = nil
	full[id] = nil
	floating[id] = nil
	home[id] = nil
	placed[id] = nil
	if sel == id then sel = nil end
	dwl.arrange()
end)

wm.on("focus", function(id)
	-- older events may still be queued: only what is true now counts
	if id ~= 0 and tags[id] and id == wm.current() then
		select(id)
		raisefloating()
	end
end)

wm.on("full", function(id, on)
	if not tags[id] then return end
	full[id] = on == 1 or nil
	dwl.arrange()
end)

wm.on("output", function()
	outs = wm.outputs()
	if not out(selmon) then selmon = sel and monof(sel) or outs[1].name end
	dwl.arrange()
end)

-- A tiled window that was resized, by its program (one with a fixed size,
-- say) or through its files, floats.
local function resized(id)
	if floating[id] or full[id] or not placed[id] or mon(monof(id)).layout == "float" then return end
	for _, w in ipairs(wm.windows()) do
		if w.id == id and (w.x1 - w.x0 ~= placed[id][1] or w.y1 - w.y0 ~= placed[id][2]) then
			floating[id] = true
			dwl.arrange()
			return
		end
	end
end

-- a floating window dragged to another monitor belongs there
wm.on("geom", function(id, x0, y0, x1, y1)
	if not tags[id] or not out(home[id]) then return end
	resized(id)
	if full[id] then return end
	if not floating[id] and mon(home[id]).layout ~= "float" then return end
	local name = outof{ x0 = x0, y0 = y0, x1 = x1, y1 = y1 }
	if not name or name == home[id] then return end
	home[id] = name
	tags[id] = mon(name).view
	if id == sel then selmon = name end
	dwl.arrange()
end)

-- new windows start full size; arrange then places them
wm.onplace(function()
	local o = (out(selmon) or outs[1]).use
	return o.x0, o.y0, o.x1, o.y1
end)

wm.onbutton(function(b)
	if b.where == "background" then
		local name = outat(b.x, b.y)
		if name and name ~= selmon then
			selmon, sel = name, nil
			dwl.arrange()
		end
		if b.buttons & wm.B3 ~= 0 then
			local items = { "New", "Delete", "tile", "monocle", "float" }
			wm.menu(items, function(i)
				if i == 1 then dwl.spawn()
				elseif i == 2 then wm.pick(function(id) if id then wm.delete(id) end end)
				elseif i then dwl.setlayout(items[i]) end
			end)
		end
		return true
	end
	if b.where == "border" then
		wm.focus(b.id)
		if floating[b.id] or tags[b.id] and mon(monof(b.id)).layout == "float" then
			if b.buttons & wm.B1 ~= 0 then wm.edge(b.id) else wm.move(b.id) end
		end
		return true
	end
	return false
end)

function dwl.keys()
	local m = dwl.mod .. "-"
	wm.bind(m .. "return", dwl.spawn)
	wm.bind(m .. "p", dwl.runmenu)
	wm.bind(m .. "shift-c", dwl.killclient)
	wm.bind(m .. "j", function() dwl.focusstack(1) end)
	wm.bind(m .. "k", function() dwl.focusstack(-1) end)
	wm.bind(m .. "h", function() dwl.setmfact(-0.05) end)
	wm.bind(m .. "l", function() dwl.setmfact(0.05) end)
	wm.bind(m .. "i", function() dwl.incnmaster(1) end)
	wm.bind(m .. "d", function() dwl.incnmaster(-1) end)
	wm.bind(m .. "shift-return", dwl.zoom)
	wm.bind(m .. "shift-space", function() dwl.togglefloating() end)
	wm.bind(m .. "button1", function(b) dwl.drag(b.id, wm.move) end)
	wm.bind(m .. "button2", function(b) if tags[b.id] then dwl.togglefloating(b.id) end end)
	wm.bind(m .. "button3", function(b) dwl.drag(b.id, wm.edge) end)
	wm.bind(m .. "e", function() if sel then wm.full(sel) end end)
	wm.bind(m .. "t", function() dwl.setlayout("tile") end)
	wm.bind(m .. "m", function() dwl.setlayout("monocle") end)
	wm.bind(m .. "f", function() dwl.setlayout("float") end)
	wm.bind(m .. ",", function() dwl.focusmon(-1) end)
	wm.bind(m .. ".", function() dwl.focusmon(1) end)
	wm.bind(m .. "shift-,", function() dwl.tagmon(-1) end)
	wm.bind(m .. "shift-.", function() dwl.tagmon(1) end)
	for i = 1, 9 do
		wm.bind(m .. i, function() dwl.view(1 << (i-1)) end)
		wm.bind(m .. "shift-" .. i, function() dwl.tag(1 << (i-1)) end)
	end
	wm.bind(m .. "0", function() dwl.view(~0) end)
	wm.bind(m .. "shift-0", function() dwl.tag(~0) end)
	wm.bind(m .. "shift-r", wm.reload)
	wm.bind(m .. "shift-q", wm.quit)
end

-- windows that exist already (after a reload) join tag 1 where they are
for _, w in ipairs(wm.windows()) do
	home[w.id] = outof(w) or selmon
	tags[w.id] = 1
	order[#order+1] = w.id
	if w.current then select(w.id) end
end

if #order > 0 then dwl.arrange() end

return dwl
