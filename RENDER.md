# p9wm renderer: the steps it follows

See README.org "Graphics: p9wm" for the overall design.

The **GPU path** uses GBM, EGL and GLES 3. The **CPU path** uses KMS dumb
buffers with memdraw/pixman. Both run the same steps; the CPU differences are
listed in §7. Build the CPU path first (README order, step 1).

**Built** (2026-12-22, `wm/gpu.c`): §1, compositing (§5 steps 1, 4–7), p9wl's
buffers (§6 steps 1–4), the fallbacks of §8. **Different from the plan**:
devdraw images stay in memory and memdraw draws them (§2–3 not built); a
window's flushed rectangles are uploaded to its texture. That keeps Plan 9's
exact pixels, makes reads free, and text is a small upload. Of §5.2 only
the primary plane: a fullscreen client's buffer goes on it, without
libliftoff. Explicit sync (§5.3) waits in p9wl, before the commit counts, not
on the GPU: p9wm then never has a frame that waits for a slow client.
Overlay planes (video) aren't built.

## Overview

```
 STARTUP (once, §1)
 ┌────────┐   ┌──────────┐   ┌──────┐ yes ┌──────────────┐   ┌───────────────┐   ┌──────────────┐   ┌──────────────┐
 │libseat │──►│ DRM/KMS  │──►│ GPU? │────►│GBM + EGL/GLES│──►│scanout buffers│──►│shaders, atlas│──►│ first commit │
 │seat fd │   │outputs,  │   └──────┘     └──────────────┘   └───────────────┘   └──────────────┘   │ (mode set)   │
 └────────┘   │modes     │      │ no      ┌──────────────────────────────┐                          └──────┬───────┘
              └──────────┘      └────────►│ dumb buffers + memdraw (§7)  │─────────────────────────────────┤
                                          └──────────────────────────────┘                                 ▼
 EVENT LOOP (every wakeup, §4)                                                                      ┌──────────────┐
  keyboard/mouse ──► rio gesture? ─yes─► menu / sweep / move (core)                                 │  event loop  │
                         └─no──► focused window's mouse / kbd files                                 └──────────────┘
  devdraw message ─► image ops / batch (§2, §3) ─► flush `v` ────────┐
  p9wl buffer ────► texture: dmabuf = no copy, shm = upload (§6) ────┼──► window DAMAGED
  /wm ctl, Lua ───► move / resize / focus / hide ────────────────────┘          │
  cursor moved only ─► cursor plane position, no frame                          ▼
                                                                    damage + no flip pending?
 FRAME (per output, §5)                                                         │ yes
 ┌─────────────┐   ┌──────────────┐   ┌──────────────┐   ┌───────────┐   ┌───────────┐   ┌────────────────┐
 │ plan planes │──►│ GPU waits on │──►│repaint region│──►│ composite │──►│  atomic   │──►│ vblank flip:   │
 │ (libliftoff)│   │client fences │   │ damage + age │   │ bottom→top│   │  commit   │   │ release bufs,  │
 └─────────────┘   └──────────────┘   └──────────────┘   └───────────┘   └───────────┘   │ frame callbacks│
        │ fullscreen game / video on a plane = direct scanout                ▲           └────────────────┘
        └────────────────────────────────────────────────────────────────────┘
```

| # | Stage | In → Out | What happens | § |
|---|---|---|---|---|
| 1 | Seat | login session → DRM fd, input fds | libseat grants access, no root | 1 |
| 2 | Outputs | DRM fd → connectors, modes, planes | atomic KMS, EDID via libdisplay-info | 1 |
| 3 | Renderer choice | GPU check → GPU or CPU path | GBM + EGL + GLES 3, else dumb buffers + memdraw | 1, 7 |
| 4 | Buffers | mode → 2–3 scanout buffers | each buffer's age tracked for partial repaint | 1 |
| 5 | Input | libinput event → window's mouse/kbd | rio gestures handled by the core, not the app | 4 |
| 6 | Images | `b`, `y`, `r`, `f` → textures | Plan 9 image = texture, 1×1 repl = colour | 2 |
| 7 | Drawing | `d`, `s`, shapes → batched instances | text from glyph atlas, shapes as CPU masks | 3 |
| 8 | Flush | batch → one instanced draw | on target change, read, full batch, `v` | 3 |
| 9 | Wayland buffer | fd from p9wl → window texture | dmabuf without copy, shm uploads damage | 6 |
| 10 | Damage | flushes, buffers, ctl → frame request | only changed areas get redrawn | 4 |
| 11 | Planes | windows + cursor → plane plan | fullscreen opaque buffer goes straight to screen | 5 |
| 12 | Sync | client fences → GPU wait | the CPU never blocks on the GPU | 5 |
| 13 | Composite | window textures → back buffer | background, windows bottom→top, borders, menus | 5 |
| 14 | Commit | back buffer + fence → atomic commit | non-blocking; on failure everything is composited | 5 |
| 15 | Flip | vblank → buffers released, callbacks | clients told when their frame was shown | 5 |
| 16 | Changes | hotplug, VT, GPU loss → reallocate/redraw | GPU loss falls back to the CPU path | 8 |

