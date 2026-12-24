package main

import (
	"testing"

	lua "github.com/yuin/gopher-lua"

	scripts "plan9linux/gui/lua"
)

// bar.lua's language, without a screen: what a line has it draw, and what the
// clicks there say.
func TestBar(t *testing.T) {
	src, err := scripts.UI.ReadFile("bar.lua")
	if err != nil {
		t.Fatal(err)
	}
	L := lua.NewState()
	defer L.Close()
	L.SetGlobal("source", lua.LString(src))
	if err := L.DoString(`
	arg = { [0] = ":bar", "-size", "0x24", "-do" }
	function textwidth(s) return 10 * #s end
	did, timers = "", {}
	wm = { on = function() end, write = function(_, s) did = did .. s .. "|" end,
		read = function(f) return f == "outputs" and "A 0 0 800 600 1\n" or "A 1\n" end }
	function panel(t) p = { w = 800, h = 24, redraw = function() end } return p end
	function lines(fn) say = fn end
	function after(ms) timers[#timers + 1] = ms return #timers end
	function cancel() end
	local when = { wday = 5, day = 3 }
	local date = os.date
	os.date = function(f) return f == "*t" and when or f:gsub("%%H", "07"):gsub("%%M", "05"):gsub("%%S", "09") end
	assert(loadstring(source, "bar.lua"))()
	-- every text and shape as "x words colour", in order
	function look(l)
		local t, c = {}, {}
		areas = {}
		function c:rect(x, y, w, h, o) if w ~= 800 then t[#t + 1] = x .. " " .. w .. " " .. o.color end end
		function c:circle(x, y, r, o) t[#t + 1] = x .. (o.border and " ring " or " dot ") .. o.color end
		function c:text(x, y, s, o) t[#t + 1] = x .. " " .. s .. " " .. o.color end
		function c:click(x, _, w, _, name) areas[#areas + 1] = { x, x + w, name } end
		say(l)
		p.draw(c)
		return table.concat(t, ", ")
	end
	function click(x, button)
		did = ""
		for _, a in ipairs(areas) do
			if x >= a[1] and x < a[2] then p.press(tostring(a[3]), 0, 0, button) end
		end
		return did
	end
	function is(got, want) if got ~= want then error(("got %q, want %q"):format(got, want), 2) end end
	`); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{
		`is(look("a%{F#ff0000}b%{F-}%{A:view 1}%{A3:menu}c%{A}d%{A}"), "10 a eeeeee, 20 b ff0000, 30 c eeeeee, 40 d eeeeee")
		is(click(35, 1), "do view 1|") is(click(35, 3), "do menu|") is(click(45, 3), "") is(click(45, 1), "do view 1|") is(click(15, 1), "")`,
		`is(look("%{c}100%%%{r}%{S:B}no%{S:A}yes%{S}%{D:%a %e %H:%M:%S}%{"), "380 100% eeeeee, 590 yes eeeeee, 620 Thu  3 07:05:09%{ eeeeee")
		is(#timers, 1) assert(timers[1] <= 1000)`,
		`is(look("%{A:view 2}%{G:line}%{G:ring}%{A}%{G:cube}%{S:B}%{G:dot}"), "10 10 eeeeee, 24 ring eeeeee") is(click(25, 1), "do view 2|")`,
		`is(look("%{P#112233}7%{P-}%{B#445566cc}x%{B-}"), "10 18 112233, 14 7 eeeeee, 28 10 445566cc, 28 x eeeeee")`,
		`is(look("%{A4:up}%{A5:down}v%{A}%{A}"), "10 v eeeeee") did = "" p.wheel("1", "up") p.wheel("1", "down") is(did, "do up|do down|")`,
		`is(look(""), "")`,
	} {
		if err := L.DoString(s); err != nil {
			t.Error(err)
		}
	}
}
