-- The windows, small: p9ui :switch ID.... A click, or arrows and return, goes to
-- one, on any workspace; button 2 or delete closes it; letters look for its name.
--
-- warren starts it: for alt-tab with -hold ID, the one that is chosen first. Then
-- warren has the keys, and says "tell switch at ID" and "tell switch quit".

local ui = require "widgets"

local hold, at, ids, output = false, nil, {}, nil
do
	local i = 1
	while arg[i] do
		if arg[i] == "-hold" then
			hold = true
			i = i + 1
			at = tonumber(arg[i] or "")
		elseif arg[i] == "-output" then
			i = i + 1
			output = arg[i]
		else
			ids[#ids + 1] = tonumber(arg[i])
		end
		i = i + 1
	end
end

-- their names, and workspaces as warren's status has them
local wins, query, sel = {}, "", 1
local where = {}
do
	local ok, s = pcall(function() return json(wm.read("status")) end)
	for _, l in ipairs(ok and s.where or {}) do
		local id, ws = l:match("^(%d+) (%d+)")
		if id then where[tonumber(id)] = tonumber(ws) end
	end
end
for _, id in ipairs(ids) do
	local ok, s = pcall(wm.read, "win/" .. id .. "/label")
	if ok then wins[#wins + 1] = { id = id, name = (s:gsub("^p9wl ", ""):gsub("%s+$", "")), ws = where[id] } end
end
if #wins == 0 then quit() end

local o
do
	local scale = {}
	local all = wm.read("scale")
	for n, k in all:gmatch("(%S+) (%S+)") do scale[n] = tonumber(k) or 1 end
	all = wm.read("outputs")
	for n, x0, y0, x1, y1, here in all:gmatch("(%S+) (%S+) (%S+) (%S+) (%S+) (%S+)") do
		if output == n or not output and here == "1" or not o then
			local k = scale[n] or 1
			o = { name = n, w = (x1 - x0) / k, h = (y1 - y0) / k, scale = k }
		end
	end
end

-- as large as they can be, all on one screen
local pad, gap, words = 18, 12, 30
local tw, th, cols, rows
for k = 1, #wins do
	local r = math.ceil(#wins / k)
	local w = math.min(280, (o.w * 0.9 - 2 * pad - (k - 1) * gap) / k)
	w = math.min(w, ((o.h * 0.85 - 2 * pad - (r - 1) * gap) / r - words) * 16 / 10)
	if not tw or w > tw + 1 then tw, cols, rows = w, k, r end
end
tw = math.floor(math.max(tw, 60))
th = math.floor(tw * 10 / 16)

local shown = wins
for i, w in ipairs(wins) do if w.id == at then sel = i end end
local function search()
	shown = {}
	for _, w in ipairs(wins) do
		if w.name:lower():find(query:lower(), 1, true) then shown[#shown + 1] = w end
	end
	sel = math.max(1, math.min(sel, #shown))
end

-- pictures: files of our own, which go when we do
local dir = os.tmpname()
os.remove(dir)
local function quoted(s) return "'" .. s:gsub("'", "'\\''") .. "'" end
if os.execute("mkdir -m 700 " .. quoted(dir)) ~= 0 then dir = nil end	-- then without them
local function clear()
	if dir then os.execute("rm -rf " .. quoted(dir)) end
	dir = nil
end

local p
local function go(w)
	if w then pcall(wm.write, "ctl", "do focus " .. w.id) end
	p.goaway()
end

local extra = 24	-- for what is typed
p = ui.popup{ name = "switch", anchor = "", margin = 0, output = o.name, keyboard = not hold,
	size = { 2 * pad + cols * (tw + gap) - gap, 2 * pad + rows * (th + words + gap) - gap + (hold and 0 or extra) },
	draw = function(u)
		for i, w in ipairs(shown) do
			local x = pad + ((i - 1) % cols) * (tw + gap)
			local y = pad + math.floor((i - 1) / cols) * (th + words + gap)
			local over = u:at(x - 5, y - 5, tw + 10, th + words + 6, { click = function() go(w) end,
				middle = function() pcall(wm.write, "win/" .. w.id .. "/ctl", "delete") end }, "w" .. w.id)
			if i == sel then u.c:rect(x - 5, y - 5, tw + 10, th + words + 6, { radius = 9, color = theme.accent })
			elseif over then u.c:rect(x - 5, y - 5, tw + 10, th + words + 6, { radius = 9, color = theme.border }) end
			u.c:rect(x, y, tw, th, { radius = 4, color = "00000060" })
			if w.file then
				local k = math.min(tw / w.w, th / w.h)
				u.c:image(x + (tw - w.w * k) / 2, y + (th - w.h * k) / 2, w.w * k, w.h * k, w.file)
			end
			local n = w.ws and w.ws > 0 and tostring(w.ws) or ""
			u:text(x + 2, y + th + 15, w.name ~= "" and w.name or "window", { color = i == sel and theme.ink or nil, width = tw - 22 })
			u:text(x + tw - 2, y + th + 15, n, { align = "right", size = 12, color = i == sel and theme.ink or theme.dim })
		end
		if not hold then
			u:text(u.w / 2, u.h - 20, query ~= "" and query or "type a name", { align = "center", color = query ~= "" and theme.fg or theme.dim })
		end
	end,
	key = function(k, mods)
		local n = #shown
		if k == "return" then go(shown[sel])
		elseif k == "delete" then if shown[sel] then pcall(wm.write, "win/" .. shown[sel].id .. "/ctl", "delete") end
		elseif k == "escape" and query ~= "" then query = "" search()
		elseif k == "left" or k == "tab" and mods.shift then sel = n > 0 and (sel - 2) % n + 1 or 1
		elseif k == "right" or k == "tab" then sel = n > 0 and sel % n + 1 or 1
		elseif k == "up" then sel = math.max(1, sel - cols)
		elseif k == "down" then sel = math.min(math.max(1, n), sel + cols)
		elseif k == "backspace" then query = query:gsub("[^\128-\191]?[\128-\191]*$", "", 1) search()
		else
			if k == "space" then k = " " end
			if not k:match("^[%z\1-\127\194-\244][\128-\191]*$") then return false end
			query = query .. k
			search()
		end
		return true
	end, }
p.closed = clear

wm.on(function(l)
	local id = tonumber(l:match("^tell switch at (%d+)$") or "")
	if id then
		for i, w in ipairs(shown) do if w.id == id then sel = i end end
		return p:redraw()
	end
	id = tonumber(l:match("^close (%d+)$") or "")
	if id then
		for i, w in ipairs(wins) do if w.id == id then table.remove(wins, i) break end end
		if #wins == 0 then return p.goaway() end
		search()
		p:redraw()
	end
end)

-- one picture at a time, so that keys are heard in between
local function picture(i)
	local w = wins[i]
	if not w or not dir then return end
	local file = dir .. "/" .. w.id .. ".png"
	local x, y = wm.shot(file, { window = w.id, most = math.floor(tw * o.scale) })
	if x and x > 0 then
		w.file, w.w, w.h = file, x, y
		p:redraw()
	end
	after(1, function() picture(i + 1) end)
end
after(1, function() picture(1) end)