## 1. Startup

1. Open the seat with libseat and get the DRM fd. Input devices are opened
   through the same seat by libinput. Root is never needed.
2. Enable atomic modesetting and universal planes. List connectors, CRTCs and
   planes. Read EDID with libdisplay-info and pick each output's preferred mode.
3. Try the GPU:
   - create a GBM device on the fd and an EGL display on it, then a GLES 3
     context;
   - check that `EGL_EXT_image_dma_buf_import(_modifiers)` and
     `EGL_ANDROID_native_fence_sync` are present;
   - if any of this fails, use the CPU path (§7).
4. For each output, allocate 2–3 scanout buffers: GBM BOs with a modifier the
   primary plane accepts, each registered with `drmModeAddFB2WithModifiers`.
   Track each buffer's *age*.
5. Compile the shaders:
   - **draw**: src × mask, with flags for repl, solid colour and channel swizzle;
   - **composite**: window texture to screen;
   - **solid fill**.

   Create the glyph atlas and a scratch mask atlas.
6. First atomic commit: set the mode, show a cleared buffer on the primary
   plane, and put the cursor on the cursor plane.
7. Open the event loop (§4) and the devdraw sockets.

## 2. Images: devdraw messages

| Message | Steps |
|---|---|
| alloc `b` | Map the Plan 9 channel descriptor to a GL format. `k1/k2/k4/cmap8` are stored expanded to R8/RGBA8; the original format is remembered for reads. A 1×1 repl image becomes a uniform colour, not a texture. |
| screen / layer `A`, `L` | Each layer gets its own texture. Composite them, with no backing-store tricks. This is what nested rio uses. |
| window image (`winname`) | The window's texture, which the compositor shows (§5). |
| load `y`, `Y` | Expand low-depth formats, then `glTexSubImage2D` the rectangle. Add it to the image's damage. |
| read `r` | Flush the batch, `glReadPixels` into a PBO, wait for the fence, convert to the image's channel format, reply. Slow; tolerated. |
| free `f` | Drop a reference. The texture is deleted only after the GPU has finished the last frame that used it. |
| flush `v` | Flush the batch (§3). If the target is a window image, mark the window damaged and request a frame. |

## 3. Drawing and batching

1. **`d` (draw)**:
   - clip: `r ∩ dst.clipr ∩ dst.r`, then adjust the src and mask points;
     drop the draw if the result is empty;
   - if src or mask is the target itself and overlaps, copy that region
     into a temporary texture first;
   - append an instance (rect, src rect, mask rect, op, flags) to the batch
     for that target.
2. **`s`, `x` (strings)**: look up each character in the font cache. Missing
   glyphs are loaded into the atlas. Append one instance per glyph, with the
   atlas as the mask.
3. **`L`, `e`, `p`, `P` (lines, ellipses, polygons)**:
   - rasterize the coverage with memdraw into an A8 mask in the scratch atlas;
   - append one instance that uses it as the mask.

   This keeps Plan 9's exact pixels; tessellation can come later.
4. **Flush the batch** when:
   - the target changes,
   - a later command reads the target,
   - the batch is full,
   - the client sends `v` or `r`.
5. **Flushing**:
   - bind the target's FBO, set the viewport and the scissor;
   - set blending for the op: premultiplied alpha, with `SoverD` =
     `ONE, ONE_MINUS_SRC_ALPHA`;
   - upload the instance buffer and draw it with one instanced call;
   - add the union of the drawn rectangles to the target's damage.

## 4. Event loop

One OS-locked thread polls on:
- the DRM fd (page-flip events),
- libinput,
- devdraw client sockets,
- the p9wl socket,
- an eventfd from the Go side (ctl strings from `/wm` and wsys),
- a hotplug netlink socket.

