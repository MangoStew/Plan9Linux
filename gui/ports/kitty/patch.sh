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
cp "$here/p9_platform.h" "$here/p9_window.c" "$here/../p9win.c" "$here/../p9win.h" "$here/../p9gl.c" "$here/../p9gl.h" glfw/
