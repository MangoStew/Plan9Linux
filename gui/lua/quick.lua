-- What one changes often, in one place: p9ui :quick. Volume, microphone and
-- brightness; Wi-Fi, Bluetooth, do not disturb, stay awake; what plays; and a
-- screenshot, the settings, the lock and the power menu.
--
-- What the machine hasn't got isn't there.
--
--	-anchor "top right", -margin N, -output MONITOR

local ui = require "widgets"
local modules = require "modules"

local opt = { anchor = "top right", margin = "8", output = "" }
for i = 1, #arg, 2 do
	local k = arg[i]:match("^%-(%l+)$")
	if opt[k] == nil or not arg[i + 1] then
		io.stderr:write("usage: p9ui :quick [-anchor EDGES] [-margin N] [-output MONITOR]\n")
		os.exit(2)
	end
	opt[k] = arg[i + 1]
end

local W, pad = 360, 16
local p, H
local state = modules.state
local song, quiet, awake = {}, nil, nil

local function read(file)
	local ok, s = pcall(wm.read, file)
	return ok and s or nil
end
local function look()
	local s = read("notify/state")
	quiet = s and json(s).quiet
	s = read("session/power")
	awake = s and s:find("awake 1", 1, true) ~= nil
	if not s then awake = nil end
end
local function command(c) pcall(wm.write, "ctl", "do " .. c) p.goaway() end

-- The sliders set a number; one at a time, and the last one counts.
local going, wanted = {}, {}
local held = {}
local function set(name, v)
	held[name], wanted[name] = v, v
	if going[name] then return end
	going[name] = true
	local n = math.floor(v * 100 + 0.5)
	wanted[name] = nil
	if name == "light" then
		spawn("brightnessctl -q -c backlight set " .. math.max(1, n) .. "%")
	else
		local wp, pa = name == "vol" and "SINK" or "SOURCE", name == "vol" and "sink" or "source"
		spawn(("if command -v wpctl >/dev/null; then wpctl set-volume @DEFAULT_AUDIO_%s@ %d%%; else pactl set-%s-volume @DEFAULT_%s@ %d%%; fi"):format(wp, n, pa, wp, n))
	end
	after(80, function()
		going[name] = nil
		if wanted[name] then return set(name, wanted[name]) end
		after(400, function()
			if going[name] then return end
			modules.look(name)
			held[name] = nil
			p:redraw()
		end)
	end)
end
local function mute(name)
	local wp, pa = name == "vol" and "SINK" or "SOURCE", name == "vol" and "sink" or "source"
	spawn(("if command -v wpctl >/dev/null; then wpctl set-mute @DEFAULT_AUDIO_%s@ toggle; else pactl set-%s-mute @DEFAULT_%s@ toggle; fi"):format(wp, pa, wp))
	after(150, function() modules.look(name) end)
end

local moon = { x = { 2, 22 }, { "M21 13 A9 9 0 1 1 11 3 A7 7 0 0 0 21 13 Z" } }
local cup = { x = { 2, 22 }, { "M5 9 H17 V15 A5 5 0 0 1 12 20 H10 A5 5 0 0 1 5 15 Z M17 10 H18.5 A2.5 2.5 0 0 1 18.5 15 H17 M8 3 V6 M12 3 V6 M15 3 V6" } }

local function size()
	local h = 2 * pad
	for _, n in ipairs{ "vol", "mic", "light" } do if state[n] then h = h + 36 end end
	local tiles = 0
	for _, x in ipairs{ state.wifi ~= nil, state.bt ~= nil, quiet ~= nil, awake ~= nil } do if x then tiles = tiles + 1 end end
	h = h + math.ceil(tiles / 2) * 56 + (tiles > 0 and 8 or 0)
	if song.player then h = h + 84 end
	return h + 36
end