Each wakeup:
1. Read input events and route them to the focused window's mouse and kbd
   queues. A rio gesture in progress (menu, sweep, move) is handled by the
   core itself.
2. Run every pending devdraw message (§2–§3), stopping when a socket would
   block.
3. Apply queued ctl strings (move, resize, hide, focus, label, Lua
   actions).
4. If anything is damaged and the output has no flip pending, render a frame
   (§5).
5. If only the cursor moved, do an atomic commit of the cursor plane's
   position. No compositing.

## 5. Frame, per output

1. **Wait for the right moment.** No new frame while the previous flip is
   still pending. Later: start rendering a few ms before vblank, to cut
   latency.
2. **Plan the planes.** Ask libliftoff to place the layers:
   - windows in stacking order, plus the cursor;
   - a fullscreen, opaque client dmabuf goes straight onto the primary plane
     (direct scanout), and steps 4–5 are skipped;
   - video buffers can go on overlay planes;
   - whatever doesn't fit on a plane gets composited.
3. **Client sync.** For p9wl buffers with explicit sync, import the acquire
   fence (syncobj → EGL sync) and wait for it *on the GPU* (`eglWaitSync`).
   The CPU never blocks on it.
4. **Repaint region.** Take the next back buffer, then
   `repaint = this frame's damage ∪ damage of the last (age − 1) frames`.
   Unknown age means the whole output.
5. **Composite**, with the scissor set to the repaint region:
   1. background;
   2. windows, bottom to top. Skip fully covered windows, and clip each
      quad to its visible region;
   3. borders, then rio overlays (button-3 menu, sweep rectangle,
      move/resize outline);
   4. a software cursor, if there is no cursor plane.
6. **Out fence.** Create an EGL native fence for the rendering and pass it
   as the plane's `IN_FENCE_FD`. Do a non-blocking atomic commit with a
   page-flip event.
   - If the test commit fails (bad plane setup), redo the frame with
     everything composited on the primary plane.
7. **On the flip event**:
   - age the buffers;
   - release client buffers that are no longer on screen (`wl_buffer.release`
     or a release syncobj);
   - send frame callbacks and presentation feedback, with the flip
     timestamp, to p9wl;
   - wake devdraw clients waiting for a flush;
   - clear the damage that was shown.

## 6. p9wl buffers ("attach buffer to window")

1. Receive the fds (`SCM_RIGHTS`) with the format, modifier, stride and
   offsets per plane.
2. **dmabuf**: import it once as an `EGLImage`, bind that to a texture, and
   cache it by buffer id. Later commits only update damage, with no copy.
3. **wl_shm**: `mmap` the buffer. On each commit, upload only the damaged
   rectangles to the window texture.
4. The window's texture becomes the client's buffer, and the window is
   marked damaged (§5).
5. Before a buffer is released (§5.7), check scanout eligibility. A buffer
   whose format and modifier a plane accepts becomes a direct-scanout
   candidate.

## 7. CPU path

- Scanout buffers are `mmap`'d dumb buffers. Images are RAM (memimage).
- §3 becomes plain memdraw calls (pixman for the SIMD inner loops). There is
  no batching.
- §5 composites with pixman into the back buffer, clipped to the repaint
  region. Planes are only primary and cursor; there's no direct scanout.
- p9wl: `wl_shm` buffers are used in place, dmabufs are `mmap`'d and copied
  (slow).

## 8. Output changes and session

- **Hotplug or mode change**:
  1. list the outputs again and reallocate their buffers (§1.4);
  2. send the affected windows a resize, as rio does, so clients redraw at
     the new size.
- **VT switch** (libseat disable):
  1. stop rendering and release the DRM fd.

  On resume: page-flip a full frame, and treat every image as damaged.
- **GPU loss** (context reset or EGL error):
  1. switch to the CPU path;
  2. send every client a resize, so it redraws everything (rio's "reshaped"
     behaviour);
  3. drop the GPU state.

## 9. Testing

- **Headless mode**: render into GBM or RAM buffers, with no KMS, and write
  each frame to a file.
- **Pixel tests**: run each devdraw message on the GPU path and compare it
  with memdraw pixel by pixel (based on 9front's `drawtest`). Small
  differences in blending and rounding are allowed, within a stated
  tolerance.
- **Timing**: log frame time, input-to-flip latency and the number of flushes
  per frame.
