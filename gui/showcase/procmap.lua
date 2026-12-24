-- What runs here, as a map: each process a tile as large as its memory (or
-- processor time, or threads), those of one name together, hotter as it works.
--	p9ui gui/showcase/procmap.lua
-- Point at a tile, or click it: lines go to its parent and its children. Type
-- to find some by name; tab, or the wheel, changes what counts; escape clears.

local p = window{ title = "Process map", size = { 1100, 640 }, color = "12151bf6" }
local floor, max, min = math.floor, math.max, math.min

local fgc, dim, line = "e6e9ef", "8b93a3", "2a303b"
local kinds = { "memory", "processor", "threads" }
local kind, find, chosen = 1, "", nil
local procs, tiles, groups = {}, {}, {}	-- tiles: by pid; where each is now, and is going
local hist = { cpu = {}, mem = {}, rx = {}, tx = {} }
local cores, mem, last, info = {}, { total = 1, free = 0, cached = 0 }, {}, { load = "", up = 0, temp = nil }
local long = 90
local moving, frames, fps, second, base = false, 0, 0, os.time(), 0
local every_s = 2

local function push(l, v)
	l[#l + 1] = v
	if #l > long then table.remove(l, 1) end
end

local function bytes(n)
	for _, u in ipairs{ "B", "K", "M" } do
		if n < 1000 then return (n < 10 and u ~= "B" and "%.1f%s" or "%.0f%s"):format(n, u) end
		n = n / 1024
	end
	return ("%.1fG"):format(n)
end

-- heat is a colour for 0 to 1.
local ramp = { { 38, 52, 74 }, { 33, 98, 122 }, { 60, 150, 120 }, { 222, 176, 72 }, { 226, 98, 62 }, { 240, 60, 90 } }
local function heat(v)
	v = max(0, min(1, v)) ^ 0.5 * (#ramp - 1)
	local i = min(#ramp - 1, floor(v) + 1)
	local f, a, b = v - i + 1, ramp[i], ramp[i + 1]
	return ("%02x%02x%02x"):format(a[1] + (b[1] - a[1]) * f, a[2] + (b[2] - a[2]) * f, a[3] + (b[3] - a[3]) * f)
end

local command = [[cat /proc/stat; echo @; cat /proc/meminfo; echo @; cat /proc/net/dev; echo @
cat /proc/loadavg /proc/uptime; cat /sys/class/thermal/thermal_zone0/temp 2>/dev/null; echo @
cat /proc/[0-9]*/stat 2>/dev/null]]

local function poll()
	local f = io.popen(command)
	local all = f:read("*a")
	f:close()
	local part = {}
	for s in (all .. "\n@\n"):gmatch("(.-)\n@\n") do part[#part + 1] = s end
	if #part < 5 then return end

	local total = 0
	for name, rest in part[1]:gmatch("(cpu%d*) +([^\n]*)") do
		local v, sum = {}, 0
		for n in rest:gmatch("%d+") do v[#v + 1] = tonumber(n) end
		for i = 1, min(8, #v) do sum = sum + v[i] end
		local idle, was = v[4] + (v[5] or 0), last[name]
		local busy = was and sum > was[1] and 1 - (idle - was[2]) / (sum - was[1]) or 0
		last[name] = { sum, idle }
		if name == "cpu" then
			total = was and sum - was[1] or 0
			push(hist.cpu, busy)
		else
			cores[tonumber(name:sub(4)) + 1] = busy
		end
	end
	local function kb(k) return (tonumber(part[2]:match(k .. ": *(%d+)")) or 0) * 1024 end
	mem = { total = max(1, kb("MemTotal")), avail = kb("MemAvailable"), free = kb("MemFree"), cached = kb("\nCached") + kb("Buffers") }
	push(hist.mem, 1 - mem.avail / mem.total)
	local rx, tx = 0, 0
	for name, rest in part[3]:gmatch("([%w%-_.]+): *([^\n]*)") do
		if name ~= "lo" then
			local v = {}
			for n in rest:gmatch("%d+") do v[#v + 1] = tonumber(n) end
			rx = rx + (v[1] or 0)
			tx = tx + (v[9] or 0)
		end
	end
	push(hist.rx, last.rx and max(0, rx - last.rx) / every_s or 0)
	push(hist.tx, last.tx and max(0, tx - last.tx) / every_s or 0)
	last.rx, last.tx = rx, tx
	info.load = part[4]:match("^(%S+ %S+ %S+)") or ""
	info.up = tonumber(part[4]:match("\n([%d.]+)")) or 0
	info.temp = tonumber(part[4]:match("\n(%d+)$"))

	local old = procs
	procs = {}
	for pid, name, state, rest in part[5]:gmatch("(%d+) %(([^\n]*)%) (%a) ([^\n]*)") do
		local v = {}
		for n in rest:gmatch("%S+") do v[#v + 1] = tonumber(n) or 0 end
		local ticks, rss = v[11] + v[12], max(0, v[21]) * 4096
		if rss > 0 then	-- not the kernel's own
			local was = old[pid]
			local cpu = was and total > 0 and max(0, ticks - was.ticks) / total * #cores or 0
			local h = was and was.hist or {}
			push(h, cpu)
			if #h > 24 then table.remove(h, 1) end
			procs[pid] = { pid = pid, name = name, state = state, parent = tostring(v[1]), threads = v[17], ticks = ticks, rss = rss, cpu = cpu, hist = h }
		end
	end
	if chosen and not procs[chosen] then chosen = nil end
end

local function weight(q)
	if kind == 1 then return q.rss end
	if kind == 2 then return q.cpu + 0.004 end
	return q.threads
end

-- squarify puts items, largest first, in a rectangle, each as square as can be;
-- put(item, x, y, w, h) has each. (Bruls, Huizing and van Wijk.)
local function squarify(items, x, y, w, h, put)
	local sum = 0
	for _, i in ipairs(items) do sum = sum + i.weight end
	if sum <= 0 or w <= 0 or h <= 0 then return end
	local k, i = w * h / sum, 1
	while i <= #items do
		local side = min(w, h)
		if side <= 0.01 then return end
		local row, worst, j = 0, math.huge, i
		while j <= #items do
			local r = row + items[j].weight * k
			local bad = max(side * side * items[i].weight * k / (r * r), r * r / (side * side * items[j].weight * k))
			if bad > worst then break end
			row, worst = r, bad
			j = j + 1
		end
		local thick, at = row / side, 0
		for n = i, j - 1 do
			local len = items[n].weight * k / thick
			if w >= h then put(items[n], x, y + at, thick, len) else put(items[n], x + at, y, len, thick) end
			at = at + len
		end
		if w >= h then
			x = x + thick
			w = w - thick
		else
			y = y + thick
			h = h - thick
		end
		i = j
	end
end

local top = 132
local function layout()
	if p.w < 100 or p.h < top + 80 then return end
	local by, list = {}, {}
	for _, q in pairs(procs) do
		local g = by[q.name]
		if not g then
			g = { name = q.name, weight = 0, items = {} }
			by[q.name] = g
			list[#list + 1] = g
		end
		q.weight = weight(q)
		g.weight = g.weight + q.weight
		table.insert(g.items, q)
	end
	-- the same order for the same weight, or tiles would swap for nothing
	table.sort(list, function(a, b) if a.weight ~= b.weight then return a.weight > b.weight end return a.name < b.name end)
	groups = list
	local seen = {}
	squarify(list, 12, top, p.w - 24, p.h - top - 34, function(g, x, y, w, h)
		g.x, g.y, g.w, g.h = x, y, w, h
		table.sort(g.items, function(a, b) if a.weight ~= b.weight then return a.weight > b.weight end return a.pid < b.pid end)
		local head = #g.items > 1 and w > 60 and h > 44 and 16 or 0
		g.head = head
		squarify(g.items, x + 2, y + 2 + head, w - 4, h - 4 - head, function(q, x1, y1, w1, h1)
			local t = tiles[q.pid]
			if not t then	-- it grows from its middle
				t = { x = x1 + w1 / 2, y = y1 + h1 / 2, w = 0, h = 0 }
				tiles[q.pid] = t
			end
			t.to = { x1, y1, w1, h1 }
			seen[q.pid] = true
		end)
	end)
	for pid in pairs(tiles) do
		if not seen[pid] then tiles[pid] = nil end
	end
	moving = true
end

local animating = false
local function step()
	local far = 0
	for _, t in pairs(tiles) do
		for i, k in ipairs{ "x", "y", "w", "h" } do
			local d = t.to[i] - t[k]
			t[k] = math.abs(d) < 0.5 and t.to[i] or t[k] + d * 0.35
			far = max(far, math.abs(t.to[i] - t[k]))
		end
	end
	p:redraw()
	animating = far > 0
	if animating then after(33, step) end
end
local function go()
	layout()
	if not animating then
		animating = true
		step()
	end
end

local function area(c, x, y, w, h, l, most, color, long)
	long = long or 90
	if #l < 2 then return end
	local d = {}
	for i, v in ipairs(l) do
		d[i] = ("%s%.1f %.1f"):format(i == 1 and "M" or "L", x + w * (long - #l + i - 1) / (long - 1), y + h - h * min(1, v / most))
	end
	local s = table.concat(d, " ")
	c:path(s .. (" L%.1f %.1f L%.1f %.1f Z"):format(x + w, y + h, x + w * (long - #l) / (long - 1), y + h), { color = color .. "38" })
	c:path(s, { width = 1.5, color = color })
end

local function arc(x, y, r, from, to)
	local a, b = math.rad(from), math.rad(to)
	return ("M%.1f %.1f A%.1f %.1f 0 %d 1 %.1f %.1f"):format(x + r * math.cos(a), y + r * math.sin(a), r, r, to - from > 180 and 1 or 0,
		x + r * math.cos(b), y + r * math.sin(b))
end

local function card(c, x, w, title, value)
	c:rect(x, 12, w, 78, { radius = 10, color = "1a1f28" })
	c:text(x + 12, 27, title, { size = 11, color = dim, width = w - 24 })
	if value then c:text(x + w - 12, 27, value, { size = 12, align = "right", color = fgc }) end
end

local function draw(c)
	local third = (p.w - 24 - 24) / 3
	-- processors
	card(c, 12, third, "Processors", info.load)
	local n = #cores
	local r = min(24, (third * 0.45) / max(1, n) / 2 - 3)
	for i, v in ipairs(cores) do
		if r < 6 then break end
		local gx, gy = 24 + r + (i - 1) * (2 * r + 7), 66
		c:path(arc(gx, gy, r, 150, 390), { width = 5, color = line })
		if v > 0.01 then c:path(arc(gx, gy, r, 150, 150 + 240 * min(1, v)), { width = 5, color = heat(v) }) end
		c:text(gx, gy, ("%.0f"):format(v * 100), { size = 12, align = "center", color = fgc })
	end
	local used = 24 + n * (2 * r + 7)
	if r < 6 then	-- too many for dials: a column each
		local w = max(2, floor(third * 0.45 / n))
		for i, v in ipairs(cores) do
			c:rect(24 + (i - 1) * w, 40, w - 1, 42, { color = line })
			c:rect(24 + (i - 1) * w, 82 - max(1, 42 * v), w - 1, max(1, 42 * v), { color = heat(v) })
		end
		used = 24 + n * w
	end
	area(c, used + 6, 38, 12 + third - used - 18, 44, hist.cpu, 1, "e2a848")
	-- memory
	local x = 12 + third + 12
	card(c, x, third, "Memory", ("%s of %s"):format(bytes(mem.total - (mem.avail or 0)), bytes(mem.total)))
	area(c, x + 12, 38, third - 24, 30, hist.mem, 1, "4fb39a")
	local w, at = third - 24, x + 12
	c:rect(at, 74, w, 7, { radius = 3, color = line })
	local app = max(0, mem.total - mem.free - mem.cached) / mem.total * w
	c:rect(at, 74, app, 7, { radius = 3, color = "4fb39a" })
	c:rect(at + app, 74, mem.cached / mem.total * w, 7, { radius = 3, color = "4fb39a60" })
	-- network
	x = x + third + 12
	local most = 10240
	for i = 1, #hist.rx do most = max(most, hist.rx[i], hist.tx[i]) end
	card(c, x, third, "Network", ("in %s/s  out %s/s"):format(bytes(hist.rx[#hist.rx] or 0), bytes(hist.tx[#hist.tx] or 0)))
	area(c, x + 12, 38, third - 24, 44, hist.rx, most, "5b9df0")
	area(c, x + 12, 38, third - 24, 44, hist.tx, most, "d873b8")

	-- what counts, and what is looked for
	local bx = 12
	for i, k in ipairs(kinds) do
		local w = textwidth(k, { size = 12 }) + 24
		c:rect(bx, 100, w, 24, { radius = 12, color = i == kind and theme.accent or "1a1f28", click = "kind" .. i })
		if p.over == "kind" .. i then c:rect(bx, 100, w, 24, { radius = 12, color = "ffffff18" }) end
		c:text(bx + w / 2, 112, k, { size = 12, align = "center", color = i == kind and theme.ink or dim })
		bx = bx + w + 6
	end
	c:rect(bx + 6, 100, 200, 24, { radius = 12, border = 1, color = find ~= "" and "e2a848" or line })
	c:text(bx + 18, 112, find == "" and "type to find" or find, { size = 12, color = find == "" and dim or fgc, width = 176 })
	local count = 0
	for _ in pairs(procs) do count = count + 1 end
	c:text(p.w - 14, 112, ("%d processes%s"):format(count, info.temp and (", %.0f°"):format(info.temp / 1000) or ""), { size = 12, align = "right", color = dim })

	-- the map
	local on = p.over and p.over:match("^pid(%d+)$") or chosen
	if not procs[on or ""] then on = nil end
	for _, g in ipairs(groups) do
		if g.w and g.w > 3 and g.h > 3 then
			if g.head > 0 then
				c:rect(g.x + 1, g.y + 1, g.w - 2, g.h - 2, { radius = 6, color = "1a1f28" })
				c:text(g.x + 8, g.y + 10, ("%s  %d"):format(g.name, #g.items), { size = 11, color = dim, width = g.w - 14 })
			end
			for _, q in ipairs(g.items) do
				local t = tiles[q.pid]
				if t and t.w > 2.5 and t.h > 2.5 then
					local other = find ~= "" and not q.name:lower():find(find, 1, true)
					c:rect(t.x + 1, t.y + 1, t.w - 2, t.h - 2, { radius = min(6, t.w / 4, t.h / 4), color = heat(q.cpu) .. (other and "30" or "ff"), click = "pid" .. q.pid })
					if not other and t.w > 34 and t.h > 18 then
						local size = floor(max(10, min(20, t.w / 8, t.h / 3)))	-- whole: each size is a font to open
						c:text(t.x + 7, t.y + 5 + size * 0.65, q.name, { size = size, color = fgc, width = t.w - 12 })
						if t.h > size * 2 + 14 then
							local v = kind == 1 and bytes(q.rss) or kind == 2 and ("%.1f%%"):format(q.cpu * 100) or ("%d"):format(q.threads)
							c:text(t.x + 7, t.y + 10 + size * 1.8, v, { size = max(10, floor(size * 0.7)), color = fgc .. "a0", width = t.w - 12 })
						end
						if t.w > 90 and t.h > 74 then
							local peak = 0.05
							for _, v in ipairs(q.hist) do peak = max(peak, v) end
							area(c, t.x + 6, t.y + t.h * 0.62, t.w - 12, t.h * 0.38 - 7, q.hist, peak, "ffffff", 24)
						end
					end
				end
			end
		end
	end

	if on then	-- its family, and what it is
		local q, t = procs[on], tiles[on]
		local function middle(t) return t.x + t.w / 2, t.y + t.h / 2 end
		if t then
			local x0, y0 = middle(t)
			local down, up = {}, {}
			for _, o in pairs(procs) do
				local a = tiles[o.pid]
				if a and (o.parent == on or o.pid == q.parent) then
					local x1, y1 = middle(a)
					local d = ("M%.1f %.1f Q%.1f %.1f %.1f %.1f"):format(x0, y0, (x0 + x1) / 2, min(y0, y1) - 30, x1, y1)
					local l = o.pid == q.parent and up or down
					l[#l + 1] = d
					c:circle(x1, y1, 4, { color = o.pid == q.parent and "e2a848" or "9fe0ff" })
				end
			end
			if #down > 0 then c:path(table.concat(down, " "), { width = 1.5, color = "9fe0ffc0" }) end
			if #up > 0 then c:path(table.concat(up, " "), { width = 2, color = "e2a848" }) end
			c:rect(t.x, t.y, t.w, t.h, { radius = 7, border = 2, color = "ffffff" })
			local bw, bh = 236, 92
			local tx, ty = min(p.w - bw - 8, x0 + 16), y0 + 16
			if ty + bh > p.h - 8 then ty = y0 - bh - 16 end
			c:rect(tx, ty, bw, bh, { radius = 10, color = "0b0d12f2" })
			c:rect(tx, ty, bw, bh, { radius = 10, border = 1, color = "ffffff40" })
			c:text(tx + 12, ty + 18, q.name, { size = 15, color = fgc, width = bw - 90 })
			c:text(tx + bw - 12, ty + 18, q.pid, { size = 12, align = "right", color = dim })
			c:text(tx + 12, ty + 40, ("%s, %d threads, state %s"):format(bytes(q.rss), q.threads, q.state), { size = 12, color = dim, width = bw - 24 })
			local from = procs[q.parent]
			c:text(tx + 12, ty + 58, "from " .. (from and from.name or q.parent) .. (#down > 0 and ("; started %d"):format(#down) or ""), { size = 12, color = dim, width = bw - 24 })
			c:rect(tx + 12, ty + 74, bw - 24, 6, { radius = 3, color = line })
			c:rect(tx + 12, ty + 74, (bw - 24) * min(1, q.cpu), 6, { radius = 3, color = heat(q.cpu) })
		end
	end
	c:text(14, p.h - 16, ("%d commands, %d pictures a second.  tab: what counts   escape: clear, then quit"):format(#c, fps), { size = 11, color = dim, width = p.w - 28 })
end

local size = ""
function p.draw(c)
	local s = p.w .. " " .. p.h
	if s ~= size then	-- at once, not in steps
		size = s
		layout()
		for _, t in pairs(tiles) do
			t.x = t.to[1]
			t.y = t.to[2]
			t.w = t.to[3]
			t.h = t.to[4]
		end
	end
	frames = frames + 1
	draw(c)
end

local function turn(d)
	kind = (kind - 1 + d) % #kinds + 1
	go()
end
function p.enter() p:redraw() end
function p.leave() p:redraw() end
function p.wheel(_, w) turn(w == "up" and -1 or 1) end
function p.click(name)
	local k, n = name:match("^(%a+)(%d+)$")
	if k == "kind" then return turn(tonumber(n) - kind) end
	chosen = k == "pid" and chosen ~= n and n or nil
	p:redraw()
end
function p.key(k)
	if k == "tab" then return turn(1)
	elseif k == "escape" then
		if find == "" and not chosen then quit() end
		find = ""
		chosen = nil
	elseif k == "backspace" then find = find:sub(1, -2)
	elseif #k == 1 then find = find .. k:lower() end
	p:redraw()
end

poll()
after(300, function()	-- the first says nothing of the processors
	poll()
	go()
end)
every(1000, function()
	fps = floor((frames - base) / max(1, os.time() - second) + 0.5)
	base = frames
	second = os.time()
	if second % every_s == 0 then
		poll()
		go()
	end
end)
