-- The login screen: p9ui :login, which p9greet starts. It uses /wm/login
-- (gui/session/p9greet/main.go) and nothing else.
--
-- Keys: type, return; up and down another user; tab the other field, where
-- the name is typed; escape clears; f1 the session; f2 to f4 as the buttons.

local function lines(file)
	local t = {}
	local all = wm.read("login/" .. file)	-- apart: gopher-lua gets it wrong in the for
	for l in all:gmatch("[^\n]+") do
		t[#t + 1] = l
	end
	return t
end

local users, sessions, last = {}, lines("sessions"), lines("last")
for _, l in ipairs(lines("users")) do
	local name, full = l:match("^([^\t]*)\t?(.*)$")
	users[#users + 1] = { name = name, full = full ~= "" and full or name }
end
users[#users + 1] = { name = "", full = "Someone else", typed = true }
local who, session = 1, 1
for i, u in ipairs(users) do if u.name == last[1] then who = i end end
if last[1] and users[who].name ~= last[1] then
	who = #users
	users[who].name = last[1]
end
for i, s in ipairs(sessions) do if s == last[2] then session = i end end

-- What is typed, as characters: backspace takes a whole one.
local secret = {}
local question		-- greetd's, when it isn't the first; { words, shown }
local naming = users[who].typed and users[who].name == ""
local message, bad = "", false
local said		-- greetd said why, in words
local busy = false	-- until greetd answers
local card, foot, clock

local function send(m)
	local ok, err = pcall(wm.write, "login/ctl", m)
	if not ok then
		busy, bad, message = false, true, "The login service doesn't answer"
		io.stderr:write(tostring(err), "\n")
	end
	return ok
end

local function pick(i)
	if busy or question then return end
	who = (i - 1) % #users + 1
	secret, message = {}, ""
	naming = users[who].typed and users[who].name == ""
	card:redraw()
end

local function go()
	if busy then return end
	if naming then
		if users[who].name ~= "" then naming = false end
	elseif question then
		busy, question = true, nil
		message = ""
		local s = table.concat(secret)
		secret = {}
		send("answer " .. s)
	else
		busy, bad, message = true, false, "Just a moment"
		send("user " .. users[who].name)	-- the secret goes with the first question
	end
	card:redraw()
end

local first = true	-- the question that comes is the first
wm.follow("login/event", function(l)
	if not l then return end
	local what, rest = l:match("^(%S+) ?(.*)$")
	if what == "ask" and first then
		first = false
		local s = table.concat(secret)
		secret = {}
		send("answer " .. s)
	elseif what == "ask" or what == "show" then
		first, busy, secret = false, false, {}
		question = { words = rest, shown = what == "show" }
	elseif what == "say" or what == "error" then
		message, bad = rest, what == "error"
		said = true
	elseif what == "denied" then
		if not said then message, bad = "That isn't right. Try again", true end
		first, busy, question, secret, said = true, false, nil, {}, nil
	elseif what == "ready" then
		message, bad = "Welcome", false
		send("start " .. (sessions[session] or ""))
	end
	card:redraw()
end)

local W, H = 380, 292
card = panel{ size = { W, H }, keyboard = true, reserve = -1 }

function card.draw(c)
	c:rect(0, 0, W, H, { radius = 20, color = theme.bg })
	c:rect(0, 0, W, H, { radius = 20, color = theme.border, border = 2 })
	local u = users[who]
	c:circle(W / 2, 62, 34, { color = theme.accent })
	if u.typed then
		c:path("M12 11 A4 4 0 1 0 12 3 A4 4 0 1 0 12 11 M4 21 A8 7 0 0 1 20 21",
			{ at = { W / 2 - 18, 43 }, scale = 1.5, width = 2.5, color = theme.ink })
	else
		c:text(W / 2, 62, u.full:match("^[%z\1-\127\194-\244][\128-\191]*"):upper(), { align = "center", size = 30, color = theme.ink })
	end
	if #users > 1 and not question then
		c:path("M15 5 L8 12 L15 19", { at = { 40, 50 }, width = 2.5, color = theme.dim })
		c:path("M9 5 L16 12 L9 19", { at = { W - 64, 50 }, width = 2.5, color = theme.dim })
		c:click(28, 38, 48, 48, "before")
		c:click(W - 76, 38, 48, 48, "after")
	end
	local name = u.typed and u.name ~= "" and u.name or u.full
	c:text(W / 2, 124, name, { align = "center", size = 18, width = W - 60, click = u.typed and "name" or nil })

	-- the field: a name, a password, or what else is asked
	local x, y, w, h = 40, 156, W - 80, 46
	c:rect(x, y, w, h, { radius = 12, color = "00000050" })
	c:rect(x, y, w, h, { radius = 12, color = busy and theme.border or bad and theme.urgent or theme.accent, border = 2 })
	local hint = naming and "Name" or question and question.words or "Password"
	local text = naming and u.name or question and question.shown and table.concat(secret)
	if busy then
		c:text(W / 2, y + h / 2, "...", { align = "center", color = theme.dim })
	elseif text and text ~= "" then
		c:text(W / 2, y + h / 2, text, { align = "center", size = 16, width = w - 24 })
	elseif #secret > 0 then
		local n = math.min(#secret, 18)
		for i = 1, n do c:circle(W / 2 + (i - (n + 1) / 2) * 14, y + h / 2, 4, { color = theme.fg }) end
	else
		c:text(W / 2, y + h / 2, hint, { align = "center", color = theme.dim, width = w - 24 })
	end
	c:text(W / 2, 226, message, { align = "center", size = 13, color = bad and theme.urgent or theme.dim, width = W - 40 })
	if sessions[session] then
		c:text(W / 2, 262, sessions[session] .. (#sessions > 1 and "  (F1)" or ""),
			{ align = "center", size = 13, color = card.over == "session" and theme.fg or theme.dim, width = W - 60, click = "session" })
	end
end

local function nextsession()
	if #sessions > 0 then session = session % #sessions + 1 end
	card:redraw()
end

local powers = {
	{ "Suspend", "suspend", "M21 13 A9 9 0 1 1 11 3 A7 7 0 0 0 21 13 Z" },
	{ "Restart", "reboot", "M20 13 A8 8 0 1 1 17.7 6.3 L20 8.5 M20 3.5 V8.5 H15" },
	{ "Shut down", "poweroff", "M12 3 V12 M17.7 6.3 A8 8 0 1 1 6.3 6.3" },
}
local sure	-- which was pressed once

local function power(i)
	if busy or question then return end	-- greetd is at the login
	if sure == i then
		sure = nil
		send(powers[i][2])
	else
		sure = i
		after(4000, function() if sure == i then sure = nil foot:redraw() end end)
	end
	foot:redraw()
end

function card.key(k)
	if k == "f1" then return nextsession() end
	for i = 1, #powers do if k == "f" .. (i + 1) then return power(i) end end
	if busy then return end
	local u = users[who]
	if k == "return" then return go() end
	if k == "up" then return pick(who - 1) end
	if k == "down" then return pick(who + 1) end
	if k == "tab" then
		if u.typed and not question then naming = not naming or u.name == "" end
	elseif k == "escape" and question then
		busy, question, secret = true, nil, {}
		said, message, bad = true, "", false
		send("cancel")
	elseif k == "escape" or k == "ctrl-u" then
		secret = {}
		if naming then u.name = "" end
	elseif k == "backspace" then
		if naming then u.name = u.name:gsub("[^\128-\191][\128-\191]*$", "") else secret[#secret] = nil end
	else
		if k == "space" then k = " " end
		if not k:match("^[%z\1-\127\194-\244][\128-\191]*$") then return end	-- "home", "f7"
		if naming then
			if k ~= " " then u.name = u.name .. k end
		elseif #secret < 500 then
			secret[#secret + 1] = k
		end
		if not question then message, bad = "", false end
	end
	card:redraw()
end

function card.click(name)
	if name == "before" then pick(who - 1)
	elseif name == "after" then pick(who + 1)
	elseif name == "session" then nextsession()
	elseif name == "name" and not busy and not question then
		naming = true
		card:redraw()
	end
end
function card.enter() card:redraw() end
function card.leave() card:redraw() end

clock = panel{ size = { 600, 150 }, anchor = "top", margin = { 36, 0, 0, 0 }, reserve = -1, layer = "top" }
function clock.draw(c)
	c:text(300, 55, os.date("%H:%M"), { align = "center", size = 88 })
	c:text(300, 125, os.date("%A, ") .. tonumber(os.date("%d")) .. os.date(" %B"), { align = "center", size = 18 })
end
local function tick()
	clock:redraw()
	after((60 - os.time() % 60) * 1000 + 50, tick)
end
after((60 - os.time() % 60) * 1000 + 50, tick)

local host = lines("host")[1] or ""
foot = panel{ size = { 520, 56 }, anchor = "bottom", margin = { 0, 0, 24, 0 }, reserve = -1 }
function foot.draw(c)
	c:rect(0, 0, foot.w, foot.h, { radius = 16, color = theme.bg })
	c:text(20, 28, host, { color = theme.dim, width = 130 })
	for i, p in ipairs(powers) do
		local x = 160 + (i - 1) * 118
		local ink = sure == i and theme.urgent or foot.over == tostring(i) and theme.fg or theme.dim
		c:path(p[3], { at = { x, 18 }, scale = 0.8, width = 2, color = ink })
		c:text(x + 28, 28, sure == i and "Sure?" or p[1], { size = 13, color = ink, width = 84 })
		c:click(x - 6, 6, 114, 44, i)
	end
end
function foot.enter() foot:redraw() end
function foot.leave() foot:redraw() end
function foot.click(name) if tonumber(name) then power(tonumber(name)) end end
