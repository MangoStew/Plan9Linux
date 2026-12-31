-- The settings, in a window: p9ui :settings [TAB]. Colours, wallpaper, monitors,
-- mouse and touchpad, and when the screen locks and goes off.
--
-- What is changed here holds at once, and is kept in ~/.config/p9wm/settings
-- and ~/.config/p9wm/session, which win over init.lua.

local ui = require "widgets"

local conf = os.getenv("XDG_CONFIG_HOME") or ""
conf = (conf ~= "" and conf or (os.getenv("HOME") or "") .. "/.config") .. "/p9wm/"
local function quoted(s) return "'" .. s:gsub("'", "'\\''") .. "'" end

local problem
local function try(fn, ...)
	local ok, e = pcall(fn, ...)
	problem = not ok and tostring(e):gsub("^.-: ", "", 1) or nil
	return ok
end
local function keep(name, text)
	os.execute("mkdir -p " .. quoted((conf .. name):match("^(.*)/")))
	local f, e = io.open(conf .. name, "w")
	if not f then problem = e return end
	f:write(text)
	f:close()
end
local function read(file)
	local ok, s = pcall(wm.read, file)
	return ok and s or ""
end

-- ---- colours ----

local names = { { "accent", "Where you are" }, { "bg", "Background" }, { "raised", "Menus" }, { "border", "Borders" },
	{ "fg", "Text" }, { "dim", "Faint text" }, { "urgent", "Urgent" } }
local given = { accent = "336b78", bg = "1b1916", raised = "292520", border = "3d372f", fg = "e8e4d0", dim = "948a7b", urgent = "d9705f" }
local accents = { "336b78", "5891d5", "6a5acd", "a05a8c", "c0504d", "c77b30", "8a8a3a", "4f8f5b", "5f6b73" }
local colours, entries = {}, {}
local win
local function loadcolours()
	local s = read("settings/colors")
	for _, n in ipairs(names) do
		colours[n[1]] = s:match("%f[%w_]" .. n[1] .. "=#?(%x%x%x%x%x%x)") or given[n[1]]
		entries[n[1]] = ui.entry(colours[n[1]])
	end
end
local function colour(k, v)
	v = v:gsub("^#", "")
	if not v:match("^%x%x%x%x%x%x$") then problem = "A colour is six digits, 0 to 9 and a to f" return end
	if try(wm.write, "settings/colors", k .. "=" .. v) then
		colours[k] = v
		ui.setentry(entries[k], v)
		if k == "accent" then theme.accent = v end
	end
end

local function drawlook(u, y)
	u:text(20, y + 16, "Colour", { bold = true })
	for i, a in ipairs(accents) do
		local x = 116 + (i - 1) * 40
		local over = u:at(x - 14, y + 2, 28, 28, { click = function() colour("accent", a) end })
		u.c:circle(x, y + 16, 12, { color = a })
		if a == colours.accent or over then u.c:circle(x, y + 16, 15, { color = theme.fg, border = 1.5 }) end
	end
	y = y + 48
	for i, n in ipairs(names) do
		local x, ry = 20 + ((i - 1) % 2) * 260, y + math.floor((i - 1) / 2) * 36
		u:text(x, ry + 14, n[2])
		u.c:rect(x + 104, ry + 2, 24, 24, { radius = 5, color = colours[n[1]] })
		u.c:rect(x + 104, ry + 2, 24, 24, { radius = 5, color = theme.fg .. "60", border = 1 })
		u:entry(x + 134, ry, 92, 28, entries[n[1]], { focus = false, enter = function(t) colour(n[1], t) end })
	end
	y = y + 4 * 36 + 4
	u:button(20, y, 150, 28, "As they were", function()
		if try(wm.write, "settings/colors", "reset") then after(300, function() loadcolours() win:redraw() end) end
	end)
end

-- ---- wallpaper ----

