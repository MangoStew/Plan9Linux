-- The XFCE desktop: the policy (gui/p9wm/wm/lua/xfwm.lua), and XFCE's session, once.
local here = debug.getinfo(1, "S").source:match("^@(.*)/[^/]*$") or "."
local xfwm = require "xfwm"

wm.style{ active = "5294e2", inactive = "3b3f4a", background = "2f343f", menu = { "383c4a", "5294e2", "2b2e39" } }
xfwm.keys()
if xfwm.start() then wm.spawn("sh '" .. here .. "/session.sh'") end
