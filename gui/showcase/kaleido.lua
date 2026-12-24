-- A kaleidoscope to draw in: a line drawn once is there 2 to 48 times.
--	p9ui gui/showcase/kaleido.lua
-- It draws by itself until you do. Drag: draw. Wheel, + and -: how many times.
-- m mirrors, u takes back, c clears, space has it draw again, s saves an SVG
-- file at home, [ and ] the pen, 1 to 8 the colours, q quits.

local p = window{ title = "Kaleidoscope", size = { 780, 650 }, color = "0a0910fa" }
local sin, cos, pi, floor, max, min = math.sin, math.cos, math.pi, math.floor, math.max, math.min

local folds, mirror, pen, colour = 8, true, 3, 1
local strokes, now = {}, nil	-- now: the one that is being drawn
local said, auto = "", nil
local bar = 64

-- Each has a hue to begin from, and how much it turns round the circle.
local palettes = {
	{ "aurora", 150, 130 }, { "ember", 5, 50 }, { "ocean", 190, 50 }, { "orchid", 275, 70 },
	{ "all", 0, 360 }, { "gold", 38, 16 }, { "moss", 95, 45 }, { "frost", 200, 20 },
}

local function hsl(h, s, l)
	local a = s * min(l, 1 - l)
	local function f(n)
		local k = (n + h / 30) % 12
		return floor(255 * (l - a * max(-1, min(k - 3, 9 - k, 1))) + 0.5)
	end
	return ("%02x%02x%02x"):format(f(0), f(8), f(4))
end

