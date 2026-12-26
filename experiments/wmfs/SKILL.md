---
name: wmfs
description: Drive a Hyprland desktop (Omarchy) by files - run commands in terminals the user sees, use a browser, search the web in it, use other programs, type, read windows, take pictures, fill forms, arrange windows and workspaces, all in two or three commands.
---

# The desktop, by p9msg

The desktop is another machine: its terminals and `~` are there. Pictures and these scripts are on your side.
A job takes two commands: `look`, then one `batch` (or `form`) with all the rest; if there is nothing to find out first
(new terminals, a browser), only the `batch`. They wait and check, and say what isn't so. After "all done and checked"
answer the user: no second look, no picture of the screen, no `p9msg -r clipboard`. Never `sleep`.

**Do everything in view of the user, unless they tell you not to.** They watch the screen and want to follow:

- Work on the workspace that shows (WS `.`), or `show` the other one first, not last. Hide or cover nothing of theirs.
- Commands that change or make something, or whose output they asked for: in a terminal that stays (`open`, or `type` into
  one that is there), not by `sh`, which closes its terminal at once. `sh` and `look 'COMMAND'` are for looking things up.
- Use the program they would: the browser's window, not curl or yt-dlp; the form, not its file.
- **Search in the browser, always**: whatever you have to look up on the web, also only for yourself (the newest video, an
  address, a version, how to do something). Not by the WebSearch or WebFetch tools, curl or yt-dlp, unless they ask for that.
- Close every window you opened once it is of no more use: `close NAME` as the last lines of the batch (an install that
  is done, a look at a file, a tab). What stays is the result they asked for, what must go on running,
  and what failed. Never close a window that you didn't open, unless they ask.
- Leave the result showing. If something can't be done in view, say so before you do it.

## 1. See all at once

    p9msg script look 'cd ~/app; ls -l; head -vc 2500 *; grep -nm3 -iE "error|refused|fail| 50[0-9]" *.log'

Prints the screens, every window (number, workspace, place), what each terminal ran, if it is RUNNING or ENDED and with
which status, its last lines; of other windows the file of a picture (Read them all in one turn). The command is
optional and runs on the desktop: put in it all that the job may need (programs, settings, data, first errors of logs),
so that you needn't ask twice. `-w '12 14'` only these windows, `-n 40` more lines of each.

## 2. Do all at once

    p9msg script batch <<'EOF'
    show 6
    open fix 6 2x2:3 sed -i 's/^size = 0$/size = 10/' ~/app/a.conf && cat ~/app/a.conf
    wait fix
    restart 14
    wait 14 started, port \d+
    close fix
    open logs 6 2x2:1 tail -f ~/logs/a.log
    open test 1 - until ~/bin/test; do sleep 1; done
    wait 60s test
    shot logs ~/shots/logs.jpg
    type 15 yes, "all" of $it
    put 15 6 2x2:2
    clipsh grep -m1 -i error ~/logs/a.log | cut -d' ' -f2
    EOF

One thing a line, in this order; text is taken as it stands, no quoting. A whole file: `open w . - cat >~/a.py <<'X'`,
its lines, `X`. It stops at the first that fails, says why and which lines are not done: give only those again.
WIN is a number, a NAME you gave (also in a batch before), or a whole title.

| | |
|---|---|
| `open NAME WS CELL COMMAND` | new terminal on workspace WS, COMMAND typed there; stays open, running or not |
| `put WIN WS CELL` | move it; WS `.`: where it is |
| `tile WS WIN...`, `columns WS WIN...` | there as tiles; as tiles side by side, left to right, of one width |
| `type WIN TEXT`, `keys WIN ctrl-c tab f5` | TEXT and Return; keys. What came of it is shown at the end: no `wait` needed |
| `restart WIN [COMMAND]` | ctrl-c, then the same command, or COMMAND |
| `wait [60s] WIN [REGEXP]` | till its command ended, or put out a line like it (grep -P) since it began: that for what never ends (top, servers). Without a time it gives up after 6 to 20 s |
| `sh COMMAND` | on the desktop, prints the output, leaves no terminal: only to look something up |
| `clip TEXT`, `clipsh COMMAND` | clipboard: exactly TEXT (more lines: each after one blank); what COMMAND puts out there |
| `shot WIN FILE.jpg`, `show WS`, `close WIN...` | picture on your side; workspace on the screen |

CELL: `2x3:4` is the 4th cell, in reading order, of 2 columns and 3 rows that fill what the bar leaves (title bars
counted in); `X,Y,W,H` in pixels, the same way; `-` a tile.

## Install something; passwords

    p9msg script batch <<'EOF'
    open inst . - omarchy-install-browser brave
    wait 570s inst
    close inst
    EOF

- First tell the user, in the same turn, what you install and that a terminal will ask for their password. `wait` puts that
  terminal in front of them, notifies them, and goes on once they have typed it. Never type, ask for or look for a password.
- Give the command's Bash call a timeout of 600000. Wait for the end, without a REGEXP: what fails then says so at once.
- If it says nobody typed it: end your turn, saying which window waits. Don't start it again, or do the rest meanwhile.
- Whatever uses sudo goes in `open`, never in `sh`, `clipsh` or `look`: there nobody can answer.
- On Omarchy: `omarchy-install-browser NAME`, `omarchy-pkg-add NAME`, `omarchy-pkg-aur-add NAME`; they don't ask [Y/n].

## A browser, other programs

    p9msg script batch <<'EOF'
    browse web . - example.org/shop
    fill web Email = a@b.org
    follow web Sign in
    page web
    EOF

**Use the browser that is open.** `browse` opens a new tab in it (`. -` leaves it where it is, in view), and starts one only if
there is none; `tab WIN ADDRESS` in that window, where several are open or they named one. Don't `start` a browser that
runs, and don't `go` in a tab that is theirs: that loses their page. `close web` closes only your tab. For two pages side
by side: `window NAME WS CELL ADDRESS`. A browser they named that isn't open: `start web . - brave example.org`.

To search: `browse web . - google.com/search?q=two+words`, on a site that has its own search there
(`youtube.com/results?search_query=two+words`); then `page web REGEXP` for the results as text, and `follow web TITLE` to open one.
Search again in the same tab: `go web ADDRESS`. If the page asks to accept cookies or to prove you are human, leave that
to the user and say so, or use another search site.

Each step waits till the page rests and says its new title; at the end there is a picture: Read it only if the text
doesn't tell. Where you know the address (a search: `site.org/search?q=two+words`), go straight there.
`go WIN ADDRESS`; `page WIN [REGEXP]` its text, or the lines like it; `follow WIN TEXT` the link or button with that text;
`fill WIN LABEL = TEXT` the field after LABEL; `click WIN X Y` as in the picture, then `type WIN TEXT` (`text`: without
Return); `scroll WIN 5`; `wait 30s WIN TITLE`; `start NAME WS CELL COMMAND` another program with a window.

## A form in a terminal, from a CSV

    p9msg script form 12 '~/shop/new.csv'

Types each row of the desktop's CSV into the form in window 12, turns choices, saves, types the code it asks for, checks
each row; decimal points, commas and dates it changes as the form asks. Other changes: `-e 'COLUMN=SED'`; after a stop
`-from ROW`; a field of another name `-as 'COLUMN=Field'`; other keys: `form -h`. 5 s, and half a second a row.

## The rest

`p9msg -r win/N/text` all of a terminal's text; `p9msg -w win/N/ctl 'fullscreen on'`, also `focus hide show float`
(`p9msg -r win/README`); `p9msg shot a.jpg` the screen; all of batch: `p9msg script batch -h`.
