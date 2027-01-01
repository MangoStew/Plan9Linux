-- What a script of p9ui's can use. It is Lua 5.1, with its own libraries
-- (os, io, string...), and:
--
--	p = panel{ size = {W, H}, ... }		something on the screen
--	p = window{ title = "Name", ... }	an ordinary window: see below
--	quit()			end the script
--	after(ms, fn), every(ms, fn)	call fn later; cancel(what they returned)
--	wm.shot(file, { window = ID, x, y, w, h, most = N })	a png of a window, or of the
--				screen, or of a part, in its pixels, made no larger than N.
--				Its width and height; or nil, and what is wrong
--	wm.icon(name, fn)	fn(file) soon, of an icon's picture as desktop files
--				name it; fn(nil): there is none
--	spawn(command)		run it, without waiting
--	wm.read(file), wm.write(file, text)	p9wm's files: "status", "ctl"...
--	wm.on(fn)		fn(line) for each of p9wm's events
--	wm.follow(file, fn)	fn(line) for each that comes in a file such as
--				"notify/event"; fn() each time its server starts
--	lines(fn)		fn(line) for each of standard input's, and fn() at its end
--	json(text)		what it says, as a table
--	textwidth(words, { size, font })
--	imagesize(file)		its width and height; or nil, and what is wrong with it
--	files(dir, { "*.png" }, hidden)	what is in dir, the folders first, each { name, dir,
--				size, time }, and of the files only such; or nil, and what is
--				wrong. hidden: also what begins with a dot
--	require "widgets"	buttons, text fields, lists, menus...: see gui/lua/widgets.lua
--	require "modules"	battery, Wi-Fi, volume...: see gui/lua/modules.lua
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
--	window = ID		it is that window's title bar, size = {0, H}: at its top,
--				inside the border, as wide, and it goes where that goes.
--				ID is p.id of a window here, or from p9wm's events
--
-- Then these, of which you write those you need. After any of them
-- p:redraw() has it drawn again; p:close() ends it. p.w and p.h are its size, p.over
-- the click name that the pointer is on.
--	function p.draw(c)			see "canvas", below
--	function p.key(name, mods)		"a", "return", "escape", "up", "ctrl-x"...
--	function p.click(name, x, y, button, mods)	also press, release, drag
--	function p.enter(name), p.leave(name)
--	function p.wheel(name, way, mods)	"up", "down"
--	function p.away()			a click elsewhere
--	function p.bad(file, message)		an image couldn't be drawn; the rest was
--	function p.closed()
-- mods has shift, ctrl, alt, super: true for those that are held.
--
-- In p.press or p.drag, of a window or a title bar:
--	p:movewindow(), p:sizewindow()	it goes with the pointer from now on. There
--					is no click then, and release is far outside
--	p:carry{ type = "files", data = "/a/b", label = "b" }
--		drag that to any other window or panel of p9ui's, and drop it. data
--		can be a list of strings. p:carry() calls it off. Here, at the end:
--	function p.dropped(id)		the window or panel it fell on, or 0
--		and there:
--	function p.dragover(name, x, y, type, mods)	it is above
--	function p.dragout()				it isn't any more, or was let go
--	function p.drop(name, x, y, type, data, mods)	data: a list, always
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
--		once: it isn't kept for the next picture, which will be long in coming.
--		true; or nil and a message, if it isn't an image: nothing is drawn
--	c:line(x, y, x, y, { width })
--	c:path(d, { at = {x, y}, scale, width })	d: as in an SVG file
--	c:click(x, y, w, h, name)
--	c:clip(x, y, w, h)	nothing is drawn, or clicked, outside this, nor outside
--		the clip before it, until c:unclip()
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

-- An image that was there once is taken to be there, until p.bad says no.
local images, badfor = {}, 1	-- s
function imagesize(file)
	images[file] = nil
	local w, h = sys.imagesize(file)
	if w then images[file] = true else images[file] = { h, os.time() } end
	return w, h
end

