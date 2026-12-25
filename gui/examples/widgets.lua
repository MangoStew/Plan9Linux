-- What require "widgets" has, in a window with a title bar of its own.
--	p9ui widgets.lua
-- Drag rows from one window of this to another, or to anything else that takes
-- drops.
local ui = require "widgets"

local names, s = {}, {}
for _, n in ipairs{ "acme", "awk", "cat", "ed", "grep", "mk", "plumber", "rc", "rio", "sam", "sed", "troff" } do names[#names + 1] = n end
local find, secret = ui.entry(""), ui.entry("glenda")
secret.secret = true
local tab, bold, size, volume, count = 1, true, "medium", 0.6, 3
local said = "nothing yet"

local function shown()
	local t = {}
	for _, n in ipairs(names) do if n:find(find.text, 1, true) then t[#t + 1] = n end end
	return t
end
local function chosen(l)
	local t = {}
	for i, n in ipairs(l) do if s.marked and s.marked[i] then t[#t + 1] = n end end
	return t
end

local p
p = ui.window{ title = "Widgets", size = { 520, 340 }, draw = function(u)
	local l = shown()
	local y = u:menubar{
		{ "File", { { "New window", function() spawn("p9ui '" .. arg[0] .. "'") end, key = "Ctrl+N" }, "-", { "Close", function() p:close() end } } },
		{ "View", { { "Bold", function() bold = not bold end, check = bold },
			{ "Size", sub = { { "small", function() size = "small" end, radio = size == "small" }, { "medium", function() size = "medium" end, radio = size == "medium" } } } } },
	}
	u:entry(12, y + 8, 220, 28, find, { hint = "Find", change = function() s.marked, s.sel = nil, nil end })
	u:rows(12, y + 44, 220, u.h - y - 84, s, { n = #l, row = 24, many = true,
		draw = function(i, x, y, w, h, on) u:text(x + 8, y + h / 2, l[i], { bold = bold, color = on and theme.ink or nil, width = w - 12 }) end,
		open = function(i) said = "opened " .. l[i] end,
		menu = function(i, x, y) ui.menu{ p = p, x = x, y = y, items = { { "Open " .. l[i], function() said = "opened " .. l[i] p:redraw() end } } } end,
		carry = function() local t = chosen(l) return { type = "names", data = t, label = #t == 1 and t[1] or #t .. " names" } end,
		drop = function(_, kind, data, mods)
			said = (mods.ctrl and "copied " or "got ") .. table.concat(data, ", ")
		end })
	local x, w = 250, u.w - 262
	local top = u:tabs(x, y + 6, w, { "Values", "Words" }, tab, function(i) tab = i end) + 22
	if tab == 1 then
		u:check(x, top, "Bold", bold, function(v) bold = v end)
		u:radio(x + 90, top, "small", size == "small", function() size = "small" end)
		u:radio(x + 165, top, "medium", size == "medium", function() size = "medium" end)
		u:slider(x, top + 34, w, volume, function(v) volume = v end)
		u:progress(x, top + 54, w, 12, volume)
		u:spin(x, top + 80, 110, 28, count, 0, 9, 1, function(v) count = v end)
		u:combo(x + 120, top + 80, w - 120, 28, size, { "small", "medium", "large" }, function(v) size = v end)
	else
		u:text(x, top, "A password:")
		u:entry(x, top + 14, w, 28, secret)
	end
	u:text(12, u.h - 20, said, { color = theme.dim, width = 300 })
	u:button(u.w - 192, u.h - 38, 86, 28, "Ask", function()
		ui.ask{ title = "A question", head = "What shall it be?", text = "Its answer is shown below.", entry = "this",
			buttons = { { "Cancel" }, { "OK", function(t) said = "answered " .. t p:redraw() end, primary = true } } }
	end)
	u:button(u.w - 98, u.h - 38, 86, 28, "Close", function() p:close() end, { primary = true })
end, key = function(k, m)
	if (k == "up" or k == "down" or k == "pageup" or k == "pagedown") and ui.rowkey(s, #shown(), k, m) then return true end
end, closed = function() quit() end }

-- the title bar
local bar = ui.panel{ window = p.id, size = { 0, 30 }, color = false, draw = function(u)
	local on = p.focused
	u.c:rect(0, 0, u.w, u.h, { color = on and theme.accent or theme.border })
	local drag = { drag = function() u.p:movewindow() end, double = function() p:set{ full = true } end }
	u:at(0, 0, u.w, u.h, drag)
	u:text(12, u.h / 2, "Widgets", { bold = true, color = theme.ink })
	u:button(u.w - 28, 4, 22, 22, "", function() p:close() end, { icon = "close", flat = true, isize = 14 })
end }
local focus = p.focus
function p.focus(on) focus(on) bar:redraw() end
