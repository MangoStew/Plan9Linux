#!/bin/sh
# Add p9wm windows to an unpacked kitty source tree. Written against 0.48.2.
#   gui/ports/kitty/patch.sh kitty-0.48.2
# They are a fourth GLFW module, glfw-p9.so, beside x11, wayland and cocoa,
# used where there are window files, or /wm/clone to make a window, if linux_display_server is auto.
set -eu
here=$(cd "$(dirname "$0")" && pwd)
. "$here/../patch-lib.sh"
cd "${1:?usage: patch.sh kitty-source-directory}"

if ! grep -q _GLFW_P9 glfw/internal.h; then
	swap glfw/internal.h '#elif defined(_GLFW_OSMESA)' '#elif defined(_GLFW_P9)
 #include "p9_platform.h"
#elif defined(_GLFW_OSMESA)'
	swap glfw/input.c '#if defined(_GLFW_X11) || defined(_GLFW_WAYLAND) || defined(_GLFW_COCOA)' '#if defined(_GLFW_X11) || defined(_GLFW_WAYLAND) || defined(_GLFW_COCOA) || defined(_GLFW_P9)'
	# our surfaces are not sRGB, whatever the driver can do; only the x11 module has this function
	after kitty/gl.c '        global_state.supports_framebuffer_srgb = (GLAD_GL_ARB_framebuffer_sRGB + GLAD_GL_EXT_framebuffer_sRGB) != 0;' '        if (!global_state.is_wayland && !glfwGetX11Window) global_state.supports_framebuffer_srgb = false;'
	# p9wm closes a window without asking: there is none left to ask in
	swap kitty/glfw.c '    global_state.callback_os_window->close_request = CONFIRMABLE_CLOSE_REQUESTED;' '    global_state.callback_os_window->close_request = !global_state.is_wayland && !glfwGetX11Window ? IMPERATIVE_CLOSE_REQUESTED : CONFIRMABLE_CLOSE_REQUESTED;'
	after glfw/source-info.json '{' '  "p9": {
    "headers": [],
    "sources": [
      "p9_window.c",
      "p9win.c",
      "p9gl.c",
      "posix_thread.c",
      "null_joystick.c",
      "backend_utils.c",
      "dbus_glfw.c",
      "linux_notify.c"
    ]
  },'
	swap glfw/glfw.py "    elif module == 'cocoa':" "    elif module == 'p9':
        ans.cflags.append('-pthread')
        for dep in 'egl dbus-1'.split():
            ans.cflags.extend(pkg_config(dep, '--cflags-only-I'))
        ans.ldpaths.extend('-pthread -lm -ldl'.split())
        for dep in 'egl dbus-1'.split():
            ans.ldpaths.extend(pkg_config(dep, '--libs'))

    elif module == 'cocoa':"
	swap setup.py "    modules = 'cocoa' if is_macos else 'x11 wayland'" "    modules = 'cocoa' if is_macos else 'x11 wayland p9'"
	swap kitty/constants.py 'def detect_if_wayland_ok() -> bool:' 'def in_p9wm() -> bool:
    d = os.environ.get("WM") or "/wm"
    return any(all(os.path.exists(os.path.join(d, x)) for x in files)
               for files in (("shm", "mouse", "kbd", "wctl", "winid"), ("clone", "win", "event")))


def detect_if_wayland_ok() -> bool:
    if in_p9wm():
        return False'
	after kitty/main.py '    glfw_path,' '    in_p9wm,'
	swap kitty/main.py "    glfw_module = 'cocoa' if is_macos else ('wayland' if is_wayland(opts) else 'x11')" \
"    glfw_module = 'cocoa' if is_macos else ('wayland' if is_wayland(opts) else 'x11')
    if glfw_module == 'x11' and opts.linux_display_server == 'auto' and in_p9wm():
        glfw_module = 'p9'"
fi
# glfwRequestWaylandFrameEvent is there in the wayland and p9 modules only
if ! grep -q glfwRequestWaylandFrameEvent kitty/state.c; then
	# p9wm says when a picture is on the screen, as Wayland does: nothing blocks for it
	swap kitty/state.c '    if (global_state.is_wayland) global_state.has_render_frames = true;' '    if (global_state.is_wayland || glfwRequestWaylandFrameEvent) global_state.has_render_frames = true;'
	swap kitty/child-monitor.c '            if (!global_state.is_wayland || (monotonic() - w->viewport_resized_at) > s_double_to_monotonic_t(1)) {' '            if (!(global_state.is_wayland || glfwRequestWaylandFrameEvent) || (monotonic() - w->viewport_resized_at) > s_double_to_monotonic_t(1)) {'
	# the scale is known without a window made for it; and one that is to be seen may open at once
	swap kitty/glfw.c '    glfwWindowHint(GLFW_VISIBLE, window_state != WINDOW_HIDDEN && global_state.is_wayland);' '    glfwWindowHint(GLFW_VISIBLE, window_state != WINDOW_HIDDEN && (global_state.is_wayland || glfwRequestWaylandFrameEvent));'
	swap kitty/glfw.c '        temp_window = glfwCreateWindow(640, 480, "temp", NULL, common_context, NULL);' '        if (!glfwRequestWaylandFrameEvent) temp_window = glfwCreateWindow(640, 480, "temp", NULL, common_context, NULL);'
	swap kitty/glfw.c '        if (temp_window == NULL) glfw_failure;' '        if (temp_window == NULL && !glfwRequestWaylandFrameEvent) glfw_failure;'
