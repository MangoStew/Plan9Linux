-- Widgets for p9ui's scripts: buttons, text fields, lists, menus, scroll bars,
-- questions. They began as XF9P's, of p9wm-showcase.
--
--	local ui = require "widgets"
--	local name = ui.entry("glenda")
--	ui.window{ title = "Hello", size = { 300, 120 }, draw = function(u)
--		u:entry(12, 12, 276, 28, name)
--		u:button(12, 60, 90, 28, "Greet", function() print(name.text) end, { primary = true })
--	end }
--
-- draw is called anew for each picture, so what it shows is always what your
-- variables say; a click calls your function, and then draw. In it:
--	u.c, u.w, u.h	the canvas (all of ui.lua's), and the size; u.p: the window
--	u:text(x, y, words, { size, color, font, align, width, bold })	y: the middle
--	u:button(x, y, w, h, words, fn, { icon, flat, on, primary, off, align, right = fn })
--	u:check(x, y, words, value, fn(new)), u:radio(x, y, words, value, fn)	give their width
--	u:combo(x, y, w, h, value, items, fn(new))	items: words, or { value, words }
--	u:slider(x, y, w, v, fn(new, last))		v: 0 to 1; last: it was let go
--	u:spin(x, y, w, h, value, low, high, step, fn(new), format)
--	u:progress(x, y, w, h, v, color)
--	u:frame(x, y, w, h, title)
--	u:tabs(x, y, w, names, current, fn(i))		gives the y below
--	u:entry(x, y, w, h, e, { hint, enter = fn(text), change = fn(text), focus = false })
--		e = ui.entry(text), kept by you: e.text; e.secret = true shows dots
--	u:rows(x, y, w, h, s, { n, row, draw = fn(i, x, y, w, h, chosen), pick = fn(i, mods),
--		open = fn(i), menu = fn(i, x, y), many = true, carry = fn(i), drop = fn(i, type, data, mods),
--		none = fn, nonemenu = fn, plain = true })
--		a list of n rows, each row high. s is a table kept by you: s.sel is the
--		row last chosen; with many, s.marked[i] is true for each that is
--		(ctrl adds one, shift all between). s.show = i has it be seen.
--		carry gives what p:carry takes, to drag a row away
--	u:scroll(x, y, h, total, page, top, fn(top))	in rows, or whatever you count
--	u:menubar{ { "File", items }, ... }		gives its height; f10 opens it
--	u:at(x, y, w, h, { click = fn(x, y, mods), right, middle, double, press, drag, release,
--		wheel = fn(1 or -1, mods), carry = fn(), drop = fn(type, data, mods, x, y) }, id)
--		a place of your own; gives whether the pointer is over it, holds it,
--		and has something above it that could be dropped
--
--	ui.window{ title, size, draw, key = fn(name, mods), enter = fn, escape = fn, closed = fn, color }
--		key: true if that was all; enter and escape: those keys
--	ui.panel{ the same, and what panel{} takes }
--	ui.popup{ name = "NAME", size, anchor, margin, draw, key }
--		a panel that goes at escape, at a click elsewhere, and when the window
--		manager says "tell NAME quit". p.goaway() ends it
--	ui.wrap(text, w, size, n)	its lines, no wider than w; n at most
--	ui.menu{ p, x, y, items }	or out, x, y in place of p: a monitor's name
--		items: "-", or { words, fn, sub = items, icon = file, check = bool,
--		radio = bool, key = "Ctrl+S", off = true }. items and sub can be functions
--	ui.ask{ title, head, text, entry = text, buttons = { { "Cancel" }, { "Delete", fn, primary = true } } }
--		fn is given what is in the entry
--	ui.tip(p, x, y, words)		words by the pointer, soon; ui.tip() takes them away
--	ui.rowkey(s, n, name, mods)	a key for a list; true if it was one
--	ui.edit(e, name, mods)		a key for an entry; the same
--	ui.where(p)			its monitor (name, w, h, scale), x and y there
--	ui.chars(text), ui.setentry(e, text), ui.closemenu()
--
-- The colours are theme's, and these, which you may set there too: base (what one
-- types in), button, hover, menu; size, of text; bold, a font.

local ui, U = {}, {}
U.__index = U
ui.methods = U	-- add yours
local floor, max, min = math.floor, math.max, math.min

-- ---- the looks ----

local function dark()
	local r, g, b = theme.bg:match("^(%x%x)(%x%x)(%x%x)")
	return not b or tonumber(r, 16) + tonumber(g, 16) + tonumber(b, 16) < 384
end
local own = {
	base = function() return dark() and "00000040" or "ffffffb0" end,
	button = function() return dark() and "ffffff16" or "ffffff90" end,
	hover = function() return dark() and "ffffff18" or "00000014" end,
	menu = function() return theme.bg:sub(1, 6) .. "f6" end,
	size = function() return 13 end,
	bold = function() return theme.font:find(":", 1, true) and theme.font or theme.font .. ":bold" end,
}
local look = setmetatable({}, { __index = function(_, k)
	local v = theme[k]
	if v == nil and own[k] then v = own[k]() end
	return v
end })

