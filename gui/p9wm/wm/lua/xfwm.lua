-- xfwm: a window manager for the XFCE desktop, in xfwm4's place: floating
-- windows, workspaces, and xfwm4's keys. XFCE's own programs do the rest;
-- gui/desktops/xfce/ starts them. Its taskbar and pager show and do what is said here
-- (publish, "ask"). Programs draw their own title bars; a Plan 9 window has
-- none, so move it by its border or with alt.
--	alt-tab, alt-shift-tab	next, previous window	alt-f4	close
--	alt-f9	minimize	alt-f10	maximize	alt-f11	fullscreen
--	ctl-f1..	workspace	ctl-alt-left, -right	previous, next one
--	ctl-alt-shift-left, -right	take the window there
--	super-left, -right, -up	left half, right half, maximize
--	ctl-alt-d	show the desktop	alt-f2, alt-f3	run, find a program
--	ctl-alt-t	terminal	ctl-alt-l	lock
-- alt-button1 moves, alt-button3 resizes; on a border, 1 resizes, 3 moves.
--
-- In init.lua: local xfwm = require "xfwm"; xfwm.keys(); xfwm.start()

local xfwm = {
	workspaces = 4,
	border = 3,
	term = "exo-open --launch TerminalEmulator",
	run = "xfce4-appfinder --collapsed",
	find = "xfce4-appfinder",
}

local win = {}		-- id -> { ws, min, max, full, back = its place before max, own = it chose its size }
local ws = 1
local placed = 0

local function visible(id) return win[id] and win[id].ws == ws and not win[id].min end

local function usable(w)	-- of the monitor with the middle of w, else the pointer's
	local outs, here = wm.outputs()
	for _, o in ipairs(outs) do
		local x, y = w and (w.x0 + w.x1) // 2, w and (w.y0 + w.y1) // 2
		if w and x >= o.x0 and x < o.x1 and y >= o.y0 and y < o.y1 then return o.use end
		if o.current then here = o.use end
	end
	return here or outs[1].use
end