function canvas:image(x, y, w, h, file, o)
	known("image", o, "cover once click")
	o = o or {}
	file = tostring(file)
	local i = images[file]
	if not i or i ~= true and os.time() - i[2] > badfor then
		imagesize(file)
		i = images[file]
	end
	if i ~= true then return nil, i[1] end
	self[#self + 1] = line("image", o, imageopts, 5, x, y, w, h, file)
	if o.click then self:click(x, y, w, h, o.click) end
	return true
end

function canvas:clip(x, y, w, h)
	self.clips = (self.clips or 0) + 1
	self[#self + 1] = line("clip", nil, nil, 0, x, y, w, h)
end

function canvas:unclip()
	if (self.clips or 0) == 0 then error("unclip: there is no clip", 3) end
	self.clips = self.clips - 1
	self[#self + 1] = "unclip"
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
	for _, k in ipairs{ "output", "layer", "anchor", "reserve", "input", "window" } do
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

local panelhas, windowhas = "size anchor margin reserve layer keyboard output input window", "title size full color"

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
local function ctl(p, l) sys.write("ui/" .. p.id .. "/ctl", l) end
function methods:movewindow() ctl(self, "drag move") end
function methods:sizewindow() ctl(self, "drag size") end
function methods:carry(t)
	if not t then return ctl(self, "carry") end
	known("carry", t, "type data label")
	local d = type(t.data) == "table" and t.data or { t.data }
	assert(t.type and #d > 0, "carry{ type = NAME, data = TEXT }")
	local l = "carry " .. t.type
	for i = 0, #d do
		local s = tostring(i == 0 and (t.label or "") or d[i])
		if i > 0 and s:find("[\r\n]") then error("carry: a new line in data", 2) end
		l = l .. ' "' .. s:gsub("[\r\n]", " "):gsub('[\\"]', "\\%0") .. '"'
	end
	ctl(self, l)
end
function methods:redraw() if self.sized then self.dirty = true end end
function methods:close()
	if not panels[self.id] then return end
	panels[self.id] = nil
	sys.close(self.id)
	if self.closed then self.closed() end
end

wm = { read = sys.read, write = sys.write }
function wm.shot(file, t)
	t = t or {}
	known("shot", t, "window x y w h most")
	return sys.shot(file, t.window and "win/" .. t.window .. "/window" or "screen", t.x or 0, t.y or 0, t.w or 0, t.h or 0, t.most or 0)
end
local wanted = {}	-- icons on their way
function wm.icon(name, fn)
	if wanted[name] then return table.insert(wanted[name], fn) end
	wanted[name] = { fn }
	sys.icon(name)
end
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

spawn, files = sys.spawn, sys.files
function quit() os.exit(0) end

-- The words after an event are the modifiers held.
local function held(s)
	local t = {}
	for k in (s or ""):gmatch("%a+") do t[k] = true end
	return t
end

local function event(p, line)
	local what, rest = line:match("^(%S+) ?(.*)$")
	if what == "size" then
		local w, h = rest:match("(%S+) (%S+)")
		p.w, p.h, p.sized, p.dirty = tonumber(w), tonumber(h), true, true
	elseif what == "gone" then
		p:close()
	elseif what == "key" then
		if p.key then
			local k, m = rest:match("^(%S+) ?(.*)$")
			p.key(k, held(m))
		end
	elseif what == "bad" then
		local file, err = sys.words(rest)	-- "FILE" "MESSAGE"
		if file then images[file] = { err, os.time() } end
		if p.bad then p.bad(file, err) else io.stderr:write("p9ui: ", tostring(file), ": ", err, "\n") end
	elseif what == "dragout" then
		if p.dragout then p.dragout() end
	elseif what == "dropped" then
		if p.dropped then p.dropped(tonumber(rest)) end
	elseif what == "dragover" then
		if p.dragover then
			local name, x, y, kind, m = rest:match("(%S+) (%S+) (%S+) (%S+) ?(.*)")
			p.dragover(name, tonumber(x), tonumber(y), kind, held(m))
		end
	elseif what == "drop" then
		if p.drop then
			local name, x, y, kind, m, d = rest:match('(%S+) (%S+) (%S+) (%S+) ([^"]*)(.*)')
			p.drop(name, tonumber(x), tonumber(y), kind, { sys.words(d) }, held(m))
		elseif p.dragout then
			p.dragout()
		end
	elseif what == "enter" or what == "leave" then
		p.over = what == "enter" and rest or nil
		if p[what] then p[what](rest) end
	elseif what == "wheel" then
		if p.wheel then
			local name, way, m = rest:match("(%S+) (%S+) ?(.*)")
			p.wheel(name, way, held(m))
		end
	elseif what == "focus" then
		p.focused = rest == "1"
		if p.focus then p.focus(p.focused) end
	elseif what == "away" then
		if p.away then p.away() end
	elseif p[what] then	-- click, press, release, drag
		local name, x, y, b, m = rest:match("(%S+) (%S+) (%S+) (%S+) ?(.*)")
		p[what](name, tonumber(x), tonumber(y), tonumber(b), held(m))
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
	elseif from == "icon" then
		local name, file = line:match("^([^\n]*)\n(.*)$")
		local fns = wanted[name]
		wanted[name] = nil
		for _, fn in ipairs(fns or {}) do fn(file ~= "" and file or nil) end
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