local function width(s, size) return textwidth(s, { size = size or look.size }) end

function ui.chars(s)
	local t = {}
	for ch in tostring(s):gmatch("[%z\1-\127\194-\244][\128-\191]*") do t[#t + 1] = ch end
	return t
end
local chars = ui.chars

local drawn = {	-- 24 by 24
	check = "M4 12L10 18L20 6", forward = "M9 5L16 12L9 19", down = "M5 9L12 16L19 9",
	minus = "M5 12H19", plus = "M5 12H19M12 5V19", close = "M6 6L18 18M18 6L6 18",
}
function U:icon(name, x, y, size, color)
	if drawn[name] then
		self.c:path(drawn[name], { at = { x, y }, scale = size / 24, color = color or look.fg, width = 2.5 })
		return true
	end
	return self.c:image(x, y, size, size, name)
end

-- ---- where things are ----

local function outputs()
	local t, scale = {}, {}
	local all = wm.read("scale")
	for n, k in all:gmatch("(%S+) (%S+)") do scale[n] = tonumber(k) or 1 end
	all = wm.read("outputs")
	for n, x0, y0, x1, y1 in all:gmatch("(%S+) (%S+) (%S+) (%S+) (%S+)[^\n]*") do
		local k = scale[n] or 1
		x0, y0, x1, y1 = tonumber(x0), tonumber(y0), tonumber(x1), tonumber(y1)
		t[#t + 1] = { name = n, x0 = x0, y0 = y0, x1 = x1, y1 = y1, w = (x1 - x0) / k, h = (y1 - y0) / k, scale = k }
	end
	return t
end

function ui.where(p)
	local ok, s = pcall(wm.read, (p.window and "win/" or "panel/") .. p.id .. "/ctl")
	local x, y, x1, y1 = (ok and s or "0 0 0 0"):match("(%-?%d+)%s+(%-?%d+)%s+(%-?%d+)%s+(%-?%d+)")
	x, y, x1, y1 = tonumber(x), tonumber(y), tonumber(x1), tonumber(y1)
	local outs = outputs()
	local o = outs[1]
	for _, q in ipairs(outs) do
		if x >= q.x0 and x < q.x1 and y >= q.y0 and y < q.y1 then o = q end
	end
	if p.window then	-- that is with the border, and the title bar
		local b = max(0, floor((x1 - x - p.w * o.scale) / 2 + 0.5))
		x, y = x + b, max(y, y1 - b - floor(p.h * o.scale + 0.5))
	end
	return o, (x - o.x0) / o.scale, (y - o.y0) / o.scale
end

-- ---- menus: panels, one for each level ----

local openmenu
function ui.closemenu()
	local m = openmenu
	openmenu = nil
	if not m then return end
	for i = #m.levels, 1, -1 do m.levels[i]:close() end
	if m.done then m.done() end
end

-- also: up = true: it ends at y; width; done(): it closed; beside(1 or -1): the
-- arrows went to the next menu
function ui.menu(t)
	ui.closemenu()
	ui.tip()
	local out, x, y = t.out, t.x, t.y
	if t.p then
		local px, py
		out, px, py = ui.where(t.p)
		x, y = px + x, py + y
	else
		local outs = outputs()
		out = outs[1]
		for _, o in ipairs(outs) do if o.name == t.out then out = o end end
	end
	local m = { levels = {}, done = t.done }
	openmenu = m
	local size = look.size
	local row = max(24, floor(size * 1.8))
	local function high(it) return it == "-" and 7 or row end

	local function open(level, items, lx, ly, parentw, up)
		while #m.levels >= level do table.remove(m.levels):close() end
		if type(items) == "function" then items = items() end
		if #items == 0 then items = { { "(nothing)", off = true } } end
		local icons, w, keys, total = false, 0, 0, 8
		for _, it in ipairs(items) do
			total = total + high(it)
			if it ~= "-" then
				if it.icon or it.check ~= nil or it.radio ~= nil then icons = true end
				w = max(w, width(it[1]))
				if it.key then keys = max(keys, width(it.key, size - 1) + 24) end
				if it.sub then keys = max(keys, 20) end
			end
		end
		local left = icons and 34 or 12
		w = max(t.width or 0, min(420, w + left + keys + 18))
		local h, first = min(total, out.h - 8), 1	-- what doesn't fit is scrolled to
		if lx + w > out.w then lx = parentw and max(0, lx - w - parentw + 4) or max(0, out.w - w) end
		if up then ly = ly - h end
		ly = max(0, min(ly, out.h - h))
		local q = panel{ size = { w, h }, anchor = "top left", margin = { ly, 0, 0, lx }, output = out.name, reserve = -1, keyboard = level == 1 or nil }
		m.levels[level] = q
		q.items = items
		local place = {}
		local function at(i)	-- what opens or runs
			local it = items[i]
			return it and it ~= "-" and not it.off and it or nil
		end
		function q.draw(c)
			local u = setmetatable({ c = c, p = q }, U)
			c:rect(0, 0, w, h, { radius = 5, color = look.menu })
			c:rect(0, 0, w, h, { radius = 5, color = look.border, border = 1 })
			c:clip(1, 4, w - 2, h - 8)
			local yy = 4
			place = {}
			for i = first, #items do
				local it = items[i]
				if yy >= h - 4 then break end
				if yy + high(it) <= h - 4 then place[i] = yy end
				if it == "-" then
					c:line(4, yy + 3.5, w - 4, yy + 3.5, { color = look.border })
				else
					local ink, mid = it.off and look.dim or look.fg, yy + row / 2
					if i == q.sel and not it.off then
						c:rect(1, yy, w - 2, row, { color = look.accent })
						ink = look.ink
					end
					if it.check ~= nil then
						c:rect(10, mid - 7, 14, 14, { radius = 2, color = ink, border = 1 })
						if it.check then u:icon("check", 10, mid - 7, 14, ink) end
					elseif it.radio ~= nil then
						c:circle(17, mid, 7, { color = ink, border = 1 })
						if it.radio then c:circle(17, mid, 3.5, { color = ink }) end
					elseif it.icon then
						u:icon(it.icon, 9, mid - 8, 16, ink)
					end
					u:text(left, mid, it[1], { color = ink, width = w - left - keys - 8 })
					if it.sub then u:icon("forward", w - 19, mid - 6, 12, ink)
					elseif it.key then u:text(w - 10, mid, it.key, { size = size - 1, color = i == q.sel and ink or look.dim, align = "right" }) end
					c:click(0, yy, w, row, "i" .. i)
				end
				yy = yy + high(it)
			end
			c:unclip()
		end
		function q.choose(i, bykey)
			local it = at(i)
			if not it then return end
			if it.sub then
				open(level + 1, it.sub, lx + w - 2, ly + (place[i] or 4) - 4, w)
				if bykey then m.levels[level + 1].move(1) end
				return
			end
			ui.closemenu()
			if it[2] then it[2]() end
		end
		function q.move(d)
			local i = q.sel or (d > 0 and 0 or #items + 1)
			for _ = 1, #items do
				i = (i - 1 + d) % #items + 1
				if at(i) then break end
			end
			q.sel = i
			if i < first then first = i end
			local yy = 4
			for j = first, i do yy = yy + high(items[j]) end
			while yy > h - 4 and first < i do
				yy = yy - high(items[first])
				first = first + 1
			end
			q:redraw()
		end
		function q.find(k)	-- the next that begins with that letter
			for n = 1, #items do
				local i = ((q.sel or 0) - 1 + n) % #items + 1
				if at(i) and items[i][1]:sub(1, 1):lower() == k:lower() then
					q.sel = i - 1
					return q.move(1)
				end
			end
		end
		local function number(name) return tonumber((name:gsub("%D", ""))) end
		function q.enter(name)
			local i = number(name)
			if not i or i == q.sel and m.levels[level + 1] then return end
			q.sel = i
			while #m.levels > level do table.remove(m.levels):close() end
			local it = at(i)
			if it and it.sub then q.choose(i) end
			q:redraw()
		end
		function q.click(name)
			local i = number(name)
			if i then q.choose(i) end
		end
		function q.wheel(_, way)
			first = max(1, min(#items, first + (way == "up" and -1 or 1)))
			local rest = 8
			for i = first, #items do rest = rest + high(items[i]) end
			while first > 1 and rest + high(items[first - 1]) <= h do
				first = first - 1
				rest = rest + high(items[first])
			end
			q:redraw()
		end
		if level > 1 then return end
		q.away = ui.closemenu
		function q.key(k)
			local top = m.levels[#m.levels]
			if k == "escape" then ui.closemenu()
			elseif k == "down" or k == "tab" then top.move(1)
			elseif k == "up" then top.move(-1)
			elseif k == "left" then
				if #m.levels > 1 then table.remove(m.levels):close() elseif t.beside then ui.closemenu() t.beside(-1) end
			elseif k == "right" then
				local it = top.sel and top.items[top.sel]
				if it and it ~= "-" and it.sub then top.choose(top.sel, true) elseif t.beside then ui.closemenu() t.beside(1) end
			elseif k == "return" or k == "space" then if top.sel then top.choose(top.sel, true) end
			elseif #k == 1 then top.find(k) end
		end
	end
	open(1, t.items, x, y, nil, t.up)
	return m
end

-- ---- what u has ----

function U:at(x, y, w, h, on, id)
	self.n = self.n + 1
	id = id or "k" .. self.n
	self.on[id] = on
	self.c:click(x, y, w, h, id)
	return id == self.p.over, id == self.p.held, on.drop ~= nil and id == self.p.above
end

function U:text(x, y, s, o)
	o = o or {}
	self.c:text(x, y, s, { size = o.size or look.size, color = o.color or look.fg, font = o.bold and look.bold or o.font, align = o.align, width = o.width })
end

function U:button(x, y, w, h, label, fn, o)
	o = o or {}
	local c, over, held = self.c, nil, nil
	if not o.off then over, held = self:at(x, y, w, h, { click = fn, right = o.right }, o.id) end
	local ink = o.off and look.dim or look.fg
	if o.primary and not o.off or o.on then
		c:rect(x, y, w, h, { radius = 4, color = look.accent })
		ink = look.ink
	elseif not o.flat then
		c:rect(x, y, w, h, { radius = 4, color = look.button })
		c:rect(x, y, w, h, { radius = 4, color = look.border, border = 1 })
	end
	if over then c:rect(x, y, w, h, { radius = 4, color = held and "00000030" or look.hover }) end
	local size = o.icon and (o.isize or min(16, h - 6)) or 0
	if o.icon and (label or "") == "" then
		self:icon(o.icon, x + (w - size) / 2, y + (h - size) / 2, size, ink)
		return
	end
	local gap = o.icon and size + 6 or 0
	local room = w - 10 - gap
	local tx = o.align == "left" and x + 8 or x + (w - min(width(label), room) - gap) / 2
	if o.icon then self:icon(o.icon, tx, y + (h - size) / 2, size, ink) end
	self:text(tx + gap, y + h / 2, label, { color = ink, width = room + 1 })
end

function U:check(x, y, label, value, fn, o)
	o = o or {}
	local c, w = self.c, 22 + width(label)
	local over = not o.off and self:at(x, y - 11, w, 22, { click = function() fn(not value) end })
	c:rect(x, y - 7.5, 15, 15, { radius = 3, color = value and look.accent or look.base })
	c:rect(x, y - 7.5, 15, 15, { radius = 3, color = over and look.accent or look.border, border = 1 })
	if value then self:icon("check", x + 1, y - 6.5, 13, look.ink) end
	self:text(x + 22, y, label, { color = o.off and look.dim or nil })
	return w
end

function U:radio(x, y, label, value, fn)
	local c, w = self.c, 22 + width(label)
	local over = self:at(x, y - 11, w, 22, { click = fn })
	c:circle(x + 7.5, y, 7.5, { color = value and look.accent or look.base })
	c:circle(x + 7.5, y, 7.5, { color = over and look.accent or look.border, border = 1 })
	if value then c:circle(x + 7.5, y, 3, { color = look.ink }) end
	self:text(x + 22, y, label)
	return w
end

function U:combo(x, y, w, h, value, items, fn)
	local words = tostring(value)
	for _, it in ipairs(items) do if type(it) == "table" and it[1] == value then words = it[2] end end
	self:button(x, y, w, h, words, function()
		local t = {}
		for i, it in ipairs(items) do
			local v, s = it, it
			if type(it) == "table" then v, s = it[1], it[2] end
			t[i] = { tostring(s), function() fn(v) self.p:redraw() end, radio = v == value }
		end
		ui.menu{ p = self.p, x = x, y = y + h, items = t, width = w }
	end, { align = "left" })
	self:icon("down", x + w - 20, y + h / 2 - 6, 12)
end

function U:slider(x, y, w, v, fn)
	local c = self.c
	local function to(px, last)
		fn(max(0, min(1, (px - x - 7) / (w - 14))), last)
		self.p:redraw()
	end
	local over, held = self:at(x, y - 11, w, 22, {
		press = function(px) to(px, false) end, drag = function(px) to(px, false) end, release = function(px) to(px, true) end,
		wheel = function(d) fn(max(0, min(1, v - d * 0.05)), true) self.p:redraw() end,
	})
	v = max(0, min(1, v))
	c:rect(x, y - 2.5, w, 5, { radius = 2.5, color = look.border })
	c:rect(x, y - 2.5, 7 + (w - 14) * v, 5, { radius = 2.5, color = look.accent })
	c:circle(x + 7 + (w - 14) * v, y, 7, { color = (over or held) and look.accent or look.fg })
end

function U:spin(x, y, w, h, value, lo, hi, step, fn, format)
	local c = self.c
	local function set(v) fn(max(lo, min(hi, floor(v / step + 0.5) * step))) self.p:redraw() end
	c:rect(x, y, w, h, { radius = 4, color = look.base })
	c:rect(x, y, w, h, { radius = 4, color = look.border, border = 1 })
	self:at(x, y, w, h, { wheel = function(d) set(value - d * step) end })
	self:text(x + 8, y + h / 2, (format or "%g"):format(value))
	self:button(x + w - 2 * h, y, h, h, "", function() set(value - step) end, { icon = "minus", flat = true, isize = 12 })
	self:button(x + w - h, y, h, h, "", function() set(value + step) end, { icon = "plus", flat = true, isize = 12 })
end

function U:progress(x, y, w, h, v, color)
	self.c:rect(x, y, w, h, { radius = 3, color = look.base })
	if v > 0 then self.c:rect(x, y, max(3, w * min(1, v)), h, { radius = 3, color = color or look.accent }) end
	self.c:rect(x, y, w, h, { radius = 3, color = look.border, border = 1 })
end

function U:frame(x, y, w, h, title)
	if title then
		self:text(x, y + 8, title, { bold = true })
		y, h = y + 20, h - 20
	end
	self.c:rect(x, y, w, h, { radius = 4, color = look.base })
	self.c:rect(x, y, w, h, { radius = 4, color = look.border, border = 1 })
end

function U:tabs(x, y, w, names, current, fn)
	local c, h, tx = self.c, 28, x + 6
	c:line(x, y + h - 0.5, x + w, y + h - 0.5, { color = look.border })
	for i, n in ipairs(names) do
		local tw = width(n) + 26
		local over = self:at(tx, y, tw, h, { click = function() fn(i) self.p:redraw() end })
		if i == current then
			c:rect(tx, y, tw, h, { color = look.base })
			c:rect(tx, y + h - 3, tw, 3, { color = look.accent })
		elseif over then c:rect(tx, y, tw, h, { color = look.hover }) end
		self:text(tx + tw / 2, y + h / 2, n, { align = "center", color = i == current and look.fg or look.dim })
		tx = tx + tw
	end
	return y + h
end

function U:scroll(x, y, h, total, page, top, set)
	if total <= page then return end
	local c, p = self.c, self.p
	local size = max(24, h * page / total)
	local room = h - size
	local at = room * top / (total - page)
	local function to(v) set(max(0, min(total - page, floor(v + 0.5)))) p:redraw() end
	local over, held = self:at(x, y, 12, h, {
		press = function(_, py)
			p.grip = py - y - at
			if p.grip < 0 or p.grip > size then	-- beside it: a page
				to(top + (p.grip < 0 and -page or page))
				p.grip = nil
			end
		end,
		drag = function(_, py) if p.grip then to((py - y - p.grip) / room * (total - page)) end end,
		wheel = function(d) to(top + 3 * d) end,
	})
	c:rect(x + 3, y + at, 7, size, { radius = 3.5, color = (over or held) and look.dim or look.border })
end

local function mark(s, i, mods)
	s.marked = s.marked or {}
	if mods.shift and s.from then
		s.marked = {}
		for k = min(s.from, i), max(s.from, i) do s.marked[k] = true end
	elseif mods.ctrl then
		s.marked[i] = not s.marked[i] or nil
		s.from = i
	else
		s.marked, s.from = { [i] = true }, i
	end
end

function U:rows(x, y, w, h, s, o)
	local c, p = self.c, self.p
	if not o.plain then
		c:rect(x, y, w, h, { color = look.base })
		c:rect(x, y, w, h, { color = look.border, border = 1 })
	end
	local page = max(1, floor((h - 2) / o.row))
	s.page, s.many = page, o.many
	s.top = max(0, min(s.top or 0, o.n - page))
	if s.show then
		if s.show <= s.top then s.top = s.show - 1 elseif s.show > s.top + page then s.top = s.show - page end
		s.show = nil
	end
	local function wheel(d) s.top = max(0, min(o.n - page, s.top + 3 * d)) p:redraw() end
	local function pick(i, mods)
		s.sel = i
		if o.many then mark(s, i, mods or {}) end
		if o.pick then o.pick(i, mods or {}) end
	end
	local function drop(i) return o.drop and function(...) return o.drop(i, ...) end end
	local _, _, above = self:at(x, y, w, h, { wheel = wheel, right = o.nonemenu, drop = drop(nil), click = function(...)
		if o.many then s.marked = {} end
		if o.none then o.none(...) end
	end })
	if above then c:rect(x, y, w, h, { color = look.accent, border = 2 }) end
	local rw = w - 2 - (o.n > page and 13 or 0)
	c:clip(x + 1, y + 1, w - 2, h - 2)
	for k = 1, min(page + 1, o.n - s.top) do	-- the last one in part
		local i = s.top + k
		local ry = y + 1 + (k - 1) * o.row
		local chosen = s.sel == i
		if o.many then chosen = s.marked and s.marked[i] or false end
		local over, _, onto = self:at(x + 1, ry, rw, o.row, {
			click = function(_, _, mods) pick(i, mods) end,
			double = o.open and function() o.open(i) end,
			right = o.menu and function(px, py)
				-- without o.pick, which may do what a click does
				s.sel = i
				if o.many and not (s.marked and s.marked[i]) then pick(i) end
				o.menu(i, px, py)
			end,
			carry = o.carry and function()
				if not (o.many and s.marked and s.marked[i]) then pick(i) end
				return o.carry(i)
			end,
			drop = drop(i), wheel = wheel,
		})
		if chosen then c:rect(x + 1, ry, rw, o.row, { color = look.accent })
		elseif over or onto then c:rect(x + 1, ry, rw, o.row, { color = look.hover }) end
		if onto then c:rect(x + 1, ry, rw, o.row, { color = look.accent, border = 1 }) end
		o.draw(i, x + 1, ry, rw, o.row, chosen)
	end
	c:unclip()
	self:scroll(x + w - 13, y + 1, h - 2, o.n, page, s.top, function(t) s.top = t end)
end

function ui.rowkey(s, n, k, mods)
	mods = mods or {}
	local d = ({ up = -1, down = 1, pageup = -(s.page or 10), pagedown = s.page or 10, home = -1e6, ["end"] = 1e6 })[k]
	if k == "ctrl-a" and s.many then
		s.marked = {}
		for i = 1, n do s.marked[i] = true end
		return true
	end
	if not d or n == 0 then return false end
	s.sel = max(1, min(n, (s.sel or 0) + d))
	s.show = s.sel
	if s.many then mark(s, s.sel, { shift = mods.shift }) end
	return true
end

-- ---- a line to type in ----
-- e.at: the cursor, after so many characters; e.mark: where what is marked
-- begins, or nil; it ends at the cursor

function ui.entry(text) return ui.setentry({}, text or "") end
function ui.setentry(e, text)
	e.text, e.mark, e.at = tostring(text), nil, #chars(text)
	return e
end
function ui.markall(e) e.at = #chars(e.text) e.mark = e.at > 0 and 0 or nil end

local function word(t, i, d)	-- where the next one begins, or this one did
	local function space(k) return t[k] == nil or t[k]:match("^[%s%p]$") ~= nil end
	local k = i + (d > 0 and 1 or 0)
	while t[k] and space(k) do k = k + d end
	while t[k] and not space(k) do k = k + d end
	return d > 0 and k - 1 or k
end

function ui.edit(e, k, mods)
	mods = mods or {}
	local t = chars(e.text)
	local at = min(e.at or #t, #t)
	local lo, hi
	if e.mark and e.mark ~= at then lo, hi = min(e.mark, at, #t), max(min(e.mark, #t), at) end
	local function to(i, whole)	-- the cursor moves
		if mods.shift then e.mark = e.mark or at
		elseif lo and whole then i, e.mark = whole, nil
		else e.mark = nil end
		e.at = max(0, min(#t, i))
	end
	local function put(s)	-- in place of what is marked
		local new = {}
		for i = 1, lo or at do new[i] = t[i] end
		for _, ch in ipairs(chars(s)) do new[#new + 1] = ch end
		e.at, e.mark = #new, nil
		for i = (hi or at) + 1, #t do new[#new + 1] = t[i] end
		e.text = table.concat(new)
	end
	if k == "left" then to(mods.ctrl and word(t, at, -1) or at - 1, not mods.ctrl and lo)
	elseif k == "right" then to(mods.ctrl and word(t, at, 1) or at + 1, not mods.ctrl and hi)
	elseif k == "home" then to(0)
	elseif k == "end" or k == "ctrl-e" then to(#t)
	elseif k == "ctrl-a" then ui.markall(e)
	elseif k == "backspace" or k == "ctrl-h" or k == "ctrl-w" or k == "delete" then
		if not lo then
			local ctrl = mods.ctrl and k ~= "ctrl-h"
			if k == "delete" then lo, hi = at, ctrl and word(t, at, 1) or min(#t, at + 1)
			else lo, hi = ctrl and word(t, at, -1) or max(0, at - 1), at end
		end
		put("")
	elseif k == "ctrl-u" then lo, hi = 0, at put("")
	elseif k == "ctrl-c" or k == "ctrl-x" then
		if lo and not e.secret then
			pcall(wm.write, "snarf", table.concat(t, "", lo + 1, hi))
			if k == "ctrl-x" then put("") end
		end
	elseif k == "ctrl-v" then
		local ok, s = pcall(wm.read, "snarf")
		if ok then put((s:gsub("[\r\n]+$", ""):gsub("%c", " "))) end
	elseif mods.ctrl or mods.alt or mods.super then return false
	elseif k == "space" then put(" ")
	elseif k:match("^[\33-\126]$") or k:match("^[\194-\244][\128-\191]+$") then put(k)
	else return false end
	return true
end

function U:entry(x, y, w, h, e, o)
	o = o or {}
	local c, p = self.c, self.p
	self.entries[#self.entries + 1] = e
	e.o = o
	if p.entry == nil and o.focus ~= false then p.entry = e end
	local on = p.entry == e
	local t = chars(e.secret and ("•"):rep(#chars(e.text)) or e.text)
	e.at = min(e.at, #t)
	local left, room = x + 8, w - 16
	-- from the first character that lets the cursor be seen
	local first = min(e.first or 1, e.at + 1)
	while first <= e.at and width(table.concat(t, "", first, e.at)) > room do first = first + 1 end
	while first > 1 and width(table.concat(t, "", first - 1)) < room do first = first - 1 end
	e.first = first
	local function to(i) return left + (i < first and 0 or width(table.concat(t, "", first, i))) end
	local function under(px)
		local i = first - 1
		if px < x and i > 0 then return i - 1 end
		while i < #t and to(i) + (to(i + 1) - to(i)) / 2 < px do i = i + 1 end
		return i
	end
	self:at(x, y, w, h, {
		press = function(px, _, mods)
			p.entry = e
			local i = under(px)
			e.mark = mods.shift and (e.mark or e.at) or i
			e.at = i
		end,
		drag = function(px) e.at = under(px) p:redraw() end,
		double = function() ui.markall(e) end,
	})
	c:rect(x, y, w, h, { radius = 4, color = look.base })
	c:rect(x, y, w, h, { radius = 4, color = on and look.accent or look.border, border = 1 })
	c:clip(x + 2, y + 1, w - 4, h - 2)
	if #t == 0 and o.hint then self:text(left, y + h / 2, o.hint, { color = look.dim, width = room }) end
	if on and e.mark and e.mark ~= e.at then
		local a, b = to(min(e.mark, e.at)), to(min(#t, max(e.mark, e.at)))
		c:rect(a, y + 4, b - a, h - 8, { color = look.accent })
	end
	if #t > 0 then self:text(left, y + h / 2, table.concat(t, "", first)) end
	if on then c:rect(to(e.at), y + 5, 1.4, h - 10, { color = look.fg }) end
	c:unclip()
end

function U:menubar(menus)
	local c, p, h, x, places = self.c, self.p, 26, 4, {}
	local function open(i)
		i = (i - 1) % #menus + 1
		p.bar = i
		p:redraw()
		ui.menu{ p = p, x = places[i], y = h, items = menus[i][2], done = function() p.bar = nil p:redraw() end,
			beside = function(d) open(i + d) end }
	end
	p.openbar = open
	for i, m in ipairs(menus) do
		local w = width(m[1]) + 16
		places[i] = x
		local over = self:at(x, 0, w, h, { press = function() open(i) end })
		if p.bar == i then c:rect(x, 0, w, h, { color = look.accent }) elseif over then c:rect(x, 0, w, h, { color = look.hover }) end
		self:text(x + w / 2, h / 2, m[1], { align = "center", color = p.bar == i and look.ink or nil })
		x = x + w
	end
	return h
end

-- ---- windows with these in them ----

local function app(p, t)
	p.on = {}
	local lastname, lasttime, px, py, carrying = nil, 0, 0, 0, nil
	local function on(name, what) return p.on[name] and p.on[name][what] end
	function p.draw(c)
		local color = t.color
		if color == nil then color = look.bg end
		if color then c:rect(0, 0, p.w, p.h, { color = color, radius = not p.window and 8 or nil }) end
		local u = setmetatable({ c = c, p = p, w = p.w, h = p.h, on = {}, n = 0, entries = {} }, U)
		t.draw(u)
		p.on, p.entries = u.on, u.entries
		local there = false
		for _, e in ipairs(u.entries) do there = there or e == p.entry end
		if not there and p.entry then
			p.entry = nil
			if #u.entries > 0 then p:redraw() end
		end
	end
	function p.press(name, x, y, b, mods)
		p.held, px, py, carrying = name, x, y, false
		ui.tip()
		if b == 1 and on(name, "press") then on(name, "press")(x, y, mods) end
		p:redraw()
	end
	function p.drag(name, x, y, b, mods)
		if b ~= 1 then return end
		if on(name, "carry") and not carrying and math.abs(x - px) + math.abs(y - py) > 6 then
			carrying = true
			local what = on(name, "carry")()
			if what then p:carry(what) end
			p:redraw()
		end
		if on(name, "drag") then on(name, "drag")(x, y, mods) end
	end
	function p.release(name, x, y, b, mods)
		p.held = nil
		if b == 1 and on(name, "release") then on(name, "release")(x, y, mods) end
		p:redraw()
	end
	function p.click(name, x, y, b, mods)
		local fn
		if b == 1 then
			local now = os.clock()
			if name == lastname and now - lasttime < 0.4 and on(name, "double") then
				lastname, fn = nil, on(name, "double")
			else
				lastname, lasttime, fn = name, now, on(name, "click")
			end
		else
			fn = on(name, b == 3 and "right" or "middle")
		end
		if fn then fn(x, y, mods) end
		p:redraw()
	end
	function p.enter() p:redraw() end
	function p.leave() p:redraw() end
	function p.wheel(name, way, mods)
		if on(name, "wheel") then on(name, "wheel")(way == "up" and -1 or 1, mods) end
	end
	function p.dragover(name)
		if p.above ~= name then p.above = name p:redraw() end
	end
	function p.dragout() p.above = nil p:redraw() end
	function p.drop(name, x, y, kind, data, mods)
		p.above = nil
		if on(name, "drop") then on(name, "drop")(kind, data, mods, x, y) end
		p:redraw()
	end
	function p.dropped(id)
		p.held = nil
		if t.dropped then t.dropped(id) end
		p:redraw()
	end
	function p.key(k, mods)
		if t.key and t.key(k, mods) then return p:redraw() end
		local e = p.entry
		if k == "f10" and p.openbar then return p.openbar(1) end
		if e and k == "tab" and #p.entries > 1 then
			for i, x in ipairs(p.entries) do
				if x == e then
					p.entry = p.entries[(i - 1 + (mods.shift and -1 or 1)) % #p.entries + 1]
					ui.markall(p.entry)
					break
				end
			end
		elseif e and k == "return" and e.o.enter then e.o.enter(e.text)
		elseif e and k ~= "return" and ui.edit(e, k, mods) then
			if e.o.change then e.o.change(e.text) end
		elseif k == "return" and t.enter then t.enter()
		elseif k == "escape" and t.escape then t.escape()
		else return end
		p:redraw()
	end
	function p.focus() p:redraw() end
	p.closed = t.closed
	return p
end

function ui.window(t) return app(window{ title = t.title, size = t.size, color = false }, t) end

function ui.panel(t)
	local s = {}
	for _, k in ipairs{ "size", "anchor", "margin", "reserve", "layer", "keyboard", "output", "input", "window" } do s[k] = t[k] end
	return app(panel(s), t)
end

function ui.popup(t)
	local function say(what) pcall(wm.write, "ctl", "do popup " .. t.name .. " " .. what) end
	local draw = t.draw
	local p = panel{ size = t.size, anchor = t.anchor or "top right", margin = t.margin or 8, keyboard = t.keyboard == nil and true or t.keyboard,
		output = t.output, reserve = t.reserve }
	function p.goaway()
		say("closed")
		if p.closed then p.closed() end
		quit()
	end
	app(p, { color = false, key = t.key, enter = t.enter, escape = p.goaway, draw = function(u)
		u.c:rect(0, 0, u.w, u.h, { radius = 14, color = look.bg:sub(1, 6) .. "fa" })
		u.c:rect(0, 0, u.w, u.h, { radius = 14, color = look.border, border = 2 })
		draw(u)
	end })
	function p.away() if not openmenu then p.goaway() end end
	wm.on(function(l) if l == "tell " .. t.name .. " quit" then p.goaway() end end)
	say("open")
	return p
end

function ui.wrap(s, w, size, n)
	local lines = {}
	for par in (s .. "\n"):gmatch("(.-)\n") do
		local line = ""
		for word in par:gmatch("%S+") do
			local more = line == "" and word or line .. " " .. word
			if line ~= "" and width(more, size) > w then
				lines[#lines + 1] = line	-- not both at once: gopher-lua mixes them up
				line = word
			else
				line = more
			end
		end
		if line ~= "" then lines[#lines + 1] = line end
	end
	if #lines > n then
		lines[n] = table.concat(lines, " ", n)	-- text cuts it, with a …
		for i = #lines, n + 1, -1 do lines[i] = nil end
	end
	return lines
end

function ui.ask(t)
	local lines, all = {}, (t.text or "") .. "\n"
	for l in all:gmatch("([^\n]*)\n") do
		local now = ""
		for w in l:gmatch("%S+") do
			local more = now == "" and w or now .. " " .. w
			if now ~= "" and width(more) > 370 then
				lines[#lines + 1] = now
				now = w
			else now = more end
		end
		lines[#lines + 1] = now
	end
	if lines[#lines] == "" then table.remove(lines) end
	local a
	local e = t.entry and ui.entry(t.entry)
	if e then ui.markall(e) end
	local buttons = t.buttons or { { "Close", primary = true } }
	local function press(b)
		a:close()
		if b[2] then b[2](e and e.text) end
	end
	local function main() for _, b in ipairs(buttons) do if b.primary then return press(b) end end end
	local h = 44 + 20 * #lines + (e and 40 or 0) + 56
	a = ui.window{ title = t.title or "", size = { 420, h }, draw = function(u)
		u:text(20, 26, t.head or t.title or "", { bold = true, size = look.size + 2, width = 380 })
		for i, l in ipairs(lines) do u:text(20, 32 + 20 * i, l, { width = 382 }) end
		if e then u:entry(20, 46 + 20 * #lines, 380, 28, e, { enter = main }) end
		local x = u.w - 12
		for i = #buttons, 1, -1 do
			local b = buttons[i]
			local w = max(86, width(b[1]) + 28)
			x = x - w
			u:button(x, u.h - 40, w, 28, b[1], function() press(b) end, { primary = b.primary })
			x = x - 8
		end
	end, enter = main, escape = function() a:close() end }
	return a
end

-- ---- a few words by the pointer ----

local tip, tipwait
function ui.tip(p, x, y, words)
	if tipwait then cancel(tipwait) tipwait = nil end
	if tip then tip:close() tip = nil end
	if not p or not words or words == "" then return end
	tipwait = after(500, function()
		tipwait = nil
		local o, px, py = ui.where(p)
		local w, h = min(420, width(words) + 17), look.size + 13
		tip = panel{ size = { w, h }, anchor = "top left", output = o.name, reserve = -1, input = "none",
			margin = { max(0, min(o.h - h, py + y)), 0, 0, max(0, min(o.w - w, px + x)) } }
		function tip.draw(c)
			c:rect(0, 0, w, h, { radius = 4, color = look.menu })
			c:rect(0, 0, w, h, { radius = 4, color = look.border, border = 1 })
			c:text(8, h / 2, words, { size = look.size, width = w - 15 })
		end
	end)
end

return ui