-- To taskbars and pagers; and to /wm/status, from which a reload reads it.
local function publish()
	local s = { ws .. "/" .. xfwm.workspaces }
	wm.req(string.format("desk %d %d", xfwm.workspaces, ws))
	for _, w in ipairs(wm.windows()) do
		local t = win[w.id]
		if t then
			wm.req(string.format("task %d %d %d", w.id, t.max and 1 or 0, visible(w.id) and 0 or 1))
			s[#s+1] = string.format("%d:%d%s%s", w.id, t.ws, t.min and "-" or "", t.max and "+" or "")
		end
	end
	wm.status(table.concat(s, " "))
end

-- Show what belongs on the screen; the keyboard goes to id, else the topmost.
local function arrange(id)
	for _, w in ipairs(wm.windows()) do
		if w.hidden and visible(w.id) then wm.wctl(w.id, "show")
		elseif not w.hidden and win[w.id] and not visible(w.id) then wm.hide(w.id) end
	end
	if not (id and visible(id)) then
		id = nil
		for _, w in ipairs(wm.windows()) do if visible(w.id) then id = w.id end end
	end
	if id then wm.focus(id) else wm.unfocus() end
	publish()
end

function xfwm.view(n)
	if n >= 1 and n <= xfwm.workspaces then ws = n; arrange() end
end

function xfwm.send(n)
	local id = wm.current()
	if win[id] and n >= 1 and n <= xfwm.workspaces then
		win[id].ws, ws = n, n
		arrange(id)
	end
end

function xfwm.activate(id)
	if not win[id] then return end
	win[id].min, ws = false, win[id].ws
	arrange(id)
end

function xfwm.minimize(id, on)
	if on == false then return xfwm.activate(id) end
	if win[id] then win[id].min = true; arrange() end
end

function xfwm.showdesktop()
	local some
	for id in pairs(win) do some = some or visible(id) end
	for id, t in pairs(win) do
		if some and visible(id) then t.min, t.desk = true, true
		elseif not some and t.desk then t.min, t.desk = false, nil end
	end
	arrange()
end

-- how: "left" or "right" half, "full" or nothing: as it was
local function fit(id, how)
	local t, w = win[id], wm.window(id)
	if not t or t.full then return end
	if not t.back then t.back = w end
	t.max = how == "full"
	if how then
		local u = usable(w)
		local mid = (u.x0 + u.x1) // 2
		wm.resize(id, how == "right" and mid or u.x0, u.y0, how == "left" and mid or u.x1, u.y1)
	else
		wm.resize(id, t.back.x0, t.back.y0, t.back.x1, t.back.y1)
		t.back = nil
	end
	publish()
end

function xfwm.maximize(id, on)
	if win[id] and (win[id].max or false) ~= on then fit(id, on and "full" or nil) end
end

-- A program's window is w by h. The first time it goes to the middle.
local function size(id, w, h)
	local t, now = win[id], wm.window(id)
	if not t or t.max or t.full then return end
	local u = usable(now)
	w = math.min(w + 2*xfwm.border, u.x1 - u.x0)
	h = math.min(h + 2*xfwm.border, u.y1 - u.y0)
	local x, y = now.x0, now.y0
	if not t.own then
		t.own = true
		x, y = u.x0 + (u.x1 - u.x0 - w) // 2, u.y0 + (u.y1 - u.y0 - h) // 2
	end
	wm.resize(id, x, y, x + w, y + h)
end

local function drag(id, gesture)
	local t = win[id]
	if not t or t.max or t.full then return end
	wm.focus(id)
	t.back = nil
	gesture(id)
end

-- What title bars, the taskbar and the pager ask for.
local asked = {
	max = function(id, on) xfwm.maximize(id, on == 1) end,
	min = function(id, on) xfwm.minimize(id, on == 1) end,
	full = function(id, on) wm.full(id, on == 1) end,
	move = function(id) drag(id, wm.move) end,
	resize = function(id) drag(id, wm.edge) end,
	size = size, activate = xfwm.activate, close = wm.delete,
	workspace = function(_, n) xfwm.view(n) end,
}
wm.on("ask", function(id, what, ...) if asked[what] then asked[what](id, ...) end end)

wm.on("bridge", publish)	-- p9wl is new and knows nothing
wm.on("focus", publish)
wm.on("label", publish)
wm.on("new", function(id) win[id] = win[id] or { ws = ws }; publish() end)
wm.on("close", function(id) win[id] = nil; arrange() end)
wm.on("full", function(id, on) if win[id] then win[id].full = on == 1; publish() end end)
-- by others, through /wm/ctl; ours may be over by the time we hear of them
local function hidden(id) local w = wm.window(id); return w and w.hidden end
wm.on("hide", function(id) if visible(id) and hidden(id) then win[id].min = true; publish() end end)
wm.on("unhide", function(id) if win[id] and not visible(id) and not hidden(id) then xfwm.activate(id) end end)
wm.on("output", function()
	for id, t in pairs(win) do if t.max then fit(id, "full") end end
	publish()
end)

wm.onplace(function(w, h)
	local u = usable()
	w, h = math.min(w, u.x1 - u.x0), math.min(h, u.y1 - u.y0)
	placed = (placed + 1) % 8
	local x = math.min(u.x0 + (u.x1 - u.x0 - w) // 2 + 24*placed, u.x1 - w)
	local y = math.min(u.y0 + (u.y1 - u.y0 - h) // 2 + 24*placed, u.y1 - h)
	return x, y, x + w, y + h
end)

wm.onbutton(function(b)
	if b.where == "background" then		-- without xfdesktop
		return wm.menu({ "terminal", "run", "quit" }, function(i)
			if i == 3 then wm.quit() elseif i then wm.spawn(i == 1 and xfwm.term or xfwm.run) end
		end)
	end
	if b.id ~= wm.current() then wm.focus(b.id) end
	if b.where == "border" then
		drag(b.id, b.buttons == wm.B1 and wm.edge or wm.move)
		return true
	end
	return false	-- the click goes on to the program
end)

local function cycle(back)
	local ids = {}
	for _, w in ipairs(wm.windows()) do if visible(w.id) then ids[#ids+1] = w.id end end
	if #ids < 2 then return end
	if not back then wm.lower(ids[#ids]) end
	wm.focus(back and ids[1] or ids[#ids-1])
end

function xfwm.keys()
	local function here(fn, ...)	-- to the current window
		local a = { ... }
		return function() local id = wm.current(); if win[id] then fn(id, table.unpack(a)) end end
	end
	wm.bind("alt-tab", function() cycle(false) end)
	wm.bind("alt-shift-tab", function() cycle(true) end)
	wm.bind("alt-f4", here(wm.delete))
	wm.bind("alt-f9", here(xfwm.minimize))
	wm.bind("alt-f10", here(function(id) xfwm.maximize(id, not win[id].max) end))
	wm.bind("alt-f11", here(wm.full))
	wm.bind("super-up", here(xfwm.maximize, true))
	wm.bind("super-left", here(fit, "left"))
	wm.bind("super-right", here(fit, "right"))
	for i = 1, xfwm.workspaces do wm.bind("ctl-f" .. i, function() xfwm.view(i) end) end
	for k, d in pairs{ left = -1, right = 1 } do
		wm.bind("ctl-alt-" .. k, function() xfwm.view(ws + d) end)
		wm.bind("ctl-alt-shift-" .. k, function() xfwm.send(ws + d) end)
	end
	wm.bind("swipe3-left", function() xfwm.view(ws + 1) end)
	wm.bind("swipe3-right", function() xfwm.view(ws - 1) end)
	wm.bind("ctl-alt-d", xfwm.showdesktop)
	wm.bind("ctl-alt-t", function() wm.spawn(xfwm.term) end)
	wm.bind("ctl-alt-l", wm.lock)
	wm.bind("alt-f2", function() wm.spawn(xfwm.run) end)
	wm.bind("alt-f3", function() wm.spawn(xfwm.find) end)
	wm.bind("alt-button1", function(b) drag(b.id, wm.move) end)
	wm.bind("alt-button3", function(b) drag(b.id, wm.edge) end)
end

-- After the settings: true the first time, false after a reload.
function xfwm.start()
	local old = wm.req("status") or ""
	wm.style{ border = xfwm.border }
	ws = tonumber(old:match("^(%d+)/")) or 1
	for _, w in ipairs(wm.windows()) do win[w.id] = { ws = ws, own = true } end
	for id, n, min, max in old:gmatch(" (%d+):(%d+)(%-?)(%+?)") do
		local t = win[tonumber(id)]
		if t then t.ws, t.min, t.max = tonumber(n), min ~= "", max ~= "" end
	end
	arrange(wm.current())
	return old == ""
end

return xfwm
