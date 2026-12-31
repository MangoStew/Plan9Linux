package main

import (
	"testing"

	lua "github.com/yuin/gopher-lua"

	scripts "plan9linux/gui/lua"
)

// modules.lua on a pretend machine: files has what /sys and /proc say, and
// tools what a command prints whose text has that in it.
func TestModules(t *testing.T) {
	L := lua.NewState()
	defer L.Close()
	L.SetGlobal("source", lua.LString(scripts.Modules))
	if err := L.DoString(`
	files, tools, ran, timers = {}, {}, {}, {}
	io.open = function(f)
		return files[f] and { read = function() return files[f] .. "\n" end, close = function() end }
	end
	io.popen = function(c)
		local out = ""
		local dir = c:match("ls %-d (%S+)")
		if dir then
			local seen, pat = {}, "^(" .. dir:gsub("%-", "%%-"):gsub("%*", "[^/]*") .. ")"
			for f in pairs(files) do
				local d = f:match(pat)
				if d and not seen[d] then seen[d] = true out = out .. d .. "\n" end
			end
		else
			local most = 0	-- the longest that fits
			for k, v in pairs(tools) do
				if c:find(k, 1, true) and #k > most then most = #k out = v end
			end
		end
		return { read = function() return out end, close = function() end }
	end
	function spawn(c) ran[#ran + 1] = c end
	function after(ms, fn) timers[#timers + 1] = fn end
	M = assert(loadstring(source, "modules.lua"))()
	function is(got, want) if got ~= want then error(("got %s, want %s"):format(tostring(got), tostring(want)), 2) end end
	function look(name) M.use(name, function() changed = name end) M.look(name) return M.state[name] end
	`); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{
		// a machine with nothing
		`for _, n in ipairs{ "bat", "wifi", "wired", "bt", "light", "vol", "mic", "cpu", "mem", "temp" } do is(look(n), nil) end
		is(M.use("cube"), false)`,
		`said, follow = {}, {}
		json = function(s) return s end
		wm = { read = function(f) return said[f] or error("no") end, follow = function(f, fn) follow[f] = fn end }
		is(look("bell"), nil) is(look("media"), nil) is(look("quick").text, nil)
		said["notify/state"] = { unread = 2, quiet = false } follow["notify/event"]("new {}") is(M.state.bell, nil)
		follow["notify/event"]("state x") is(M.state.bell.text, "2") is(M.state.bell.tip, "2 new notifications")
		said["notify/state"] = { unread = 0, quiet = true } follow["notify/event"]() is(M.state.bell.text, nil) is(M.state.bell.off, true)
		said["media/state"] = { player = "x", name = "X", status = "playing", title = ("é"):rep(40), artist = "Y" }
		follow["media/event"]("x") is(M.state.media.text, ("é"):rep(28) .. "…") is(M.state.media.off, false)
		said["media/state"].status = "stopped" follow["media/event"]("x") is(M.state.media, nil)`,
		`local b = "/sys/class/power_supply/BAT0/"
		files[b .. "type"], files[b .. "status"], files[b .. "capacity"] = "Battery", "Discharging", "50"
		files[b .. "charge_now"], files[b .. "charge_full"], files[b .. "current_now"] = "1500", "3000", "1000"
		files["/sys/class/power_supply/mouse/type"], files["/sys/class/power_supply/mouse/scope"] = "Battery", "Device"
		files["/sys/class/power_supply/mouse/capacity"] = "3"
		local s = look("bat") is(s.text, "50%") is(s.tip, "Battery 50%, discharging, 1:30 left") is(s.urgent, false) is(changed, "bat")
		changed = nil look("bat") is(changed, nil)
		files[b .. "capacity"] = "9" is(look("bat").urgent, true)
		files[b .. "status"] = "Charging" s = look("bat") is(s.urgent, false) is(s.tip, "Battery 9%, charging, full in 1:30")`,
		`files["/sys/class/backlight/x/brightness"], files["/sys/class/backlight/x/max_brightness"] = "13552", "19200"
		is(look("light").text, "71%")`,
		`tools["get-volume @DEFAULT_AUDIO_SINK@"] = "Volume: 0.40 [MUTED]\n" local s = look("vol") is(s.text, "40%") is(s.off, true)
		tools["get-volume @DEFAULT_AUDIO_SINK@"] = "Volume: front-left: 39322 /  60% / -13.31 dB\nMute: no\n" s = look("vol") is(s.text, "60%") is(s.off, false)`,
		`files["/proc/stat"] = "cpu  10 0 10 80 0 0 0 0 0 0\ncpu0 1" is(look("cpu").tip, "Processors 20%, load ?")
		files["/proc/stat"] = "cpu  60 0 10 130 0 0 0 0 0 0\ncpu0 1" is(look("cpu").text, "50%")
		files["/proc/meminfo"] = "MemTotal: 4000 kB\nMemFree: 1 kB\nMemAvailable:  1000 kB" is(look("mem").text, "75%")`,
		`files["/sys/class/thermal/thermal_zone0/type"], files["/sys/class/thermal/thermal_zone0/temp"] = "acpitz", "20000"
		files["/sys/class/hwmon/hwmon3/name"], files["/sys/class/hwmon/hwmon3/temp1_input"] = "k10temp", "61600"
		is(look("temp").text, "62°")`,
		`local d = "/sys/class/net/wlan0/"
		files[d .. "device"], files[d .. "phy80211/name"], files[d .. "operstate"] = "", "phy0", "up"
		files["/sys/class/net/tun0/operstate"], files["/sys/class/net/tun0/type"] = "up", "1"
		tools["connmanctl technologies"] = "/net/connman/technology/p2p\n  Type = p2p\n  Powered = False\n/net/connman/technology/wifi\n  Type = wifi\n  Powered = True\n"
		tools["connmanctl services"] = "*AO A b's              wifi_1_managed_psk\n*A  Old                wifi_2_managed_psk\n    New net            wifi_3_managed_psk\n                       wifi_4_hidden_managed_psk\n"
		tools["connmanctl services wifi_1_managed_psk"] = "  Strength = 50\n"
		is(look("wired"), nil)
		local s = look("wifi") is(s.tip, "Wi-Fi: A b's, 50%") is(s.icon[3].dim, false) is(s.icon[4].dim, true)
		local m = s.menu() is(#m, 5) is(m[1].check, true) is(m[3][1], "A b's") is(m[3].check, true) is(m[4].off, false) is(m[5].off, true)
		ran = {} m[4][2]() is(ran[1], "connmanctl connect wifi_2_managed_psk") m[1][2]() is(ran[2], "connmanctl disable wifi")`,
		// NetworkManager; the name of a network is a stranger's
		`tools = { ["nmcli -t radio"] = "enabled\n", ["device wifi list --rescan"] = "*:77:x'; reboot; '\\:\n :20:B\n",
			["connection show"] = "x'; reboot; '\\:\n", ["IN-USE,SSID device wifi list"] = " :B\n*:x'; reboot; '\\:\n :B\n" }
		local s = look("wifi") is(s.tip, "Wi-Fi: x'; reboot; ':, 77%")
		local m = s.menu() is(#m, 4) is(m[3].off, true) is(m[4].check, true)
		ran = {} m[4][2]() is(ran[1], [[nmcli connection down id 'x'\''; reboot; '\'':']])`,
		`files["/sys/class/bluetooth/hci0/x"], files["/sys/class/bluetooth/hci0:51/x"] = "", ""
		tools = { ["bluetoothctl show"] = "Powered: yes\n", ["devices Paired"] = "Device AA:BB:CC:DD:EE:FF Ear\nDevice AA:BB:CC:DD:EE:00 Mouse\n",
			["devices Connected"] = "Device AA:BB:CC:DD:EE:FF Ear\n" }
		local s = look("bt") is(s.text, "1") is(s.tip, "Bluetooth: Ear")
		local m = s.menu() is(#m, 4) is(m[3].check, true) is(m[4].check, false)
		ran = {} m[4][2]() is(ran[1], "timeout 20 bluetoothctl connect AA:BB:CC:DD:EE:00")`,
	} {
		if err := L.DoString(s); err != nil {
			t.Error(err)
		}
	}
}

