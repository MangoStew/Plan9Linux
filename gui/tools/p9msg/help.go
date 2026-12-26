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
	"runh": `usage: p9msg run [-b] [-in N] [-t SECONDS] COMMAND...

Open a terminal on the screen, put COMMAND and Return into it as from the
keyboard, where the user sees it, wait until it is done and print its output.
The keys go to that window whatever has the focus, and are checked to be there.
The exit status is the command's; the terminal stays open.
  -b           don't wait, for what goes on as top does: print only the number
               of its window. If it ends at once, as without -b
  -in N        type into window N, a terminal at its prompt, not a new one
  -t SECONDS   how long to wait, 30 if not given. Then p9msg fails with
               status 124, and the command still runs

  p9msg run 'uname -r | tee ~/kernel'
  p9msg run -in 14 make
  n=$(p9msg run -b 'tail -f log') && p9msg wait win/$n/text ready

COMMAND can be long and have many lines, so this writes a file there:

  p9msg run "cat >~/bin/a <<'EOF'
  ...
  EOF"

It says which window it was: read all of it with p9msg -r win/N/text. It works in
the kitty that warren starts, with bash, zsh or fish.
`,
	"scripth": `usage: p9msg script
       p9msg script NAME [ARG...]

List the scripts in ~/.config/p9wm/scripts, or run one.

To add one, put a file there. Its name is the command; the first comment in it
says how to call it and what it does, and is what the list shows. NAME.lua is
run by p9ui, in Lua 5.1, and ends with quit() (p9ui -lib); anything else must
be executable and start with #!/bin/sh or the like.

  #!/bin/sh
  # check DIR: run make test there in a new terminal; its output and status
  exec p9msg run "cd '$1' && make test"

A script can call others: p9msg script NAME.
`,
	"waith": `usage: p9msg wait [-t SECONDS] FILE REGEXP

Read a file of p9wm's tree until a line of it matches REGEXP; print that line.
After SECONDS, 10 if not given, print what the file has, and fail.

  p9msg wait win/14/text 'tests? passed'
  p9msg wait win/14/label vim
  p9msg wait status '"layout":"master"'
`,
	"shoth": `usage: p9msg shot [-in N] [-r X0,Y0,X1,Y1] [-s [-t SECONDS]] FILE.jpg | FILE.png

Save a picture of the screen, or of less, which is quicker to send and to read.
  -in N            only window N, without its border, even if others cover it
  -r X0,Y0,X1,Y1   only that part of the screen, or of window N
  -s               first wait until it no longer changes: a page that loads.
                   A second at least, and at most 8, or -t SECONDS

  p9msg shot -in 14 a.jpg
  p9msg shot -r 0,0,1366,56 bar.png

p9msg -r win/N/ctl says where window N is on the screen: X0 Y0 X1 Y1. The words
in a terminal are p9msg -r win/N/text. The JPEG is a tenth of the PNG or less.
`,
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
  key TEXT                       as if it was typed; a line break is Return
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
  brightness up|down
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
  win/N/cmd                its shell's last command: done or not, status, output
  screen.jpg, screen.png   the screen (p9msg shot)
  win/N/window.jpg, .png   what is in a window
  settings/colors, settings/wallpaper
  notify/log               the last notifications
  session/programs, session/state, session/idle
settings, notify and session need p9session, which warren starts.
`,
	"-fh": `usage: p9msg -f FILE

Print a file's lines as they come, until it is interrupted:
  event                    windows, focus, monitors, status, the lock
  lockstate                for a lock screen
  settings/event           what was changed
  notify/event             notifications, as JSON
  session/event            locked, unlocked
settings, notify and session need p9session, which warren starts.
`,
	"-wh": `usage: p9msg -w FILE TEXT...

Write to a file of p9wm's tree; without TEXT, what comes by a pipe:
  ctl                      what p9msg does without -w (p9msg -mh)
  snarf                    the snarf buffer
  kbdin                    type into the current window
  scale "NAME 1.5"         how large things are on a monitor
  input "touchpad natural 1"
  win/N/ctl                move X Y; resize MINX MINY MAXX MAXY; top; bottom;
                           current; hide; unhide; delete; keys 1; keys 0
  win/N/paste              the same at once, as pasted into a terminal
  win/N/label              its name
  win/N/type               type into it, current or not; a line break is Return
  settings/colors          KEY=RRGGBB ...; KEY= or reset for the theme's
  settings/wallpaper       a file name; reset
  notify/send, notify/urgent
                           a notification
  notify/ctl               dismiss ID, dismiss all
  session/ctl              lock, logout, idle MINUTES, restart|stop|start NAME
settings, notify and session need p9session, which warren starts.
`,
}
