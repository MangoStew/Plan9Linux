-- A small Hyprland to try wmfs with: try.sh. For your own, the last lines do.
hl.monitor({ output = "", mode = "preferred", position = "auto", scale = "auto" })
hl.config({ misc = { disable_hyprland_logo = true }, ecosystem = { no_update_news = true, no_donation_nag = true } })

hl.bind("SUPER + Return", hl.dsp.exec_cmd("foot"))
hl.bind("SUPER + Q", hl.dsp.window.close())
hl.bind("SUPER + V", hl.dsp.window.float({ action = "toggle" }))
hl.bind("SUPER + J", hl.dsp.window.cycle_next())
hl.bind("SUPER + SHIFT + E", hl.dsp.exit())
for i = 1, 9 do
	hl.bind("SUPER + " .. i, hl.dsp.focus({ workspace = i }))
	hl.bind("SUPER + SHIFT + " .. i, hl.dsp.window.move({ workspace = i }))
end
hl.bind("SUPER + mouse:272", hl.dsp.window.drag(), { mouse = true })
hl.bind("SUPER + mouse:273", hl.dsp.window.resize(), { mouse = true })

hl.on("hyprland.start", function()
	hl.exec_cmd("wmfs 2>$P9SRV/wmfs.log")
	hl.exec_cmd("foot")
end)
