-- The lock screen's looks: p9ui :lock, which warren starts. It is there all the
-- time; its panels, of the layer "lock", show only while the screen is locked.
--
-- It only draws. p9wm (gui/p9wm/lock.go) has the keys and the password, and says
-- in /wm/lockstate what there is to show: open, typing N, checking, wrong,
-- broken. Without this script p9wm shows a plain lock screen of its own.
--
-- For another, copy this one, and in init.lua: warren.lock = "/home/me/lock.lua"

local name = os.getenv("USER") or os.getenv("LOGNAME") or ""
local full = name
local f = io.open("/etc/passwd")
if f then
	for l in f:lines() do
		local n, gecos = l:match("^([^:]*):[^:]*:[^:]*:[^:]*:([^:,]*)")
		if n == name and gecos ~= "" then full = gecos end
	end
	f:close()
end
local initial = (full:match("^[%z\1-\127\194-\244][\128-\191]*") or "?"):upper()

local state, typed = "open", 0
local screens = {}	-- by monitor: { field, clock }

-- The name, and below it a pill: the initial, then dots or words.
local W, H, pill = 340, 92, 52
local function drawfield(c)
	local bad = state == "wrong" or state == "broken"
	local y, mid = H - pill, H - pill / 2
	c:text(W / 2, 16, full, { align = "center", size = 17, width = W })
	c:rect(0, y, W, pill, { radius = pill / 2, color = theme.bg })
	c:rect(0, y, W, pill, { radius = pill / 2, color = bad and theme.urgent or typed > 0 and theme.accent or theme.border, border = 2 })
	c:circle(pill / 2, mid, 18, { color = bad and theme.urgent or theme.accent })
	c:text(pill / 2, mid, initial, { align = "center", size = 17, color = theme.ink })
	if typed > 0 then
		local n = math.min(typed, 18)
		for i = 1, n do c:circle(W / 2 + (i - (n + 1) / 2) * 13, mid, 4, { color = theme.fg }) end
		return
	end
	local words = state == "checking" and "Just a moment" or state == "wrong" and "Wrong password. Try again"
		or state == "broken" and "Can't check passwords: see the log" or "Password"
	c:text(W / 2, mid, words, { align = "center", color = bad and theme.urgent or theme.dim, width = W - 2 * pill })
end

local function drawclock(c)
	c:text(350, 80, os.date("%H:%M"), { align = "center", size = 128 })
	c:text(350, 172, os.date("%A, ") .. tonumber(os.date("%d")) .. os.date(" %B"), { align = "center", size = 22 })
end

-- One of each on every monitor. Those of one that is unplugged wait for it.
local function monitors()
	local all = wm.read("outputs")
	for l in all:gmatch("[^\n]+") do
		local out = l:match("^%S+")
		if not screens[out] then
			local field = panel{ size = { W, H }, anchor = "bottom", margin = { 0, 0, 72, 0 }, reserve = -1, layer = "lock", output = out }
			local clock = panel{ size = { 700, 200 }, anchor = "top", margin = { 64, 0, 0, 0 }, reserve = -1, layer = "lock", output = out }
			field.draw, clock.draw = drawfield, drawclock
			screens[out] = { field = field, clock = clock }
		end
	end
end
monitors()

local function redraw(what)
	for _, s in pairs(screens) do s[what]:redraw() end
end

wm.follow("lockstate", function(l)
	if not l then return end
	local was = state
	state = l:match("^%S+")
	local n = l:match("^typing (%d+)")
	typed = tonumber(n or 0)
	redraw("field")
	if was == "open" then redraw("clock") end	-- the machine may have slept
end)

local function tick()
	redraw("clock")
	after((60 - os.time() % 60) * 1000 + 50, tick)
end
after((60 - os.time() % 60) * 1000 + 50, tick)

wm.on(function(l)
	if l == "tell lock quit" then quit() end	-- another takes over
	if l:match("^output ") then monitors() end
end)
