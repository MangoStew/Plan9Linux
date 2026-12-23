-- A calculator, to show how a program in a window is made:
--	p9ui gui/examples/calc.lua
-- Click, or type; return is =, backspace takes back, escape clears.

local keys = {
	{ "C", "(", ")", "/" },
	{ "7", "8", "9", "*" },
	{ "4", "5", "6", "-" },
	{ "1", "2", "3", "+" },
	{ "0", ".", "<", "=" },
}
local expr, done = "", false	-- done: it is an answer, and a digit begins again

local p = window{ title = "Calculator", size = { 280, 380 } }

local function press(k)
	if k == "C" then expr = ""
	elseif k == "<" then expr = done and "" or expr:sub(1, -2)
	elseif k == "=" then
		-- only numbers and signs get here, so it is safe to run
		local f = loadstring("return " .. expr)
		local ok, v = pcall(f or error)
		expr = ok and v and string.format("%.10g", v) or "?"
		done = true
		return p:redraw()
	else
		if done and (k:match("[%d.(]") or expr == "?") then expr = "" end
		expr = expr .. k
	end
	done = false
	p:redraw()
end

function p.draw(c)
	local gap = 8
	local top = 72
	local w = (p.w - 5 * gap) / 4
	local h = (p.h - top - 5 * gap) / 5
	-- the end of a long one is what matters
	local size, s = 32, expr == "" and "0" or expr
	while textwidth(s, { size = size }) > p.w - 32 do s = s:sub(2) end
	c:text(p.w - 16, top / 2 + 4, s, { size = size, align = "right", color = p.focused and theme.fg or theme.dim })
	for i, row in ipairs(keys) do
		for j, k in ipairs(row) do
			local x, y = gap + (j - 1) * (w + gap), top + (i - 1) * (h + gap)
			local color = k == "=" and theme.accent or "ffffff10"
			c:rect(x, y, w, h, { radius = 10, color = color, click = "key" .. k })
			if p.over == "key" .. k then c:rect(x, y, w, h, { radius = 10, color = "ffffff18" }) end
			c:text(x + w / 2, y + h / 2, k, { size = 20, align = "center", color = k == "=" and theme.ink or theme.fg })
		end
	end
end

function p.click(name) if name ~= "-" then press(name:sub(4)) end end	-- -: between the keys
function p.enter() p:redraw() end
function p.leave() p:redraw() end
function p.focus() p:redraw() end
function p.key(k)
	local as = { ["return"] = "=", backspace = "<", escape = "C" }
	k = as[k] or k
	if #k == 1 and ("C0123456789.+-*/()=<"):find(k, 1, true) then press(k) end
end
