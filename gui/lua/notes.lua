-- The notifications there were: p9ui :notes, as a click on the bar's bell does.
-- They are /wm/notify/history, which p9session keeps until it ends.
--
-- A click on one shows all of it; its x, or delete, forgets it. "Do not
-- disturb": only the urgent ones are shown as they come.
--
--	-anchor "top right", -margin N, -output MONITOR

local ui = require "widgets"

local opt = { anchor = "top right", margin = "8", output = "" }
for i = 1, #arg, 2 do
	local k = arg[i]:match("^%-(%l+)$")
	if opt[k] == nil or not arg[i + 1] then
		io.stderr:write("usage: p9ui :notes [-anchor EDGES] [-margin N] [-output MONITOR]\n")
		os.exit(2)
	end
	opt[k] = arg[i + 1]
end

local W, H, pad = 400, 520, 14
local list, state, open, top = {}, { quiet = false }, {}, 0
local fresh = {}	-- those that were new when it opened
local p

local function ctl(s) pcall(wm.write, "notify/ctl", s) end

local function load()
	local ok, s = pcall(wm.read, "notify/history")
	list = {}
	for l in (ok and s or ""):gmatch("[^\n]+") do
		local n = json(l)
		if not n.seen then fresh[n.id] = true end
		table.insert(list, 1, n)
	end
	ok, s = pcall(wm.read, "notify/state")
	if ok then state = json(s) end
end

local function ago(t)
	local d = os.time() - t
	if d < 60 then return "now" end
	if d < 3600 then return math.floor(d / 60) .. " min" end
	if os.date("%Y%m%d", t) == os.date("%Y%m%d") then return os.date("%H:%M", t) end
	return os.date("%d %b %H:%M", t)
end

local function scroll(d, room, all)
	top = math.max(0, math.min(top + 40 * d, all - room))
	p:redraw()
end

load()
p = ui.popup{ name = "notes", anchor = opt.anchor, margin = tonumber(opt.margin), output = opt.output ~= "" and opt.output or nil,
	size = { W, H },
	draw = function(u)
		u:text(pad + 2, 28, "Notifications", { size = 16, bold = true })
		u:button(W - pad - 60, 14, 60, 28, "Clear", function() ctl("forget all") end, { off = #list == 0 })
		u:button(W - pad - 194, 14, 126, 28, "Do not disturb", function() ctl("quiet " .. (state.quiet and 0 or 1)) end, { on = state.quiet })
		if #list == 0 then
			return u:text(W / 2, H / 2, "Nothing has come", { align = "center", color = theme.dim })
		end
		local y0, room = 54, H - 54 - pad
		local all, hs = 0, {}
		for i, n in ipairs(list) do
			n.lines = ui.wrap(n.body, W - 2 * pad - 24, 13, open[n.id] and 20 or 2)
			hs[i] = 42 + 18 * #n.lines
			all = all + hs[i] + 6
		end
		top = math.max(0, math.min(top, all - room))
		local function wheel(d) scroll(d, room, all) end
		u:at(0, y0, W, room, { wheel = wheel })
		u.c:clip(0, y0, W, room)
		local y = y0 - top
		for i, n in ipairs(list) do
			if y + hs[i] > y0 and y < y0 + room then
				local over = u:at(pad, y, W - 2 * pad, hs[i], { wheel = wheel, click = function() open[n.id] = not open[n.id] end }, "n" .. n.id)
				u.c:rect(pad, y, W - 2 * pad, hs[i], { radius = 9, color = theme.border .. (over and "ff" or "90") })
				if n.urgent or fresh[n.id] then
					u.c:circle(pad + 11, y + 20, 3.5, { color = n.urgent and theme.urgent or theme.accent })
				end
				local x = pad + (((n.urgent or fresh[n.id]) and 22) or 12)
				local when = (n.app ~= "" and n.app .. ", " or "") .. ago(n.time)
				local w = math.min(textwidth(when, { size = 11 }) + 1, 150)
				u:text(x, y + 20, n.title, { size = 14, width = W - pad - 44 - w - x })
				u:text(W - pad - 34 - w, y + 20, when, { size = 11, color = theme.dim, width = w })
				u:button(W - pad - 28, y + 9, 22, 22, "", function() ctl("forget " .. n.id) end, { icon = "close", flat = true, isize = 10, id = "x" .. n.id })
				for j, l in ipairs(n.lines) do
					u:text(pad + 12, y + 24 + 18 * j, l, { color = theme.dim, width = W - 2 * pad - 24 })
				end
			end
			y = y + hs[i] + 6
		end
		u.c:unclip()
	end,
	key = function(k)
		if k == "up" or k == "down" then
			top = math.max(0, top + (k == "up" and -40 or 40))	-- draw knows the end
		elseif k == "delete" and list[1] then
			ctl("forget " .. list[1].id)
		else return false end
		return true
	end }

ctl("seen")
wm.follow("notify/event", function()
	load()
	p:redraw()
end)
every(30000, function() p:redraw() end)
