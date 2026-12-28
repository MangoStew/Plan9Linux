-- A line of text as a bar: p9ui :bar. For scripts and window managers.
--
--	while p9msg -r status; do sleep 1; done | p9ui :bar
--	p9ui :bar -anchor bottom -size 400x32 -margin 0,0,8,0 -radius 16 -bg 222222c0 <pipe
--
-- Each line of standard input replaces the last. In it,
--
--	%{l} %{c} %{r}        what follows is at the left, in the middle, at the right
--	%{E}                  what follows, at the left, is cut short where the middle
--	                      needs the room; without it the middle makes way
--	%{F#RRGGBB} %{B#RRGGBB}   its colour and what is behind it, with AA perhaps; %{F-} %{B-}: as before
--	%{P#RRGGBB}           a round label of that colour behind it, no narrower than high; %{P-}
--	%{G:dot} %{G:ring} %{G:line}   a small shape in the text's colour; a line
--	                      touches what is beside it, so they make a map
--	%{O:14}               14 pixels of nothing
--	%{A:TEXT}...%{A}      a click on this prints TEXT; %{A3:TEXT} with button 3,
--	                      4 and 5 the wheel; they may be in one another
--	%{M:bat}              a module: a small picture and its number, kept right. They
--	                      are bat wifi wired bt light vol mic cpu mem temp: see
--	                      modules.lua. What the machine hasn't got takes no room.
--	                      7 pixels at both its sides are its own, but none at the
--	                      bar's ends: %{O:7} between one and a text makes all alike
--	                      The pointer on it says more, and a click on wifi or bt
--	                      has a menu, unless it is in an %{A:}
--	%{D:%a %d %b %H:%M}   the date, as strftime has it, kept right
--	%{S:NAME}             what follows is for monitor NAME alone; %{S}: for all
--	%%                    a %
--
-- With -do, clicks go to the window manager, as p9msg do TEXT does. With -tell
-- NAME the lines come from there: its events "tell NAME LINE" (wm.tell in
-- Lua). Then "do NAME" asks for the first, and the line "quit" ends it;
-- "margin 7,7,0,7" moves it.
--
-- With -tray, the icons that other programs want there (/wm/tray, by p9session)
-- are at the right, before that text. A click opens the program, button 3 its menu.
--
-- The other options, and what they are without:
--
--	-output MONITOR       every monitor
--	-anchor "top left right", -size 0x26 (0: as wide as the monitor), -margin 0,0,0,0
--	-reserve N            what windows leave for it: its height, if it is at
--	                      the top or the bottom
--	-layer top, -font sans, -fontsize 14, -fg eeeeee, -bg 222222, -radius 0, -pad 10

local opt = {
	layer = "top", anchor = "top left right", size = "0x26", margin = "0,0,0,0", reserve = "", output = "",
	font = "sans", fontsize = "14", fg = "eeeeee", bg = "222222", radius = "0", pad = "10", tell = "",
}
do
	local i = 1
	while arg[i] do
		local k = arg[i]:match("^%-%-?(%l+)$")
		if k == "do" then
			opt.act = true
		elseif k == "tray" then
			opt.icons = true
		else
			if not opt[k] or not arg[i + 1] then
				io.stderr:write("p9ui :bar: what is ", arg[i], "? p9ui :bar -h lists the options\n")
				os.exit(2)
			end
			i = i + 1
			opt[k] = arg[i]
		end
		i = i + 1
	end
end

local function color(s)
	s = s:gsub("^#", "")
	return s:match("^%x+$") and (#s == 6 or #s == 8) and s or nil
end
local function numbers(s, n)
	local t = {}
	for v in s:gmatch("%-?%d+") do t[#t + 1] = tonumber(v) end
	if #t ~= n then error(("%q: want %d numbers"):format(s, n), 0) end
	return t
end
local size, margin = numbers(opt.size, 2), numbers(opt.margin, 4)
local radius, pad, points = tonumber(opt.radius), tonumber(opt.pad), tonumber(opt.fontsize)
local fg = color(opt.fg) or error("bad colour " .. opt.fg, 0)
local bg = color(opt.bg) or error("bad colour " .. opt.bg, 0)
local reserve = tonumber(opt.reserve)
if not reserve then
	local top, bottom = opt.anchor:find("top"), opt.anchor:find("bottom")
	reserve = (top and not bottom or bottom and not top) and size[2] or 0
end
local font = { size = points, font = opt.font }

-- ---- the tray ----

local tray = {}	-- its items, in the order they came
local ui	-- what its menus are made with; from widgets()
local function widgets()
	if not ui then
		ui = require "widgets"
		theme.size, theme.font = points, opt.font
	end
end

local function trayitem(id)
	for i, it in ipairs(tray) do if it.id == id then return it, i end end
end

-- entries is a menu's as ui.menu has them.
local function trayentries(id, l)
	local t = {}
	for _, e in ipairs(l) do
		if e.line then
			t[#t + 1] = "-"
		else
			t[#t + 1] = { e.label, function() pcall(wm.write, "tray/ctl", ("choose %d %d"):format(id, e.id)) end,
				off = e.off, check = e.check, radio = e.radio, sub = e.sub and trayentries(id, e.sub) }
		end
	end
	return t
end

local function trayclick(p, id, x, button)
	local it = trayitem(id)
	if not it then return end
	local function act(what)
		local all = wm.read("pointer")
		local sx, sy = all:match("%S+ %S+ %S+ (%S+) (%S+)")
		pcall(wm.write, "tray/ctl", ("%s %d %s %s"):format(what, id, sx, sy))
	end
	ui.tip()
	if button == 2 then return act("middle") end
	if button == 1 and not it.onlymenu then return act("click") end
	if not it.menu then return act("menu") end
	local ok, l = pcall(function() return json(wm.read("tray/" .. id .. "/menu")) end)
	if not ok or #l == 0 then return end
	local bottom = opt.anchor:find("bottom") and not opt.anchor:find("top")
	ui.menu{ p = p, x = x, y = bottom and -4 or p.h + 4, up = bottom and true or nil, items = trayentries(id, l) }
end

-- ---- the language ----

local days = { "Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday" }

local function date(f)
	if f == "" then f = "%H:%M" end
	local s = f:gsub("%%(.)", function(k)
		if k == "e" then return ("%2d"):format(os.date("*t").day) end
		if k == "a" or k == "A" then	-- gopher-lua's %a is always "mon"
			local d = days[os.date("*t").wday]
			return k == "A" and d or d:sub(1, 3)
		end
		if k == "R" then return os.date("%H:%M") end
		if k == "T" then return os.date("%H:%M:%S") end
		return k:match("[HIMSpdmyYbBFZ]") and os.date("%" .. k) or k
	end)
	return s, f:find("%%[ST]") and 1 or 60
end

local modules, redraw

-- parse gives the pieces for a monitor, each { at, text, shape or mod, fg, bg, pill,
-- clicks }, and how often the date in it changes, in seconds, if there is one.
local function parse(l, out)
	local ps, ticks = {}, nil
	local at, ink, back, pill, mine = "l", fg, nil, false, true
	local clicks = {}	-- never changed, only replaced: pieces share it
	local text, cut = "", false
	local function add(shape, mod, n)
		if mine and (shape or mod or text ~= "") then
			ps[#ps + 1] = { at = at, text = text, shape = shape, n = n, mod = mod, cut = cut, fg = ink, bg = back, pill = pill, clicks = clicks }
		end
		if not shape then text = "" end
	end
	local i = 1
	while i <= #l do
		local p = l:find("%", i, true)
		if not p then
			text = text .. l:sub(i)
			break
		end
		text = text .. l:sub(i, p - 1)
		local tag = l:match("^%%{([^}]+)}", p)
		if not tag then
			text = text .. "%"
			i = p + (l:sub(p + 1, p + 1) == "%" and 2 or 1)
		else
			i = p + #tag + 3
			local k, v = tag:sub(1, 1), tag:sub(2)
			if k ~= "D" then add() end
			if k == "l" or k == "c" or k == "r" then
				at, cut = k, false
			elseif k == "E" then
				cut = true
			elseif k == "F" then
				ink = color(v) or fg
			elseif k == "B" or k == "P" then
				pill, back = k == "P" and v ~= "-", color(v)
			elseif k == "G" then
				v = v:gsub("^:", "")
				if v == "dot" or v == "ring" or v == "line" then add(v) end
			elseif k == "O" then
				local n = tonumber((v:gsub("^:", "")))
				if n and n > 0 then add("gap", nil, n) end
			elseif k == "M" then
				v = v:gsub("^:", "")
				if mine then
					if not modules then
						widgets()
						modules = require "modules"
					end
					if modules.use(v, function() redraw() end) then add(nil, v) end
				end
			elseif k == "S" then
				v = v:gsub("^:", "")
				mine = v == "" or v == out
			elseif k == "D" then
				if mine then
					local s, t = date((v:gsub("^:", "")))
					text, ticks = text .. s, math.min(ticks or t, t)
				end
			elseif k == "A" then
				local b, command = v:match("^([^:]*):(.*)$")
				local new = {}
				for j, a in ipairs(clicks) do new[j] = a end
				if b then
					new[#new + 1] = { button = tonumber(b:match("^[1-5]$") or 1), text = command }
				else
					new[#new] = nil
				end
				clicks = new
			end
		end
	end
	add()
	return ps, ticks
end

-- ---- the bars ----

local line = ""
local bars = {}	-- by monitor
local clock

local side = 7	-- what a module or a tray icon has at both sides, so that one that isn't there leaves no hole

local function round(x) return math.floor(x + 0.5) end

-- How wide a piece is. A label is never narrower than it is high, so that one
-- digit has a circle, and they line up; shapes are in whole pixels, and touch.
local function width(p, h)
	if p.shape == "gap" then return p.n end
	if p.shape == "line" then return round(h * 0.4) end
	if p.shape then return 2 * round(h / 6) end
	if p.mod then
		local s = modules.state[p.mod]
		if not s then return 0 end
		local l, r = modules.ink(s.icon, points + 2)
		local w = r - l + 2 * side
		if s.text then w = w + 5 + textwidth(s.text, font) else w = w + 1 end	-- a text's width has a pixel of nothing at its end
		return math.ceil(w)
	end
	local w = p.w or textwidth(p.text, font)
	p.w = w
	if p.pill then
		h = h - 2 * round(h / 6)
		w = math.max(w + h / 2, h)
	end
	return w
end

local function drawpiece(c, p, x, w, h, room)
	if p.pill then
		local d = round(h / 6)
		if p.bg then c:rect(round(x), d, round(w), h - 2 * d, { radius = (h - 2 * d) / 2, color = p.bg }) end
		c:text(round(x) + (round(w) - p.w) / 2, h / 2, p.text, { size = points, font = opt.font, color = p.fg })
		return
	end
	if p.bg then c:rect(math.floor(x), 0, round(x + w) - math.floor(x), h, { color = p.bg }) end
	if p.mod then
		local s, size = modules.state[p.mod], points + 2
		local ink = s.urgent and theme.urgent or p.fg
		local l, r = modules.ink(s.icon, size)
		modules.icon(c, s.icon, round(x + side - l), round((h - size) / 2), size, ink, theme.dim)
		if s.text then c:text(round(x + side - l) + r + 5, h / 2, s.text, { size = points, font = opt.font, color = s.off and theme.dim or ink }) end
		return
	end
	if p.shape == "gap" then return end
	x = p.shape and math.floor(x) or x
	if p.shape == "line" then
		c:rect(x, h / 2 - 1, w, 2, { color = p.fg })
	elseif p.shape then
		c:circle(x + w / 2, h / 2, w / 2, { color = p.fg, border = p.shape == "ring" and 2 or nil })
	else
		c:text(x, h / 2, p.text, { size = points, font = opt.font, color = p.fg, width = room })
	end
end

local tick
local function newbar(name)
	local p = panel{ size = size, anchor = opt.anchor, margin = margin, reserve = reserve, layer = opt.layer, output = name }
	local areas
	function p.draw(c)
		local ps, ticks = parse(line, name)
		local h, sum = p.h, { l = 0, c = 0, r = 0 }
		local first, last = {}, {}
		for _, q in ipairs(ps) do
			local w = width(q, h)
			if not (q.cut and q.at == "l") then sum[q.at] = sum[q.at] + w end
			if w > 0 then
				first[q.at] = first[q.at] or q
				last[q.at] = q
			end
		end
		-- at the bar's ends a module goes as far as a text would
		local function mod(q) return q and q.mod and side or 0 end
		local from, to = pad - mod(first.l), p.w - pad + mod(last.r)
		c:rect(0, 0, p.w, h, { radius = radius, color = bg })
		areas = {}
		-- the ends have what they need, and the middle what is left
		local left = from + sum.l
		local right = math.max(to - sum.r, left)
		local lo, hi = left + 16, right - 16
		if #tray > 0 then
			local size = math.min(points + 4, h - 2 * round(h / 6))
			local w = size + 2 * side
			local right = not first.r and right + side or first.r.mod and right or right - side
			hi = right - #tray * w - 16 + side
			for i, it in ipairs(tray) do
				local at = right - (#tray - i + 1) * w
				if at > left then
					if p.over == "tray" .. it.id then c:rect(at, round(h / 6), w, h - 2 * round(h / 6), { radius = 6, color = theme.fg .. "20" }) end
					if it.icon == "" or not c:image(round(at + (w - size) / 2), round((h - size) / 2), size, size, it.icon) then
						local s = (it.title ~= "" and it.title or it.name):match("[%z\1-\127\194-\244][\128-\191]*") or "?"
						c:text(at + w / 2, h / 2, s:upper(), { size = points, font = opt.font, color = fg, align = "center" })
					end
					if it.urgent then c:circle(at + (w + size) / 2 - 1, round((h - size) / 2) + 1, 3, { color = theme.urgent }) end
					c:click(at, 0, w, h, "tray" .. it.id)
				end
			end
		end
		local x = { l = from, r = right, c = math.min(math.max((p.w - sum.c) / 2, lo), math.max(hi - sum.c, lo)) }
		local most = { l = p.w - pad, r = to, c = hi }
		for _, q in ipairs(ps) do
			if q.cut and q.at == "l" then most.l = sum.c > 0 and x.c - 16 or hi end
		end
		for _, q in ipairs(ps) do
			local at, room = x[q.at], most[q.at] - x[q.at]
			local w = width(q, h)
			if not q.pill and not q.shape and not q.mod then w = math.min(w, room) end
			if q.mod and w == 0 then
				-- the machine has none
			elseif room > 0 and w <= room + 1 then
				drawpiece(c, q, at, w, h, room)
				if #q.clicks > 0 or q.mod then
					areas[#areas + 1] = { clicks = q.clicks, mod = q.mod, x = at }
					c:click(at, 0, w, h, #areas)
				end
				x[q.at] = at + w
			else
				x[q.at] = most[q.at]
			end
		end
		if ticks then tick(ticks) end
	end
	local function under(name) return areas and areas[tonumber(name)] end
	local function state(a) return a and a.mod and modules.state[a.mod] end
	local bottom = opt.anchor:find("bottom") and not opt.anchor:find("top")
	local function act(name, button)
		local a = under(name)
		local clicks, s = a and a.clicks, state(a)
		for i = clicks and #clicks or 0, 1, -1 do	-- the innermost first
			if clicks[i].button == button then
				if opt.act then
					wm.write("ctl", "do " .. clicks[i].text)
				else
					io.stdout:write(clicks[i].text, "\n")
				end
				return
			end
		end
		if s and s.menu and button <= 3 then
			ui.menu{ p = p, x = a.x, y = bottom and -4 or p.h + 4, up = bottom and true or nil, items = s.menu() }
		end
	end
	local function intray(name) return tonumber((name:match("^tray(%d+)$") or "")) end
	function p.press(name, x, _, button)
		if intray(name) then trayclick(p, intray(name), x, button) else act(name, button) end
	end
	function p.wheel(name, way)
		if intray(name) then
			pcall(wm.write, "tray/ctl", ("scroll %d %d"):format(intray(name), way == "up" and -120 or 120))
		else
			act(name, way == "up" and 4 or 5)
		end
	end
	function p.enter(name)
		local s = state(under(name))
		if s then return ui.tip(p, under(name).x, bottom and -36 or p.h + 6, s.tip) end
		local it = trayitem(intray(name))
		if not it then return end
		p:redraw()
		local bottom = opt.anchor:find("bottom")
		ui.tip(p, p.w, bottom and -36 or p.h + 6, it.tip ~= "" and it.tip:match("[^\n]*") or it.title)
	end
	function p.leave(name)
		if intray(name) then
			ui.tip()
			p:redraw()
		elseif state(under(name)) then
			ui.tip()
		end
	end
	function p.closed() if bars[name] == p then bars[name] = nil end end
	return p
end

function redraw()
	for _, p in pairs(bars) do p:redraw() end
end

function tick(every)
	if clock and clock.every <= every then return end
	if clock then cancel(clock.id) end
	clock = { every = every }
	clock.id = after((every - os.time() % every) * 1000, function()
		clock = nil
		redraw()
	end)
end

local function monitors()
	local there, scale = {}, {}
	local all = wm.read("scale")
	for name, k in all:gmatch("(%S+) (%S+)") do scale[name] = k end
	all = wm.read("outputs")
	for name in all:gmatch("(%S+)[^\n]*\n?") do
		if opt.output == "" or opt.output == name then there[name] = scale[name] or "1" end
	end
	for name, p in pairs(bars) do
		if there[name] ~= p.scale then p:close() end	-- another scale: a new one
	end
	for name in pairs(there) do
		if not bars[name] then
			bars[name] = newbar(name)
			bars[name].scale = there[name]
		end
	end
end

local function show(l)
	line = l
	redraw()
end

if opt.icons then
	widgets()
	wm.follow("tray/event", function(l)
		if not l then
			tray = {}	-- it starts anew
		elseif l:sub(1, 5) == "item " then
			local it = json(l:sub(6))
			local _, i = trayitem(it.id)
			tray[i or #tray + 1] = it
		else
			local _, i = trayitem(tonumber((l:match("^gone (%d+)$") or "")))
			if i then table.remove(tray, i) end
		end
		redraw()
	end)
end

wm.on(function(l)
	if l:sub(1, 7) == "output " then return monitors() end
	local level = modules and l:match("^tell level (%a+) ")	-- osd.lua is changing it
	if level then
		level = ({ volume = "vol", brightness = "light" })[level] or level
		for _, ms in ipairs{ 150, 700 } do after(ms, function() modules.look(level) end) end
	end
	if opt.tell ~= "" and l:sub(1, #opt.tell + 6) == "tell " .. opt.tell .. " " then
		l = l:sub(#opt.tell + 7)
		if l == "quit" then quit() end
		local m = l:match("^margin ([%d,-]+)$")
		if m then
			margin = numbers(m, 4)
			for _, p in pairs(bars) do p:set{ margin = margin } end
			return
		end
		show(l)
	end
end)
monitors()
if opt.tell ~= "" then
	wm.write("ctl", "do " .. opt.tell)
else
	lines(function(l) if l then show(l) else quit() end end)
end
