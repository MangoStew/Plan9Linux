# From Wayland to Plan 9 files

How to make a Wayland program use its p9wm window directly: by the files in
`/wm` (`p9wm -ns`), with no Wayland anywhere. What it gains: it works over
the network (`p9 import`), scripts can see and drive it, and it needs no
display library. The files are described in `cmd/p9wm/files.go`.

## Choose the cheapest way

| The program | Do this | Work |
|---|---|---|
| uses SDL 2 or 3 | nothing: our SDL driver (`INSTALL.md`, "SDL programs") | none |
| must run today, or is GTK, Qt or tied to Wayland throughout | `p9way program` | none |
| has an output or platform layer with several back ends (mpv, GLFW, a game engine) | add a back end with `ports/p9win.c` | 300 to 600 lines |
| is yours, or small | write to `p9win`, or to the files | small |

What we did, as examples:

| Program | How | Why |
|---|---|---|
| mpv | `ports/mpv/vo_p9.c`, an output like its X11 one | one struct of functions to fill in |
| kitty | `ports/kitty/p9_window.c`, a fourth module beside x11, wayland, cocoa | its GLFW has a fixed list of platform functions |
| foot | `p9way foot` | Wayland is its design: about 15,000 lines use it |
| emacs (pgtk) | `p9way emacs` | GTK draws and handles input; that would be a GDK back end |

`guix build -f ports/guix.scm` builds mpv and kitty. Elsewhere, run
`ports/mpv/patch.sh` or `ports/kitty/patch.sh` on the unpacked source and
build as usual. Outside p9wm both work as they always did.

## p9way: unmodified programs

    p9way foot
    p9way emacs

starts a p9wl for this program alone and shows its windows through `/wm`.
The first takes over the window you are in; others are new ones. It ends
with the program and gives its exit status. p9wm needs no `-wl`.

- `XDG_SESSION_TYPE` is set and `DISPLAY` unset. A GTK program that still
  picks something else: `GDK_BACKEND=wayland`; Qt: `QT_QPA_PLATFORM=wayland`.
- The keyboard layout is `$XKB_DEFAULT_LAYOUT`'s (US if unset). Characters
  the layout lacks are typed all the same.
- Menus are drawn inside their window; one taller than the window is cut off.
- OpenGL programs draw in software. No drag and drop, no primary selection.
- Under `p9wm -wl` Wayland programs run without p9way, and faster. p9way is
  for the network, and for a p9wm without p9wl.

## What becomes what

| Wayland | `/wm` | `p9win.h` |
|---|---|---|
| `wl_display_connect` | are there `/wm/shm`, `mouse`, `kbd`, `wctl`, `winid`? | `p9win_here` |
| `xdg_toplevel`, the first | the window you were started in: it exists already | `p9win_open(0)` |
| `xdg_toplevel`, others | open `clone`, read N; the files are in `win/N/`; close it: gone | `p9win_open(1)` |
| `configure`, its size | an `r` record in `mouse`; then the size from `wctl`, or `shm` | `P9resize`, `p9win_size` |
| `set_title` | write `label` | `p9win_title` |
| `set_fullscreen` | `full 1` to `wctl` | `p9win_full` |
| `xdg_toplevel.close` | reads of the window's files fail; SIGHUP | `P9gone` |
| `activated` state | `focus N` in `event` | `P9focus` |
| `wl_shm` pool and buffer | a memfd sealed with F_SEAL_SHRINK; `buf PID FD w h stride` to `shm` | `p9win_pixels` |
| `damage` + `commit` | `show x0 y0 x1 y1` to `shm` | `p9win_show` |
| `wl_buffer.release` | the write returned: draw again | same |
| frame callback | read `shm` after a `show` | `p9win_vsync` |
| dmabuf | `dmabuf ...`, `show SLOT` to `shm` | `p9win_dmabuf`, `showbuf`; `p9gl` does it |
| `wl_pointer` | `mouse`: `m x y buttons msec`; the wheel is buttons 8 and 16 | `P9mouse` |
| `wl_keyboard` + xkbcommon | `kbd`: `k`/`K` keys now down, `c` a character | `P9key`, `P9text` |
| `wl_pointer.set_cursor` | 72 bytes to `cursor`: 16 by 16, two colours | `p9win_cursor` |
| data device (clipboard) | read and write `snarf` | `p9win_getsnarf`, `putsnarf` |
| `wl_output` | `outputs` | `p9win_outputs` |
| `xdg_popup`, subsurface | draw it yourself, in your window | |
| `xdg_decoration` | p9wm draws the border: draw none | |
| layer shell, app id, icons, IME, drag and drop | nothing | |

