-- An orrery: where the planets are, over a train of meshing gears.
--	p9ui gui/showcase/orrery.lua
-- Wheel, or left and right: time's speed. Drag: turn time by hand. Click a
-- planet: about it. space stops, n is now, r backwards, g gears, h numbers, q.
--
-- The longitudes are right to a fraction of a degree (JPL's approximate
-- elements for 1800-2050); the distances aren't to scale.

local p = window{ title = "Orrery", size = { 960, 650 }, color = "0b0f1af4" }

local rad, sin, cos, pi, floor = math.rad, math.sin, math.cos, math.pi, math.floor
local brass, ivory, faint = "c9a35b", "efe6cf", "8d8a80"

-- name, colour, size, then a, e, L, L a century, perihelion
local planets = {
	{ "Mercury", "b9a58f", 4, 0.38710, 0.20564, 252.25032, 149472.67411, 77.45780 },
	{ "Venus", "e8c98a", 6, 0.72334, 0.00678, 181.97910, 58517.81539, 131.60247 },
	{ "Earth", "6fb1e6", 6.5, 1.00000, 0.01671, 100.46457, 35999.37245, 102.93768 },
	{ "Mars", "dc6b45", 5, 1.52371, 0.09339, -4.55343, 19140.30268, -23.94363 },
	{ "Jupiter", "d9a878", 12, 5.20289, 0.04839, 34.39644, 3034.74613, 14.72848 },
	{ "Saturn", "e3cf9b", 10, 9.53668, 0.05386, 49.95424, 1222.49362, 92.59888 },
	{ "Uranus", "9fd8dc", 8, 19.18916, 0.04726, 313.23810, 428.48203, 170.95428 },
	{ "Neptune", "5b7fe0", 8, 30.06992, 0.00859, -55.12003, 218.45945, 44.96476 },
}
local signs = { "Aries", "Taurus", "Gemini", "Cancer", "Leo", "Virgo", "Libra", "Scorpio", "Sagittarius", "Capricorn", "Aquarius", "Pisces" }

-- Days since J2000.
local function now() return os.time() / 86400 + 2440587.5 - 2451545 end
local t = now()
local speeds = { 0, 1 / 86400, 1 / 24, 1, 5, 20, 80, 365 }
local names = { "stopped", "real time", "1 hour/s", "1 day/s", "5 days/s", "20 days/s", "80 days/s", "1 year/s" }
local speed, way, before = 5, 1, 5
local chosen, gears, numbers, held = 4, true, true, nil
local frames, fps, second, ops, base = 0, 15, os.time(), 0, 0

-- place gives a planet's longitude and distance from the sun.
local function place(q, d)
	local M = rad((q[6] + q[7] * d / 36525 - q[8]) % 360)
	local E = M + q[5] * sin(M)
	for _ = 1, 4 do E = E - (E - q[5] * sin(E) - M) / (1 - q[5] * cos(E)) end
	local x = cos(E) - q[5]
	local y = math.sqrt(1 - q[5] ^ 2) * sin(E)
	return math.atan2(y, x) + rad(q[8]), q[4] * math.sqrt(x * x + y * y)
end

local function date(d)
	return os.date("!%d %B %Y", floor((d + 2451545 - 2440587.5) * 86400))
end

local function circle(x, y, r, back)
	local s = back and 0 or 1
	return ("M%.1f %.1f A%.1f %.1f 0 1 %d %.1f %.1f A%.1f %.1f 0 1 %d %.1f %.1f Z"):format(
		x + r, y, r, r, s, x - r, y, r, r, s, x + r, y)
end

-- Gears: n teeth, m to a tooth; each turns the next, at angle at from it.
local train = { { n = 24 }, { n = 40, at = -2.35 }, { n = 16, at = -0.6 }, { n = 52, at = 0.75 }, { n = 20, at = 2.2 }, { n = 34, at = 2.9 } }