local paper = ui.entry("")
local pics, dirs = nil, nil
local function loadpaper()
	ui.setentry(paper, (read("settings/wallpaper"):match("[^\n]*") or ""))
	local home = os.getenv("HOME") or ""
	local f = io.popen("find -L " .. quoted(home .. "/Pictures") .. " " .. quoted(home .. "/.local/share/backgrounds") .. " " .. quoted(home .. "/Wallpapers")
		.. " /run/current-system/profile/share/backgrounds /usr/share/backgrounds -maxdepth 3 -name Screenshots -prune -o -type f"
		.. " \\( -iname '*.png' -o -iname '*.jpg' -o -iname '*.jpeg' \\) -print 2>/dev/null | head -60")
	pics = {}
	for l in (f:read("*a") or ""):gmatch("[^\n]+") do pics[#pics + 1] = l end
	f:close()
end
local list = {}
local function wallpaper(f)
	if f == "" then f = "reset" end
	if try(wm.write, "settings/wallpaper", f) then ui.setentry(paper, f == "reset" and "" or f) end
end
local function drawpaper(u, y)
	if not pics then loadpaper() end
	u:text(20, y + 14, "File", { bold = true })
	u:entry(70, y, u.w - 90, 28, paper, { hint = "a png, jpeg or gif", enter = wallpaper })
	y = y + 40
	u:rows(20, y, u.w - 40, u.h - y - 100, list, { n = #pics, row = 26, pick = function(i) wallpaper(pics[i]) end,
		draw = function(i, x, ry, w, h, chosen)
			u:text(x + 8, ry + h / 2, pics[i]:match("[^/]*$"), { width = w - 130, color = chosen and theme.ink or nil })
			u:text(x + w - 8, ry + h / 2, pics[i]:match("([^/]*)/[^/]*$") or "", { align = "right", width = 110, size = 11, color = chosen and theme.ink or theme.dim })
		end })
	if #pics == 0 then u:text(u.w / 2, y + 40, "There are none in Pictures, Wallpapers or backgrounds", { align = "center", color = theme.dim }) end
	u:button(20, u.h - 84, 150, 28, "As it was", function() wallpaper("") end)
end

-- ---- monitors ----

local function monitors()
	local t, scale = {}, {}
	local all = read("scale")
	for n, k in all:gmatch("(%S+) (%S+)") do scale[n] = tonumber(k) or 1 end
	all = read("outputs")
	for n, x0, y0, x1, y1 in all:gmatch("(%S+) (%S+) (%S+) (%S+) (%S+)[^\n]*") do
		t[#t + 1] = { name = n, x = tonumber(x0), y = tonumber(y0), w = x1 - x0, h = y1 - y0, scale = scale[n] or 1 }
	end
	table.sort(t, function(a, b) return a.x < b.x end)
	return t
end
local function saved(name)	-- "NAME VALUE..." lines
	local t, f = {}, io.open(conf .. "settings/" .. name)
	if f then
		local s = f:read("*a") or ""
		for k, v in s:gmatch("(%S+) ([^\n]+)") do t[k] = v end
		f:close()
	end
	return t
end
local function save(name, t)
	local s = {}
	for k, v in pairs(t) do s[#s + 1] = k .. " " .. v .. "\n" end
	table.sort(s)
	keep("settings/" .. name, table.concat(s))
end
local function setscale(m, k)
	k = math.floor(k * 20 + 0.5) / 20
	if try(wm.write, "scale", m.name .. " " .. k) then
		local t = saved("scale")
		t[m.name] = k
		save("scale", t)
	end
end
local function order(ms, i, d)	-- side by side, i in the place of the one beside it
	ms[i], ms[i + d] = ms[i + d], ms[i]
	local x, s, t = 0, "arrange", saved("arrange")
	for _, m in ipairs(ms) do
		s = s .. (" %s %d 0"):format(m.name, x)
		t[m.name] = x .. " 0"
		x = x + m.w
	end
	if try(wm.write, "ctl", "do " .. s) then save("arrange", t) end
end
local function drawmonitors(u, y)
	local ms = monitors()
	for i, m in ipairs(ms) do
		u.c:rect(20, y, u.w - 40, 70, { radius = 8, color = theme.border .. "80" })
		u:text(34, y + 20, m.name, { bold = true })
		u:text(34, y + 46, ("%d × %d, at %d %d"):format(m.w, m.h, m.x, m.y), { color = theme.dim })
		u:text(u.w - 280, y + 35, "Size of things")
		u:spin(u.w - 186, y + 21, 100, 28, m.scale * 100, 50, 300, 25, function(v) setscale(m, v / 100) end, "%g%%")
		u:button(u.w - 80, y + 21, 24, 28, "<", function() order(ms, i, -1) end, { off = i == 1 })
		u:button(u.w - 54, y + 21, 24, 28, ">", function() order(ms, i, 1) end, { off = i == #ms })
		y = y + 80
	end
end

-- ---- mouse and touchpad ----

local input = {}
local function loadinput()
	input = {}
	local s = read("input")
	for kind, k, v in s:gmatch("(%a+) (%a+) (%S+)") do input[kind .. " " .. k] = tonumber(v) end
end
local function setinput(k, v)
	if type(v) == "boolean" then v = v and 1 or 0 end
	if try(wm.write, "input", k .. " " .. v) then
		input[k] = tonumber(v)
		local t, f = {}, io.open(conf .. "settings/input")
		if f then
			local s = f:read("*a") or ""
			for a, b in s:gmatch("(%a+ %a+) (%S+)") do t[a] = b end
			f:close()
		end
		t[k] = v
		save("input", t)
	end
end
local function drawinput(u, y)
	for _, kind in ipairs{ "touchpad", "mouse" } do
		u:text(20, y + 14, kind == "mouse" and "Mouse" or "Touchpad", { bold = true, size = 14 })
		y = y + 30
		u:check(20, y + 12, "Scrolling moves the page, not the view", input[kind .. " natural"] == 1, function(v) setinput(kind .. " natural", v) end)
		y = y + 28
		if kind == "touchpad" then
			u:check(20, y + 12, "A tap is a click", input["touchpad tap"] == 1, function(v) setinput("touchpad tap", v) end)
			y = y + 28
		end
		for _, r in ipairs{ { "speed", "Speed of the pointer", -1, 1 }, { "scroll", "Speed of scrolling", 0.2, 3 } } do
			local k = kind .. " " .. r[1]
			if input[k] then
				u:text(20, y + 14, r[2])
				u:slider(180, y + 14, 220, (input[k] - r[3]) / (r[4] - r[3]), function(v, last)
					input[k] = r[3] + v * (r[4] - r[3])
					if last then setinput(k, ("%.2f"):format(input[k])) end
				end)
				u:text(412, y + 14, ("%.2f"):format(input[k]), { color = theme.dim })
				y = y + 30
			end
		end
		y = y + 14
	end
end

-- ---- when nobody is there ----

local power
local function loadpower()
	power = nil
	local s = read("session/power")
	if s == "" then return end
	power = { battery = s:find("suspend %S+ battery") ~= nil }
	for k, v in s:gmatch("(%a+) (%S+)") do power[k] = power[k] or tonumber(v) end
end
local function setpower(k, v)
	power[k] = v
	local words = k == "suspend" and power.suspend .. (power.battery and " battery" or "") or tostring(v)
	if try(wm.write, "session/ctl", k .. " " .. words) then keep("session/" .. k, words .. "\n") end
end
local choices = { { 0, "Never" } }
for _, m in ipairs{ 1, 2, 3, 5, 10, 11, 15, 20, 30, 45, 60, 120 } do
	choices[#choices + 1] = { m, m == 1 and "1 minute" or m .. " minutes" }
end
local function drawpower(u, y)
	if not power then return u:text(20, y + 14, "p9session isn't running here: nothing locks", { color = theme.dim }) end
	for _, r in ipairs{ { "idle", "Lock the screen after" }, { "off", "Turn it off after" }, { "suspend", "Suspend after" } } do
		u:text(20, y + 14, r[2])
		local items, there = {}, false
		for _, c in ipairs(choices) do items[#items + 1] = c there = there or c[1] == power[r[1]] end
		if not there then items[#items + 1] = { power[r[1]], power[r[1]] .. " minutes" } end
		u:combo(200, y, 150, 28, power[r[1]], items, function(v) setpower(r[1], v) end)
		y = y + 38
	end
	u:check(200, y + 10, "Only on battery", power.battery, function(v)
		power.battery = v
		setpower("suspend", power.suspend)
	end)
	y = y + 38
	u:check(20, y + 10, "Stay awake, until p9wm ends", power.awake == 1, function(v)
		if try(wm.write, "session/ctl", "awake " .. (v and 1 or 0)) then power.awake = v and 1 or 0 end
	end)
	y = y + 40
	u:text(20, y, "Locked, it goes off after a minute. A film that shows stops the clock.", { color = theme.dim })
end

-- ---- all of it ----

local tabs = { "Colours", "Wallpaper", "Monitors", "Input", "Power" }
local pages = { drawlook, drawpaper, drawmonitors, drawinput, drawpower }
local now = 1
for i, n in ipairs(tabs) do if arg[1] and n:lower() == arg[1]:lower() then now = i end end
loadcolours()
loadinput()
loadpower()
win = ui.window{ title = "Settings", size = { 560, 420 },
	draw = function(u)
		local y = u:tabs(0, 6, u.w, tabs, now, function(i) now, problem = i, nil end)
		pages[now](u, y + 18)
		if problem then u:text(20, u.h - 24, problem, { color = theme.urgent, width = u.w - 40 }) end
	end,
	key = function(k)
		if k == "ctrl-tab" or k == "ctrl-pagedown" then now = now % #tabs + 1 return true end
	end,
	escape = function() quit() end }
wm.on(function(l) if l:match("^output ") then win:redraw() end end)
