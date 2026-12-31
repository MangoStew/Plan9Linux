-- The launcher: p9ui :menu. Type some of a name, and return runs it.
--
--	p9ui :menu			the applications, and the commands in $PATH
--	ls | p9ui :menu -dmenu		choose a line of standard input; it is printed
--
-- The letters needn't be next to each other (ffx: Firefox), and what is used
-- often comes first. If nothing matches, return runs what was typed, by sh
-- (with -dmenu, prints it); ctrl-t does so whatever matches.
--
-- It also has, without -dmenu:
--	2*(3+4)		what that is; return copies it. + - * / ^ %, pi, sqrt, sin, cos, tan,
--			asin, acos, atan, ln, log (base 10), exp, abs, floor, ceil, round,
--			min, max; angles are in radians
--	:heart		emoji and signs by name; return copies one
--	/report		files and directories in $HOME, but hidden ones; return opens it
--
-- Up, down, ctrl-p, ctrl-n, tab, page up and down, the wheel: choose. ctrl-u:
-- begin again; ctrl-w: a word less; ctrl-v: the snarf buffer. Escape, or a
-- click elsewhere: nothing, and with -dmenu exit status 1. So does the event
-- "tell menu quit" (wm.tell in p9wm's Lua).
--
-- Also: -prompt WORDS, -output MONITOR (else where the pointer is), -width N,
-- -lines N, -fontsize N, and -terminal COMMAND, which runs another in one.

local opt = { width = 560, lines = 10, fontsize = 16, terminal = "kitty", prompt = "", output = "" }
do
	local i = 1
	while arg[i] do
		local k = arg[i]:match("^%-%-?(%l+)$")
		if k == "dmenu" then
			opt.dmenu = true
		else
			local v = arg[i + 1]
			if type(opt[k]) == "number" then v = tonumber(v) end
			if opt[k] == nil or v == nil then
				io.stderr:write("p9ui :menu: what is ", arg[i], "? p9ui :menu -h lists the options\n")
				os.exit(2)
			end
			opt[k] = v
			i = i + 1
		end
		i = i + 1
	end
	if opt.prompt == "" then opt.prompt = opt.dmenu and "choose" or "run, or  2+3  :emoji  /file" end
end

local function quoted(s) return "'" .. s:gsub("'", "'\\''") .. "'" end

-- ---- what there is ----

-- A desktop file is a line: id, file, then the keys below; none if it isn't for
-- menus, or not here. The first directory that has one wins, even if only to
-- say that it is hidden.
local findapps = [[
set -f; IFS=:
for d in "${XDG_DATA_HOME:-$HOME/.local/share}" ${XDG_DATA_DIRS:-/usr/local/share:/usr/share}; do
	[ -n "$d" ] && [ -d "$d/applications" ] && set -- "$@" "$d/applications"
done
[ $# = 0 ] || find -L "$@" -name '*.desktop' -type f 2>/dev/null | awk '
function get(k) { return K[k "[" lang "]"] != "" ? K[k "[" lang "]"] : K[k "[" short "]"] != "" ? K[k "[" short "]"] : K[k] }
function among(k,  a, n, i) {
	n = split(K[k], a, ";")
	for (i = 1; i <= n; i++) if (a[i] != "" && index(":" ENVIRON["XDG_CURRENT_DESKTOP"] ":", ":" a[i] ":")) return 1
	return 0
}
BEGIN {
	lang = ENVIRON["LC_ALL"]
	if (lang == "") lang = ENVIRON["LC_MESSAGES"]
	if (lang == "") lang = ENVIRON["LANG"]
	sub(/\..*/, "", lang); short = lang; sub(/_.*/, "", short)
}
{
	f = id = $0
	sub(/^.*\/applications\//, "", id); gsub(/\//, "-", id)
	if (id in seen) next
	seen[id] = 1; split("", K); on = 0
	while ((getline l < f) > 0) {
		gsub(/^[ \t\r]+|[ \t\r]+$/, "", l); gsub(/\t/, " ", l)
		if (l ~ /^\[/) { on = l == "[Desktop Entry]"; continue }
		p = index(l, "=")
		if (!on || p < 2 || l ~ /^#/) continue
		k = substr(l, 1, p - 1); v = substr(l, p + 1)
		sub(/ +$/, "", k); sub(/^ +/, "", v); K[k] = v
	}
	close(f)
	if (K["Type"] != "Application" || K["NoDisplay"] == "true" || K["Hidden"] == "true") next
	if (K["OnlyShowIn"] != "" && !among("OnlyShowIn") || among("NotShowIn")) next
	about = get("GenericName"); if (about == "") about = get("Comment")
	print id "\t" f "\t" get("Name") "\t" about "\t" get("Keywords") "\t" K["Name"] "\t" get("GenericName") \
		"\t" K["Exec"] "\t" K["Icon"] "\t" K["Path"] "\t" K["Terminal"] "\t" K["TryExec"]
}']]

local findcommands = [[
set -f; IFS=:
find -L $PATH -maxdepth 1 ! -name '.*' -type f -perm /111 2>/dev/null | sed 's|.*/||' | LC_ALL=C sort -u | LC_ALL=C sort -f]]

-- They look while the panel opens.
local apps, commands
if not opt.dmenu then
	apps, commands = io.popen(findapps), io.popen(findcommands)
end

local function linesof(f)
	local all, t = f:read("*a") or "", {}
	if all ~= "" and all:sub(-1) ~= "\n" then all = all .. "\n" end
	for l in all:gmatch("([^\n]*)\n") do t[#t + 1] = l end
	return t
end

local escapes = { s = " ", n = "\n", t = "\t", r = "\r", ["\\"] = "\\" }
local function unescape(s) return (s:gsub("\\(.)", escapes)) end

-- words splits an Exec line, whose %f, %U and so on have nothing to name here.
local function words(s, name, icon, file)
	local argv, w, inside = {}, nil, false	-- w: the word so far
	local i = 1
	while i <= #s do
		local c = s:sub(i, i)
		if c == '"' then
			inside, w = not inside, w or ""
		elseif inside and c == "\\" and i < #s then
			i = i + 1
			w = w .. s:sub(i, i)
		elseif not inside and c:match("[ \t\n]") then
			if w then argv[#argv + 1] = w end
			w = nil
		elseif c == "%" and i < #s then
			i = i + 1
			c = s:sub(i, i)
			local is = c == "%" and "%" or c == "c" and name or c == "k" and file
			if is then
				w = (w or "") .. is
			elseif c == "i" and icon ~= "" and not w then
				argv[#argv + 1] = "--icon"
				argv[#argv + 1] = icon
			end
		else
			w = (w or "") .. c
		end
		i = i + 1
	end
	if w then argv[#argv + 1] = w end
	return argv
end

-- A name to search in, and the same in small letters, byte for byte.
local function lower(s)
	local low = s:lower()
	return #low == #s and low or s
end

local usagefile = (os.getenv("XDG_CACHE_HOME") or "") ~= "" and os.getenv("XDG_CACHE_HOME") or os.getenv("HOME") .. "/.cache"
local filelist = usagefile .. "/p9menu-files"
usagefile = usagefile .. "/p9menu"	-- its name when it was a program
local usage = {}	-- how often each id was run

local function readusage()
	local f = io.open(usagefile)
	if not f then return end
	for _, l in ipairs(linesof(f)) do
		local n, id = l:match("^(%d+) (.+)$")
		if n and tonumber(n) > 0 then usage[id] = tonumber(n) end
	end
	f:close()
end

local function remember(id)
	usage[id] = (usage[id] or 0) + 1
	local t = {}
	for k, n in pairs(usage) do t[#t + 1] = n .. " " .. k .. "\n" end
	os.execute("umask 077; mkdir -p " .. quoted(usagefile:match("^(.*)/")))
	local new = usagefile .. ".new"	-- not by popen: gopher-lua never ends what it writes to
	local f = assert(io.open(new, "w"))
	f:write(table.concat(t))
	f:close()
	assert(os.rename(new, usagefile))
end

local function load()
	local items = {}
	if opt.dmenu then
		for _, l in ipairs(linesof(io.stdin)) do items[#items + 1] = { name = l, low = lower(l) } end
		return items
	end
	readusage()
	local names, have = linesof(commands), {}
	for _, n in ipairs(names) do have[n] = true end
	for _, l in ipairs(linesof(apps)) do
		local f = {}
		l = l .. "\t"
		for v in l:gmatch("([^\t]*)\t") do f[#f + 1] = v end
		for i = 3, #f do f[i] = unescape(f[i]) end
		local id, file, name, about, keywords, plain, generic, run, icon, dir, terminal, try = unpack(f)
		local argv = words(run, name, icon, file)
		local here = try == "" or have[try] or try:find("/", 1, true) and os.execute("[ -x " .. quoted(try) .. " ]") == 0
		if here and name ~= "" and argv[1] then
			local also = {}
			local function add(s) if s ~= "" then also[#also + 1] = { s, lower(s) } end end
			for k in keywords:gmatch("[^;]+") do add(k) end
			add(plain) add(generic) add(argv[1]:match("[^/]*$"))
			items[#items + 1] = { id = id, name = name, low = lower(name), about = about, also = also,
				argv = argv, icon = icon, dir = dir, terminal = terminal == "true", used = usage[id] or 0 }
		end
	end
	-- what is used often, then applications, then commands, which are sorted
	local rest = {}
	for _, n in ipairs(names) do
		local it = { id = n, name = n, low = lower(n), argv = { n }, command = true, used = usage[n] or 0 }
		if it.used > 0 then items[#items + 1] = it else rest[#rest + 1] = it end
	end
	table.sort(items, function(a, b)
		if a.used ~= b.used then return a.used > b.used end
		if a.command ~= b.command then return not a.command end
		if a.low ~= b.low then return a.low < b.low end
		return a.id < b.id
	end)
	for _, it in ipairs(rest) do items[#items + 1] = it end
	return items
end

-- ---- the search ----

local whole = 1000	-- the least score if the letters are together

local function starts(s, i)	-- a word
	if i == 1 then return true end
	local was = s:sub(i - 1, i - 1)
	return not was:match("[%w\128-\255]") or was:match("%l") and s:sub(i, i):match("%u")
end

-- score says how well w, in small letters, matches s: more is better, nil not
-- at all. low is s in small letters. If there is a hit, the places go there.
local function score(w, s, low, hit)
	local short = 100 - math.min(#s, 100)	-- the shorter the better
	local best, from
	local i = low:find(w, 1, true)
	while i do
		local v = whole
		if i == 1 then v = #w == #low and v + 1000 or v + 500 elseif starts(s, i) then v = v + 300 end
		if not best or v > best then best, from = v, i end
		i = low:find(w, i + 1, true)
	end
	if best then
		if hit then for j = from, from + #w - 1 do hit[j] = true end end
		return best + short
	end
	-- here and there: from each place that has the first letter
	local first = w:match("^[^\128-\191][\128-\191]*") or w:sub(1, 1)
	local where
	i = low:find(first, 1, true)
	while i do
		local v = starts(s, i) and 500 or 350
		local at, to = { i, #first }, i + #first	-- to: after the last one
		local k = #first + 1
		while k <= #w do
			local c = w:match("^[^\128-\191][\128-\191]*", k) or w:sub(k, k)
			local n = low:find(c, to, true)
			if not n then break end
			if n > to and not starts(s, n) then v = v - 30 - 10 * (n - to) end
			if hit then
				at[#at + 1] = n
				at[#at + 1] = #c
			end
			to, k = n + #c, k + #c
		end
		if k <= #w then break end	-- nor from any later one
		if not best or v > best then best, where = v, at end
		i = low:find(first, i + 1, true)
	end
	if not best or best < 0 then return nil end
	if hit then
		for j = 1, #where, 2 do
			for b = where[j], where[j] + where[j + 1] - 1 do hit[b] = true end
		end
	end
	return best + short
end

-- rate is the score of an item for all the words, or nil.
local function rate(it, ws, hit)
	local sum = 20 * math.min(it.used or 0, 20)
	if it.command then
		sum = sum - 450	-- there are so many: after what an application is for, but before letters inside its name
	end
	for _, w in ipairs(ws) do
		local by
		local s = score(w, it.name, it.low)
		for _, a in ipairs(it.also or {}) do
			-- only as it is: letters from here and there of a description match anything
			if a[2]:find(w, 1, true) then
				local v = score(w, a[1], a[2]) - 400
				if not s or v > s then s, by = v, a end
			end
		end
		if not s then return nil end
		if hit and not by then score(w, it.name, it.low, hit) end
		sum = sum + s
	end
	return sum
end

local items, query, asked = {}, "", {}
local found, sel, top = {}, 1, 1	-- found: items

local note	-- what to say where nothing is found

-- those of a list that match asked, the best first
local function matching(among)
	if #asked == 0 then return among end
	local ms = {}
	for _, it in ipairs(among) do
		local s = rate(it, asked)
		if s then ms[#ms + 1] = { it, s, it.at } end
	end
	table.sort(ms, function(a, b)
		if a[2] ~= b[2] then return a[2] > b[2] end
		return a[3] < b[3]
	end)
	local t = {}
	for i, m in ipairs(ms) do t[i] = m[1] end
	return t
end

-- What a sum comes to, as text; nil if s isn't one. Nothing else that Lua can do
-- gets as far as Lua.
local sums = { pi = math.pi, sqrt = math.sqrt, sin = math.sin, cos = math.cos, tan = math.tan, asin = math.asin, acos = math.acos,
	atan = math.atan, ln = math.log, log = math.log10, exp = math.exp, abs = math.abs, floor = math.floor, ceil = math.ceil,
	round = function(x) return math.floor(x + 0.5) end, min = math.min, max = math.max }
local function sum(s)
	s = s:gsub("^%s*=", ""):gsub("%s*=%s*$", "")
	if #s > 200 or not s:match("^[%w%s%.%+%-%*/%^%%%(%),]+$") or s:find("--", 1, true) then return nil end
	local bare = s:gsub("(%d%.?)[eE]([%+%-]?%d)", "%1%2")	-- 1e3
	for w in bare:gmatch("%a%w*") do if not sums[w] then return nil end end
	if not bare:find("%d%s*[%+%-%*/%^%%]") and not bare:find("%a") and not bare:find("%)%s*[%+%-%*/%^%%]") then return nil end
	local fn = loadstring("return (" .. s .. ")")
	if not fn then return nil end
	local ok, v = pcall(setfenv(fn, sums))
	if not ok or type(v) ~= "number" or v - v ~= 0 then return nil end
	if v == math.floor(v) and math.abs(v) < 1e15 then return ("%.0f"):format(v) end
	return ("%.12g"):format(v)
end

local emoji
local function emojis()
	if not emoji then
		emoji = {}
		for l in require("emoji"):gmatch("[^\n]+") do
			local e, words = l:match("^(%S+) (.*)$")
			emoji[#emoji + 1] = { name = words, low = words, copy = e, sign = e, at = #emoji }
		end
	end
	return emoji
end

-- The files are in a list, made anew each time that they are asked for; until it
-- is there the last one does.
local looking
local again
local function files()
	if not looking then
		looking = true
		local new = quoted(filelist .. ".new")
		os.execute("umask 077; mkdir -p " .. quoted(filelist:match("^(.*)/")))
		spawn("umask 077; cd && find . -mindepth 1 \\( -name '.*' -o -name node_modules \\) -prune -o -print 2>/dev/null | cut -c3- | head -n 400000 >"
			.. new .. "; mv " .. new .. " " .. quoted(filelist))
	end
	if #asked == 0 then
		note = "a part of a file's name"
		return {}
	end
	local f = io.open(filelist)
	if not f then
		note = "Looking..."
		after(300, function() again() end)
		return {}
	end
	f:close()
	local c = "cat " .. quoted(filelist)
	for _, w in ipairs(asked) do c = c .. " | grep -iF -e " .. quoted(w) end
	f = io.popen(c .. " | head -n 500")
	local t = {}
	for i, l in ipairs(linesof(f)) do
		local dir, name = l:match("^(.*)/([^/]+)$")
		name = name or l
		t[i] = { name = name, low = lower(name), about = dir, path = l, also = dir and { { dir, lower(dir) } }, at = i }
	end
	f:close()
	return t
end

local was, base	-- a query, and what it found
local function search()
	asked, note = {}, nil
	local q = lower(query)
	local kind = not opt.dmenu and q:match("^[:/]")
	for w in (kind and q:sub(2) or q):gmatch("%S+") do asked[#asked + 1] = w end
	sel, top = 1, 1
	if kind then
		was = nil
		found = matching(kind == ":" and emojis() or files())
		return
	end
	-- with letters added, no other than those there were
	local among = was and q:sub(1, #was) == was and base or items
	was, base = q, matching(among)
	found = base
	local v = not opt.dmenu and sum(q)
	if v then
		found = { { name = "= " .. v, low = "= " .. v, copy = v, about = "copy" } }
		for i, it in ipairs(base) do found[i + 1] = it end
	end
end

-- ---- what is chosen ----

local function none() os.exit(opt.dmenu and 1 or 0) end

local function done(it, typed)
	if opt.dmenu then
		io.stdout:write(it and it.name or typed, "\n")
		os.exit(0)
	end
	if not it then
		spawn(typed)
		quit()
	end
	if it.copy then
		pcall(wm.write, "snarf", it.copy)
		quit()
	end
	if it.path then
		spawn("cd && exec xdg-open " .. quoted("./" .. it.path))
		quit()
	end
	pcall(remember, it.id)	-- it runs all the same
	local argv = {}
	for i, w in ipairs(it.argv) do argv[i] = quoted(w) end
	local run = "exec " .. table.concat(argv, " ")
	if it.terminal then run = "exec " .. opt.terminal .. " " .. table.concat(argv, " ") end	-- it may have quotes of its own
	if (it.dir or "") ~= "" then run = "cd " .. quoted(it.dir) .. "; " .. run end
	spawn(run)
	quit()
end

-- ---- the panel ----

local pad, input, row = 12, 40, 32
local rows, W = opt.lines, opt.width
do	-- no larger than the monitor
	local scale = {}
	local all = wm.read("scale")
	for n, s in all:gmatch("(%S+) (%S+)") do scale[n] = tonumber(s) end
	all = wm.read("outputs")
	for n, x0, y0, x1, y1, here in all:gmatch("(%S+) (%S+) (%S+) (%S+) (%S+) (%S+)") do
		if n == opt.output or opt.output == "" and here == "1" then
			local k = scale[n] or 1
			W = math.min(W, math.floor((x1 - x0) / k))
			rows = math.max(1, math.min(rows, math.floor(((y1 - y0) / k - 2 * pad - input) / row)))
		end
	end
end

-- the accent, halfway to white: as text on the dark
local bright = theme.accent:sub(1, 6):gsub("%x%x", function(h)
	local v = tonumber(h, 16)
	return ("%02x"):format(v + math.floor((255 - v) / 2))
end)
local size = opt.fontsize
local function width(s) return textwidth(s, { size = size }) end

local p	-- the panel
local icons, asking = {}, {}	-- files, by name; those that are looked for

local function icon(c, it, x, mid)	-- in the first column
	local s = row - 10
	if it.sign then return c:text(x + s / 2, mid, it.sign, { size = size, align = "center" }) end
	local name = it.icon or ""
	if name == "" or not wm.icon then return end
	if icons[name] then
		c:image(x, mid - s / 2, s, s, icons[name])
	elseif not asking[name] then
		asking[name] = true
		wm.icon(name, function(file)
			icons[name] = file
			if file then p:redraw() end
		end)
	end
end

local function drawrow(c, it, y, chosen)
	local plain, light, hint = theme.fg, bright, theme.dim
	if chosen then
		c:rect(pad, y, W - 2 * pad, row, { radius = 8, color = theme.accent })
		plain, light, hint = theme.ink, theme.ink, theme.ink:sub(1, 6) .. "aa"
	end
	local x, right, mid = 2 * pad, W - 2 * pad, y + row / 2
	if not opt.dmenu then
		icon(c, it, x, mid)
		x = x + row
	end
	local hit = {}
	if #asked > 0 then rate(it, asked, hit) end
	local i = 1
	while i <= #it.name and x < right do	-- the letters that matched in another colour
		local j = i + 1
		while j <= #it.name and hit[j] == hit[i] do j = j + 1 end
		local s = it.name:sub(i, j - 1)
		c:text(x, mid, s, { size = size, color = hit[i] and light or plain, width = right - x })
		x, i = x + width(s), j
	end
	if (it.about or "") ~= "" and right - x > 72 then
		c:text(right, mid, it.about, { size = size, color = hint, align = "right", width = right - x - 24 })
	end
end

local settings = { size = { W, 2 * pad + input + rows * row }, keyboard = true, reserve = -1 }
if opt.output ~= "" then settings.output = opt.output end
p = panel(settings)

function again()	-- the list of files came
	search()
	p:redraw()
end

local loaded, early = false, {}	-- early: the keys before it was

function p.draw(c)
	c:rect(0, 0, W, p.h, { radius = 16, color = theme.bg })
	c:rect(0, 0, W, p.h, { radius = 16, color = theme.border, border = 2 })
	-- all of them, always: a place that comes back would be news of the pointer
	for i = 1, rows do c:click(pad, pad + input + (i - 1) * row, W - 2 * pad, row, i) end
	if not loaded then return end
	local mid, right = pad + input / 2, W - 2 * pad
	c:circle(2 * pad + 6, mid, 6, { color = bright, border = 3 })
	local count = math.min(sel, #found) .. "/" .. #found
	c:text(right, mid, count, { size = size, color = theme.dim, align = "right" })
	local x = 2 * pad + 22
	local room, q = right - width(count) - pad - x, query
	while q ~= "" and width(q) > room do q = q:gsub("^[^\128-\191]?[\128-\191]*", "") end	-- its end is what matters
	if q ~= "" then c:text(x, mid, q, { size = size }) else c:text(x + 5, mid, opt.prompt, { size = size, color = theme.dim }) end
	c:rect(x + width(q) + 1, mid - size * 0.6, 2, size * 1.2, { color = bright })
	if note and #found == 0 then c:text(W / 2, pad + input + rows * row / 2, note, { size = size, color = theme.dim, align = "center" }) end
	for i = 1, math.min(rows, #found - top + 1) do
		drawrow(c, found[top + i - 1], pad + input + (i - 1) * row, top + i - 1 == sel)
	end
end

local function move(d)
	sel = math.max(1, math.min(sel + d, #found))
	top = math.max(sel - rows + 1, math.min(top, sel))
	p:redraw()
end

local function edit(q)
	query = q
	search()
	p:redraw()
end

local moves = {
	up = -1, ["ctrl-p"] = -1, down = 1, ["ctrl-n"] = 1, tab = 1,
	pageup = -rows, pagedown = rows, home = -1e6, ["end"] = 1e6,
}

function p.key(k)
	if k == "escape" or k == "ctrl-c" or k == "ctrl-g" then return none() end
	if not loaded then
		early[#early + 1] = k
		return
	end
	local typed = query:match("^%s*(.-)%s*$")
	if moves[k] then
		move(moves[k])
	elseif k == "return" and found[sel] then
		done(found[sel])
	elseif k == "return" or k == "ctrl-t" then
		if typed ~= "" then done(nil, typed) end
	elseif k == "backspace" or k == "delete" then
		edit((query:gsub("[^\128-\191]?[\128-\191]*$", "", 1)))
	elseif k == "ctrl-u" then
		edit("")
	elseif k == "ctrl-w" then
		edit((query:gsub(" +$", ""):gsub("[^ ]*$", "", 1)))
	elseif k == "ctrl-v" then
		local ok, s = pcall(wm.read, "snarf")
		if ok then edit(query .. (s:match("^%s*([^\n]*)") or "")) end
	else
		if k == "space" then k = " " end
		if k:match("^[%z\1-\127\194-\244][\128-\191]*$") then edit(query .. k) end	-- not "f7"
	end
end

local function at(name) return top + (tonumber(name) or 0) - 1 end

function p.enter(name)
	if found[at(name)] and at(name) ~= sel then
		sel = at(name)
		p:redraw()
	end
end
p.press = p.enter
function p.click(name) if tonumber(name) and found[at(name)] then done(found[at(name)]) end end
function p.wheel(_, way) move(way == "up" and -1 or 1) end
p.away = none
p.closed = none
wm.on(function(l) if l == "tell menu quit" then none() end end)	-- another takes over

-- It is there before all is found: it has the keyboard only then, and people
-- type at once.
local draw = p.draw
function p.draw(c)
	draw(c)
	p.draw = draw
	after(0, function()
		items = load()
		for i, it in ipairs(items) do it.at = i end
		loaded = true
		search()
		p:redraw()
		for _, k in ipairs(early) do p.key(k) end
	end)
end
