-- The honeycomb rice: warren, with the colours of ~/.config/theme if there
-- are any, else warren's own; then those written to /wm/settings/colors
-- (p9settings); its bar and the wallpaper. See doc/POLICY.org, "The honeycomb rice".
local warren = require "warren"

local w = warren.colors
local c = {	-- the default palette: warren's
	accent = w.accent, border = w.border, bg = w.bg, bg_alt = w.raised,
	fg = w.fg, fg_dim = w.dim, urgent = w.urgent,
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

-- The border of the window in use: from light into the accent.
local function lighter(hex, by)
	return (hex:gsub("%x%x", function(x)
		local v = tonumber(x, 16)
		return string.format("%02x", math.floor(v + (255 - v) * by))
	end))
end

local own = io.open(conf .. "/foot/foot.ini")
if own then own:close() end

-- The first of these fonts that is installed: foot takes a missing one for
-- some other, perhaps not monospaced. Nerd Fonts has Iosevka Term too, under
-- its own name. The first, if fc-list can't tell.
local function installed(...)
	for _, name in ipairs{ ... } do
		local p = io.popen("fc-list '" .. name .. "' family 2>/dev/null")
		local some = p and p:read("l")
		if p then p:close() end
		if some then return name end
	end
	return (...)
end
local font = installed("Iosevka Term", "IosevkaTerm Nerd Font Mono", "DejaVu Sans Mono", "Liberation Mono")

-- colours the windows, and the terminals to come: foot's own settings say
-- how those look, until colours are set here (set).
local function look(set)
	wm.style{
		active = { lighter(c.accent, 0.45), c.accent },
		inactive = c.border .. "b0",
		background = c.bg,
		menu = { c.bg, c.accent, c.border },
	}
	local w = warren.colors		-- the bar's and the launcher's
	w.bg, w.raised, w.border, w.accent = c.bg, c.bg_alt, c.border, c.accent
	w.fg, w.dim, w.urgent = c.fg, c.fg_dim, c.urgent
	warren.bar = "-size 0x32 -margin 8,10,0,10 -radius 16 -pad 6 -fontsize 16 -bg " .. c.bg .. "a0"
	warren.font = font
	warren.restyle()
	local term = "foot -o colors-dark.alpha=0.74"
	local function opt(k, v) if v then term = term .. " -o '" .. k .. "=" .. v .. "'" end end
	if not own then	-- foot's defaults are small and plain
		opt("font", font .. ":size=16,Symbols Nerd Font Mono:size=16")
		opt("pad", "12x10")
	end
	if set or not own then
		opt("colors-dark.background", c.term_bg or c.bg)
		opt("colors-dark.foreground", c.term_fg or c.fg)
		for i = 0, 7 do
			opt("colors-dark.regular" .. i, c["color" .. i])
			opt("colors-dark.bright" .. i, c["color" .. i + 8])
		end
	end
	warren.term = term
end

takefile(io.open(conf .. "/theme/current.sh") or io.open(os.getenv("RICE_PALETTE") or ""))
look(takefile(io.open(conf .. "/p9wm/settings/colors")))
warren.commands.settings = function(text)	-- p9settings: all the colours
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

warren.gap = 10
warren.edge = 5

-- The wallpaper: what p9settings keeps, else the theme's, else warren's pines.
local function exists(name)
	local f = name and io.open(name)
	if f then f:close() return name end
end
local kept = io.open(conf .. "/p9wm/settings/wallpaper")
warren.wallpaper = exists(kept and kept:read("l"))
	or exists(conf .. "/theme/wallpaper") or exists(os.getenv("RICE_WALLPAPER"))
	or warren.wallpaper
if kept then kept:close() end

warren.notify = false		-- p9session has it, below
warren.keys()
warren.start()

-- /wm/settings and /wm/notify, and what is in ~/.config/p9wm/session/run:
-- once, not again on every reload.
wm.spawn("sh -c 'p9msg -r session/state >/dev/null 2>&1 || exec p9session p9settings p9notify'")
