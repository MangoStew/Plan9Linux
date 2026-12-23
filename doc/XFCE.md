# XFCE on p9wm

Built 2026-12-23. **Headless only, tty2 untried.** XFCE 4.20's own programs run
unmodified on p9wm, which takes the place of xfwm4 (or of xfwl4, XFCE's own
Wayland compositor).

    xfce/start                               # builds, and says what to type on tty2
    xfce/start -b nested -size 1600x900      # a window in a desktop, to try it

| Part | |
|---|---|
| `wm/lua/xfwm.lua` | the window manager, a policy like dwl and ember: floating windows, workspaces, xfwm4's keys (listed at its top) |
| `xfce/init.lua`, `session.sh` | the policy with XFCE's colours; starts `xfce4-session` |
| `xfce/programs.scm`, `guix.scm`, `start` | which XFCE programs; the command `p9xfce` with them; build and run |
| `p9wl/desktop.c` | what XFCE needs of Wayland: `xdg-output`, `wlr-foreign-toplevel-management` (taskbar), `ext-workspace` (pager) |
| `wm/core.c`, `wm/ext.c` | requests `desk` and `task`, event `ask` (`POLICY.md`, "A desktop") |
| `spikes/step23-xfce.sh` | the test |

XFCE is GPL: its programs are run, nothing is copied from them.

## How it is

- Every window is in the taskbar, Plan 9's too, and is still files in `/wm`.
- Programs draw their own title bars. A Plan 9 window has none: move it by its
  border (button 3) or with alt-button1, resize with button 1 or alt-button3.
- "Log out" ends p9wm. xfce4-session would run `loginctl terminate-session`;
  `XFCE4_SESSION_COMPOSITOR` in `session.sh` keeps it from that.
- "Lock screen" and ctl-alt-l are p9wm's own lock.
- Notifications are xfce4-notifyd's, so `/wm/notify` has none.

## Missing

- Which window is on which workspace isn't told to XFCE: the taskbar shows the
  windows of all workspaces, and the pager can't move them. It would take
  XFCE's private protocol, which may change in 4.22.
- Display settings (`wlr-output-management`): use `wm.arrange`.
- The keyboard and mouse settings do nothing: p9wm sets those.
- Snapping when dragged to an edge, showing windows while alt-tab goes through
  them, "always on top", "on all workspaces".
- Layers are above or below the windows, with no order between the two on each side.
- LXQt: untried; it wants much the same protocols.
