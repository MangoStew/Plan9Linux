-- A picture of the screen: p9ui :shot. Mark a part with the mouse; or a click, or
-- return: this monitor; w: the current window. Escape, or button 3: none.
--
-- It is a png in ~/Pictures/Screenshots (or xdg-user-dirs' pictures), and
-- Wayland programs can paste it.
--
--	p9ui :shot screen, p9ui :shot window	without asking
--	-delay SECONDS	before it is taken; -file NAME; -quiet: no notification;
--	-nopaste: only a file

local opt = { delay = 0 }
do
	local i = 1
	while arg[i] do
		local a = arg[i]
		if a == "screen" or a == "window" then opt.what = a
		elseif a == "-quiet" then opt.quiet = true
		elseif a == "-nopaste" then opt.nopaste = true
		elseif (a == "-delay" or a == "-file") and arg[i + 1] then
			i = i + 1
			opt[a:sub(2)] = a == "-delay" and (tonumber(arg[i]) or 0) or arg[i]
		else
			io.stderr:write("usage: p9ui :shot [screen | window] [-delay SECONDS] [-file NAME] [-quiet] [-nopaste]\n")
			os.exit(2)
		end
		i = i + 1
	end
end

local function quoted(s) return "'" .. s:gsub("'", "'\\''") .. "'" end

local function pictures()
	local home = os.getenv("HOME") or "/tmp"
	local conf = os.getenv("XDG_CONFIG_HOME")
	local f = io.open(((conf or "") ~= "" and conf or home .. "/.config") .. "/user-dirs.dirs")
	local d
	if f then
		d = f:read("*a"):match('XDG_PICTURES_DIR="([^"\n]+)"')
		f:close()
	end
	d = d and d:gsub("^%$HOME", function() return home end) or home .. "/Pictures"
	return d .. "/Screenshots"
end

local function take(t)
	local file = opt.file
	if not file then
		local dir = pictures()
		os.execute("mkdir -p " .. quoted(dir))
		local name, n = dir .. "/" .. os.date("%Y-%m-%d %H.%M.%S"), 1
		file = name .. ".png"
		-- mkdir: of two at the same moment only one can make it
		while n < 100 and os.execute(("p=%s; f=%s; mkdir $p 2>/dev/null && { [ ! -e $f ] || { rmdir $p; false; }; }"):format(quoted(file .. ".part"), quoted(file)):gsub("%$(%l)", '"$%1"')) ~= 0 do
			n = n + 1
			file = name .. "-" .. n .. ".png"
		end
	end
	local w, h = wm.shot(file, t)
	if not opt.file then os.remove(file .. ".part") end
	if not w then
		pcall(wm.write, "notify/send", "No screenshot\n" .. tostring(h))
		io.stderr:write("p9ui :shot: ", tostring(h), "\n")
		os.exit(1)
	end
	if file:sub(1, 1) == "/" and not opt.nopaste then pcall(wm.write, "ctl", "image " .. file) end	-- to paste
	if not opt.quiet then pcall(wm.write, "notify/send", ("Screenshot, %d by %d\n%s"):format(w, h, file)) end
	quit()
end

local function monitors()
	local t, scale = {}, {}
	local all = wm.read("scale")
	for n, k in all:gmatch("(%S+) (%S+)") do scale[n] = tonumber(k) or 1 end
	all = wm.read("outputs")
	for n, x0, y0, x1, y1, here in all:gmatch("(%S+) (%S+) (%S+) (%S+) (%S+) (%S+)") do
		t[#t + 1] = { name = n, x = tonumber(x0), y = tonumber(y0), w = x1 - x0, h = y1 - y0, scale = scale[n] or 1, here = here == "1" }
	end
	return t
end
local function here()
	local ms = monitors()
	for _, m in ipairs(ms) do if m.here then return m end end
	return ms[1]
end

local function window()
	local ctl = wm.read("ctl")
	local id = tonumber(ctl:match("^%s*%S+%s+%S+%s+%S+%s+%S+%s+(%d+)") or "")
	if not id or id == 0 then return nil end
	local x0, y0, x1, y1 = wm.read("win/" .. id .. "/ctl"):match("(%-?%d+)%s+(%-?%d+)%s+(%-?%d+)%s+(%-?%d+)")
	return { x = tonumber(x0), y = tonumber(y0), w = x1 - x0, h = y1 - y0 }
end

-- As the screen is once the panels are gone, and what they faded into.
local function soon(t)
	after(math.max(180, opt.delay * 1000), function() take{ x = t.x, y = t.y, w = t.w, h = t.h } end)
end

if opt.what == "screen" then return soon(here()) end
if opt.what == "window" then
	local w = window()
	if not w then
		io.stderr:write("p9ui :shot: there is no current window\n")
		os.exit(1)
	end
	return soon(w)
end

local ps, was = {}, window()
local function done(t)
	for _, p in ipairs(ps) do p.closed = nil p:close() end
	if not t then quit() end
	ps = {}
	soon(t)
end
for _, m in ipairs(monitors()) do
	local p = panel{ size = { 0, 0 }, anchor = "top left right bottom", reserve = -1, output = m.name, keyboard = m.here }
	ps[#ps + 1] = p
	local x0, y0, x1, y1
	local function area()
		return math.min(x0, x1), math.min(y0, y1), math.abs(x1 - x0), math.abs(y1 - y0)
	end
	function p.draw(c)
		local shade = "00000070"
		if x0 and x1 then
			local x, y, w, h = area()
			c:rect(0, 0, p.w, y, { color = shade })
			c:rect(0, y + h, p.w, p.h - y - h, { color = shade })
			c:rect(0, y, x, h, { color = shade })
			c:rect(x + w, y, p.w - x - w, h, { color = shade })
			c:rect(x - 1, y - 1, w + 2, h + 2, { color = theme.accent, border = 1 })
			local words = ("%d × %d"):format(math.floor(w * m.scale + 0.5), math.floor(h * m.scale + 0.5))
			c:text(x + w / 2, y + h + 14 < p.h and y + h + 14 or y - 14, words, { align = "center", color = "ffffff" })
		else
			c:rect(0, 0, p.w, p.h, { color = shade })
			local words = "Mark a part, or click for all of it" .. (was and "; w: the window" or "")
			local w = textwidth(words, { size = 15 }) + 40
			c:rect((p.w - w) / 2, p.h / 2 - 20, w, 40, { radius = 12, color = theme.bg })
			c:text(p.w / 2, p.h / 2, words, { size = 15, align = "center" })
		end
		c:click(0, 0, p.w, p.h, "all")
	end
	function p.press(_, x, y, b) if b == 1 then x0, y0 = x, y end end
	function p.drag(_, x, y, b)
		if not x0 or b ~= 1 then return end
		x1, y1 = math.max(0, math.min(p.w, x)), math.max(0, math.min(p.h, y))
		p:redraw()
	end
	function p.release(_, x, y, b)
		if b ~= 1 or not x0 then return done() end
		if not x1 then return done(m) end
		local ax, ay, w, h = area()
		if w < 4 or h < 4 then return done(m) end
		local k = m.scale
		done{ x = m.x + math.floor(ax * k + 0.5), y = m.y + math.floor(ay * k + 0.5), w = math.floor(w * k + 0.5), h = math.floor(h * k + 0.5) }
	end
	function p.key(k)
		if k == "escape" then done()
		elseif k == "return" or k == "space" then done(m)
		elseif k == "w" and was then done(was) end
	end
	p.closed = quit
end
wm.on(function(l) if l == "tell shot quit" and #ps > 0 then done() end end)
