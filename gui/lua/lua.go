// Package lua holds the desktop's scripts, for the programs that have them
// built in: warren, p9wm's default policy; greet, the policy of the login
// screen's p9wm; p9ui's own scripts, "p9ui :bar" and the others; and widgets,
// a library for more of them.
//
// What they call is elsewhere: gui/p9wm/wm/prelude.lua (wm.*, Lua 5.4) and
// gui/panel/p9ui/ui.lua (Lua 5.1).
package lua

import "embed"

//go:embed warren.lua
var Warren string

// Init is the init.lua that p9wm makes for someone who has none.
//
//go:embed init.lua
var Init string

//go:embed greet.lua
var Greet []byte

//go:embed bar.lua calendar.lua choose.lua clip.lua lock.lua login.lua menu.lua notes.lua osd.lua power.lua
//go:embed quick.lua settings.lua shot.lua switch.lua wall.lua
var UI embed.FS

// Widgets is what a script of p9ui's gets by require "widgets".
//
//go:embed widgets.lua
var Widgets string

// Modules is what it gets by require "modules": the battery, Wi-Fi and so on,
// for bars.
//
//go:embed modules.lua
var Modules string

// Emoji is what the launcher gets by require "emoji".
//
//go:embed emoji.lua
var Emoji string
