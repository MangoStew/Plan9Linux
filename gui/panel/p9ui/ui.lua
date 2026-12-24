-- What a script of p9ui's can use. It is Lua 5.1, with its own libraries
-- (os, io, string...), and:
--
--	p = panel{ size = {W, H}, ... }		something on the screen
--	p = window{ title = "Name", ... }	an ordinary window: see below
--	quit()			end the script
--	after(ms, fn), every(ms, fn)	call fn later; cancel(what they returned)
--	spawn(command)		run it, without waiting
--	wm.read(file), wm.write(file, text)	p9wm's files: "status", "ctl"...
--	wm.on(fn)		fn(line) for each of p9wm's events
--	wm.follow(file, fn)	fn(line) for each that comes in a file such as
--				"notify/event"; fn() each time its server starts
--	lines(fn)		fn(line) for each of standard input's, and fn() at its end
--	json(text)		what it says, as a table
--	textwidth(words, { size, font })
--	theme			colours: bg fg dim border accent ink urgent, and font
--	arg			the script's arguments; theme.KEY=VALUE sets that
--
-- panel's settings, and p:set{...} later:
--	size = {W, H}		0: all there is
--	anchor = "top right"	the edges it is at; else the middle
--	margin = {TOP, RIGHT, BOTTOM, LEFT}, or one number
--	reserve = N		windows leave it that much; -1: it covers bars too
--	layer = "overlay"	or top, bottom, background; lock: shows only while it is locked
--	keyboard = true		it has the keys; "click": when clicked
--	output = "eDP-1"	the monitor
--	input = "none"		clicks go to what is below
--
-- Then these, of which you write those you need. After any of them
-- p:redraw() has it drawn again; p:close() ends it. p.w and p.h are its size, p.over
-- the click name that the pointer is on.
--	function p.draw(c)			see "canvas", below
--	function p.key(name)			"a", "return", "escape", "up", "ctrl-x"...
--	function p.click(name, x, y, button)	also press, release, drag
--	function p.enter(name), p.leave(name)
--	function p.wheel(name, way)		"up", "down"
--	function p.away()			a click elsewhere
--	function p.closed()
--
-- A window has the same functions, and
--	function p.focus(on)	it has the keys now, or hasn't
-- but not p.away. Its settings, and p:set{...} later:
--	title = "Name"
--	size = {W, H}		to float, this large; else it is tiled as others are
--	full = true		the whole monitor (p:set)
--	color = theme.bg	behind what you draw; false: nothing
-- When it is closed the script goes on without, and ends if that was all it
-- had. If it was the user who closed the last one, timers don't count.

local sys = ...

