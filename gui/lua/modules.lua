-- What the machine says of itself, for bars: %{M:NAME} in p9ui :bar. NAME is
--
--	bat		the battery; its tip says how long it lasts
--	wifi		how strong; a click has a menu: on or off, the networks. By
--			connman or NetworkManager; iw if it is neither, without a menu
--	wired		a cable, while it is connected
--	bt		Bluetooth, and how many are connected; a click has a menu, by bluetoothctl
--	light		the display's brightness
--	vol, mic	how loud, and if it is off: by wpctl, or else pactl
--	cpu, mem, temp	how busy, how full, how hot
--	bell		notifications, and how many weren't seen (/wm/notify)
--	media		what plays (/wm/media)
--	quick		only a picture, to click on for p9ui :quick
--
-- What a machine hasn't got (no battery, no sound server) isn't in the bar.
-- For other scripts:
--
--	local modules = require "modules"
--	modules.use(name, fn)	look now and then; fn() after each change
--	modules.state[name]	nil: there is none; or { icon, text, tip, menu,
--		urgent, off }. icon: what modules.icon draws, x: from where to
--		where it is, of 24; menu(): items for ui.menu
--	modules.icon(c, icon, x, y, size, color, dim)
--	modules.ink(icon, size)	where in it the drawing begins and ends
--	modules.look(name)	now, not at its time

local M = { state = {} }
local floor, max, min = math.floor, math.max, math.min

-- ---- asking ----

local function sh(command)
	local f = io.popen("LC_ALL=C; export LC_ALL; { " .. command .. "\n} 2>/dev/null")
	if not f then return "" end
	local s = f:read("*a") or ""
	f:close()
	return s
end
local function quoted(s) return "'" .. s:gsub("'", "'\\''") .. "'" end	-- names of networks are strangers' words

local function read(file)
	local f = io.open(file)
	if not f then return nil end
	local s = f:read("*a")	-- nil: some say no only now
	f:close()
	return s and s:match("^%s*(.-)%s*$")
end
local function number(file) return tonumber(read(file) or "") end

