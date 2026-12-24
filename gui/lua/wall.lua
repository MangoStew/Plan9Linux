-- A picture as the wallpaper: p9ui :wall FILE. Png, jpeg or gif, or :pines, one
-- that p9ui has with it.
--
-- With -tell NAME, the window manager's events "tell NAME FILE" (wm.tell in
-- Lua) are another picture, and "tell NAME quit" ends it; "do NAME" asks for
-- the first. It is on every monitor, or that of -output.

local file, tell, output
do
	local i = 1
	while arg[i] do
		if arg[i] == "-tell" then
			i = i + 1
			tell = arg[i]
		elseif arg[i] == "-output" then
			i = i + 1
			output = arg[i]
		else
			file = arg[i]
		end
		i = i + 1
	end
	if not file then
		io.stderr:write("usage: p9ui :wall [-tell NAME] [-output MONITOR] FILE\n")
		os.exit(2)
	end
end

-- good is name as the server, which is in /, can open it; or nil. A script ends
-- when a picture can't be drawn, and then the old one would go.
local function good(name)
	if name == ":pines" then return name end
	if name:sub(1, 1) ~= "/" then
		local f = io.popen("pwd")
		local dir = f:read("*l")
		f:close()
		name = dir .. "/" .. name
	end
	local f, err = io.open(name, "rb")
	local head = f and f:read(4) or ""
	if f then f:close() end
	if head == "\137PNG" or head == "GIF8" or head:sub(1, 2) == "\255\216" then return name end
	io.stderr:write("p9ui :wall: ", err or name .. ": not a png, jpeg or gif", "\n")
end

file = good(file)
local walls = {}	-- by monitor

local function monitors()
	local there, scale = {}, {}
	local all = wm.read("scale")
	for name, k in all:gmatch("(%S+) (%S+)") do scale[name] = k end
	all = wm.read("outputs")
	for name in all:gmatch("(%S+)[^\n]*\n?") do
		if not output or output == name then there[name] = scale[name] or "1" end
	end
	for name, p in pairs(walls) do
		if there[name] ~= p.scale then p:close() end
	end
	for name, k in pairs(there) do
		if not walls[name] then
			local p = panel{ size = { 0, 0 }, layer = "background", reserve = -1, input = "none", output = name }
			walls[name], p.scale = p, k
			function p.draw(c)
				c:rect(0, 0, p.w, p.h, { color = "000000" })
				if file then c:image(0, 0, p.w, p.h, file, { cover = true, once = true }) end
			end
			function p.closed() if walls[name] == p then walls[name] = nil end end
		end
	end
end

wm.on(function(l)
	if l:sub(1, 7) == "output " then return monitors() end
	if tell and l:sub(1, #tell + 6) == "tell " .. tell .. " " then
		l = l:sub(#tell + 7)
		if l == "quit" then quit() end
		local new = good(l)
		if not new then return end
		file = new
		for _, p in pairs(walls) do p:redraw() end
	end
end)
monitors()
if tell then wm.write("ctl", "do " .. tell) end
