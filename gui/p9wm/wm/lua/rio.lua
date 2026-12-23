-- rio: Plan 9's window policy (overlapping windows, button-3 menu).
--
-- Button 3 on the background: New, Resize, Move, Delete, Hide, then the
-- hidden windows. A click into another window only selects it. Button 1
-- on a border drags that edge or corner, button 3 on a border moves the
-- window. New windows from `new` without a rectangle open centred.
--
-- Use it from ~/.config/p9wm/init.lua with `require "rio"`, then add
-- bindings or hooks after it.

local rio = {}

local ops = { "New", "Resize", "Move", "Delete", "Hide" }

local function select(id)
	wm.raise(id)
	wm.focus(id)
end

local actions = {
	New = function()
		wm.sweep(function(x0, y0, x1, y1)
			if x0 then wm.new(x0, y0, x1, y1) end
		end)
	end,
	Resize = function()
		wm.pick(function(id)
			if not id then return end
			wm.sweep(function(x0, y0, x1, y1)
				if x0 then
					wm.resize(id, x0, y0, x1, y1)
					select(id)
				end
			end, true)
		end)
	end,
	Move = function()
		wm.pick(function(id)
			if id then
				select(id)
				wm.move(id)
			end
		end, true)
	end,
	Delete = function()
		wm.pick(function(id) if id then wm.delete(id) end end)
	end,
	Hide = function()
		wm.pick(function(id) if id then wm.hide(id) end end)
	end,
}

function rio.menu()
	local items, hidden = {}, {}
	for i, op in ipairs(ops) do items[i] = op end
	for _, w in ipairs(wm.windows()) do
		if w.hidden then
			items[#items+1] = w.label ~= "" and w.label or "(hidden)"
			hidden[#items] = w.id
		end
	end
	wm.menu(items, function(i)
		if not i then return end
		if hidden[i] then
			wm.unhide(hidden[i])
		else
			actions[items[i]]()
		end
	end)
end

wm.onbutton(function(b)
	if b.where == "background" then
		if b.buttons & wm.B3 ~= 0 then rio.menu() end
		return true
	end
	if b.where == "border" then
		select(b.id)
		if b.buttons & wm.B1 ~= 0 then
			wm.edge(b.id)
		elseif b.buttons & wm.B3 ~= 0 then
			wm.move(b.id)
		end
		return true
	end
	return false	-- inside a window: the core selects it, or passes the click on
end)

return rio
