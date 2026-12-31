package main

import "plan9linux/9p/usage"

// topic is the help that args ask for, as -rh, -r -h or do -h; "" if none.
func topic(args []string) string {
	switch {
	case len(args) == 1:
		return topics[args[0]]
	case len(args) == 2 && usage.Asked(args[1]):
		return topics[args[0]+"h"]
	}
	return ""
}

var topics = map[string]string{
	"-mh": `usage: p9msg MESSAGE...

Messages for p9wm:
  do COMMAND [ARG]               ask the window manager; p9msg do -h lists them
  new [-r minx miny maxx maxy] [-dx N] [COMMAND]
                                 a window
  lock                           only the password unlocks it
  reload                         read init.lua again
  quit
  unfocus                        no window has the keyboard
  redraw
  dump FILE.ppm                  a picture of the screen
  mouse X Y BUTTONS [MODS]       as if the mouse did it
  key TEXT                       as if it was typed
  outputs NAME WxH ...           headless: pretend monitors

For one window, by its number: p9msg -w win/3/ctl MESSAGE (p9msg -wh).
`,
	"doh": `usage: p9msg do COMMAND [ARG]

These are warren's, the default window manager; an init.lua can have others.
  view N, send N           go to workspace N; send the window there
  last                     the workspace before
  cycle 1, cycle -1        the next workspace, the previous one
  layout [NAME]            dwindle, master, monocle or float; without: the next
  float, full              float or tile the window; fullscreen
  gap N                    pixels between windows
  close                    the window
  terminal, scratchpad
  volume up|down|mute
  mic mute
  brightness up|down
  notes, quick, calendar, clipboard, overview
                           a panel; again: it goes
  shot [screen|window]     a picture of the screen; without: it asks of what
  preferences [TAB]        the settings' window
  media toggle|next|previous
  quiet                    do not disturb, or do
  focus N                  window N comes to the front
  arrange NAME X Y ...     where monitors are
  lock, power              the lock; the menu to shut down
  popup NAME open|closed   what p9ui's panels say of themselves
  wallpaper FILE
  bar                      start it again
  monitor NAME             go to that monitor
  on NAME COMMAND [ARG]    go there, then do COMMAND
  reload, quit
`,
	"-rh": `usage: p9msg -r FILE

Print a file of p9wm's tree:
  status                   the window manager's line for bars (warren: JSON)
  outputs                  the monitors: name, place, 1 where the pointer is
  scale                    how large things are on each
  idle                     milliseconds without input
  locked                   1 or 0
  snarf                    the snarf buffer
  ctl                      the screen's size and the current window
  win/N/ctl, win/N/label, win/N/wdir, win/N/text
                           a window's place, name, directory and text
  settings/colors, settings/wallpaper
  notify/log               the last notifications
  notify/history, notify/state
                           the same as JSON; how many are new, and "quiet"
  clip/list                what was copied before
  media/state, media/players, media/position
                           what plays
  session/programs, session/state, session/idle
  session/power            when it locks, goes off and suspends
settings, notify, clip, media and session need p9session, which warren starts.
`,
	"-fh": `usage: p9msg -f FILE

Print a file's lines as they come, until it is interrupted:
  event                    windows, focus, monitors, status, the lock
  lockstate                for a lock screen
  settings/event           what was changed
  notify/event             notifications, as JSON
  clip/event, media/event  a change
  session/event            locked, unlocked
settings, notify, clip, media and session need p9session, which warren starts.
`,
	"-wh": `usage: p9msg -w FILE TEXT...

Write to a file of p9wm's tree:
  ctl                      what p9msg does without -w (p9msg -mh)
  snarf                    the snarf buffer
  kbdin                    type into the current window
  scale "NAME 1.5"         how large things are on a monitor
  input "touchpad natural 1"
  win/N/ctl                move X Y; resize MINX MINY MAXX MAXY; top; bottom;
                           current; hide; unhide; delete; keys 1; keys 0
  win/N/label              its name
  settings/colors          KEY=RRGGBB ...; KEY= or reset for the theme's
  settings/wallpaper       a file name; reset
  notify/send, notify/urgent
                           a notification
  notify/ctl               dismiss ID, dismiss all, choose ID N; quiet 0|1;
                           seen; forget ID, forget all
  clip/ctl                 use ID, forget ID, forget all
  media/ctl                toggle, play, pause, stop, next, previous,
                           seek SECONDS, player NAME
  session/ctl              lock, logout, restart|stop|start NAME; idle, off or
                           suspend MINUTES (0: never); awake 0|1
settings, notify, clip, media and session need p9session, which warren starts.
`,
}
