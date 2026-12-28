-- For step 15: is gui/lua/init.lua the same as warren without one? Run in the
-- source directory, by Lua 5.4. Says what differs; nothing if all is well.
local function run(which)
	local log, binds = {}, {}
	local quiet = function() end
	wm = setmetatable({ bind = function(k, fn)
		if binds[k] then print(which .. ": twice: " .. k) end
		binds[k] = fn
	end }, { __index = function() return quiet end })
	for _, k in ipairs{ "reload", "lock", "quit", "move", "edge" } do wm[k] = function() log[#log + 1] = "wm." .. k end end
	local warren = dofile("gui/lua/warren.lua")
	local was = {}
	for k, v in pairs(warren) do
		was[k] = v
		if type(v) == "function" and k ~= "keys" then
			warren[k] = function(...)
				local t = { k }
				for i, x in ipairs{ ... } do
					-- a press is a table, a gesture one of the two above
					if type(x) == "function" then local n = #log; x(); x = table.remove(log); assert(#log == n) end
					t[i + 1] = type(x) == "table" and "press" or tostring(x)
				end
				log[#log + 1] = table.concat(t, " ")
			end
		end
	end
	package.loaded.warren = warren
	if which == "keys" then warren.keys() else dofile("gui/lua/init.lua") end
	local does = {}
	for k, fn in pairs(binds) do
		log = {}
		fn({ id = 1 })
		does[k] = table.concat(log, ", ")
	end
	return does, was, warren
end
local a, defaults = run("keys")
local b, _, set = run("init.lua")
local n = 0
for k, v in pairs(a) do n = n + 1; if b[k] ~= v then print(k, v, b[k]) end end
for k, v in pairs(b) do if not a[k] then print(k, "only in init.lua", v) end end
if n < 60 then print("only " .. n .. " keys?") end

-- what it says the settings are, and all of it is Lua
local function same(x, y)
	if type(x) ~= "table" or type(y) ~= "table" then return x == y end
	for k, v in pairs(x) do if not same(v, y[k]) then return false end end
	return #x == #y
end
local bar, own = set.bar, defaults.bar
if not (same(bar.left, own.left) and same(bar.middle, own.middle) and bar.height == own.height
and same(own.right, { "modules" }) and same(bar.right, defaults.modules)) then print("another bar") end
for _, k in ipairs{ "clock", "tray" } do if set[k] ~= defaults[k] then print("warren." .. k, set[k], defaults[k]) end end
local said = 0
for l in io.lines("gui/lua/init.lua") do
	local key, value = l:match("^%-%- warren%.([%w.]+) = (.*)$")
	if key then
		said = said + 1
		local v, is = load("return " .. value)(), defaults
		for part in key:gmatch("%w+") do is = is[part] end
		if not same(v, is) then print("warren." .. key, value, is) end
	elseif l:match("^%-%- wm%.") or l:match("^%-%- bind") then
		assert(load(l:sub(4)))
	end
end
if said < 10 then print("only " .. said .. " settings?") end