theme = {
	bg = "1b1916d8", fg = "e8e4d0", dim = "948a7b", border = "3d372f",
	accent = "336b78", ink = "e8e4d0", urgent = "d9705f", font = "sans",
}
do
	local rest = { [0] = arg[0] }
	for _, a in ipairs(arg) do
		local k, v = a:match("^theme%.(%w+)=(.*)$")
		if k then theme[k] = v else rest[#rest + 1] = a end
	end
	arg = rest
end

-- canvas: x and y are from the panel's corner. Each of these can have a table
-- of options last. All: color = "RRGGBB" or "RRGGBBAA"; click = NAME.
--	c:rect(x, y, w, h, { radius, border })	border: only the edge, so thick
--	c:circle(x, y, r, { border })
--	c:text(x, y, words, { size, font, align = "center" or "right", width })
--		y is its middle; it is cut to width
--	c:image(x, y, w, h, file, { cover = true, once = true })
--		once: it isn't kept for the next picture, which will be long in coming
--	c:line(x, y, x, y, { width })
--	c:path(d, { at = {x, y}, scale, width })	d: as in an SVG file
--	c:click(x, y, w, h, name)
local canvas = {}
canvas.__index = canvas

-- A misspelt option is an error, where the script has it.
local names = {}	-- of options: "a b" as { a = true, b = true }
local function known(what, t, has)
	if not t then return end
	local set = names[has]
	if not set then
		set = {}
		for k in has:gmatch("%S+") do set[k] = true end
		names[has] = set
	end
	for k in pairs(t) do
		if not set[k] then
			error(("%s has no %q (it has %s)"):format(what, tostring(k), has), 4)	-- 4: gopher-lua counts error too
		end
	end
end

-- line(kind, options, their names, which value is text, values...) is a
-- command. It is in Go: a picture has hundreds.
local line = sys.line
local rectopts, textopts = { "radius", "color", "border" }, { "color", "size", "font", "align", "width" }
local imageopts, lineopts, pathopts = { "cover", "once" }, { "color", "width" }, { "at", "scale", "color", "width" }

function canvas:rect(x, y, w, h, o)
	known("rect", o, "color radius border click")
	o = o or {}
	self[#self + 1] = line("rect", o, rectopts, 0, x, y, w, h)
	if o.click then self:click(x, y, w, h, o.click) end
end

function canvas:circle(x, y, r, o)
	known("circle", o, "color border click")
	local t = { radius = r }
	for k, v in pairs(o or {}) do t[k] = v end
	self:rect(x - r, y - r, 2 * r, 2 * r, t)
end

function canvas:text(x, y, s, o)
	known("text", o, "color size font align width click")
	o = o or {}
	self[#self + 1] = line("text",
		{ color = o.color or theme.fg, size = o.size, font = o.font or theme.font, align = o.align, width = o.width },
		textopts, 3, x, y, s)
	if o.click then
		local size, w = o.size or 14, o.width or 100
		local left = o.align == "center" and w / 2 or o.align == "right" and w or 0
		self:click(x - left, y - size, w, 2 * size, o.click)
	end
end

function canvas:image(x, y, w, h, file, o)
	known("image", o, "cover once click")
	o = o or {}
	self[#self + 1] = line("image", o, imageopts, 5, x, y, w, h, file)
	if o.click then self:click(x, y, w, h, o.click) end
end

function canvas:line(x0, y0, x1, y1, o)
	known("line", o, "color width")
	self[#self + 1] = line("line", o, lineopts, 0, x0, y0, x1, y1)
end

function canvas:path(d, o)
	known("path", o, "at scale color width")
	self[#self + 1] = line("path", o, pathopts, 1, d)
end

function canvas:click(x, y, w, h, name)
	self[#self + 1] = line("click", nil, nil, 5, x, y, w, h, name)
end

local panels = {}	-- by number
local methods = {}

local function settings(t)
	local l = {}
	local function add(k, v) l[#l + 1] = k .. " " .. tostring(v) end
	for _, k in ipairs{ "output", "layer", "anchor", "reserve", "input" } do
		if t[k] then add(k, t[k]) end
	end
	if t.size then add("size", table.concat(t.size, " ")) end
	if type(t.margin) == "number" then
		add("margin", (t.margin .. " "):rep(4))
	elseif t.margin then
		add("margin", table.concat(t.margin, " "))
	end
	if t.keyboard ~= nil then
		add("keyboard", t.keyboard == true and "exclusive" or t.keyboard or "none")
	end
	return table.concat(l, "\n")
end

local panelhas, windowhas = "size anchor margin reserve layer keyboard output input", "title size full color"

local function make(p, lines, kind)
	setmetatable(p, { __index = methods })
	p.id = sys.clone(lines, kind)
	panels[p.id] = p
	return p
end

function panel(t)
	assert(type(t) == "table" and t.size, "panel{ size = {W, H} }")
	known("panel", t, panelhas)
	if not t.layer then t.layer = "overlay" end
	return make({ w = t.size[1], h = t.size[2] }, settings(t), "clone")
end

local function winsettings(t)
	local l = {}
	if t.title then l[#l + 1] = "label " .. t.title:gsub("[\r\n]", " ") end
	if t.size then l[#l + 1] = "size " .. table.concat(t.size, " ") end
	if t.full ~= nil then l[#l + 1] = "full " .. (t.full and 1 or 0) end
	return table.concat(l, "\n")
end

function window(t)
	t = t or {}
	known("window", t, windowhas)
	t.title = t.title or arg[0]:match("([^/]*)$"):gsub("%.lua$", "")
	local color = t.color
	if color == nil then color = theme.bg end
	return make({ w = 0, h = 0, window = true, color = color }, winsettings(t), "window")
end

function methods:set(t)
	known(self.window and "window" or "panel", t, self.window and windowhas or panelhas)
	if self.window and t.color ~= nil then
		self.color = t.color
		self:redraw()
	end
	local l = (self.window and winsettings or settings)(t)
	if l == "" or not panels[self.id] then return end
	local file = "ui/" .. self.id .. "/ctl"
	local ok, err = pcall(sys.write, file, l)
	-- if it was closed just now, "gone" is on its way
	if not ok and pcall(sys.read, file) then error(err, 2) end
end
function methods:redraw() if self.sized then self.dirty = true end end
function methods:close()
	if not panels[self.id] then return end
	panels[self.id] = nil
	sys.close(self.id)
	if self.closed then self.closed() end
end

wm = { read = sys.read, write = sys.write }
local listeners = {}
function wm.on(fn)
	listeners[#listeners + 1] = fn
	if #listeners == 1 then sys.listen() end
end
local followers = {}
function wm.follow(file, fn)
	local new = not followers[file]
	followers[file] = followers[file] or {}
	table.insert(followers[file], fn)
	if new then sys.follow(file) end
end

local online
function lines(fn)
	online = fn
	sys.lines()
end

json = sys.json
function textwidth(s, o)
	o = o or {}
	return sys.width(tostring(s), o.size or 14, o.font or theme.font)
end

local timers, last = {}, 0
function after(ms, fn, again)
	last = last + 1
	local id = tostring(last)
	timers[id] = { fn = fn, again = again }
	sys.after(ms, id)
	return id
end
function every(ms, fn) return after(ms, fn, ms) end
function cancel(id) timers[id] = nil end

spawn = sys.spawn
function quit() os.exit(0) end

local function event(p, line)
	local what, rest = line:match("^(%S+) ?(.*)$")
	if what == "size" then
		local w, h = rest:match("(%S+) (%S+)")
		p.w, p.h, p.sized, p.dirty = tonumber(w), tonumber(h), true, true
	elseif what == "gone" then
		p:close()
	elseif what == "key" then
		if p.key then p.key(rest) end
	elseif what == "enter" or what == "leave" then
		p.over = what == "enter" and rest or nil
		if p[what] then p[what](rest) end
	elseif what == "wheel" then
		if p.wheel then p.wheel(rest:match("(%S+) (%S+)")) end
	elseif what == "focus" then
		p.focused = rest == "1"
		if p.focus then p.focus(p.focused) end
	elseif what == "away" then
		if p.away then p.away() end
	elseif p[what] then	-- click, press, release, drag
		local name, x, y, b = rest:match("(%S+) (%S+) (%S+) (%S+)")
		p[what](name, tonumber(x), tonumber(y), tonumber(b))
	end
end

-- p9ui calls this: ("draw"), ("timer", id), ("event", line), (panel, line).
return function(from, line)
	if from == "draw" then
		for id, p in pairs(panels) do
			if p.dirty then
				p.dirty = false
				local c = setmetatable({}, canvas)
				if p.window and p.color then c:rect(0, 0, p.w, p.h, { color = p.color }) end
				if p.draw then p.draw(c) end
				c[#c + 1] = ""
				sys.picture(id, table.concat(c, "\n"))
			end
		end
	elseif from == "timer" then
		local t = timers[line]
		if not t then return end
		if t.again then sys.after(t.again, line) else timers[line] = nil end
		t.fn()
	elseif from == "event" then
		for _, fn in ipairs(listeners) do fn(line) end
	elseif from == "line" then
		online(line)
	elseif from == "end" then
		online()
	elseif from == "begin" then
		for _, fn in ipairs(followers[line]) do fn() end
	elseif from:sub(1, 5) == "file " then
		for _, fn in ipairs(followers[from:sub(6)]) do fn(line) end
	else
		local p = panels[tonumber(from)]
		if p then event(p, line) end
	end
end