fi
# "kitten @ ls" says which window of p9wm each is: p9wm gives out their text (/wm/win/N/text)
if ! grep -q glfwGetP9Window kitty/glfw.c; then
	after kitty/glfw-wrapper.h '#define glfwGetX11Window glfwGetX11Window_impl' '
typedef unsigned long (*glfwGetP9Window_func)(GLFWwindow*);
GFW_EXTERN glfwGetP9Window_func glfwGetP9Window_impl;
#define glfwGetP9Window glfwGetP9Window_impl'
	after kitty/glfw-wrapper.c '    if (glfwGetX11Window_impl == NULL) dlerror(); // clear error indicator' '
    *(void **) (&glfwGetP9Window_impl) = dlsym(handle, "glfwGetP9Window");
    if (glfwGetP9Window_impl == NULL) dlerror(); // clear error indicator'
	swap kitty/glfw.c '    if (!glfwGetX11Window) { PyErr_SetString(PyExc_RuntimeError, "Failed to load glfwGetX11Window"); return NULL; }' '    if (glfwGetP9Window) return PyLong_FromUnsignedLong(glfwGetP9Window(w->handle));
    if (!glfwGetX11Window) { PyErr_SetString(PyExc_RuntimeError, "Failed to load glfwGetX11Window"); return NULL; }'
fi
# The shell tells when a command is done (/wm/win/N/cmd). For that kitty reads bash's startup files itself, and
# doesn't know the one of Guix, eweOS and others: aliases and the prompt were lost.
# Packages leave it off for that; here it is on, without its cursor, title and sudo.
grep -q '"no-cursor", "no-title"' setup.py ||
	swap setup.py "        raw = repl('shell_integration', raw, frozenset(Options.shell_integration.split()), frozenset(args.shell_integration.split()))" '        raw = repl('\''shell_integration'\'', raw, frozenset(Options.shell_integration.split()), frozenset({"enabled", "no-cursor", "no-title", "no-sudo"}))'
grep -q 'ETC_LOCATION/bashrc"' shell-integration/bash/kitty.bash ||
	swap shell-integration/bash/kitty.bash '                for _ksi_i in "$KITTY_BASH_ETC_LOCATION/bash.bashrc" "$KITTY_BASH_ETC_LOCATION/bash/bashrc" ; do' '                for _ksi_i in "$KITTY_BASH_ETC_LOCATION/bash.bashrc" "$KITTY_BASH_ETC_LOCATION/bash/bashrc" "$KITTY_BASH_ETC_LOCATION/bashrc" ; do'
# One thread takes keys, reads what programs print, and draws. It read all that a program had printed, up to 1 MB and
# a second or half of it on a slow machine, before it did the rest. Now a window has a few ms of each turn.
if ! grep -q PARSE_SLICE kitty/vt-parser.c; then
	after kitty/vt-parser.c '#define BUF_SZ (1024u*1024u)' '#define PARSE_SLICE ms_to_monotonic_t(4ll)
#define PARSE_CHUNK 4096u'
	swap kitty/vt-parser.h '    bool input_read, write_space_created, has_pending_input;' '    bool input_read, write_space_created, has_pending_input, has_more;'
	swap kitty/vt-parser.c '        const bool sentinel_found = utf8_decode_to_esc(&self->utf8_decoder, self->buf + self->read.pos, self->read.sz - self->read.pos);' '        const bool sentinel_found = utf8_decode_to_esc(&self->utf8_decoder, self->buf + self->read.pos, MIN(PARSE_CHUNK, self->read.sz - self->read.pos));'
	swap kitty/vt-parser.c '    } while (self->read.pos < self->read.sz);' '    } while (false);    // run_worker goes on, if there is time'
	swap kitty/vt-parser.c '                self->read.consumed = 0;' '                const monotonic_t until = monotonic() + PARSE_SLICE;'
	swap kitty/vt-parser.c '                } while (self->read.pos < self->read.sz);' '                } while (self->read.pos < self->read.sz && (flush || monotonic() < until));
                pd->has_more = self->read.pos < self->read.sz;'
	swap kitty/vt-parser.c '                self->new_input_at = 0;' '                if (!pd->has_more) self->new_input_at = 0;'
	# moving the rest to the front each time would cost more than the reading
	swap kitty/vt-parser.c '                if (self->read.consumed) {' '                if (self->read.consumed && (!pd->has_more || self->read.consumed >= BUF_SZ / 2)) {'
	swap kitty/vt-parser.c '                    if (self->read.sz) memmove(self->buf, self->buf + self->read.consumed, self->read.sz);' '                    if (self->read.sz) memmove(self->buf, self->buf + self->read.consumed, self->read.sz);
                    self->read.consumed = 0;'
	swap kitty/child-monitor.c '    } else if (pd.has_pending_input) set_maximum_wait(OPT(input_delay) - pd.time_since_new_input);' '    } else if (pd.has_pending_input) set_maximum_wait(OPT(input_delay) - pd.time_since_new_input);
    if (pd.has_more) set_maximum_wait(0);'
fi
cp "$here/p9_platform.h" "$here/p9_window.c" "$here/../p9win.c" "$here/../p9win.h" "$here/../p9gl.c" "$here/../p9gl.h" glfw/