local function draw(u)
	local c, y = u.c, pad
	for _, n in ipairs{ "vol", "mic", "light" } do
		local s = state[n]
		if s then
			local v = held[n] or (tonumber(((s.text or s.tip):match("(%d+)%%"))) or 0) / 100
			u:at(pad, y, 30, 28, { click = n ~= "light" and function() mute(n) end or nil })
			modules.icon(c, s.icon, pad + 3, y + 3, 22, s.off and theme.dim or theme.fg, theme.dim)
			u:slider(pad + 40, y + 14, W - 2 * pad - 90, v, function(new) set(n, new) end)
			u:text(W - pad, y + 14, math.floor(v * 100 + 0.5) .. "%", { align = "right", color = theme.dim })
			y = y + 36
		end
	end
	local tiles = {}
	if state.wifi then tiles[#tiles + 1] = { "Wi-Fi", (state.wifi.tip:gsub("^Wi%-Fi:? ?", ""):gsub("^%l", string.upper)), state.wifi.icon, not state.wifi.off, menu = state.wifi.menu } end
	if state.bt then tiles[#tiles + 1] = { "Bluetooth", state.bt.tip == "Bluetooth" and "On" or (state.bt.tip:gsub("^Bluetooth:? ?", ""):gsub("^%l", string.upper)), state.bt.icon, not state.bt.off, menu = state.bt.menu } end
	if quiet ~= nil then
		tiles[#tiles + 1] = { "Do not disturb", quiet and "Only urgent ones" or "Off", moon, quiet, function()
			pcall(wm.write, "notify/ctl", "quiet " .. (quiet and 0 or 1))
			look()
		end }
	end
	if awake ~= nil then
		tiles[#tiles + 1] = { "Stay awake", awake and "The screen stays on" or "Off", cup, awake, function()
			pcall(wm.write, "session/ctl", "awake " .. (awake and 0 or 1))
			look()
		end }
	end
	local tw = (W - 2 * pad - 8) / 2
	for i, t in ipairs(tiles) do
		local x, ty = pad + ((i - 1) % 2) * (tw + 8), y + math.floor((i - 1) / 2) * 56
		local over = u:at(x, ty, tw, 48, { click = function()
			if t.menu then ui.menu{ p = p, x = x, y = ty + 50, items = t.menu() } elseif t[5] then t[5]() end
		end }, "tile" .. i)
		local ink = t[4] and theme.ink or theme.fg
		c:rect(x, ty, tw, 48, { radius = 10, color = t[4] and theme.accent or theme.border })
		if over then c:rect(x, ty, tw, 48, { radius = 10, color = "ffffff18" }) end
		modules.icon(c, t[3], x + 10, ty + 13, 22, ink, ink:sub(1, 6) .. "70")
		u:text(x + 40, ty + 16, t[1], { color = ink, width = tw - 46 })
		u:text(x + 40, ty + 33, t[2] or "", { size = 11, color = ink:sub(1, 6) .. "b0", width = tw - 46 })
	end
	if #tiles > 0 then y = y + math.ceil(#tiles / 2) * 56 + 8 end
	if song.player then
		c:rect(pad, y, W - 2 * pad, 76, { radius = 10, color = theme.border })
		local x = pad + 12
		if song.art ~= "" and c:image(pad + 8, y + 8, 60, 60, song.art, { cover = true }) then x = pad + 80 end
		local room = W - pad - 8 - x
		u:text(x, y + 17, song.title ~= "" and song.title or song.name, { size = 14, width = room })
		u:text(x, y + 34, song.artist ~= "" and song.artist or song.name, { size = 12, color = theme.dim, width = room })
		local function media(what) return function() pcall(wm.write, "media/ctl", what) end end
		for i, b in ipairs{ { "previous", "M18 5 L9 12 L18 19 Z M6 5 V19", song.previous },
			{ "toggle", song.status == "playing" and "M8 5 V19 M16 5 V19" or "M8 5 L19 12 L8 19 Z", true },
			{ "next", "M6 5 L15 12 L6 19 Z M18 5 V19", song.next } } do
			local bx = x + (i - 1) * 40
			local over = b[3] and u:at(bx, y + 44, 32, 26, { click = media(b[1]) }, b[1])
			if over then c:rect(bx, y + 44, 32, 26, { radius = 6, color = "ffffff18" }) end
			c:path(b[2], { at = { bx + 7, y + 48 }, scale = 0.75, width = 2, color = b[3] and theme.fg or theme.dim })
		end
		y = y + 84
	end
	local bw = (W - 2 * pad - 3 * 8) / 4
	for i, b in ipairs{ { "Shot", "shot" }, { "Settings", "preferences" }, { "Lock", "lock" }, { "Power", "power" } } do
		u:button(pad + (i - 1) * (bw + 8), y, bw, 30, b[1], function() command(b[2]) end)
	end
end

local function changed()
	if not p then return end
	local h = size()
	if h ~= H then
		H = h
		p:set{ size = { W, H } }
	end
	p:redraw()
end
look()
for _, n in ipairs{ "vol", "mic", "light" } do modules.use(n, changed) end
do
	local s = read("media/state")
	if s then song = json(s) end
end
H = size()
p = ui.popup{ name = "quick", anchor = opt.anchor, margin = tonumber(opt.margin), output = opt.output ~= "" and opt.output or nil,
	size = { W, H }, draw = draw }
-- these ask programs that may take long, and others are heard in between
after(1, function()
	modules.use("wifi", changed)
	changed()
	after(1, function()
		modules.use("bt", changed)
		changed()
	end)
end)
if read("media/state") then wm.follow("media/event", function(l) if l then song = json(l) changed() end end) end
if quiet ~= nil then wm.follow("notify/event", function(l) if l and l:match("^state ") then look() changed() end end) end
