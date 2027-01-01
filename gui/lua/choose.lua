-- Which file? In a window: p9ui :choose N shows the question N of /wm/choose,
-- which p9session has. Programs ask there, browsers by D-Bus's portals.
--
-- For a script, without a number: it prints what was chosen, a path a line, and
-- ends with 1 if nothing was.
--
--	f=$(p9ui :choose [-save NAME | -folder] [-many] [-title WORDS]
--		[-filter '*.png *.jpg'] [FOLDER])
--
-- Letters look for a name; / or ~ begin a path; backspace goes up. With many,
-- ctrl and shift mark more than one.

local ui = require "widgets"

local function quoted(s) return "'" .. s:gsub("'", "'\\''") .. "'" end
local q, number
do
	local i, rest = 1, {}
	local o = { kind = "open", filters = {}, filter = 0 }
	local function usage()
		io.stderr:write("usage: p9ui :choose [-save NAME | -folder] [-many] [-title WORDS] [-filter GLOBS] [FOLDER]\n")
		os.exit(2)
	end
	while arg[i] do
		local a = arg[i]
		if a == "-folder" then o.kind = "folder"
		elseif a == "-many" then o.many = true
		elseif (a == "-save" or a == "-title" or a == "-filter") and arg[i + 1] then
			i = i + 1
			if a == "-save" then o.kind, o.name = "save", arg[i]
			elseif a == "-title" then o.title = arg[i]
			else
				local g = {}
				for w in arg[i]:gmatch("%S+") do g[#g + 1] = w end
				o.filters[#o.filters + 1], o.filter = { name = arg[i], globs = g }, 1
			end
		elseif a:sub(1, 1) == "-" then usage()
		else rest[#rest + 1] = a end
		i = i + 1
	end
	if #rest > 1 then usage() end
	if rest[1] and rest[1]:match("^%d+$") then
		number = rest[1]
		q = json(wm.read("choose/" .. number .. "/question"))
		q.filters = q.filters or {}
	else
		q = o
		q.folder = rest[1]
	end
end
if q.kind == "save" then q.many = false end
local words = ({ open = { "Open a file", "Open" }, save = { "Save as", "Save" }, folder = { "Choose a folder", "Choose" } })[q.kind]
local title = (q.title or "") ~= "" and q.title or words[1]
local accept = (q.accept or "") ~= "" and q.accept or words[2]

-- ---- places ----

local home = os.getenv("HOME") or "/"
local function dirof(var, other)
	local d = os.getenv(var) or ""
	return d ~= "" and d or home .. "/" .. other
end
local places = { { "Home", home } }
do
	local own = {}
	local f = io.open(dirof("XDG_CONFIG_HOME", ".config") .. "/user-dirs.dirs")
	if f then
		for k, d in (f:read("*a") or ""):gmatch('XDG_(%u+)_DIR="([^"\n]+)"') do
			own[k] = d:gsub("^%$HOME", function() return home end)
		end
		f:close()
	end
	for _, p in ipairs{ { "DOWNLOAD", "Downloads" }, { "DOCUMENTS", "Documents" }, { "PICTURES", "Pictures" }, { "MUSIC", "Music" }, { "VIDEOS", "Videos" } } do
		local d = (own[p[1]] or home .. "/" .. p[2]):gsub("(.)/+$", "%1")
		if d ~= home and files(d) then places[#places + 1] = { d:match("[^/]*$"), d } end
	end
	local media = "/run/media/" .. (os.getenv("USER") or "")
	for _, f in ipairs(files(media) or {}) do
		if f.dir then places[#places + 1] = { f.name, media .. "/" .. f.name } end
	end
	places[#places + 1] = { "Everything", "/" }
end

-- ---- the folder that shows ----

local dir, list, s = nil, {}, {}
local path, name = ui.entry(""), ui.entry(q.name or "")
local hidden, problem = false, nil
local win
local function join(d, n) return (d == "/" and "" or d) .. "/" .. n end
local function clean(p)	-- a path as typed, without . and ..
	p = p:gsub("^~", function() return home end)
	if p:sub(1, 1) ~= "/" then p = join(dir or "/", p) end
	local t = {}
	for w in p:gmatch("[^/]+") do
		if w == ".." then table.remove(t) elseif w ~= "." then t[#t + 1] = w end
	end
	return "/" .. table.concat(t, "/")
end
local function go(d, sel)	-- sel: the name to be on
	local f = q.filters[q.filter]
	local l, err = files(d, f and f.globs, hidden)
	if not l then problem = err return false end
	dir, list, s, problem = d, l, {}, nil
	ui.setentry(path, d)
	for i, e in ipairs(list) do
		if e.name == sel then s.sel, s.show, s.marked, s.from = i, i, { [i] = true }, i end
	end
	return true
end
local function again() go(dir, s.sel and list[s.sel] and list[s.sel].name) end
local function up()
	if dir ~= "/" then go(dir:match("^(.*)/[^/]*$"):gsub("^$", "/"), dir:match("[^/]*$")) end
end

-- ---- the answer ----

local last = dirof("XDG_CACHE_HOME", ".cache") .. "/p9wm/folder"	-- where one was chosen
local function answer(t)
	os.execute("mkdir -p " .. quoted((last:match("^(.*)/"))))
	local f = io.open(last, "w")
	if f then f:write(dir, "\n") f:close() end
	if not number then
		for _, p in ipairs(t) do print(p) end
		quit()
	end
	local ok, err = pcall(function()
		local ctl = "choose/" .. number .. "/ctl"
		for _, p in ipairs(t) do wm.write(ctl, "pick " .. p) end
		wm.write(ctl, "answer " .. (q.filter or 0))
	end)
	if not ok then io.stderr:write("p9ui :choose: ", tostring(err), "\n") end
	quit()
end
local function none() if number then quit() else os.exit(1) end end

local function marked()
	local t = {}
	for i, e in ipairs(list) do
		if q.many and s.marked and s.marked[i] or not q.many and s.sel == i then t[#t + 1] = e end
	end
	return t
end

local function save(p)
	p = clean(p)
	if files(p) then
		go(p)
		ui.setentry(name, "")
		return
	end
	local parent = p:match("^(.*)/[^/]*$"):gsub("^$", "/")
	if not files(parent) then problem = "There is no folder " .. parent return end
	local f = io.open(p)
	if not f then return answer{ p } end
	f:close()
	ui.ask{ title = title, head = "Replace " .. p:match("[^/]*$") .. "?", text = "It is there already, and what is in it will be lost.",
		buttons = { { "Cancel" }, { "Replace", function() answer{ p } end, primary = true } } }
end

local function accepted()
	if q.kind == "save" then
		if name.text:match("^%s*$") then problem = "It needs a name" return end
		return save(name.text)
	end
	local t, l = marked(), {}
	if q.kind == "folder" then
		for _, e in ipairs(t) do if e.dir then l[#l + 1] = join(dir, e.name) end end
		return answer(#l > 0 and l or { dir })
	end
	if #t == 1 and t[1].dir then return go(join(dir, t[1].name)) end
	for _, e in ipairs(t) do if not e.dir then l[#l + 1] = join(dir, e.name) end end
	if #l == 0 then problem = "Choose a file" return end
	answer(l)
end

local function typed(p)	-- in the line at the top
	p = clean(p)
	if go(p) then win.entry = nil return end
	if q.kind == "save" then return save(p) end
	local f = q.kind == "open" and io.open(p)
	if f then
		f:close()
		answer{ p }
	end
end

local function newfolder()
	ui.ask{ title = title, head = "New folder", entry = "", buttons = { { "Cancel" }, { "Make", function(n)
		if (n or "") == "" then return end
		local p = clean(n)
		if os.execute("mkdir " .. quoted(p) .. " 2>/dev/null") == 0 then go(p) else problem = "It can't be made" end
		win:redraw()
	end, primary = true } } }
end

-- ---- the window ----

local function size(n)
	if n < 1000 then return n .. " B" end
	for _, u in ipairs{ "kB", "MB", "GB", "TB" } do
		n = n / 1000
		if n < 999.5 or u == "TB" then return (n < 9.95 and "%.1f %s" or "%.0f %s"):format(n, u) end
	end
end
local today = os.date("%Y-%m-%d")
local function when(t)
	local d = os.date("%Y-%m-%d", t)
	return d == today and os.date("%H:%M", t) or d
end

local function draw(u)
	u:button(12, 12, 36, 28, "Up", up, { off = dir == "/" })
	u:entry(54, 12, u.w - 54 - (q.kind == "open" and 12 or 114), 28, path, { focus = false, enter = typed })
	if q.kind ~= "open" then u:button(u.w - 108, 12, 96, 28, "New folder", newfolder) end
	for i, p in ipairs(places) do
		if 52 + i * 28 < u.h - 80 then
			u:button(12, 24 + i * 28, 124, 26, p[1], function() go(p[2]) win.entry = nil end, { flat = true, on = p[2] == dir, align = "left" })
		end
	end
	local bottom = u.h - 52 - (q.kind == "save" and 38 or 0)
	local x, w = 144, u.w - 156
	u:rows(x, 52, w, bottom - 52, s, { n = #list, row = 26, many = q.many,
		pick = function(i)
			if q.kind == "save" then
				if not list[i].dir then ui.setentry(name, list[i].name) end
			else win.entry = nil end
		end,
		open = function(i)
			if list[i].dir then go(join(dir, list[i].name)) elseif q.kind ~= "folder" then s.marked = { [i] = true } accepted() end
		end,
		draw = function(i, rx, y, rw, h, chosen)
			local e = list[i]
			local ink = chosen and theme.ink or nil
			local faint = ink or theme.dim
			if e.dir then
				u.c:path("M3 6H10L12 8H21V19H3Z", { at = { rx + 7, y + 4 }, scale = 0.75, color = ink or theme.accent })
			end
			u:text(rx + 32, y + h / 2, e.name, { width = rw - 200, color = not e.dir and q.kind == "folder" and faint or ink })
			if not e.dir then u:text(rx + rw - 90, y + h / 2, size(e.size), { align = "right", size = 11, color = faint, width = 70 }) end
			u:text(rx + rw - 8, y + h / 2, when(e.time), { align = "right", size = 11, color = faint, width = 76 })
		end })
	if #list == 0 then u:text(x + w / 2, 90, "Nothing here", { align = "center", color = theme.dim }) end
	if q.kind == "save" then
		u:text(12, bottom + 22, "Name", { bold = true })
		u:entry(x, bottom + 8, w, 28, name, { enter = accepted })
	end
	local y = u.h - 40
	u:check(12, y + 14, "Hidden files", hidden, function(v) hidden = v again() end)
	if problem then
		u:text(x, y + 14, problem, { color = theme.urgent, width = u.w - x - 220 })
	elseif #q.filters > 0 then
		local items = {}
		for i, f in ipairs(q.filters) do items[i] = { i, f.name ~= "" and f.name or table.concat(f.globs, " ") } end
		u:combo(x, y, 180, 28, q.filter, items, function(v) q.filter = v again() end)
	end
	local aw = math.max(86, math.min(160, textwidth(accept, { size = 13 }) + 28))
	u:button(u.w - 12 - aw, y, aw, 28, accept, accepted, { primary = true })
	u:button(u.w - 20 - aw - 86, y, 86, 28, "Cancel", none)
end

local look, looked = "", nil	-- letters typed, for a name
local function key(k, mods)
	if k == "ctrl-l" then win.entry = path ui.markall(path) return true end
	if k == "ctrl-." then hidden = not hidden again() return true end
	local typing = win.entry ~= nil
	if not typing or k == "up" or k == "down" or k == "pageup" or k == "pagedown" then
		if ui.rowkey(s, #list, k, mods) then return true end
	end
	if typing then
		if k == "escape" and win.entry == path then ui.setentry(path, dir) win.entry = nil return true end
		return false
	end
	if k == "backspace" or k == "left" then up() return true end
	if k == "right" then
		local e = s.sel and list[s.sel]
		if e and e.dir then go(join(dir, e.name)) end
		return true
	end
	if k == "/" or k == "~" then win.entry = ui.setentry(path, k) return true end
	if mods.ctrl or mods.alt or mods.super or #ui.chars(k) ~= 1 then return false end
	look = look .. k:lower()
	cancel(looked or "")
	looked = after(1000, function() look = "" end)
	for i, e in ipairs(list) do
		if e.name:lower():sub(1, #look) == look then
			s.sel, s.show, s.marked, s.from = i, i, { [i] = true }, i
			break
		end
	end
	return true
end

local function lastfolder()
	local f = io.open(last)
	local d = f and f:read("*l")
	if f then f:close() end
	return d
end
local function first(d) return (d or "") ~= "" and go(clean(d), q.kind == "open" and q.name or nil) end
if not (first(q.folder) or first(lastfolder()) or first(home)) then first("/") end
problem = nil
if q.kind == "save" then	-- all but the ending, to type another
	local stem = #ui.chars(name.text:match("^(.+)%.[^.]*$") or name.text)
	name.mark, name.at = stem > 0 and 0 or nil, stem
end
win = ui.window{ title = title, size = { 740, 480 }, draw = draw, key = key, enter = accepted, escape = none, closed = none }

if number then	-- we have its event open while we show it; nobody asks any more: gone
	local there
	wm.follow("choose/" .. number .. "/event", function(l)
		if l == "gone" or there and not l then quit() end
		there = true
	end)
	after(3000, function() if not there then quit() end end)
end
