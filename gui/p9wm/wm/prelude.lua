-- p9wm prelude: the wm.* helpers every policy uses. Built into p9wm and
-- run before init.lua. MIT licence, as the rest of p9wm.
--
-- From C: wm.req, wm.menu, wm.sweep, wm.pick, wm.move, wm.edge, wm.log.
-- The core calls wm._button, wm._key, wm._place and wm._event below.

local wm = wm
local C = { menu = wm.menu, sweep = wm.sweep, pick = wm.pick }

wm.B1, wm.B2, wm.B3 = 1, 2, 4
wm.SHIFT, wm.CTL, wm.ALT, wm.SUPER = 1, 2, 4, 8

local function words(s)
	local t = {}
	for w in s:gmatch("%S+") do t[#t+1] = w end
	return t
end

-- requests

function wm.ctl(s) return wm.req("ctl " .. s) end
function wm.wctl(id, s) return wm.req("wctl " .. id .. " " .. s) end

-- Screen rectangle and the current window's id (0: none).
function wm.screen()
	local f = words(assert(wm.req("info")))
	return tonumber(f[1]), tonumber(f[2]), tonumber(f[3]), tonumber(f[4]), tonumber(f[5])
end

-- The monitors: {name, x0, y0, x1, y1, current, use}; current has the
-- pointer; use = {x0, y0, x1, y1} is what bars leave for windows.
function wm.outputs()
	local t = {}
	for line in assert(wm.req("outputs")):gmatch("[^\n]+") do
		local f = words(line)
		t[#t+1] = { name = f[1], x0 = tonumber(f[2]), y0 = tonumber(f[3]),
			x1 = tonumber(f[4]), y1 = tonumber(f[5]), current = f[6] == "1" }
	end
	local i = 0
	for line in assert(wm.req("usable")):gmatch("[^\n]+") do
		local f = words(line)
		i = i + 1
		t[i].use = { x0 = tonumber(f[1]), y0 = tonumber(f[2]), x1 = tonumber(f[3]), y1 = tonumber(f[4]) }
	end
	return t
end

-- Where monitors go: wm.arrange{ ["DP-1"] = {0, 0}, ["eDP-1"] = {1920, 300} }.
-- It holds for those plugged in later too; others go to the right.
function wm.arrange(t)
	local s = "arrange"
	for name, p in pairs(t) do s = s .. string.format(" %s %d %d", name, p[1], p[2]) end
	return wm.req(s)
end

-- How large things are on a monitor: wm.scale{ ["eDP-1"] = 1.5 }. Sizes and
-- places stay pixels; programs draw larger.
function wm.scale(t)
	local s = "scale"
	for name, k in pairs(t) do s = s .. string.format(" %s %.4f", name, k) end
	return wm.req(s)
end

-- Mice and touchpads: wm.input{ touchpad = { natural = true, tap = false,
-- speed = 0.3 }, mouse = { speed = -0.2 } }; see doc/POLICY.org.
function wm.input(t)
	local s = "input"
	for kind, set in pairs(t) do
		for k, v in pairs(set) do
			if type(v) == "boolean" then v = v and 1 or 0 end
			s = s .. string.format(" %s %s %s", kind, k, v)
		end
	end
	local ok, err = wm.req(s)
	if not ok then wm.log(tostring(err)) end
	return ok, err
end

function wm.unfocus() return wm.ctl("unfocus") end

function wm.current()
	return select(5, wm.screen())
end

-- All windows, bottom to top: {id, x0, y0, x1, y1, current, hidden, label}.
function wm.windows()
	local t = {}
	for line in assert(wm.req("wins")):gmatch("[^\n]+") do
		local id, x0, y0, x1, y1, c, h, label =
			line:match("^(%d+) (%-?%d+) (%-?%d+) (%-?%d+) (%-?%d+) (%d) (%d) ?(.*)$")
		if id then
			t[#t+1] = { id = tonumber(id), x0 = tonumber(x0), y0 = tonumber(y0),
				x1 = tonumber(x1), y1 = tonumber(y1), current = c == "1",
				hidden = h == "1", label = label }
		end
	end
	return t
end

function wm.window(id)
	for _, w in ipairs(wm.windows()) do
		if w.id == id then return w end
	end
end

-- A new empty window; run cmd in it (nil: the terminal, false: nothing).
function wm.new(x0, y0, x1, y1, cmd)
	local r, err
	if x0 then
		r, err = wm.req(string.format("new %d %d %d %d", x0, y0, x1, y1))
	else
		r, err = wm.req("new")
	end
	if not r then return nil, err end
	local id = tonumber(r)
	if cmd ~= false then wm.exec(id, cmd) end
	return id
end

-- Run a program that opens its own window: a Wayland one (p9wm -wl).
function wm.spawn(cmd) return wm.req("spawn " .. cmd) end
wm.wayland = os.getenv("P9WM_WL") ~= nil

function wm.exec(id, cmd) return wm.req("exec " .. id .. " " .. (cmd or "")) end
-- where: true: it stays where it is, perhaps under others.
function wm.focus(id, where) return wm.wctl(id, where and "focus" or "current") end
function wm.raise(id) return wm.wctl(id, "top") end
function wm.lower(id) return wm.wctl(id, "bottom") end
function wm.hide(id) return wm.wctl(id, "hide") end
function wm.unhide(id) return wm.wctl(id, "unhide") end
function wm.delete(id) return wm.wctl(id, "delete") end
function wm.moveto(id, x, y) return wm.wctl(id, string.format("move %d %d", x, y)) end
function wm.resize(id, x0, y0, x1, y1)
	return wm.wctl(id, string.format("resize %d %d %d %d", x0, y0, x1, y1))
end
-- Fullscreen, or not; on nil: the other. The event "full" id on follows.
function wm.full(id, on)
	return wm.wctl(id, "full" .. (on == nil and "" or on and " 1" or " 0"))
end
-- Leave n pixels at the top of a window, inside its border, for a title bar;
-- 0: none. panel{ window = id } of p9ui draws it.
function wm.title(id, n) return wm.req(string.format("title %d %d", id, n)) end

-- A border of its own: wm.look(id, { border = 1, active = "ff0000", inactive =
-- {"ffcb00", "ff7a00"} }); false: wm.style's again.
function wm.look(id, t)
	for k, v in pairs(t) do
		if type(v) == "table" then v = table.concat(v, " ") end
		local ok, err = wm.req(string.format("look %d %s %s", id, k, v or "-"))
		if not ok then return nil, err end
	end
	return ""
end

function wm.reload() return wm.ctl("reload") end
function wm.quit() return wm.ctl("quit") end
function wm.lock() return wm.ctl("lock") end	-- only a password unlocks

-- The look: wm.style{ border = 2, active = {"ffcb00", "ff7a00"}, radius = 10,
-- blur = 3, ... }; see doc/POLICY.org. What isn't named stays as it is.
local styled, now = {}, {}
function wm.style(t)
	for k, v in pairs(t) do
		styled[k] = true
		if type(v) == "table" then v = table.concat(v, " ") end
		if type(v) == "boolean" then v = v and 1 or 0 end
		local ok, err = wm.req("style " .. k .. " " .. v)
		if ok then now[k] = v else wm.log("style " .. k .. ": " .. tostring(err)) end
	end
end

-- What it was last told of k, as text or a number; nil: nothing.
function wm.styled(k) return now[k] end

-- A window manager's own look: only what wm.style hasn't been told.
function wm.defaultstyle(t)
	local new = {}
	for k, v in pairs(t) do
		if not styled[k] then new[k] = v end
	end
	wm.style(new)
	for k in pairs(new) do styled[k] = nil end	-- so that it can change them again
end

-- Windows hidden and shown after this slide by dx, dy; 0, 0: they fade.
function wm.slide(dx, dy) return wm.req(string.format("slide %d %d", dx, dy)) end

-- Tell bars something, on one line: /wm/status, and the event "status TEXT".
function wm.status(s) return wm.req("setstatus " .. (s:gsub("\n", " "))) end

-- An event "tell TEXT" for programs that read /wm/event, such as a shell.
function wm.tell(s) return wm.req("tell " .. (s:gsub("\n", " "))) end

-- gestures: results as numbers, nil when cancelled

function wm.menu(items, fn)
	return C.menu(items, function(s) fn(s and tonumber(s)) end)
end

function wm.sweep(fn, box)
	return C.sweep(function(s)
		if not s then return fn(nil) end
		local f = words(s)
		fn(tonumber(f[1]), tonumber(f[2]), tonumber(f[3]), tonumber(f[4]))
	end, box)
end

function wm.pick(fn, onpress)
	return C.pick(function(s) fn(s and tonumber(s)) end, onpress)
end

-- events: wm.on("new", function(id) ... end); "*" gets (name, args...)

local handlers = {}

function wm.on(name, fn)
	handlers[name] = handlers[name] or {}
	table.insert(handlers[name], fn)
end

local function run(name, ...)
	for _, fn in ipairs(handlers[name] or {}) do
		local ok, err = pcall(fn, ...)
		if not ok then wm.log("on " .. name .. ": " .. tostring(err)) end
	end
end

function wm._event(line)
	local name, rest = line:match("^(%S+) ?(.*)$")
	local args
	if name == "label" then
		local id, label = rest:match("^(%d+) ?(.*)$")
		args = { tonumber(id), label }
	elseif name == "do" then	-- echo do TEXT >/wm/ctl: wm.on("do", fn(text))
		args = { rest }
	elseif name == "output" then
		args = words(rest)
	else
		args = {}
		for i, w in ipairs(words(rest)) do args[i] = tonumber(w) or w end
	end
	run(name, table.unpack(args))
	run("*", name, table.unpack(args))
end

-- timers: wm.after(ms, fn), wm.every(ms, fn); wm.cancel(what they returned)

local timers, lasttimer = {}, 0

function wm.after(ms, fn, again)
	assert(type(ms) == "number" and type(fn) == "function", "want milliseconds and a function")
	ms = math.max(1, math.ceil(ms))
	lasttimer = lasttimer + 1
	timers[lasttimer] = { at = wm.msec() + ms, fn = fn, again = again and ms }
	wm._wake(ms)
	return lasttimer
end
function wm.every(ms, fn) return wm.after(ms, fn, true) end
function wm.cancel(id) if id then timers[id] = nil end end

function wm._tick()
	local now, due, nxt = wm.msec(), {}, nil
	for id, t in pairs(timers) do
		if t.at <= now then due[#due+1] = id end
	end
	table.sort(due, function(a, b)
		local x, y = timers[a].at, timers[b].at
		if x ~= y then return x < y end
		return a < b
	end)
	for _, id in ipairs(due) do
		local t = timers[id]
		if t then	-- one before it may have cancelled it
			if t.again then t.at = now + t.again else timers[id] = nil end
			local ok, err = pcall(t.fn)
			if not ok then wm.log("timer: " .. tostring(err)) end
		end
	end
	for _, t in pairs(timers) do nxt = math.min(nxt or t.at, t.at) end
	if nxt then wm._wake(nxt - wm.msec()) end
end

-- buttons: wm.onbutton(fn); fn{id=, where="window"|"title"|"border"|"background",
-- buttons=, mods=, x=, y=} returns true when it handled the press.
-- Unhandled presses focus the window, or go to its program if it is
-- current. A binding (wm.bind "super-button1") is tried first.

local buttonfn

function wm.onbutton(fn) buttonfn = fn end

local bindings = {}	-- "mods:rune" -> fn
local buttonbindings = {}	-- "mods:button bit" -> fn

function wm._button(id, where, buttons, mods, x, y)
	local b = { id = id, where = where, buttons = buttons, mods = mods, x = x, y = y }
	local fn = buttonbindings[mods .. ":" .. buttons]
	if fn then
		local ok, r = pcall(fn, b)
		if not ok then wm.log("button: " .. tostring(r)) end
		if not ok or r ~= false then return true end
	end
	if not buttonfn then return false end
	return buttonfn(b) and true or false
end

-- keys and buttons: wm.bind("super-shift-j", fn), wm.bind("super-button1",
-- fn); modifiers shift ctl alt super. A button's fn gets the table above;
-- it returns false to pass the press on.

local modbits = { shift = wm.SHIFT, ctl = wm.CTL, ctrl = wm.CTL, alt = wm.ALT, super = wm.SUPER }
local keynames = {
	["return"] = 10, enter = 10, tab = 9, space = 32, esc = 27, escape = 27,
	backspace = 8, delete = 127, minus = 45, equal = 61,
	up = 0xF00E, down = 0x80, left = 0xF011, right = 0xF012,
	home = 0xF00D, ["end"] = 0xF018, pgup = 0xF00F, pgdown = 0xF013,
	volumeup = 0xF024, volumedown = 0xF023, mute = 0xF025, micmute = 0xF028,
	brightnessup = 0xF027, brightnessdown = 0xF026,
	play = 0xF022, next = 0xF021, prev = 0xF020, print = 0xF010,
}
for i = 1, 12 do keynames["f" .. i] = 0xF000 + i end

local buttonnames = { button1 = wm.B1, button2 = wm.B2, button3 = wm.B3 }

-- "swipe3-left", "super-swipe4-up": fingers on a touchpad
local swipebindings = {}	-- "mods:fingers:way" -> fn

local function swipespec(spec)
	local pre, n, way = spec:lower():match("^(.-)swipe(%d)%-(%a+)$")
	if not n then return end
	assert(tonumber(n) >= 3 and tonumber(n) <= 5 and ({ left = 1, right = 1, up = 1, down = 1 })[way], "bad swipe " .. spec)
	local mods = 0
	for m in pre:gmatch("[^-]+") do mods = mods | assert(modbits[m], "bad modifier " .. m) end
	return mods .. ":" .. n .. ":" .. way
end

function wm._swipe(fingers, way, mods)
	local fn = swipebindings[mods .. ":" .. fingers .. ":" .. way]
	if not fn then return false end
	local ok, err = pcall(fn)
	if not ok then wm.log("swipe: " .. tostring(err)) end
	return true
end

local function keyspec(spec)
	local mods, key = 0, nil
	for part in spec:gmatch("[^-]+") do
		local p = part:lower()
		if key then mods = mods | assert(modbits[key:lower()], "bad modifier " .. key) end
		key = part
	end
	assert(key, "empty key " .. spec)
	local b = buttonnames[key:lower()]
	if b then return mods, b, true end
	local r = keynames[key:lower()] or (utf8.len(key) == 1 and utf8.codepoint(key:lower()))
	assert(r, "bad key " .. spec)
	return mods, r
end

function wm.bind(spec, fn)
	local swipe = swipespec(spec)
	if swipe then swipebindings[swipe] = fn return end
	local mods, r, isbutton = keyspec(spec)
	local t = isbutton and buttonbindings or bindings
	t[mods .. ":" .. r] = fn
end

local function lower(r)
	if r >= 65 and r <= 90 then return r + 32 end
	return r
end

function wm._key(rune, base, mods)
	local fn = bindings[mods .. ":" .. lower(base)]
	if not fn then return false end
	local ok, err = pcall(fn)
	if not ok then wm.log("key: " .. tostring(err)) end
	return true
end

-- placement: wm.onplace(fn); fn(dx, dy) returns x0, y0, x1, y1 or nil

local placefn

function wm.onplace(fn) placefn = fn end

function wm._place(dx, dy)
	if not placefn then return nil end
	return placefn(dx, dy)
end
