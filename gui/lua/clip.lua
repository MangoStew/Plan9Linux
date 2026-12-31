-- What was copied lately: p9ui :clip. Type some of it; return, or a click, has it
-- in the snarf buffer again, to paste. Delete forgets one, ctrl-delete all.
--
-- It is /wm/clip, which p9session keeps in memory only, without what a password
-- manager copied.

local ui = require "widgets"

local W, row = 520, 34
local all, found = {}, {}
local s, e = { sel = 1 }, ui.entry("")
local p

local function search()
	found = {}
	local q = e.text:lower()
	for _, c in ipairs(all) do
		if q == "" or c.text:lower():find(q, 1, true) then found[#found + 1] = c end
	end
	s.sel = math.max(1, math.min(s.sel or 1, #found))
	s.show = s.sel
end

local function load()
	local ok, l = pcall(wm.read, "clip/list")
	all = {}
	for x in (ok and l or ""):gmatch("[^\n]+") do all[#all + 1] = json(x) end
	search()
end

local function use(i)
	if not found[i] then return end
	pcall(wm.write, "clip/ctl", "use " .. found[i].id)
	p.goaway()
end
local function forget(what)
	pcall(wm.write, "clip/ctl", "forget " .. what)
	load()
end

load()
p = ui.popup{ name = "clip", anchor = "", margin = 0, size = { W, 70 + 10 * row },
	draw = function(u)
		u:entry(12, 12, W - 24, 34, e, { hint = "Copied before", change = function() s.sel = 1 search() end, enter = function() use(s.sel) end })
		if #found == 0 then
			return u:text(W / 2, 70 + 5 * row, #all == 0 and "Nothing was copied yet" or "None has that", { align = "center", color = theme.dim })
		end
		u:rows(12, 56, W - 24, 10 * row + 2, s, { n = #found, row = row, plain = true, pick = use,
			menu = function(i, x, y)
				ui.menu{ p = p, x = x, y = y, items = { { "Copy", function() use(i) end }, { "Forget", function() forget(found[i].id) end },
					{ "Forget all", function() forget("all") end } } }
			end,
			draw = function(i, x, y, w, h, chosen)
				local c = found[i]
				local more = c.size > 60 and ("%d"):format(c.size) or nil
				u:text(x + 8, y + h / 2, (c.text:gsub("%s+", " ")), { size = 14, color = chosen and theme.ink or nil, width = w - (more and 70 or 16) })
				if more then u:text(x + w - 8, y + h / 2, more, { size = 11, align = "right", color = chosen and theme.ink or theme.dim }) end
			end })
	end,
	key = function(k, mods)
		if k == "delete" and mods.ctrl or k == "ctrl-delete" then forget("all")
		elseif k == "delete" and found[s.sel] and e.at == #ui.chars(e.text) then forget(found[s.sel].id)
		elseif k == "up" or k == "down" or k == "pageup" or k == "pagedown" then return ui.rowkey(s, #found, k, mods)
		else return false end
		return true
	end }
wm.follow("clip/event", function()
	load()
	p:redraw()
end)
