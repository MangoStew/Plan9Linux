-- The power menu: p9ui :power. Arrows and return, a letter, or a click;
-- escape or a click elsewhere: nothing.
--
-- Suspend and what is below it are by loginctl or, where there is no logind,
-- by sudo, which must then allow it without a password. In sudoers:
--	%wheel ALL=(root) NOPASSWD: /usr/bin/poweroff, /usr/bin/reboot, /usr/bin/tee /sys/power/state

local p

-- say shows what went wrong, until a key or a click.
local function say(title, words)
	local q = panel{ size = { 520, 96 }, keyboard = true, reserve = -1 }
	function q.draw(c)
		c:rect(0, 0, q.w, q.h, { radius = 20, color = theme.bg, click = "all" })
		c:rect(0, 0, q.w, q.h, { radius = 20, color = theme.urgent, border = 2 })
		c:text(q.w / 2, 34, title, { align = "center", size = 16, width = q.w - 40 })
		c:text(q.w / 2, 62, words, { align = "center", color = theme.dim, width = q.w - 40 })
	end
	function q.key() quit() end
	function q.click() quit() end
	function q.away() quit() end
end

local function system(name, verb, plain)
	return function()
		local f = io.popen("{ if command -v loginctl >/dev/null; then loginctl " .. verb ..
			"; else " .. plain .. "; fi && echo ok; } 2>&1")
		local out = f:read("*a")
		f:close()
		if out:match("ok%s*$") then return end
		say(name .. " didn't work", out:match("([^\n]*)%s*$"))
		return true
	end
end

-- Icons are 24 by 24, lines 2 thick.
local items = {
	{ "Lock", "l", "M7 11 V7 A5 5 0 0 1 17 7 V11 M5 11 H19 V21 H5 Z",
		function()
			local ok, e = pcall(wm.write, "ctl", "lock")
			if ok then return end
			say("Lock didn't work", (tostring(e):gsub("^.-can't lock: ", "")))
			return true
		end },
	{ "Log out", "o", "M9 21 H4 V3 H9 M16 17 L21 12 L16 7 M21 12 H9",
		function()
			-- without p9session there is only p9wm to end
			if not pcall(wm.write, "session/ctl", "logout") then wm.write("ctl", "quit") end
		end },
	{ "Suspend", "s", "M21 13 A9 9 0 1 1 11 3 A7 7 0 0 0 21 13 Z",
		system("Suspend", "suspend", "echo mem | sudo -n tee /sys/power/state >/dev/null") },
	{ "Restart", "r", "M20 13 A8 8 0 1 1 17.7 6.3 L20 8.5 M20 3.5 V8.5 H15",
		system("Restart", "reboot", "sudo -n reboot") },
	{ "Shut down", "d", "M12 3 V12 M17.7 6.3 A8 8 0 1 1 6.3 6.3",
		system("Shut down", "poweroff", "sudo -n poweroff") },
}

local tile, gap, pad = 104, 8, 16
local sel = 1
p = panel{
	size = { 2 * pad + #items * (tile + gap) - gap, 2 * pad + tile },
	keyboard = true, reserve = -1,
}

function p.draw(c)
	c:rect(0, 0, p.w, p.h, { radius = 20, color = theme.bg })
	c:rect(0, 0, p.w, p.h, { radius = 20, color = theme.border, border = 2 })
	for i, it in ipairs(items) do
		local x = pad + (i - 1) * (tile + gap)
		local ink = theme.fg
		if i == sel then
			c:rect(x, pad, tile, tile, { radius = 12, color = theme.accent })
			ink = theme.ink
		end
		c:path(it[3], { at = { x + tile / 2 - 18, pad + 18 }, scale = 1.5, width = 2.5, color = ink })
		c:text(x + tile / 2, pad + 80, it[1], { align = "center", color = ink, width = tile - 8 })
		c:click(x, pad, tile, tile, i)
	end
end

local function choose(i)
	p:close()	-- first: the lock, or the next session, shouldn't have it on top
	if not items[i][4]() then quit() end	-- or it has something to say
end

local function move(d)
	sel = (sel - 1 + d) % #items + 1
	p:redraw()
end

function p.key(k)
	if k == "escape" then quit()
	elseif k == "left" or k == "up" then move(-1)
	elseif k == "right" or k == "down" or k == "tab" then move(1)
	elseif k == "return" or k == "space" then choose(sel)
	else
		for i, it in ipairs(items) do
			if k == it[2] then choose(i) end
		end
	end
end

function p.enter(name) sel = tonumber(name) p:redraw() end
function p.click(name) if tonumber(name) then choose(tonumber(name)) end end
function p.away() quit() end

-- another takes over
wm.on(function(l) if l == "tell power quit" then quit() end end)
