-- The month: p9ui :calendar, as a click on warren's clock does.
--
-- Left and right, or the wheel: another month; up and down: another year; home, or
-- a click on the month: this one. Escape or a click elsewhere ends it.
--
--	-anchor "top"	where it is; -margin N; -output MONITOR
--	-first 0	the week begins on Sunday; 1: on Monday. Without it, as $LC_TIME or
--			$LANG has it

local ui = require "widgets"

local opt = { anchor = "top", margin = "8", output = "", first = "" }
for i = 1, #arg, 2 do
	local k = arg[i]:match("^%-(%l+)$")
	if opt[k] == nil or not arg[i + 1] then
		io.stderr:write("usage: p9ui :calendar [-anchor EDGES] [-margin N] [-output MONITOR] [-first 0|1]\n")
		os.exit(2)
	end
	opt[k] = arg[i + 1]
end

-- Where weeks begin on Sunday, as CLDR has it, of the countries with many people.
local sunday = {}
for c in ("AG AS BD BR BS BT BW BZ CA CO DM DO ET GT GU HK HN ID IL IN JM JP KE KH KR LA MH MM MO MT MX MZ NI NP PA PE PH PK PR PT PY SA SG SV TH TT TW UM US VE VI WS YE ZA ZW"):gmatch("%u+") do
	sunday[c] = true
end
local first = tonumber(opt.first)
if not first then
	local l = os.getenv("LC_ALL") or ""
	if l == "" then l = os.getenv("LC_TIME") or "" end
	if l == "" then l = os.getenv("LANG") or "" end
	first = sunday[l:match("_(%u%u)") or ""] and 0 or 1
end

local months = { "January", "February", "March", "April", "May", "June", "July", "August", "September", "October", "November", "December" }
local days = { [0] = "Su", "Mo", "Tu", "We", "Th", "Fr", "Sa" }

local now = os.date("*t")
local year, month = now.year, now.month

local function go(n)
	local m = year * 12 + month - 1 + n
	if m < 12 * 1 or m > 12 * 9998 then return end
	year, month = math.floor(m / 12), m % 12 + 1
end
local function today() year, month = now.year, now.month end

-- Without os.time, which knows no years far away: the weekday, 0 for Sunday
-- (Sakamoto), and how many days a month has.
local shift = { 0, 3, 2, 5, 0, 3, 5, 1, 4, 6, 2, 4 }
local function weekday(y, m, d)
	if m < 3 then y = y - 1 end
	return (y + math.floor(y / 4) - math.floor(y / 100) + math.floor(y / 400) + shift[m] + d) % 7
end
local function length(y, m)
	if m == 2 then return (y % 4 == 0 and y % 100 ~= 0 or y % 400 == 0) and 29 or 28 end
	return (m == 4 or m == 6 or m == 9 or m == 11) and 30 or 31
end
local function yearday(y, m, d)
	for k = 1, m - 1 do d = d + length(y, k) end
	return d
end
-- ISO 8601's week, of the Thursday in it
local function week(y, m, d)
	local wd = (weekday(y, m, d) + 6) % 7	-- Monday 0
	local t = yearday(y, m, d) - wd + 3
	if t < 1 then
		y = y - 1
		t = t + yearday(y, 12, 31)
	elseif t > yearday(y, 12, 31) then
		t = t - yearday(y, 12, 31)
	end
	return math.floor((t - 1) / 7) + 1
end

local cell, side, head = 36, 30, 84
local p
p = ui.popup{ name = "calendar", anchor = opt.anchor, margin = tonumber(opt.margin), output = opt.output ~= "" and opt.output or nil,
	size = { side + 7 * cell + 24, head + 6 * cell + 12 },
	draw = function(u)
		u:at(0, 0, u.w, u.h, { wheel = function(d) go(d) p:redraw() end })
		u:button(12, 12, 28, 28, "<", function() go(-1) end, { flat = true })
		u:button(u.w - 40, 12, 28, 28, ">", function() go(1) end, { flat = true })
		u:button(48, 12, u.w - 96, 28, months[month] .. " " .. year, today, { flat = true })
		for i = 0, 6 do
			u:text(12 + side + (i + 0.5) * cell, 62, days[(first + i) % 7], { align = "center", color = theme.dim, size = 12 })
		end
		local lead, n = (weekday(year, month, 1) - first) % 7, length(year, month)
		local py, pm = month == 1 and year - 1 or year, month == 1 and 12 or month - 1
		for k = 0, 41 do
			local d = k - lead + 1
			local x, y = 12 + side + (k % 7 + 0.5) * cell, head + (math.floor(k / 7) + 0.5) * cell
			local other = d < 1 or d > n
			if k % 7 == (4 - first) % 7 and d >= -2 and d - 3 <= n then	-- Thursday says which week it is
				local ty, tm, td = year, month, d
				if d < 1 then ty, tm, td = py, pm, length(py, pm) + d
				elseif d > n then ty, tm, td = month == 12 and year + 1 or year, month % 12 + 1, d - n end
				u:text(10, y, week(ty, tm, td), { color = theme.dim:sub(1, 6) .. "80", size = 11 })
			end
			if d < 1 then d = length(py, pm) + d elseif d > n then d = d - n end
			local here = not other and d == now.day and month == now.month and year == now.year
			if here then u.c:circle(x, y, cell / 2 - 3, { color = theme.accent }) end
			u:text(x, y, d, { align = "center", size = 14, color = here and theme.ink or other and theme.dim:sub(1, 6) .. "80" or theme.fg })
		end
	end,
	key = function(k)
		if k == "left" or k == "pageup" then go(-1)
		elseif k == "right" or k == "pagedown" then go(1)
		elseif k == "up" then go(-12)
		elseif k == "down" then go(12)
		elseif k == "home" then today()
		else return false end
		return true
	end }

every(60000, function()	-- past midnight
	local t = os.date("*t")
	if t.day == now.day then return end
	now = t
	p:redraw()
end)
