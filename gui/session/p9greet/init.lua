-- p9wm's policy while nobody is logged in: a wallpaper, and that is all. No
-- key and no button does anything, so that there is no way to a program.
-- p9greet runs it; -init FILE is another (monitors' places and scales, say).
wm.defaultstyle{ border = 0, radius = 20, anim = 0, alpha = true, blur = 2,
	shadow = { 26, "00000090", 0, 8 }, background = "1b1916" }
local image = os.getenv("P9GREET_WALLPAPER")
if image ~= "" then
	wm.spawn("p9panel -tell wallpaper -image '" .. (image or ":pines"):gsub("'", "'\\''") .. "'")
end
