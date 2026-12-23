-- The honeycomb rice: ember, with the colours of ~/.config/theme if there
-- are any, then those written to /wm/settings/colors (p9settings), and the
-- Quickshell shell beside this file. See doc/POLICY.org, "The honeycomb rice".
local here = debug.getinfo(1, "S").source:match("^@(.*)/[^/]*$") or "."
local ember = require "ember"

local c = {	-- the default palette
	accent = "d4a017", border = "444444", bg = "222222", fg = "eeeeee",
}
local home = os.getenv("HOME") or ""
local conf = os.getenv("XDG_CONFIG_HOME") or home .. "/.config"

local function take(text)
	local some = false
	for k, v in text:gmatch("([%w_]+)=(%x%x%x%x%x%x)") do c[k], some = v, true end
	return some
end
local function takefile(f)
	if not f then return false end
	local some = take(f:read("a"))
	f:close()
	return some
end

-- The ribbon of the Guix logo: a light gold, folding into the accent.
local function lighter(hex, by)
	return (hex:gsub("%x%x", function(x)
		local v = tonumber(x, 16)
		return string.format("%02x", math.floor(v + (255 - v) * by))
	end))
end

local own = io.open(conf .. "/foot/foot.ini")
if own then own:close() end

-- colours the windows, and the terminals to come: foot's own settings say
-- how those look, until colours are set here (set).
local function look(set)
	wm.style{
		active = { lighter(c.accent, 0.45), c.accent },
		inactive = c.border .. "b0",
		background = c.bg,
		menu = { c.bg, c.accent, c.border },
	}
	local term = "foot -o colors-dark.alpha=0.74"
	local function opt(k, v) if v then term = term .. " -o '" .. k .. "=" .. v .. "'" end end
	if not own then	-- foot's defaults are small and plain
		opt("font", "Iosevka Term:size=16,Symbols Nerd Font Mono:size=16")
		opt("pad", "12x10")
	end
	if set or not own then
		opt("colors-dark.background", c.term_bg)
		opt("colors-dark.foreground", c.term_fg)
		for i = 0, 7 do
			opt("colors-dark.regular" .. i, c["color" .. i])
			opt("colors-dark.bright" .. i, c["color" .. i + 8])
		end
	end
	ember.term = term
end

takefile(io.open(conf .. "/theme/current.sh") or io.open(os.getenv("RICE_PALETTE") or ""))
look(takefile(io.open(conf .. "/p9wm/settings/colors")))
ember.commands.settings = function(text)	-- p9settings: all the colours
	if take(text or "") then look(true) end
end

wm.style{
	border = 2,
	radius = 12,
	shadow = { 28, "00000080", 0, 8 },
	opacity = { 1, 0.94 },
	alpha = true,		-- a terminal's own transparency shows
	blur = 3,
	anim = 260,
	live = true,
}

ember.gap = 10
ember.edge = 5
ember.menu = function() wm.tell("launcher") end
ember.keys()
ember.start()

-- The shell: once, not again on every reload.
if wm.wayland and not os.getenv("RICE_NOSHELL") and (wm.req("status") or "") ~= "" then
	wm.spawn("sh '" .. here .. "/shell.sh'")
end