local function gear(x, y, n, m, turn)
	local r = n * m / 2
	local d, step = {}, 2 * pi / n
	for i = 0, n - 1 do
		local a = turn + i * step
		for j, v in ipairs{ { -0.29, -0.55 }, { -0.14, 0.45 }, { 0.14, 0.45 }, { 0.29, -0.55 } } do
			local b, q = a + v[1] * step, r + v[2] * m
			d[#d + 1] = ("%s%.1f %.1f"):format(i == 0 and j == 1 and "M" or "L", x + q * cos(b), y + q * sin(b))
		end
	end
	d[#d + 1] = "Z"
	-- openings between the spokes, the other way round so that they are holes
	local spokes, out, hub = n > 30 and 6 or n > 18 and 5 or 3, r - 2.2 * m, math.max(r * 0.3, 1.6 * m)
	if out > hub + 2 then
		for i = 0, spokes - 1 do
			local a0, a1 = turn + (i + 0.13) * 2 * pi / spokes, turn + (i + 0.87) * 2 * pi / spokes
			d[#d + 1] = ("M%.1f %.1f A%.1f %.1f 0 0 0 %.1f %.1f L%.1f %.1f A%.1f %.1f 0 0 1 %.1f %.1f Z"):format(
				x + out * cos(a1), y + out * sin(a1), out, out, x + out * cos(a0), y + out * sin(a0),
				x + hub * cos(a0), y + hub * sin(a0), hub, hub, x + hub * cos(a1), y + hub * sin(a1))
		end
	end
	d[#d + 1] = circle(x, y, math.max(1.5, m * 0.6), true)
	return table.concat(d, " ")
end

local function drawgears(c, x, y, R)
	local m = R / 62
	local turn = t * 0.02
	for i, g in ipairs(train) do
		if i > 1 then
			local was = train[i - 1]
			local far = (was.n + g.n) * m / 2
			x = x + far * cos(g.at)
			y = y + far * sin(g.at)
			-- a tooth of one is in a gap of the other, where they meet
			turn = g.at + pi + pi / g.n - (turn - g.at) * was.n / g.n
		end
		c:path(gear(x, y, g.n, m, turn), { color = brass .. (i % 2 == 0 and "38" or "50") })
	end
end

local stars = {}
do
	math.randomseed(7)
	for i = 1, 160 do stars[i] = { math.random(), math.random(), math.random() } end
end

-- The rim is the same as long as the window is as large.
local rim = {}
local function makerim(x, y, R)
	if rim.x == x and rim.y == y and rim.R == R then return rim end
	rim = { x = x, y = y, R = R }
	local fine, coarse = {}, {}
	for a = 0, 359 do
		local l = a % 30 == 0 and 40 or a % 10 == 0 and 13 or a % 5 == 0 and 9 or 5
		local s, k = sin(rad(a)), cos(rad(a))
		local d = ("M%.1f %.1f L%.1f %.1f"):format(x + (R - 2) * k, y - (R - 2) * s, x + (R - 2 - l) * k, y - (R - 2 - l) * s)
		if a % 10 == 0 then coarse[#coarse + 1] = d else fine[#fine + 1] = d end
	end
	rim.fine, rim.coarse = table.concat(fine, " "), table.concat(coarse, " ")
	return rim
end

function p.draw(c)
	local wide = p.w > p.h * 1.3
	local side = wide and math.min(290, p.w - p.h) or 0
	local x, y = (p.w - side) / 2, p.h / 2
	local R = math.max(60, math.min(p.w - side, p.h) / 2 - 14)

	for i, s in ipairs(stars) do
		local lit = 0.55 + 0.45 * sin(frames * 0.09 * (0.4 + s[3]) + i)
		c:rect(floor(s[1] * p.w), floor(s[2] * p.h), s[3] > 0.85 and 2 or 1, s[3] > 0.85 and 2 or 1,
			{ color = ("ffffff%02x"):format(floor(30 + 140 * lit * s[3])) })
	end
	if gears then drawgears(c, x, y, R) end

	-- the rim
	local r = makerim(x, y, R)
	c:path(circle(x, y, R) .. " " .. circle(x, y, R - 42) .. " " .. circle(x, y, R - 16), { width = 1.5, color = brass .. "c0" })
	c:path(r.fine, { width = 1, color = brass .. "90" })
	c:path(r.coarse, { width = 1.5, color = ivory .. "c0" })
	for i, s in ipairs(signs) do
		local a = rad(30 * i - 15)
		c:text(x + (R - 29) * cos(a), y - (R - 29) * sin(a), R > 200 and s:sub(1, 3):upper() or s:sub(1, 1),
			{ size = 11, align = "center", color = ivory .. "d0" })
	end

	-- orbits, all in one
	local first, last = R * 0.17, R - 62
	local orbits = {}
	for i = 1, #planets do orbits[i] = circle(x, y, first + (last - first) * (i - 1) / 7) end
	c:path(table.concat(orbits, " "), { width = 1, color = "ffffff26" })

	-- the sun, and its rays
	local rays = {}
	for i = 0, 23 do
		local a, l = i * pi / 12 + frames * 0.01, i % 2 == 0 and 0.115 or 0.09
		rays[#rays + 1] = ("%s%.1f %.1f L%.1f %.1f"):format(i == 0 and "M" or "L", x + R * l * cos(a), y + R * l * sin(a),
			x + R * 0.066 * cos(a + pi / 24), y + R * 0.066 * sin(a + pi / 24))
	end
	c:path(table.concat(rays, " ") .. " Z", { color = "f3a83c" })
	c:circle(x, y, R * 0.062, { color = "ffdf8a" })
	c:circle(x, y, R * 0.042, { color = "fff6d8" })

	local where = {}
	for i, q in ipairs(planets) do
		local l, d = place(q, t)
		local orbit = first + (last - first) * (i - 1) / 7
		local at = orbit * (1 + (d / q[4] - 1) * 0.35)	-- a hint of the ellipse
		local px, py = x + at * cos(l), y - at * sin(l)
		where[i] = { l = l, d = d, x = px, y = py }
		-- where it was: fading, behind it
		for k = 1, 7 do
			local a0, a1 = l - way * (k - 1) * 0.11, l - way * k * 0.11
			c:line(x + orbit * cos(a0), y - orbit * sin(a0), x + orbit * cos(a1), y - orbit * sin(a1),
				{ width = 2.6 - k * 0.25, color = q[2] .. ("%02x"):format(190 - 25 * k) })
		end
		local size = q[3] * math.max(0.6, R / 300)
		if i == chosen or p.over == "planet" .. i then
			c:circle(px, py, size + 6, { border = 1.5, color = i == chosen and ivory or faint })
		end
		if i == 6 then c:path(("M%.1f %.1f A%.1f %.1f -20 1 1 %.1f %.1f A%.1f %.1f -20 1 1 %.1f %.1f Z"):format(
			px - size * 1.8, py + size * 0.65, size * 1.92, size * 0.6, px + size * 1.8, py - size * 0.65,
			size * 1.92, size * 0.6, px - size * 1.8, py + size * 0.65), { width = 1.6, color = "c9b47fd0" }) end
		c:circle(px, py, size, { color = q[2] })
		c:circle(px - size * 0.3, py - size * 0.3, size * 0.45, { color = "ffffff50" })
		if i == 5 then
			c:line(px - size * 0.9, py - size * 0.2, px + size * 0.9, py - size * 0.2, { width = 1.5, color = "9a6a4590" })
			c:line(px - size * 0.85, py + size * 0.35, px + size * 0.85, py + size * 0.35, { width = 2, color = "9a6a4590" })
		elseif i == 3 then	-- the moon, by its mean longitude
			local m = rad(218.316 + 13.176396 * t)
			c:circle(px + (size + 6) * cos(m), py - (size + 6) * sin(m), 2, { color = "dddddd" })
		end
		c:click(px - 14, py - 14, 28, 28, "planet" .. i)
	end

	-- hands, from the sun to the one chosen
	local w = where[chosen]
	c:line(x + R * 0.12 * cos(w.l), y - R * 0.12 * sin(w.l), x + (R - 44) * cos(w.l), y - (R - 44) * sin(w.l), { width = 1, color = ivory .. "70" })
	c:circle(x + (R - 44) * cos(w.l), y - (R - 44) * sin(w.l), 3.5, { color = ivory })

	if side > 200 then
		local q, sx = planets[chosen], p.w - side + 6
		local sw = side - 24
		c:rect(sx, 16, sw, p.h - 32, { radius = 14, color = "10141fd8" })
		c:rect(sx, 16, sw, p.h - 32, { radius = 14, color = brass .. "70", border = 1 })
		c:text(sx + 18, 46, date(t), { size = 19, color = ivory, width = sw - 30 })
		c:text(sx + 18, 72, names[speed] .. (way < 0 and ", backwards" or ""), { size = 12, color = faint })
		for i = 1, #speeds do
			local on = i <= speed
			c:rect(sx + 18 + (i - 1) * (sw - 36) / #speeds, 88, (sw - 36) / #speeds - 4, 8,
				{ radius = 4, color = on and brass or "ffffff20", click = "speed" .. i })
		end
		c:circle(sx + 34, 130, 10, { color = q[2] })
		c:text(sx + 54, 130, q[1], { size = 22, color = ivory })
		local ex = where[3].d * cos(where[3].l) - w.d * cos(w.l)
		local ey = where[3].d * sin(where[3].l) - w.d * sin(w.l)
		local far = math.sqrt(ex * ex + ey * ey)
		local seen = math.deg(math.atan2(-ey, -ex)) % 360
		local rows = {
			{ "From the sun", ("%.3f au"):format(w.d) },
			{ "Longitude", ("%.1f°"):format(math.deg(w.l) % 360) },
			{ "Its year", q[4] < 2 and ("%.0f days"):format(365.25 * q[4] ^ 1.5) or ("%.1f years"):format(q[4] ^ 1.5) },
		}
		if chosen ~= 3 then
			rows[#rows + 1] = { "From us", ("%.3f au"):format(far) }
			rows[#rows + 1] = { "Its light takes", ("%.1f min"):format(far * 8.3168) }
			rows[#rows + 1] = { "Seen in", signs[floor(seen / 30) + 1] }
		end
		for i, l in ipairs(rows) do
			local ry = 142 + 24 * i
			c:text(sx + 18, ry, l[1], { size = 12, color = faint })
			c:text(sx + sw - 18, ry, l[2], { size = 13, color = ivory, align = "right" })
		end
		-- how far each is from us, over the year around now
		local top, h = 330, math.min(150, p.h - 330 - 130)
		if h > 50 then
			c:text(sx + 18, top - 12, "Distance from us, two years", { size = 11, color = faint })
			local d, most, all = {}, 0, {}
			for i = 0, 48 do
				local at = t + (i - 24) * 15.2
				local l1, d1 = place(q, at)
				local l2, d2 = place(planets[3], at)
				all[i] = chosen == 3 and d1 or math.sqrt(d1 ^ 2 + d2 ^ 2 - 2 * d1 * d2 * cos(l1 - l2))
				most = math.max(most, all[i])
			end
			for i = 0, 48 do
				d[#d + 1] = ("%s%.1f %.1f"):format(i == 0 and "M" or "L", sx + 18 + (sw - 36) * i / 48, top + h - h * all[i] / most)
			end
			local line = table.concat(d, " ")
			c:path(line .. (" L%.1f %.1f L%.1f %.1f Z"):format(sx + sw - 18, top + h, sx + 18, top + h), { color = q[2] .. "30" })
			c:path(line, { width = 2, color = q[2] })
			c:line(sx + sw / 2, top, sx + sw / 2, top + h, { width = 1, color = "ffffff50" })
		end
		for i, q2 in ipairs(planets) do	-- the eight, to choose
			local bx = sx + 18 + (i - 0.5) * (sw - 36) / 8
			c:circle(bx, p.h - 92, 9, { color = q2[2] .. (i == chosen and "ff" or "80"), click = "planet" .. i })
			if i == chosen then c:circle(bx, p.h - 92, 13, { border = 1.5, color = ivory }) end
		end
		c:text(sx + 18, p.h - 58, "wheel: speed   drag: time", { size = 11, color = faint, width = sw - 30 })
		c:text(sx + 18, p.h - 40, "space  n  r  g  h  q", { size = 11, color = faint, width = sw - 30 })
	else
		c:text(p.w / 2, p.h - 10, date(t), { size = 12, color = ivory, align = "center" })
	end
	ops = #c
	if numbers then c:text(12, 14, ("%d fps  %d commands"):format(fps, ops), { size = 11, color = faint }) end
end

local function tick()
	frames = frames + 1
	if os.time() ~= second then	-- there is no finer clock
		fps = math.max(1, floor((frames - base) / (os.time() - second) + 0.5))
		base = frames
		second = os.time()
	end
	if not held then t = t + way * speeds[speed] / math.max(fps, 4) end
	p:redraw()
end
every(50, tick)

local function set(n)
	speed = math.max(1, math.min(#speeds, n))
end
function p.wheel(_, w) set(speed + (w == "up" and 1 or -1)) end
function p.press(name, x) if name == "-" then held = x end end
function p.drag(name, x)
	if held then
		t = t + (x - held) * 2
		held = x
	end
end
function p.release() held = nil end
function p.click(name)
	local kind, n = name:match("^(%a+)(%d+)$")
	if kind == "planet" then chosen = tonumber(n) elseif kind == "speed" then set(tonumber(n)) end
end
function p.key(k)
	if k == "right" or k == "up" then set(speed + 1)
	elseif k == "left" or k == "down" then set(speed - 1)
	elseif k == "space" then
		if speed == 1 then speed = before else
			before = speed
			speed = 1
		end
	elseif k == "tab" then chosen = chosen % 8 + 1
	elseif k == "n" then t = now()
	elseif k == "r" then way = -way
	elseif k == "g" then gears = not gears
	elseif k == "h" then numbers = not numbers
	elseif k == "q" or k == "escape" then quit()
	elseif k:match("^[1-8]$") then chosen = tonumber(k) end
end
