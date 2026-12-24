// P9ui is for making parts of the desktop: menus, bars, popups; and small
// programs in windows. You say what to draw, it draws.
//
//	p9ui menu.lua [ARGS]    run a script
//	p9ui :power             one that is built in: lock, log out, shut down
//	p9ui :menu              the launcher; ls | p9ui :menu -dmenu asks for a script
//	p9ui :bar               a line of text as a bar, for scripts: see bar.lua
//	p9ui :wall FILE         a picture as the wallpaper
//	p9ui :osd               another: notifications, and the volume as it changes
//	p9ui :login             the login screen, for p9greet
//	p9ui :lock              the lock screen's looks; p9wm does the locking
//	p9ui -lib               print the Lua library, to see what there is
//	p9ui                    be the server, /wm/ui; a script starts it if need be
//
// A script:
//
//	local p = panel{ size = {300, 300} }
//	function p.draw(c)
//		c:rect(0, 0, p.w, p.h, { radius = 24, color = theme.accent, click = "all" })
//		c:text(p.w/2, p.h/2, "hello world", { size = 24, align = "center" })
//	end
//	function p.click() quit() end
//
// window{ title = "Hello" } in place of panel makes that an ordinary window.
//
// The files, which any program can use:
//
//	ui/clone      opening it makes a canvas: a panel, there as long as this
//	              is open. A read gives its number; a write is one to its ctl
//	ui/N/ctl      p9wm's settings for a panel (gui/p9wm/panel.go): layer, anchor,
//	              size, margin, reserve, output, keyboard, input; or hide,
//	              show, delete. Read: its size, the scale, the settings
//	ui/window     the same, for an ordinary window. Its ctl has only label
//	              TEXT; size W H, to float; full 0|1, current, top, bottom,
//	              hide, unhide, show and delete
//	ui/N/draw     write a picture, a command a line. It is shown when the
//	              file closes, or at a line "show", in place of the last.
//	              Read: the picture there is
//	ui/N/event    read what happens, a line a read
//
// All sizes are for a monitor of scale 1; on others they are enlarged, sharp.
//
//	rect X Y W H [radius N] [color RRGGBB[AA]] [border N]
//	text X Y "WORDS" [size N] [font NAME] [color K] [align left|center|right] [width N]
//		Y is its middle; no wider than width
//	image X Y W H FILE [cover] [once]
//		png, jpeg or gif; cover: cut off, not stretched; once: not kept
//		in memory for the next picture. :pines is one of p9ui's own
//	line X Y X Y [width N] [color K]
//	path "M 0 0 L 9 9 ..." [at X Y] [scale N] [color K] [width N]
//		as in an SVG file; filled, or with a width drawn along
//	click X Y W H NAME
//		a place for the mouse, which the events name
//
//	size W H                    the first, and when it changes
//	key NAME                    a, A, space, return, escape, up, ctrl-x, f1 ...
//	click NAME X Y BUTTON       pressed and let go there
//	press, release, drag        the same; drag is a move in between
//	enter NAME, leave NAME      the pointer
//	wheel NAME up|down
//	away                        a press outside, if it has the keyboard
//	focus 1, focus 0            a window has the keyboard, or not
//
// NAME is - where there is none. With /wm mounted:
//
//	exec 3<>/wm/ui/clone; read n <&3
//	echo size 300 80 >&3
//	echo 'text 20 40 "Suspend?"' >/wm/ui/$n/draw
//	read what </wm/ui/$n/event
package main

import (
	"flag"
	"fmt"
	"log"
	"os"
)

func main() {
	log.SetFlags(0)
	log.SetPrefix("p9ui: ")
	lib := flag.Bool("lib", false, "print the Lua library")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: p9ui [script.lua | :menu | :bar | :wall | :power | :osd | :login | :lock] [args]\n       p9ui -lib")
	}
	flag.Parse()
	var err error
	switch {
	case *lib:
		fmt.Print(library)
	case flag.NArg() == 0:
		err = serve()
	default:
		err = run(flag.Arg(0), flag.Args()[1:])
	}
	if err != nil {
		log.Fatal(err)
	}
}
