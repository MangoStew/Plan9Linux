-- p9wm's settings: ~/.config/p9wm/init.lua
--
-- p9wm made this file on its first start, as there was none, and won't touch
-- it again: it is yours. After a change: mod-shift-r, or p9msg reload; if there
-- is a mistake in it, the old settings stay and ~/.local/state/p9/p9wm.log says
-- where it is. To start over: p9wm -module init >~/.config/p9wm/init.lua
-- All that Lua can do here: doc/POLICY.org.

local warren = require "warren"

-- The key that goes with the others: "super", "alt" or "ctl".
local mod = "super"
warren.mod = mod


-- SETTINGS. What is said here is what they are anyway; to change one, take
-- away the "-- " before it.

-- warren.gap = 7		-- between windows, at the screen's edges, and round the bar
-- warren.edge = nil		-- another room at the edges and round the bar: this, and half of gap
-- warren.radius = 9		-- how round the corners of the windows and the bar are; 0: square
-- warren.layout = "dwindle"	-- or "master", "monocle", "float"
-- warren.split = 0.5		-- the first window's share
-- warren.follow = false	-- true: the window under the pointer is the current one
-- warren.font = "sans"		-- the bar's and the launcher's
-- warren.wallpaper = ":pines"	-- or a file: "/home/me/wall.jpg"; false: none
-- warren.term = nil		-- another terminal than kitty: "foot"

-- warren.colors.accent = "336b78"	-- where you are; and bg, raised, border, dim, fg, urgent
-- wm.style{ border = 2, shadow = false, blur = 0, anim = 0 }	-- less work for a slow machine


-- THE BAR. What is in it, and where: take away, move, or add. There are
--	workspaces	a click goes there
--	layout		a click: the next one
--	title		of the current window
--	clock
--	media		the song; a click: pause, button 3 or the wheel: another
--	cpu mem temp wired wifi bt light vol mic bat	those that the machine has;
--			the wheel is for light and vol, a click for vol, mic, wifi, bt
--	bell		notifications: a click lists them, button 3: do not disturb
--	quick		volume, networks, and so on, in one place
-- and a function that returns text: function() return "hello" end

warren.bar = {		-- or false: no bar
	left = { "workspaces", "layout", "title" },
	middle = { "clock" },
	right = { "media", "cpu", "mem", "temp", "wired", "wifi", "bt", "light", "vol", "mic", "bat", "bell", "quick" },
	height = 32,
}
warren.clock = "%d %b  %H:%M  %A"	-- 27 Dec  20:47  Sunday; %a: Sun, %m: 12, %I:%M %p: 08:47 PM
warren.tray = true			-- programs' icons, before the right part


-- AUTOSTART. Commands to run once, when p9wm starts; a reload doesn't run them
-- again. warren starts the bar, the wallpaper and notifications itself.

warren.autostart = {
	-- "kitty",
	-- "firefox",
	-- "syncthing --no-browser",
	-- "sh -c 'sleep 5; exec nextcloud --background'",	-- a shell, for more than a command
	-- function() wm.new(0, 0, 900, 700, "acme") end,	-- a Plan 9 program: its place, and size
}


-- KEYS. wm.bind("KEY", what to do). Modifiers: shift ctl alt super. Keys: a
-- character, or return tab space esc backspace delete up down left right home
-- end pgup pgdown f1 to f12, minus, print. To be rid of one, delete its line.

local function bind(key, fn) wm.bind(mod .. "-" .. key, fn) end

-- a program of yours
-- bind("b", function() wm.spawn("firefox") end)

-- programs
bind("return", warren.terminal)
bind("p", warren.launcher)
bind("s", warren.scratchpad)		-- a terminal that comes and goes
bind("shift-p", warren.powermenu)	-- lock, log out, suspend, restart, shut down

-- panels; the same key closes them
bind("a", warren.quick)			-- volume, brightness, networks, what plays
bind("n", warren.notes)			-- the notifications there were
bind("d", warren.calendar)
bind("v", warren.clipboard)		-- what was copied before
bind("i", function() warren.settings() end)
bind("shift-s", function() warren.shot() end)	-- a picture of the screen, or of a part
wm.bind("print", function() warren.shot() end)	-- "screen" or "window" in it: at once

-- the current window
bind("shift-c", warren.close)
bind("e", warren.full)			-- fullscreen
bind("shift-space", function() warren.togglefloating() end)
bind("shift-return", warren.zoom)	-- to the front

-- another window: the next, the one before, or that way; with shift, move it
bind("j", function() warren.focusnext(1) end)
bind("k", function() warren.focusnext(-1) end)
bind("shift-j", function() warren.shift(1) end)
bind("shift-k", function() warren.shift(-1) end)
for _, way in ipairs{ "left", "right", "up", "down" } do
	bind(way, function() warren.focusto(way) end)
	bind("shift-" .. way, function() warren.swapto(way) end)
end

-- all windows: alt-tab, and small pictures of them
if mod ~= "alt" then
	wm.bind("alt-tab", function() warren.switch(1) end)
	wm.bind("alt-shift-tab", function() warren.switch(-1) end)
end
bind("o", warren.overview)

-- workspaces 1 to 9; with shift, send the window there
for i = 1, 9 do
	bind(tostring(i), function() warren.view(i) end)
	bind("shift-" .. i, function() warren.send(i) end)
end
bind("tab", warren.viewlast)
bind("[", function() warren.cycle(-1) end)
bind("]", function() warren.cycle(1) end)

-- layouts
bind("space", warren.nextlayout)
bind("t", function() warren.setlayout("dwindle") end)
bind("w", function() warren.setlayout("master") end)
bind("m", function() warren.setlayout("monocle") end)
bind("f", function() warren.setlayout("float") end)
bind("h", function() warren.setsplit(-0.05) end)
bind("l", function() warren.setsplit(0.05) end)
bind("=", function() warren.setgap(4) end)
bind("minus", function() warren.setgap(-4) end)

-- monitors: the left, the right one; with shift, send the window
bind(",", function() warren.focusmon(-1) end)
bind(".", function() warren.focusmon(1) end)
bind("shift-,", function() warren.sendmon(-1) end)
bind("shift-.", function() warren.sendmon(1) end)

-- the mouse, on a window
bind("button1", function(b) warren.drag(b, wm.move) end)
bind("button2", function(b) warren.togglefloating(b.id) end)
bind("button3", function(b) warren.drag(b, wm.edge) end)

-- p9wm itself
bind("shift-r", wm.reload)
bind("shift-l", wm.lock)
bind("shift-q", wm.quit)

-- without mod: a laptop's own keys, and three fingers on its touchpad
wm.bind("volumeup", function() warren.level("volume", "up") end)
wm.bind("volumedown", function() warren.level("volume", "down") end)
wm.bind("mute", function() warren.level("volume", "mute") end)
wm.bind("micmute", function() warren.level("mic", "mute") end)
wm.bind("brightnessup", function() warren.level("brightness", "up") end)
wm.bind("brightnessdown", function() warren.level("brightness", "down") end)
wm.bind("play", function() warren.media("toggle") end)
wm.bind("next", function() warren.media("next") end)
wm.bind("prev", function() warren.media("previous") end)
wm.bind("swipe3-left", function() warren.viewby(1) end)
wm.bind("swipe3-right", function() warren.viewby(-1) end)


-- Last, as it reads what is above.
warren.start()
