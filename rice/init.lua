-- The honeycomb rice: ember, with the colours of ~/.config/theme if there
-- are any, and the Quickshell shell beside this file. See README.md.
local here = debug.getinfo(1, "S").source:match("^@(.*)/[^/]*$") or "."

local c = {	-- the default palette
	accent = "d4a017", border = "444444", bg = "222222", fg = "eeeeee",
}
local home = os.getenv("HOME") or ""
local f = io.open(home .. "/.config/theme/current.sh") or io.open(os.getenv("RICE_PALETTE") or "")
if f then
	for k, v in f:read("a"):gmatch("([%w_]+)=(%x%x%x%x%x%x)") do c[k] = v end
	f:close()
end

-- The ribbon of the Guix logo: a light gold, folding into the accent.
local function lighter(hex, by)
	return (hex:gsub("%x%x", function(x)
		local v = tonumber(x, 16)
		return string.format("%02x", math.floor(v + (255 - v) * by))
	end))
end

wm.style{
	border = 2,
	active = { lighter(c.accent, 0.45), c.accent },
	inactive = c.border .. "b0",
	background = c.bg,
	menu = { c.bg, c.accent, c.border },
	radius = 12,
	shadow = { 28, "00000080", 0, 8 },
	opacity = { 1, 0.94 },
	alpha = true,		-- a terminal's own transparency shows
	blur = 3,
	anim = 260,
	live = true,
}

local ember = require "ember"
ember.gap = 10
ember.edge = 5
ember.term = "foot -o colors-dark.alpha=0.74"
local own = io.open(home .. "/.config/foot/foot.ini")
if own then own:close()
else	-- foot's defaults are small and plain
	local function set(k, v) if v then ember.term = ember.term .. " -o '" .. k .. "=" .. v .. "'" end end
	set("font", "Iosevka Term:size=16,Symbols Nerd Font Mono:size=16")
	set("pad", "12x10")
	set("colors-dark.background", c.term_bg)
	set("colors-dark.foreground", c.term_fg)
	for i = 0, 7 do
		set("colors-dark.regular" .. i, c["color" .. i])
		set("colors-dark.bright" .. i, c["color" .. i + 8])
	end
end
ember.menu = function() wm.tell("launcher") end
ember.keys()
ember.start()

-- The shell: once, not again on every reload.
if wm.wayland and not os.getenv("RICE_NOSHELL") and (wm.req("status") or "") ~= "" then
	wm.spawn("sh '" .. here .. "/shell.sh'")
end