## The program's shape

```c
P9win *w = p9win_open(0);
P9event e;
struct pollfd p = { p9win_fd(w), POLLIN };
int wid, hgt, stride, draw = 1;

p9win_title(w, "hello");
p9win_size(w, &wid, &hgt);
for(;;){
	if(draw){
		uint32_t *pix = p9win_pixels(w, wid, hgt, &stride);
		paint(pix, wid, hgt, stride);		/* x8r8g8b8; stride in bytes */
		p9win_show(w, 0, 0, wid, hgt);
		draw = 0;
	}
	poll(&p, 1, -1);			/* and the program's own descriptors */
	while(p9win_event(w, &e))
		if(e.type == P9gone)
			return 0;
		else if(e.type == P9resize)
			draw = p9win_size(w, &wid, &hgt) == 0;
}
```

Copy `ports/p9win.[ch]` into the program (libc and pthreads, MIT). For
OpenGL add `p9gl.[ch]`: contexts drawn off screen by the GPU, and a "swap
buffers" that gives p9wm the frame where it is, in GPU memory. Where p9wm has
no GPU or is another machine, it reads the frame back (`P9GL=readback`: always).

## What is different, and bites

- **You don't choose your size.** `p9win_ask` asks; the answer is a
  `P9resize`, or nothing. Start with the size the window has.
- **Keys and text are two events.** A key says what it types *unshifted*:
  shift-2 is the key `2`, then the text `@`. Shortcuts look at `P9key` with
  `mods`; text comes from `P9text` alone. If your program wants both in one
  event (GLFW does), hold the key back until its text comes, as
  `p9_window.c` does. Text can also come with no key: composed, or written
  by a script.
- **Repeat** is p9wm's: `P9text` with `repeat` set. Don't run a timer.
- **No scale.** A pixel is a pixel; the output's scale is 1.
- **Pixels are opaque.** Blend with your background before showing.
- **One clipboard**, text only, and nothing says when it changes: read it
  when pasting. Keep an X-style primary selection inside the program.
- **Shared memory needs the same machine.** Over the network `buf` fails;
  p9win then writes images to `window`. `P9NOSHM=1` makes it do so, for a test.

Without p9win, these are the traps of a kernel 9P mount:

- `poll` says that every file is ready. Give each file you wait on a thread.
- A blocked read can't be interrupted by closing the file; and a write waits
  for a read on the *same open* of a file. Open `mouse` twice to do both.
- Read whole records: 49 bytes of `mouse`, 36 of `shm`, a good 4 KB of `kbd`.
- One program at a time has `kbd` open (EBUSY).

## Porting a program: the order that worked

1. Find the seam: the struct of functions, or the platform file. If Wayland
   calls are spread all over, stop and use p9way.
2. Make the build take a new back end with `p9win.c` in it, every function a
   stub. Choose it when `p9win_here()`, before X11 and Wayland.
3. Window, pixels, title. Then resize, then `P9gone`.
4. Keys, text, mouse, wheel. Then cursor, clipboard, full screen.
5. Look for what the program does "if not Wayland": it often means X11. In
   kitty: functions only its x11 module has, and sRGB surfaces, which Mesa
   doesn't have off screen.
6. Put it in `spikes/step13-ports.sh`.

Keep the change to the program's own files a few lines, made by a script that
stops if it doesn't find them (`ports/patch-lib.sh`), and the rest in new files.

## Limits

- mpv: scaled by the CPU; no hardware decoding to the screen, no HDR. For
  large video use `p9wm -wl` and mpv's own outputs.
- kitty: no panels, no IME, no transparent background.
- p9gl: frames stay on the GPU only if p9wm draws on it too (`-gpu`), and may
  open our descriptors: with Yama's `ptrace_scope` 1 or more they are read back.
  It relies on the kernel's implicit sync: right for AMD and Intel, not NVIDIA.
- Cursors become 16 by 16 in black and white.