local function glob(pattern)
	local t = {}
	for f in sh("ls -d " .. pattern):gmatch("[^\n]+") do t[#t + 1] = f end
	return t
end

local function percent(a, b) return floor(100 * a / b + 0.5) end

-- run does it without waiting, and looks at what became of it.
local function run(name, command)
	spawn(command)
	for _, ms in ipairs{ 700, 2500, 6000 } do after(ms, function() M.look(name) end) end
end

-- ---- the modules: each gives its state, or nil ----

local look, every = {}, { wifi = 10, wired = 10, bt = 10, bat = 10, bell = 3600, media = 3600, quick = 3600 }	-- seconds; else 5

local function hours(h)
	local m = floor(h * 60 + 0.5)
	return ("%d:%02d"):format(floor(m / 60), m % 60)
end

function look.bat()
	local n, sum, now, full, rate, status = 0, 0, 0, 0, 0, nil
	for _, d in ipairs(glob("/sys/class/power_supply/*")) do
		if read(d .. "/type") == "Battery" and read(d .. "/scope") ~= "Device" and read(d .. "/present") ~= "0" then	-- Device: a mouse's
			local kind = number(d .. "/energy_now") and "energy" or "charge"
			local a, b = number(d .. "/" .. kind .. "_now"), number(d .. "/" .. kind .. "_full")
			local c = number(d .. "/capacity") or a and b and b > 0 and percent(a, b)
			if c then
				n, sum = n + 1, sum + c
				now, full = now + (a or 0), full + (b or 0)
				rate = rate + math.abs(number(d .. (kind == "energy" and "/power_now" or "/current_now")) or 0)
				local s = read(d .. "/status")
				if not status or s == "Charging" or s == "Discharging" then status = s end
			end
		end
	end
	if n == 0 then return nil end
	local v = min(100, n > 1 and full > 0 and percent(now, full) or floor(sum / n + 0.5))
	local charging = status == "Charging"
	local tip = ("Battery %d%%, %s"):format(v, (status or "unknown"):lower())
	if rate > 0 and full > 0 then
		if charging and full > now then
			tip = tip .. ", full in " .. hours((full - now) / rate)
		elseif status == "Discharging" then
			tip = tip .. ", " .. hours(now / rate) .. " left"
		end
	end
	local icon = { x = { 1.2, 22.8 }, { "M2 7 H19 V17 H2 Z M22 10.5 V13.5" } }
	if charging then
		icon[2] = { "M11.5 8.2 L7 12.7 H10.2 L9.5 15.8 L14 11.3 H10.8 Z", fill = true }
	elseif v > 5 then
		icon[2] = { ("M4 9 H%.1f V15 H4 Z"):format(4 + 13 * v / 100), fill = true }
	end
	return { icon = icon, text = v .. "%", tip = tip, urgent = v <= 15 and status == "Discharging" }
end

-- The network adapters that are machines', not tunnels.
local function adapters(wireless)
	local t = {}
	for _, d in ipairs(glob("/sys/class/net/*/device")) do
		d = d:sub(1, -8)
		if (read(d .. "/phy80211/name") ~= nil) == wireless then t[#t + 1] = d end
	end
	return t
end

-- Those who know of Wi-Fi: each gives { on, name, strength } or nil, if it isn't
-- the one that does it here; and list, power and join, for the menu.
local managers = {
	{	-- connman
		now = function()
			local on = sh("timeout 3 connmanctl technologies"):match("Type = wifi%s+Powered = (%a+)")
			if not on then return nil end
			local t = { on = on == "True" }
			for l in sh("timeout 3 connmanctl services"):gmatch("[^\n]+") do
				local name, id = l:match("^..[OR]%s(.-)%s+(wifi_%S+)$")
				if id then
					t.name = name
					t.strength = tonumber(sh("timeout 3 connmanctl services " .. id):match("Strength = (%d+)") or "")
				end
			end
			return t
		end,
		list = function()
			spawn("timeout 20 connmanctl scan wifi >/dev/null 2>&1")	-- for the next time
			local t = {}
			for l in sh("timeout 3 connmanctl services"):gmatch("[^\n]+") do
				local known, state, name, id = l:match("^(.).(.)%s(.-)%s+(wifi_%S+)$")
				if id and name ~= "" then
					t[#t + 1] = { name = name, id = id, known = known == "*", on = state == "O" or state == "R" }
				end
			end
			return t
		end,
		power = function(on) return "connmanctl " .. (on and "enable" or "disable") .. " wifi" end,
		join = function(n) return "connmanctl " .. (n.on and "disconnect " or "connect ") .. n.id end,
	},
	{	-- NetworkManager
		now = function()
			local on = sh("timeout 3 nmcli -t radio wifi"):match("^(%a+)")
			if not on then return nil end
			local t = { on = on == "enabled" }
			for l in sh("timeout 3 nmcli -t -f IN-USE,SIGNAL,SSID device wifi list --rescan no"):gmatch("[^\n]+") do
				local v, name = l:match("^%*:(%d+):(.*)$")
				if v then
					t.name = name:gsub("\\(.)", "%1")
					t.strength = tonumber(v)
				end
			end
			return t
		end,
		list = function()
			local known, seen, t = {}, {}, {}
			for l in sh("timeout 3 nmcli -t -f NAME connection show"):gmatch("[^\n]+") do known[l] = true end
			for l in sh("timeout 3 nmcli -t -f IN-USE,SSID device wifi list"):gmatch("[^\n]+") do
				local on, raw = l:match("^(.):(.+)$")
				if raw and (on == "*" or not seen[raw]) then
					local n = seen[raw]
					if not n then
						n = { name = raw:gsub("\\(.)", "%1"), known = known[raw] }
						seen[raw] = n
						t[#t + 1] = n
					end
					n.on = on == "*"
				end
			end
			return t
		end,
		power = function(on) return "nmcli radio wifi " .. (on and "on" or "off") end,
		join = function(n) return "nmcli connection " .. (n.on and "down id " or "up id ") .. quoted(n.name) end,
	},
	{	-- none that we know
		now = function(d)
			local s = sh("timeout 3 iw dev " .. quoted(d:match("[^/]+$")) .. " link")
			local t = { on = true, name = s:match("SSID: ([^\n]+)") }
			local v = tonumber(s:match("signal: (%-?%d+)") or "")
			t.strength = v and max(0, min(100, 2 * (v + 100)))
			return t
		end,
	},
}

local manager
function look.wifi()
	local d = adapters(true)[1]
	if not d then return nil end
	local now = manager and manager.now(d)
	if not now then
		for _, m in ipairs(managers) do
			manager = m
			now = m.now(d)
			if now then break end
		end
	end
	local up = read(d .. "/operstate") == "up"
	local v = up and (now.strength or 100) or 0
	local icon = { x = { 1.7, 22.3 }, { "M12 18.5 V19.5", dim = not up } }
	for i, a in ipairs{ "M8.8 15.8 A4.5 4.5 0 0 1 15.2 15.8", "M5.6 12.6 A9 9 0 0 1 18.4 12.6", "M2.5 9.5 A13.5 13.5 0 0 1 21.5 9.5" } do
		icon[i + 1] = { a, dim = v < ({ 1, 40, 65 })[i] }
	end
	local tip = not now.on and "Wi-Fi is off" or not up and "Wi-Fi: not connected"
		or "Wi-Fi: " .. (now.name or "connected") .. (now.strength and (", %d%%"):format(now.strength) or "")
	local by = manager
	return { icon = icon, tip = tip, off = not up, menu = by.list and function()
		local t = { { "Wi-Fi", function() run("wifi", by.power(not now.on)) end, check = now.on } }
		if not now.on then return t end
		t[2] = "-"
		for i, n in ipairs(by.list()) do
			if i > 14 then break end
			-- a new one wants its password, which connmanctl or nmcli asks for in a terminal
			t[#t + 1] = { n.name, function() run("wifi", by.join(n)) end, check = n.on or false, off = not n.known }
		end
		return t
	end }
end

function look.wired()
	for _, d in ipairs(adapters(false)) do
		if read(d .. "/type") == "1" and read(d .. "/operstate") == "up" then
			local v = number(d .. "/speed")
			return { icon = { x = { 1.2, 22.8 }, { "M9 3 H15 V8 H9 Z M12 8 V12 M5 16 V12 H19 V16 M2 16 H8 V21 H2 Z M16 16 H22 V21 H16 Z" } },
				tip = "Wired: " .. d:match("[^/]+$") .. (v and v > 0 and (", %d Mb/s"):format(v) or "") }
		end
	end
end

function look.bt()
	local adapter, n = nil, 0
	for _, d in ipairs(glob("/sys/class/bluetooth/hci*")) do	-- hci0, and hci0:51 for a connection
		if d:find(":", 1, true) then n = n + 1 else adapter = adapter or d end
	end
	if not adapter then return nil end
	-- without its daemon bluetoothctl waits for one
	local s = sh("pgrep bluetoothd >/dev/null && timeout 2 bluetoothctl show")
	local on = s:match("Powered: (%a+)")
	local ours = on ~= nil
	if ours then
		on = on == "yes"
	else
		on = sh("cat " .. adapter .. "/rfkill*/soft"):match("^0") ~= nil
	end
	local function devices(which)
		local t = {}
		for id, name in sh("timeout 2 bluetoothctl devices " .. which):gmatch("Device (%x%x:%x%x:%x%x:%x%x:%x%x:%x%x) ([^\n]*)") do
			t[#t + 1] = { id = id, name = name }
		end
		return t
	end
	local tip = on and "Bluetooth" or "Bluetooth is off"
	if n > 0 and ours then
		local names = {}
		for i, d in ipairs(devices("Connected")) do names[i] = d.name end
		if #names > 0 then tip = "Bluetooth: " .. table.concat(names, ", ") end
	end
	return { icon = { x = { 6.2, 17.8 }, { "M7 7 L17 17 L12 21 V3 L17 7 L7 17", dim = not on } }, text = n > 0 and tostring(n) or nil,
		tip = tip, off = not on, menu = ours and function()
		local t = { { "Bluetooth", function()
			run("bt", on and "bluetoothctl power off" or "rfkill unblock bluetooth; timeout 9 bluetoothctl power on")
		end, check = on } }
		if not on then return t end
		t[2] = "-"
		local connected = {}
		for _, d in ipairs(devices("Connected")) do connected[d.id] = true end
		for _, d in ipairs(devices("Paired")) do
			local c = connected[d.id] or false
			t[#t + 1] = { d.name, function()
				run("bt", "timeout 20 bluetoothctl " .. (c and "disconnect " or "connect ") .. d.id)
			end, check = c }
		end
		return t
	end or nil }
end

function look.light()
	for _, d in ipairs(glob("/sys/class/backlight/*")) do
		local v, most = number(d .. "/brightness"), number(d .. "/max_brightness")
		if v and most and most > 0 then
			v = percent(v, most)
			return { icon = { x = { 1.2, 22.8 }, { "M12 8 A4 4 0 1 1 12 16 A4 4 0 1 1 12 8 M12 2 V4 M12 20 V22 M2 12 H4 M20 12 H22"
				.. " M5 5 L6.4 6.4 M17.6 17.6 L19 19 M5 19 L6.4 17.6 M17.6 6.4 L19 5" } }, text = v .. "%", tip = "Brightness " .. v .. "%" }
		end
	end
end

-- 0 to 100 and more, and whether it is off; nil: no sound server, or no such thing.
local function sound(which)
	local up = which:upper()
	local s = sh("timeout 2 wpctl get-volume @DEFAULT_AUDIO_" .. up .. "@ || { timeout 2 pactl get-" .. which .. "-volume @DEFAULT_" .. up
		.. "@ && timeout 2 pactl get-" .. which .. "-mute @DEFAULT_" .. up .. "@; }")
	local v = s:match("Volume: (%d+%.%d+)")
	if v then return floor(v * 100 + 0.5), s:find("MUTED", 1, true) ~= nil end
	return tonumber(s:match("(%d+)%%") or ""), s:find("Mute: yes", 1, true) ~= nil
end

function look.vol()
	local v, off = sound("sink")
	if not v then return nil end
	local icon = { x = { 3.2, 22.3 }, { "M4 9 H8 L13 5 V19 L8 15 H4 Z", dim = off } }
	if off then
		icon[2] = { "M16.5 9.5 L21.5 14.5 M21.5 9.5 L16.5 14.5" }
	else
		icon[2] = { "M16.5 9 A4 4 0 0 1 16.5 15", dim = v == 0 }
		icon[3] = { "M19 6.5 A8 8 0 0 1 19 17.5", dim = v <= 50 }
	end
	return { icon = icon, text = v .. "%", off = off, tip = "Volume " .. v .. "%" .. (off and ", muted" or "") }
end

function look.mic()
	local v, off = sound("source")
	if not v then return nil end
	local icon = { x = { 4.7, 19.3 }, { "M12 3 A3 3 0 0 1 15 6 V11 A3 3 0 0 1 9 11 V6 A3 3 0 0 1 12 3 M5.5 11 A6.5 6.5 0 0 0 18.5 11 M12 17.5 V21", dim = off } }
	if off then icon[2] = { "M4 4 L20 20" } end
	return { icon = icon, off = off, tip = "Microphone " .. v .. "%" .. (off and ", muted" or "") }
end

local busy, all = nil, nil	-- as of the last look
function look.cpu()
	local l = (read("/proc/stat") or ""):match("^cpu%s+([^\n]+)")
	if not l then return nil end
	local t = {}
	for v in l:gmatch("%d+") do t[#t + 1] = tonumber(v) end
	local sum = 0
	for i = 1, min(#t, 8) do sum = sum + t[i] end	-- the two after are in the first
	local work = sum - t[4] - (t[5] or 0)
	local v = percent(work, max(sum, 1))	-- the first time: since it started
	if all and sum > all then v = max(0, min(100, percent(work - busy, sum - all))) end
	busy = work
	all = sum
	return { icon = { x = { 2.2, 21.8 }, { "M7 7 H17 V17 H7 Z M10 3 V7 M14 3 V7 M10 17 V21 M14 17 V21 M3 10 H7 M3 14 H7 M17 10 H21 M17 14 H21" } },
		text = v .. "%", urgent = v >= 95,
		tip = "Processors " .. v .. "%, load " .. ((read("/proc/loadavg") or ""):match("^%S+ %S+ %S+") or "?") }
end

function look.mem()
	local s = read("/proc/meminfo") or ""
	local most, free = tonumber(s:match("MemTotal:%s+(%d+)") or ""), tonumber(s:match("MemAvailable:%s+(%d+)") or "")
	if not most or not free then return nil end
	local v = percent(most - free, most)
	return { icon = { x = { 2.2, 21.8 }, { "M3 7 H21 V16 H3 Z M7.5 10 V13 M12 10 V13 M16.5 10 V13 M6 16 V19 M12 16 V19 M18 16 V19" } },
		text = v .. "%", urgent = v >= 92,
		tip = ("Memory: %.1f of %.1f GB"):format((most - free) / 1048576, most / 1048576) }
end

local sensor
local function findsensor()
	local best = 0
	local function try(file, kind, marks)
		if (marks[kind] or 0) > best and number(file) then
			best = marks[kind]
			sensor = file
		end
	end
	for _, d in ipairs(glob("/sys/class/hwmon/hwmon*")) do
		try(d .. "/temp1_input", read(d .. "/name") or "", { coretemp = 4, k10temp = 4, zenpower = 4, cpu_thermal = 4 })
	end
	for _, d in ipairs(glob("/sys/class/thermal/thermal_zone*")) do
		try(d .. "/temp", read(d .. "/type") or "", { x86_pkg_temp = 3, ["cpu-thermal"] = 3, acpitz = 1 })
	end
end
function look.temp()
	local v = sensor and number(sensor)
	if not v then
		sensor = nil
		findsensor()
		v = sensor and number(sensor)
	end
	if not v then return nil end
	v = floor(v / 1000 + 0.5)
	return { icon = { x = { 7.2, 16.8 }, { "M10 14.5 V5 A2 2 0 0 1 14 5 V14.5 A4 4 0 1 1 10 14.5 Z" }, { "M12 9 V17" } },
		text = v .. "°", urgent = v >= 90, tip = "Processor: " .. v .. " °C" }
end

-- These have a file that says when they change.
local events = { bell = "notify/event", media = "media/event" }

local function state(file)
	local ok, s = pcall(function() return json(wm.read(file)) end)
	return ok and s or nil
end

function look.bell()
	local s = state("notify/state")
	if not s then return nil end
	local icon = { x = { 3.2, 20.8 }, { "M12 3 A6 6 0 0 1 18 9 V14 L20 17 H4 L6 14 V9 A6 6 0 0 1 12 3 M10 20.5 H14", dim = s.quiet } }
	if s.quiet then icon[2] = { "M4 4 L20 20" } end
	return { icon = icon, text = s.unread > 0 and tostring(s.unread) or nil, off = s.quiet,
		tip = (s.unread == 0 and "No new notifications" or s.unread == 1 and "A new notification" or s.unread .. " new notifications") .. (s.quiet and "; do not disturb" or "") }
end

local function short(s, n)
	local t = {}
	for ch in s:gmatch("[%z\1-\127\194-\244][\128-\191]*") do
		if #t == n then return table.concat(t):gsub("%s+$", "") .. "…" end
		t[#t + 1] = ch
	end
	return s
end

function look.media()
	local s = state("media/state")
	if not s or not s.player or s.player == "" or s.status == "stopped" then return nil end
	local playing = s.status == "playing"
	local title = s.title ~= "" and s.title or s.name
	return { icon = playing and { x = { 5.2, 18.8 }, { "M9 18 V5 L18 3 V16" }, { "M9 18 A2.5 2.5 0 1 1 8.9 17 M18 16 A2.5 2.5 0 1 1 17.9 15" } }
		or { x = { 6.2, 17.8 }, { "M9 6 V18 M15 6 V18" } },
		text = short(title, 28), off = not playing, tip = title .. (s.artist ~= "" and ", " .. s.artist or "") .. " (" .. s.name .. ")" }
end

function look.quick()
	return { icon = { x = { 2.2, 21.8 }, { "M3 7 H11 M17 7 H21 M3 17 H7 M13 17 H21" }, { "M14 4 A3 3 0 1 1 13.9 4 M10 14 A3 3 0 1 1 9.9 14" } }, tip = "Volume, networks, and so on" }
end

-- ---- when ----

local tell, due = {}, {}

local function same(a, b)
	if type(a) ~= "table" or type(b) ~= "table" then return a == b or type(a) == "function" and type(b) == "function" end
	for k, v in pairs(a) do if not same(v, b[k]) then return false end end
	for k in pairs(b) do if a[k] == nil then return false end end
	return true
end

function M.look(name)
	if not tell[name] then return end
	local ok, s = pcall(look[name])
	if not ok then
		io.stderr:write("p9ui: module ", name, ": ", tostring(s), "\n")
		s = nil
	end
	local old = M.state[name]
	M.state[name] = s
	if not same(old, s) then tell[name]() end
end

local ticking
local function tick()
	after(5000, function()
		tick()
		for name in pairs(tell) do
			due[name] = due[name] - 5
			if due[name] <= 0 then
				due[name] = every[name] or 5
				M.look(name)
			end
		end
	end)
end

-- false: there is no module of that name
function M.use(name, fn)
	if not look[name] then return false end
	if tell[name] then return true end
	tell[name] = function() end	-- not for the first
	due[name] = every[name] or 5
	M.look(name)
	tell[name] = fn
	if events[name] then
		wm.follow(events[name], function(l)
			if not l or name == "media" or l:match("^state ") then M.look(name) end
		end)
	end
	if not ticking then
		ticking = true
		tick()
	end
	return true
end

-- An icon is as wide as what is drawn: a thin one has no more room round it.
function M.ink(icon, size)
	local x = icon.x or { 0, 24 }
	return x[1] * size / 24, x[2] * size / 24
end

-- 24 by 24, enlarged to size
function M.icon(c, icon, x, y, size, color, dim)
	for _, p in ipairs(icon) do
		c:path(p[1], { at = { x, y }, scale = size / 24, color = p.dim and dim or color, width = not p.fill and 1.6 or nil })
	end
end

return M
