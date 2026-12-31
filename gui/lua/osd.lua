-- What shows by itself: p9ui :osd. The notifications of /wm/notify (p9session),
-- where a click dismisses one, or does what its program has for it (button 3
-- only dismisses), and its choices are buttons; and how loud or bright it is, after the policy's
--	wm.tell("level volume up")
-- level volume up|down|mute, level mic mute, level brightness up|down: it
-- makes the change, too. By wpctl or pactl, and brightnessctl.

local function output() return wm.read("status"):match('"monitor":"([^"]*)"') end

-- Notifications: one panel, the newest on top.

local width, pad, gap, most = 340, 14, 8, 5
local notes, stack = {}, nil

-- s in lines no wider than w, n at most.
local function wrap(s, w, size, n)
	local lines = {}
	for par in (s .. "\n"):gmatch("(.-)\n") do
		local line = ""
		for word in par:gmatch("%S+") do
			local more = line == "" and word or line .. " " .. word
			if line ~= "" and textwidth(more, { size = size }) > w then
				lines[#lines + 1] = line	-- not both at once: gopher-lua mixes them up
				line = word
			else
				line = more
			end
		end
		if line ~= "" then lines[#lines + 1] = line end
	end
	if #lines > n then
		lines[n] = table.concat(lines, " ", n)	-- text cuts it, with a …
		for i = #lines, n + 1, -1 do lines[i] = nil end
	end
	return lines
end

local function show()
	if #notes == 0 then
		if stack then stack:close() end
		stack = nil
		return
	end
	local h = -gap
	for i = 1, math.min(#notes, most) do h = h + gap + notes[i].h end
	if stack then
		stack:set{ size = { width, h }, layer = "overlay" }
		return stack:redraw()
	end
	stack = panel{ size = { width, h }, anchor = "top right", margin = 14, output = output() }
	function stack.draw(c)
		local y = 0
		for i = 1, math.min(#notes, most) do
			local n = notes[i]
			c:rect(0, y, width, n.h, { radius = 14, color = theme.bg, click = n.id })
			c:rect(0, y, width, n.h, { radius = 14, color = n.urgent and theme.urgent or theme.border, border = 2 })
			local w = width - 2 * pad
			if n.app and n.app ~= n.title then
				local a = math.min(textwidth(n.app, { size = 11 }), w / 3)
				c:text(width - pad - a, y + pad + 9, n.app, { size = 11, color = theme.dim, width = a + 1 })
				w = w - a - 10
			end
			c:text(pad, y + pad + 9, n.title, { size = 15, width = w })
			for j, l in ipairs(n.lines) do
				c:text(pad, y + pad + 10 + 20 * j, l, { size = 13, color = theme.dim, width = width - 2 * pad })
			end
			local k = #(n.choices or {})
			local bw = (width - 2 * pad - (k - 1) * gap) / k
			for j = 1, k do
				local x, by = pad + (j - 1) * (bw + gap), y + n.h - pad - 28
				c:rect(x, by, bw, 28, { radius = 8, color = theme.border, click = n.id .. "." .. j })
				local tw = math.min(textwidth(n.choices[j], { size = 13 }) + 1, bw - 12)
				c:text(x + (bw - tw) / 2, by + 14, n.choices[j], { size = 13, width = tw })
			end
			y = y + n.h + gap
		end
	end
	function stack.click(name, _, _, button)
		local id, choice = name:match("^(%d+)%.?(%d*)$")
		local what = "dismiss " .. id
		if button ~= 3 then
			for _, n in ipairs(notes) do
				if n.id == tonumber(id) and n.default then what = "choose " .. id .. " 0" end
			end
			if choice ~= "" then what = "choose " .. id .. " " .. choice end
		end
		pcall(wm.write, "notify/ctl", what)
	end
	function stack.closed() stack = nil end
end

wm.follow("notify/event", function(l)
	if not l then	-- p9session is new: it tells of all there are
		notes = {}
		return show()
	end
	local what, rest = l:match("^(%S+) (.*)$")
	if what == "new" then
		local n = json(rest)
		n.lines = wrap(n.body, width - 2 * pad, 13, 4)
		n.h = 2 * pad + 18 + 20 * #n.lines
		if n.choices then n.h = n.h + 28 + 10 end
		local at
		for i, o in ipairs(notes) do if o.id == n.id then at = i end end
		if at then notes[at] = n else table.insert(notes, 1, n) end
	elseif what == "gone" then
		for i, n in ipairs(notes) do
			if n.id == tonumber(rest) then table.remove(notes, i) break end
		end
	end
	show()
end)

-- Levels.

local function sh(command)
	local f = io.popen("LC_ALL=C; export LC_ALL; { " .. command .. "; } 2>&1")
	local s = f:read("*a")
	f:close()
	return s
end

-- These give 0 to 100, and whether it is off; or nil and what is wrong.
local function sound(which, way)
	local wp, pa = "@DEFAULT_AUDIO_" .. which:upper() .. "@", "@DEFAULT_" .. which:upper() .. "@"
	local w, p
	if way == "mute" then
		w = "wpctl set-mute " .. wp .. " toggle"
		p = "pactl set-" .. which .. "-mute " .. pa .. " toggle"
	else
		local up = way == "up"
		w = "wpctl set-volume -l 1 " .. wp .. " 5%" .. (up and "+" or "-")
		p = "pactl set-" .. which .. "-volume " .. pa .. (up and " +5%" or " -5%")
		if up then
			w = "wpctl set-mute " .. wp .. " 0; " .. w
			p = "pactl set-" .. which .. "-mute " .. pa .. " 0; " .. p
		end
	end
	local out = sh("if command -v wpctl >/dev/null; then " .. w .. "; wpctl get-volume " .. wp
		.. "; else " .. p .. "; pactl get-" .. which .. "-volume " .. pa .. "; pactl get-" .. which .. "-mute " .. pa .. "; fi")
	local v = out:match("Volume: (%d+%.%d+)")
	if v then return math.floor(v * 100 + 0.5), out:find("MUTED", 1, true) ~= nil end
	v = tonumber(out:match("(%d+)%%") or "")
	if not v then return nil, "no sound server" end
	if v > 100 and way == "up" then	-- pactl knows no limit
		sh("pactl set-" .. which .. "-volume " .. pa .. " 100%")
		v = 100
	end
	return v, out:find("Mute: yes", 1, true) ~= nil
end

local function brightness(way)
	local out = sh("brightnessctl -m -n -c backlight set 5%" .. (way == "up" and "+" or "-"))
	local v = tonumber(out:match(",(%d+)%%,") or "")
	if not v then return nil, "can't set the brightness" end
	return v, false
end

local icons = {	-- 24 by 24
	volume = "M4 9 H8 L13 5 V19 L8 15 H4 Z M16.5 9 A4 4 0 0 1 16.5 15 M19 6.5 A8 8 0 0 1 19 17.5",
	mic = "M12 3 A3 3 0 0 1 15 6 V11 A3 3 0 0 1 9 11 V6 A3 3 0 0 1 12 3 M5.5 11 A6.5 6.5 0 0 0 18.5 11 M12 17.5 V21",
	brightness = "M12 8 A4 4 0 1 1 12 16 A4 4 0 1 1 12 8 M12 2 V4 M12 20 V22 M2 12 H4 M20 12 H22"
		.. " M5 5 L6.4 6.4 M17.6 17.6 L19 19 M5 19 L6.4 17.6 M17.6 6.4 L19 5",
}
local level, now, hide

local function draw(c)
	local p, h = level, level.h / 2
	c:rect(0, 0, p.w, p.h, { radius = 16, color = theme.bg })
	c:rect(0, 0, p.w, p.h, { radius = 16, color = theme.border, border = 2 })
	c:path(icons[now.kind], { at = { 14, h - 12 }, width = 2, color = now.off and theme.dim or theme.fg })
	if now.off then c:line(14, h + 12, 38, h - 12, { width = 2, color = theme.urgent }) end
	if not now.v then
		return c:text(52, h, now.why, { color = theme.dim, width = p.w - 66 })
	end
	local w = p.w - 52 - 60
	c:rect(52, h - 4, w, 8, { radius = 4, color = theme.border })
	if now.v > 0 then
		c:rect(52, h - 4, math.max(8, w * math.min(now.v, 100) / 100), 8, { radius = 4, color = now.off and theme.dim or theme.accent })
	end
	c:text(p.w - 16, h, now.v .. "%", { align = "right" })
end

local function change(kind, way)
	local v, off
	if kind == "volume" then v, off = sound("sink", way)
	elseif kind == "mic" then v, off = sound("source", way)
	elseif kind == "brightness" then v, off = brightness(way)
	else return end
	now = { kind = kind, v = v, off = v and off, why = not v and off }
	if level then
		level:redraw()
	else
		level = panel{ size = { 280, 52 }, anchor = "bottom", margin = 80, output = output() }
		level.draw = draw
		function level.closed() level = nil end
	end
	if hide then cancel(hide) end
	hide = after(1500, function()
		hide = nil
		if level then level:close() end
	end)
end

wm.on(function(l)
	if l == "tell osd quit" then quit() end	-- another takes over
	local kind, way = l:match("^tell level (%a+) (%a+)$")
	if kind then change(kind, way) end
end)
