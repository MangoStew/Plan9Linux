/* kitty's GLFW in p9wm windows. Part of Plan9Linux; doc/PORTING.org. MIT licence. */
#pragma once
#include <dlfcn.h>
#include <stdio.h>
#include "p9win.h"

typedef struct P9gl P9gl;

#define _GLFW_PLATFORM_WINDOW_STATE         _GLFWwindowP9 p9
#define _GLFW_PLATFORM_LIBRARY_WINDOW_STATE _GLFWlibraryP9 p9
#define _GLFW_PLATFORM_MONITOR_STATE        _GLFWmonitorP9 p9
#define _GLFW_PLATFORM_CURSOR_STATE         _GLFWcursorP9 p9
#define _GLFW_PLATFORM_CONTEXT_STATE
#define _GLFW_PLATFORM_LIBRARY_CONTEXT_STATE

#include "posix_thread.h"
#include "null_joystick.h"
#include "backend_utils.h"
#include "dbus_glfw.h"

#define _glfw_dlopen(name) dlopen(name, RTLD_LAZY | RTLD_LOCAL)
#define _glfw_dlclose(handle) dlclose(handle)
#define _glfw_dlsym(handle, name) dlsym(handle, name)

typedef struct Opening Opening;

typedef struct _GLFWwindowP9 {
    P9win *win;             // NULL until it is shown
    Opening *opening;       // ... and while this isn't
    char *title;            // for when it is open
    bool cursorset;         // so is w->cursor
    P9gl *gl;
    id_type watch;
    int width, height;
    bool transparent;       // what is behind shows through
    float scale;            // of its monitor
    bool resized, rescaled, full, hidden, entered;
    bool made;              // just now, visible: the event loop hasn't run since
    int buttons, mods;
    double x, y;
    GLFWkeyevent key;       // the last key that went down ...
    bool down;              // ... still is
    bool waiting;           // ... and waits for its text
    bool paced;             // P9frame says when a picture is on the screen
    bool unshown;           // the last isn't yet
    void (*onframe)(unsigned long long);    // wants to know
    unsigned long long onframeid;
} _GLFWwindowP9;

typedef struct _GLFWmonitorP9 { int r[4]; } _GLFWmonitorP9;

typedef struct _GLFWcursorP9 {
    uint32_t *argb;         // NULL: the arrow
    int w, h, x, y;
} _GLFWcursorP9;

typedef struct _GLFWlibraryP9 {
    EventLoopData eventLoopData;
    int nofd;               // the event loop wants a display's: never ready
    int interval;
    bool ownused;
    float scale;            // of the monitor where the last window was; 0: not known
    _GLFWDBUSData dbus;     // for notifications
    char *primary;          // Plan 9 has one snarf buffer: this stays here
} _GLFWlibraryP9;