-- make has a stroke's copies: a path and a colour each. Units: 1000 is the
-- radius; from the middle. It is done again only when it changes.
local function make(s)
	s.copies = {}
	local pts, pal = s.pts, palettes[s.colour]
	for k = 0, folds - 1 do
		local a = 2 * pi * k / folds
		local ca, sa = cos(a), sin(a)
		for m = 1, mirror and 2 or 1 do
			local d = {}
			local function at(q, r)	-- between two of them, too
				local x, y = (q[1] + r[1]) / 2, (q[2] + r[2]) / 2
				if m == 2 then y = -y end
				return ("%.0f %.0f"):format(x * ca - y * sa, x * sa + y * ca)
			end
			d[1] = "M" .. at(pts[1], pts[1])
			if #pts == 1 then
				d[2] = "L" .. at(pts[1], { pts[1][1] + 1, pts[1][2] })
			end
			for i = 2, #pts - 1 do
				d[#d + 1] = "Q" .. at(pts[i], pts[i]) .. " " .. at(pts[i], pts[i + 1])
			end
			if #pts > 1 then d[#d + 1] = "L" .. at(pts[#pts], pts[#pts]) end
			local turn = (k + (m - 1) * 0.5) / folds
			local h = pal[2] + pal[3] * (0.5 - 0.5 * cos(2 * pi * turn)) + s.drift
			s.copies[#s.copies + 1] = { table.concat(d, " "), hsl(h % 360, s.colour == 8 and 0.45 or 0.75, 0.62) }
		end
	end
end

local function remake()
	for _, s in ipairs(strokes) do make(s) end
	p:redraw()
end

local function middle() return bar + (p.w - bar) / 2, p.h / 2, max(50, min(p.w - bar, p.h) / 2 - 16) end

local function add(x, y)	-- in units
	local q = now.pts[#now.pts]
	if q and (q[1] - x) ^ 2 + (q[2] - y) ^ 2 < 60 then return end
	table.insert(now.pts, { x, y })
	if #now.pts >= 160 then	-- the rest is another
		local s = now
		now = { pts = { { x, y } }, colour = s.colour, pen = s.pen, drift = s.drift }
		make(s)
		strokes[#strokes + 1] = now
	end
	make(now)
	p:redraw()
end

local function begin()
	now = { pts = {}, colour = colour, pen = pen, drift = (#strokes * 11) % 40 - 20 }
	strokes[#strokes + 1] = now
end

-- bloom draws by itself: petals, each by another curve.
local function bloom()
	strokes = {}
	now = nil
	math.randomseed(os.time())
	local seed, petals = math.random() * 6, 14
	local a, b = math.random(2, 5), math.random(1, 4)
	auto = { n = 0, petal = 0 }
	local me = auto
	local function step()
		if auto ~= me then return end
		if me.n % 40 == 0 then
			if me.petal == petals then
				auto = nil
				now = nil
				return
			end
			me.petal = me.petal + 1
			colour = (floor(seed * 10) + floor(me.petal / 4)) % #palettes + 1
			pen = 1 + me.petal * 5 % 3
			begin()
		end
		for _ = 1, 2 do
			local u = (me.n % 40) / 39
			local r = 60 + 64 * me.petal * (0.6 + 0.4 * sin(pi * u * a + seed + me.petal))
			local v = (u * 1.1 - 0.05) * pi / folds + 0.22 * sin(b * 2 * pi * u + me.petal * 0.7 + seed)
			add(min(970, r) * cos(v), min(970, r) * sin(v))
			me.n = me.n + 1
			if me.n % 40 == 0 then break end
		end
		after(40, step)
	end
	step()
end

local buttons = {	-- icons 24 by 24
	{ "more", "M12 5 V19 M5 12 H19" }, { "fewer", "M5 12 H19" },
	{ "mirror", "M12 3 V21 M9 7 L3 17 H9 Z M15 7 L21 17 H15 Z" },
	{ "thicker", "M4 7 H20 M4 12 H20 M4 13 H20 M4 18 H20 M4 19 H20 M4 17 H20" },
	{ "undo", "M9 5 L4 10 L9 15 M4 10 H14 A5 5 0 0 1 14 20 H10" },
	{ "clear", "M5 7 H19 M9 7 V4 H15 V7 M7 7 L8 20 H16 L17 7" },
	{ "bloom", "M12 9 A3 3 0 1 1 12 15 A3 3 0 1 1 12 9 M12 9 V3 M12 15 V21 M9 12 H3 M15 12 H21 M10 10 L6 6 M14 14 L18 18 M14 10 L18 6 M10 14 L6 18" },
	{ "save", "M12 4 V15 M7 10 L12 15 L17 10 M4 19 H20" },
}

function p.draw(c)
	local x, y, R = middle()
	local guide = {}
	for k = 0, 2 * folds - 1 do
		local a = pi * k / folds
		guide[#guide + 1] = ("M%.1f %.1f L%.1f %.1f"):format(x + R * 0.04 * cos(a), y + R * 0.04 * sin(a), x + R * cos(a), y + R * sin(a))
	end
	c:path(table.concat(guide, " "), { width = 1, color = "ffffff12" })
	c:circle(x, y, R, { border = 1, color = "ffffff30" })
	for _, s in ipairs(strokes) do
		if s.copies then
			for _, q in ipairs(s.copies) do
				c:path(q[1], { at = { x, y }, scale = R / 1000, width = max(0.8, s.pen * R / 330), color = q[2] .. "d8" })
			end
		end
	end

	c:rect(0, 0, bar, p.h, { color = "15131df8" })
	c:text(bar / 2, 24, ("%d×"):format(folds * (mirror and 2 or 1)), { size = 18, align = "center", color = "f0ecfa" })
	local step = min(42, (p.h - 60 - 8 * 24 - 30) / #buttons)
	for i, b in ipairs(buttons) do
		local by = 44 + (i - 1) * step
		local on = p.over == b[1] or b[1] == "mirror" and mirror or b[1] == "bloom" and auto
		if step > 20 then
			c:rect(12, by, 40, step - 4, { radius = 9, color = on and "ffffff28" or "ffffff0c", click = b[1] })
			c:path(b[2], { at = { bar / 2 - 9, by + step / 2 - 11 }, scale = 0.75, width = 1.8, color = "d8d2ea" })
		end
	end
	local top = 52 + #buttons * step
	for i, q in ipairs(palettes) do
		local py = top + (i - 1) * 24
		for k = 0, 4 do
			c:rect(13 + k * 7.6, py, 7.6, 18, { color = hsl((q[2] + q[3] * k / 4) % 360, i == 8 and 0.45 or 0.75, i == colour and 0.62 or 0.36) })
		end
		if i == colour then c:rect(10, py - 3, 44, 24, { radius = 6, border = 2, color = "f0ecfa" }) end
		c:click(10, py - 3, 44, 24, "colour" .. i)
	end
	local tip = p.over and (p.over:match("^colour(%d)") and palettes[tonumber(p.over:match("%d"))][1] or p.over) or said
	if tip ~= "" then c:text(bar + 14, 18, tip, { size = 13, color = "a9a3bb", width = p.w - bar - 20 }) end
	c:text(p.w - 12, p.h - 14, ("%d lines, %d commands"):format(#strokes, #c), { size = 11, align = "right", color = "6d6880" })
end

local function save()
	local name = os.getenv("HOME") .. os.date("/kaleido-%Y%m%d-%H%M%S.svg")
	local f, err = io.open(name, "w")
	if not f then
		said = err
		return p:redraw()
	end
	f:write('<svg xmlns="http://www.w3.org/2000/svg" viewBox="-1020 -1020 2040 2040">\n',
		'<rect x="-1020" y="-1020" width="2040" height="2040" fill="#0a0910"/>\n',
		'<g fill="none" stroke-linecap="round" stroke-linejoin="round" stroke-opacity=".85">\n')
	for _, s in ipairs(strokes) do
		for _, q in ipairs(s.copies or {}) do
			f:write(('<path d="%s" stroke="#%s" stroke-width="%.1f"/>\n'):format(q[1], q[2], s.pen * 3))
		end
	end
	f:write("</g>\n</svg>\n")
	f:close()
	said = "saved " .. name
	p:redraw()
end

local function fold(d)
	folds = max(1, min(24, folds + d))
	remake()
end

local does = {
	more = function() fold(1) end,
	fewer = function() fold(-1) end,
	mirror = function()
		mirror = not mirror
		remake()
	end,
	thicker = function() pen = pen >= 12 and 1.5 or pen + 1.5 said = ("pen %.1f"):format(pen) end,
	undo = function()
		auto = nil
		now = nil
		table.remove(strokes)
	end,
	clear = function()
		auto = nil
		now = nil
		strokes = {}
	end,
	bloom = bloom, save = save,
}

function p.press(name, x, y, b)
	local cx, cy, R = middle()
	if name ~= "-" or x < bar or b ~= 1 then return end
	auto = nil
	said = ""
	begin()
	add((x - cx) / R * 1000, (y - cy) / R * 1000)
end
function p.drag(_, x, y)
	if not now or auto then return end
	local cx, cy, R = middle()
	add((x - cx) / R * 1000, (y - cy) / R * 1000)
end
function p.release() if not auto then now = nil end end
function p.click(name)
	local n = name:match("^colour(%d)$")
	if n then colour = tonumber(n) elseif does[name] then does[name]() end
	p:redraw()
end
function p.enter() p:redraw() end
function p.leave() p:redraw() end
function p.wheel(_, w) fold(w == "up" and 1 or -1) end
local keys = { ["+"] = "more", ["="] = "more", ["-"] = "fewer", up = "more", down = "fewer", m = "mirror", ["]"] = "thicker",
	u = "undo", ["ctrl-z"] = "undo", c = "clear", space = "bloom", s = "save" }
function p.key(k)
	if k == "q" or k == "escape" then quit()
	elseif k:match("^[1-8]$") then colour = tonumber(k)
	elseif k == "[" then pen = max(1.5, pen - 1.5) said = ("pen %.1f"):format(pen)
	elseif keys[k] then does[keys[k]]() end
	p:redraw()
end

bloom()