// Those that are there are drawn and clicked, and one that isn't leaves no hole.
func TestBarModules(t *testing.T) {
	src, _ := scripts.UI.ReadFile("bar.lua")
	L := lua.NewState()
	defer L.Close()
	L.SetGlobal("source", lua.LString(src))
	if err := L.DoString(`
	arg = { [0] = ":bar", "-size", "0x24", "-do" }
	theme = { dim = "555555", urgent = "ff0000" }
	function textwidth(s) return 10 * #s end
	did, menus, looked = "", 0, ""
	wm = { on = function(fn) event = fn end, write = function(_, s) did = did .. s .. "|" end,
		read = function(f) return f == "outputs" and "A 0 0 800 600 1\n" or "A 1\n" end }
	function panel(t) p = { w = 800, h = 24, redraw = function() end } return p end
	function lines(fn) say = fn end
	function after(ms, fn) fn() end
	package.preload.widgets = function() return { menu = function(t) menus = menus + #t.items end, tip = function(_, _, _, s) tip = s end } end
	package.preload.modules = function() return {
		state = { vol = { icon = {}, text = "5%", tip = "Volume" }, bt = { icon = {}, tip = "none", menu = function() return { 1, 2 } end } },
		use = function(n) return n ~= "cube" end, look = function(n) looked = looked .. n end, ink = function(i, size) return 2, size - 2 end, icon = function() end } end
	assert(loadstring(source, "bar.lua"))()
	local c, x = {}, {}
	function c:rect() end
	function c:text(at, _, s) x[#x + 1] = at .. " " .. s end
	function c:click(at, _, w, _, name) x[#x + 1] = "[" .. at .. " " .. w .. " " .. name .. "]" end
	say("%{A:volume mute}%{A4:volume up}%{M:vol}%{A}%{A}%{M:bat}%{M:cube}%{M:bt}%{O:7}x%{r}%{M:bt}")
	p.draw(c)
	got = table.concat(x, " ")
	p.press("1", 0, 0, 1) p.wheel("1", "up") p.press("2", 0, 0, 1) p.enter("2") event("tell level brightness up")
	-- a long title makes way for the middle, which stays there; a short one has all it needs
	cut = ""
	function c:text(at, _, s, o) cut = cut .. at .. " " .. s:sub(1, 3) .. " " .. o.width .. "|" end
	say("ab%{E}" .. ("t"):rep(100) .. "%{c}MID%{r}R") p.draw(c)
	say("ab%{E}t%{r}R") p.draw(c)
	`); err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]string{
		"cut": "10 ab 359|30 ttt 339|385 MID 379|780 R 10|10 ab 754|30 t 734|780 R 10|",
		"got": "27 5% [3 51 1] [54 27 2] 88 x [770 27 3]", "did": "do volume mute|do volume up|", "menus": "2", "tip": "none", "looked": "lightlight",
	} {
		if got := L.GetGlobal(k).String(); got != want {
			t.Errorf("%s: %q, want %q", k, got, want)
		}
	}
}
