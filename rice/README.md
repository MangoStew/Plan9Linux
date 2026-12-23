# The honeycomb rice

p9wm with the ember window manager, its effects, and a Quickshell shell:
wallpaper, bar, launcher, calendar, volume, notifications.

    rice/start        on a text VT: the real thing; in a desktop: in a window

To have it always, make `~/.config/p9wm/init.lua` one line:

    dofile("/path/to/Plan9Linux/rice/init.lua")

- **Colours** come from `~/.config/theme/current.sh`, the wallpaper from
  `~/.config/theme/wallpaper` (or `$RICE_WALLPAPER`). The shell follows a
  theme change at once; window borders at super-shift-r.
- **Quickshell** need not be installed: `shell.sh` gets it with `guix shell`.
- **The comb** is the workspaces: gold is on the screen, pale has windows.
  Click one to go there. Click the layout's name for the next layout, the
  clock for the calendar, the volume to mute (the wheel changes it).
- **Notifications** need a session bus with no other daemon (mako) on it.

**As a login session**, for a user with none of this at home: `rice.scm`
builds `p9rice`, which brings Quickshell, the fonts, a wallpaper and a
palette, and starts `p9run`. A session bus too, if there is none. Its `#:home` links
configs into that user's home, leaving files of their own alone.

**Colours and wallpaper** can be changed while it runs, and are kept:
`p9msg -w settings/colors accent=5891d5`, `p9msg -w settings/wallpaper FILE`;
`reset` for the theme's again. New terminals follow; open ones don't.

| Keys (super-) | |
|---|---|
| return, p, s | terminal, launcher, scratchpad |
| 1..9, tab, [ ] | workspace (shift-1..9: send the window), the last one, previous/next |
| j k, arrows | focus; with shift: move the window |
| h l, - = | first split, gaps |
| space, t w m f | next layout; dwindle, master, monocle, float |
| e, shift-space, shift-c | fullscreen, float, close |
| button 1, 3 | move, resize |
| shift-l | lock the screen |
| shift-r, shift-q | reload, quit |

`init.lua` holds the look and the settings; `shell/*.qml` the shell, which
reloads itself when they are saved.
