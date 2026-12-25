/*
 * kitty's GLFW in p9wm windows, by p9win and p9gl.
 * Part of Plan9Linux; doc/PORTING.org. MIT licence.
 *
 * The first window shown is the one kitty was started in, if any (a program
 * that p9wm spawns has none), the others are new ones (/wm/clone).
 * kitty makes windows before it knows whether it will show them, so a window
 * has no P9win until then.
 */
#define _GNU_SOURCE
#define GLFW_LOOP_BACKEND p9
#include "internal.h"
#include "../kitty/monotonic.h"
#include "main_loop.h"
#include "linux_notify.h"
#include "p9gl.h"

#include <errno.h>
#include <pthread.h>
#include <signal.h>
#include <stdlib.h>
#include <string.h>
#include <sys/eventfd.h>

static bool endopen(_GLFWwindow *w);

/* ---- input ---- */

static uint32_t keycode(uint32_t r) {
    if (r >= P9KF1 && r < P9KF1 + 12) return GLFW_FKEY_F1 + (r - P9KF1);
    switch (r) {
        case P9Khome: return GLFW_FKEY_HOME;
        case P9Kend: return GLFW_FKEY_END;
        case P9Kup: return GLFW_FKEY_UP;
        case P9Kdown: return GLFW_FKEY_DOWN;
        case P9Kleft: return GLFW_FKEY_LEFT;
        case P9Kright: return GLFW_FKEY_RIGHT;
        case P9Kpgup: return GLFW_FKEY_PAGE_UP;
        case P9Kpgdown: return GLFW_FKEY_PAGE_DOWN;
        case P9Kins: return GLFW_FKEY_INSERT;
        case P9Kdel: return GLFW_FKEY_DELETE;
        case P9Kprint: return GLFW_FKEY_PRINT_SCREEN;
        case P9Kbs: return GLFW_FKEY_BACKSPACE;
        case P9Kesc: return GLFW_FKEY_ESCAPE;
        case P9Kshift: return GLFW_FKEY_LEFT_SHIFT;
        case P9Kctl: return GLFW_FKEY_LEFT_CONTROL;
        case P9Kalt: return GLFW_FKEY_LEFT_ALT;
        case P9Kaltgr: return GLFW_FKEY_ISO_LEVEL3_SHIFT;
        case P9Ksuper: return GLFW_FKEY_LEFT_SUPER;
        case '\n': case '\r': return GLFW_FKEY_ENTER;
        case '\t': return GLFW_FKEY_TAB;
    }
    return r;
}

static int modifiers(int m) {
    return (m & P9shift ? GLFW_MOD_SHIFT : 0) | (m & P9ctrl ? GLFW_MOD_CONTROL : 0) |
        (m & P9alt ? GLFW_MOD_ALT : 0) | (m & P9super ? GLFW_MOD_SUPER : 0);
}

static void sendkey(_GLFWwindow *w, GLFWKeyAction action, const char *text) {
    GLFWkeyevent ev = w->p9.key;    // GLFW changes what it is given
    ev.action = action;
    ev.text = text;
    w->p9.waiting = false;
    _glfwInputKeyboard(w, &ev);
}

// kitty wants a key and what it types in one event; kbd says them one after
// the other. So a key that will type waits for its P9text.
static void onkey(_GLFWwindow *w, const P9event *e) {
    if (w->p9.waiting) sendkey(w, GLFW_PRESS, NULL);
    w->p9.mods = modifiers(e->mods);
    GLFWkeyevent ev = {0};
    ev.key = keycode(e->rune);
    ev.native_key = ev.native_key_id = e->rune;
    ev.mods = w->p9.mods;
    if (!e->down) {
        ev.action = GLFW_RELEASE;
        if (ev.native_key_id == w->p9.key.native_key_id) w->p9.down = false;
        _glfwInputKeyboard(w, &ev);
        return;
    }
    w->p9.key = ev;
    w->p9.down = true;
    if (ev.key == e->rune && !(e->mods & (P9ctrl | P9alt | P9super))) w->p9.waiting = true;
    else sendkey(w, GLFW_PRESS, NULL);
}

static void ontext(_GLFWwindow *w, const P9event *e) {
    char s[5];
    const bool printable = e->rune >= ' ' && keycode(e->rune) == e->rune && (e->rune < 0xE000 || e->rune > 0xF8FF);
    p9win_utf8(e->rune, s);
    if (w->p9.waiting) {
        if (e->mods & P9shift && printable) w->p9.key.shifted_key = e->rune;
        sendkey(w, GLFW_PRESS, printable ? s : NULL);
    } else if (w->p9.down) {    // held, or its press was enough
        if (e->repeat) sendkey(w, GLFW_REPEAT, printable && !(e->mods & (P9ctrl | P9alt | P9super)) ? s : NULL);
    } else if (printable) {     // typed by no key: composed, or by a program
        GLFWkeyevent ev = {0};
        ev.action = GLFW_PRESS;
        ev.text = s;
        ev.ime_state = GLFW_IME_COMMIT_TEXT;
        _glfwInputKeyboard(w, &ev);
    } else {
        GLFWkeyevent ev = {0};
        ev.key = keycode(e->rune);
        ev.action = GLFW_PRESS;
        _glfwInputKeyboard(w, &ev);
        ev.action = GLFW_RELEASE;
        _glfwInputKeyboard(w, &ev);
    }
}

static void onmouse(_GLFWwindow *w, const P9event *e) {
    static const struct { int bit, button; } b[] = {
        {P9left, GLFW_MOUSE_BUTTON_LEFT}, {P9middle, GLFW_MOUSE_BUTTON_MIDDLE}, {P9right, GLFW_MOUSE_BUTTON_RIGHT},
    };
    const int changed = e->buttons ^ w->p9.buttons;
    w->p9.buttons = e->buttons;
    if (!w->p9.entered) {
        w->p9.entered = true;
        _glfwInputCursorEnter(w, true);
    }
    if (e->x != w->p9.x || e->y != w->p9.y) {
        w->p9.x = e->x;
        w->p9.y = e->y;
        _glfwInputCursorPos(w, e->x, e->y);
    }
    for (unsigned i = 0; i < arraysz(b); i++) {
        if (changed & b[i].bit) _glfwInputMouseClick(w, b[i].button, e->buttons & b[i].bit ? GLFW_PRESS : GLFW_RELEASE, w->p9.mods);
    }
    if (e->buttons & (P9up | P9down)) {
        const double y = e->buttons & P9up ? 1 : -1;
        GLFWScrollEvent ev = {.keyboard_modifiers = w->p9.mods, .y_offset = y, .unscaled = {.y = y}};
        _glfwInputScroll(w, &ev);
    }
}

static void setsize(_GLFWwindow *w, int x, int y) {
    if (x == w->p9.width && y == w->p9.height) return;
    w->p9.width = x;
    w->p9.height = y;
    if (w->p9.gl) p9gl_size(w->p9.gl, x, y);
    w->p9.resized = true;
}

static void getsize(_GLFWwindow *w) {
    int x, y;
    if (w->p9.win && p9win_size(w->p9.win, &x, &y) == 0) setsize(w, x, y);
}

static void setscale(_GLFWwindow *w, float k) {
    _glfw.p9.scale = k;
    if (k == w->p9.scale) return;
    w->p9.scale = k;
    w->p9.rescaled = true;
}

static void tellsizes(void) {
    for (_GLFWwindow *w = _glfw.windowListHead; w; w = w->next) {
        if (w->p9.rescaled) {
            w->p9.rescaled = false;
            _glfwInputWindowContentScale(w, w->p9.scale, w->p9.scale);
        }
        if (!w->p9.resized) continue;
        w->p9.resized = false;
        _glfwInputWindowSize(w, w->p9.width, w->p9.height);
        _glfwInputFramebufferSize(w, w->p9.width, w->p9.height);
        _glfwInputWindowDamage(w);
    }
}

// What was shown is on the screen, or won't be.
static void frame(_GLFWwindow *w) {
    void (*f)(unsigned long long) = w->p9.onframe;
    w->p9.unshown = false;
    w->p9.onframe = NULL;
    if (f) f(w->p9.onframeid);
}

static void onevents(int fd UNUSED, int events UNUSED, void *data) {
    const GLFWid id = (GLFWid)(uintptr_t)data;
    P9event e;
    while (true) {
        // a callback may destroy the window
        _GLFWwindow *w = _glfwWindowForId(id);
        if (!w || !w->p9.win || !p9win_event(w->p9.win, &e)) return;
        switch (e.type) {
            case P9mouse: onmouse(w, &e); break;
            case P9key: onkey(w, &e); break;
            case P9text: ontext(w, &e); break;
            case P9resize: getsize(w); break;
            case P9scale: setscale(w, (float)e.scale); break;
            case P9frame: frame(w); break;
            case P9lost:
                w->p9.paced = p9win_pace(w->p9.win) == 0;
                if (w->p9.paced && w->p9.gl) p9gl_nogpu(w->p9.gl);   // p9wm can't use our buffers any more
                frame(w);
                _glfwInputWindowDamage(w);
                break;
            case P9focus:
                if (w->p9.waiting) sendkey(w, GLFW_PRESS, NULL);
                _glfwInputWindowFocus(w, e.down);
                break;
            case P9gone:
                // no more is coming, and poll would say so for ever
                removeWatch(&_glfw.p9.eventLoopData, w->p9.watch);
                _glfwInputWindowCloseRequest(w);
                break;
        }
    }
}

static void handle(monotonic_t timeout) {
    for (_GLFWwindow *w = _glfw.windowListHead; w; w = w->next) {
        w->p9.made = false;
        if (w->p9.opening) endopen(w);
        if (w->p9.resized || w->p9.rescaled) timeout = 0;
    }
    pollForEvents(&_glfw.p9.eventLoopData, timeout, NULL);
    tellsizes();
    glfw_dbus_session_bus_dispatch();
    if (_glfw.p9.eventLoopData.wakeup_fd_ready) check_for_wakeup_events(&_glfw.p9.eventLoopData);
}

void _glfwPlatformPollEvents(void) { handle(0); }
void _glfwPlatformWaitEvents(void) { handle(-1); }
void _glfwPlatformWaitEventsTimeout(monotonic_t timeout) { handle(timeout); }
void _glfwPlatformPostEmptyEvent(void) { wakeupEventLoop(&_glfw.p9.eventLoopData); }

/* ---- OpenGL ---- */

static void makecurrent(_GLFWwindow *w) {
    if (p9gl_current(w ? w->p9.gl : NULL) < 0) {
        _glfwInputError(GLFW_PLATFORM_ERROR, "p9: can't make the context current");
        return;
    }
    _glfwPlatformSetTls(&_glfw.contextSlot, w);
}

static void swap(_GLFWwindow *w) {
    // kitty's first swap has nothing to see, and p9wm shows no window before its first picture
    if (w->p9.opening && w->p9.made) return;
    if (!endopen(w) || w->p9.hidden) return;
    // paced, kitty goes on with its other windows, and draws in this one when it has been seen
    if (p9gl_show(w->p9.gl, w->p9.win, _glfw.p9.interval && !w->p9.paced) == 0) w->p9.unshown = w->p9.paced;
}

// kitty's name for it; no Wayland here. A window that waits for nothing may draw now.
GLFWAPI void glfwRequestWaylandFrameEvent(GLFWwindow *handle, unsigned long long id, void (*callback)(unsigned long long id)) {
    _GLFWwindow *w = (_GLFWwindow *)handle;
    w->p9.onframe = callback;
    w->p9.onframeid = id;
    if (!w->p9.unshown) frame(w);
}

static void swapinterval(int n) { _glfw.p9.interval = n; }
static int extension(const char *name) { return p9gl_ext(name); }
static GLFWglproc getproc(const char *name) { return (GLFWglproc)p9gl_proc(name); }

static void destroycontext(_GLFWwindow *w) {
    p9gl_close(w->p9.gl);
    w->p9.gl = NULL;
}

/* ---- windows ---- */

// A window opens in a thread, while kitty makes the OpenGL context and its tabs.
struct Opening {
    pthread_t thread;
    pthread_mutex_t lock;
    pthread_cond_t cond;
    bool running, another, transparent, sized;
    int x, y;
    P9win *win;
    int err;
};

static void sized(void *a, int x, int y) {
    Opening *o = a;
    pthread_mutex_lock(&o->lock);
    o->x = x;
    o->y = y;
    o->sized = true;
    pthread_cond_signal(&o->cond);
    pthread_mutex_unlock(&o->lock);
}

static void *openwin(void *a) {
    Opening *o = a;
    o->win = o->another || !p9win_here() ? p9win_opensized(sized, o) : p9win_open(0);
    o->err = errno;
    if (o->win) p9win_alpha(o->win, o->transparent);
    sized(o, o->x, o->y);
    return NULL;
}

static bool startopen(_GLFWwindow *w) {
    sigset_t all, was;
    Opening *o = calloc(1, sizeof(*o));
    if (!o) return false;
    o->another = _glfw.p9.ownused;
    o->transparent = w->p9.transparent;
    _glfw.p9.ownused = true;    // for good: who started us is under it
    pthread_mutex_init(&o->lock, NULL);
    pthread_cond_init(&o->cond, NULL);
    sigfillset(&all);
    pthread_sigmask(SIG_SETMASK, &all, &was);
    o->running = pthread_create(&o->thread, NULL, openwin, o) == 0;
    pthread_sigmask(SIG_SETMASK, &was, NULL);
    if (!o->running) openwin(o);
    w->p9.opening = o;
    return true;
}

// It is open, and what was asked of it meanwhile is done.
static bool endopen(_GLFWwindow *w) {
    Opening *o = w->p9.opening;
    if (!o) return w->p9.win != NULL;
    if (o->running) pthread_join(o->thread, NULL);
    w->p9.opening = NULL;
    w->p9.win = o->win;
    const int err = o->err;
    pthread_mutex_destroy(&o->lock);
    pthread_cond_destroy(&o->cond);
    free(o);
    if (!w->p9.win) {
        _glfwInputError(GLFW_PLATFORM_ERROR, "p9: no window: %s", strerror(err));
        return false;
    }
    w->p9.paced = p9win_pace(w->p9.win) == 0;
    w->p9.watch = addWatch(&_glfw.p9.eventLoopData, "p9win", p9win_fd(w->p9.win), POLLIN, 1, onevents, (void *)(uintptr_t)w->id);
    if (w->p9.title) p9win_title(w->p9.win, w->p9.title);
    free(w->p9.title);
    w->p9.title = NULL;
    if (w->p9.cursorset) _glfwPlatformSetCursor(w, w->cursor);
    if (w->p9.hidden) p9win_hide(w->p9.win, 1);
    return true;
}

// The size, as soon as it is known: kitty lays out its tabs for it.
static bool waitsize(_GLFWwindow *w) {
    Opening *o = w->p9.opening;
    pthread_mutex_lock(&o->lock);
    while (!o->sized) pthread_cond_wait(&o->cond, &o->lock);
    const int x = o->x, y = o->y;
    pthread_mutex_unlock(&o->lock);
    if (x > 0 && y > 0) {
        setsize(w, x, y);
        return true;
    }
    if (!endopen(w)) return false;
    getsize(w);
    return true;
}

void _glfwPlatformShowWindow(_GLFWwindow *w, bool move_to_active_screen UNUSED) {
    if (w->p9.win || w->p9.opening) {
        if (w->p9.hidden && endopen(w)) p9win_hide(w->p9.win, 0);
        w->p9.hidden = false;
        return;
    }
    if (startopen(w) && endopen(w)) getsize(w);
}

int _glfwPlatformCreateWindow(_GLFWwindow *w, const _GLFWwndconfig *wnd, const _GLFWctxconfig *ctx, const _GLFWfbconfig *fb, const GLFWLayerShellConfig *lsc) {
    if (lsc) {
        _glfwInputError(GLFW_FEATURE_UNAVAILABLE, "p9: no panels");
        return false;
    }
    w->p9.width = wnd->width;
    w->p9.height = wnd->height;
    w->p9.transparent = fb->transparent;
    if (wnd->visible && !startopen(w)) return false;
    _glfwPlatformGetWindowContentScale(NULL, &w->p9.scale, NULL);   // until it is on a monitor
    if (ctx->client != GLFW_NO_API) {
        const P9glconf c = {
            .es = ctx->client == GLFW_OPENGL_ES_API, .major = ctx->major, .minor = ctx->minor,
            .core = ctx->profile == GLFW_OPENGL_CORE_PROFILE, .forward = ctx->forward, .debug = ctx->debug, .srgb = fb->sRGB,
        };
        w->p9.gl = p9gl_open(&c, ctx->share ? ctx->share->p9.gl : NULL, w->p9.width, w->p9.height);
        if (!w->p9.gl) {
            _glfwInputError(GLFW_VERSION_UNAVAILABLE, "p9: no OpenGL %d.%d", ctx->major, ctx->minor);
            return false;
        }
        w->context.makeCurrent = makecurrent;
        w->context.swapBuffers = swap;
        w->context.swapInterval = swapinterval;
        w->context.extensionSupported = extension;
        w->context.getProcAddress = getproc;
        w->context.destroy = destroycontext;
    }
    if (wnd->visible) {
        if (!waitsize(w)) return false;
        w->p9.resized = false;  // kitty asks for the size next
        w->p9.made = true;
    }
    return true;
}

void _glfwPlatformDestroyWindow(_GLFWwindow *w) {
    if (w->p9.opening) endopen(w);
    if (w->context.destroy) w->context.destroy(w);
    if (!w->p9.win) return;
    removeWatch(&_glfw.p9.eventLoopData, w->p9.watch);
    p9win_close(w->p9.win);
    w->p9.win = NULL;
}

void _glfwPlatformHideWindow(_GLFWwindow *w) {
    if (!endopen(w)) return;
    w->p9.hidden = true;
    p9win_hide(w->p9.win, 1);
}

void _glfwPlatformSetWindowTitle(_GLFWwindow *w, const char *title) {
    if (w->p9.win) p9win_title(w->p9.win, title);
    else if (w->p9.opening) {
        free(w->p9.title);
        w->p9.title = title ? strdup(title) : NULL;
    }
}

void _glfwPlatformGetWindowSize(_GLFWwindow *w, int *x, int *y) {
    if (x) *x = w->p9.width;
    if (y) *y = w->p9.height;
}

void _glfwPlatformGetFramebufferSize(_GLFWwindow *w, int *x, int *y) { _glfwPlatformGetWindowSize(w, x, y); }

void _glfwPlatformSetWindowSize(_GLFWwindow *w, int x, int y) {
    if (!w->p9.win) {
        w->p9.width = x;
        w->p9.height = y;
        if (w->p9.gl) p9gl_size(w->p9.gl, x, y);
        return;
    }
    p9win_ask(w->p9.win, x, y);     // a P9resize says what came of it
}

bool _glfwPlatformToggleFullscreen(_GLFWwindow *w, unsigned int flags UNUSED) {
    if (!w->p9.win) return false;
    w->p9.full = !w->p9.full;
    p9win_full(w->p9.win, w->p9.full);
    return w->p9.full;
}

bool _glfwPlatformIsFullscreen(_GLFWwindow *w, unsigned int flags UNUSED) { return w->p9.full; }
// GLFW and kitty ask for it several times for each new window; p9wm has its own idea of those.
void _glfwPlatformFocusWindow(_GLFWwindow *w) { if (w->p9.win && !w->p9.made) p9win_raise(w->p9.win); }
int _glfwPlatformWindowFocused(_GLFWwindow *w) { return _glfw.focusedWindowId == w->id; }
int _glfwPlatformWindowVisible(_GLFWwindow *w) { return (w->p9.win || w->p9.opening) && !w->p9.hidden; }
int _glfwPlatformWindowIconified(_GLFWwindow *w) { return w->p9.hidden; }
int _glfwPlatformWindowHovered(_GLFWwindow *w) { return w->p9.entered; }
void _glfwPlatformIconifyWindow(_GLFWwindow *w) { _glfwPlatformHideWindow(w); }
void _glfwPlatformRestoreWindow(_GLFWwindow *w) { _glfwPlatformShowWindow(w, false); }

void _glfwPlatformGetWindowPos(_GLFWwindow *w UNUSED, int *x, int *y) {
    if (x) *x = 0;
    if (y) *y = 0;
}

void _glfwPlatformGetWindowFrameSize(_GLFWwindow *w UNUSED, int *l, int *t, int *r, int *b) {
    if (l) *l = 0;
    if (t) *t = 0;
    if (r) *r = 0;
    if (b) *b = 0;
}

void _glfwPlatformGetWindowContentScale(_GLFWwindow *w, float *x, float *y) {
    // without a window, as the last one had it: a P9scale comes for each new one
    if (!w && _glfw.p9.scale <= 0) _glfw.p9.scale = (float)p9win_scale(NULL);
    const float k = w ? w->p9.scale : _glfw.p9.scale;
    if (x) *x = k;
    if (y) *y = k;
}

monotonic_t _glfwPlatformGetDoubleClickInterval(_GLFWwindow *w UNUSED) { return ms_to_monotonic_t(500ll); }

void _glfwPlatformGetKeyboardRepeatDelay(monotonic_t *delay, monotonic_t *interval) {
    *delay = ms_to_monotonic_t(500ll);
    *interval = ms_to_monotonic_t(30ll);
}

// What p9wm decides, or has none of.
void _glfwPlatformSetWindowIcon(_GLFWwindow *w UNUSED, int n UNUSED, const GLFWimage *i UNUSED) {}
bool _glfwPlatformSetLayerShellConfig(_GLFWwindow *w UNUSED, const GLFWLayerShellConfig *c UNUSED) { return false; }
const GLFWLayerShellConfig *_glfwPlatformGetLayerShellConfig(_GLFWwindow *w UNUSED) { return NULL; }
void _glfwPlatformSetWindowPos(_GLFWwindow *w UNUSED, int x UNUSED, int y UNUSED) {}
void _glfwPlatformSetWindowSizeLimits(_GLFWwindow *w UNUSED, int a UNUSED, int b UNUSED, int c UNUSED, int d UNUSED) {}
void _glfwPlatformSetWindowAspectRatio(_GLFWwindow *w UNUSED, int n UNUSED, int d UNUSED) {}
void _glfwPlatformSetWindowSizeIncrements(_GLFWwindow *w UNUSED, int x UNUSED, int y UNUSED) {}
void _glfwPlatformMaximizeWindow(_GLFWwindow *w UNUSED) {}
int _glfwPlatformWindowMaximized(_GLFWwindow *w UNUSED) { return false; }
void _glfwPlatformRequestWindowAttention(_GLFWwindow *w UNUSED) {}
int _glfwPlatformWindowBell(_GLFWwindow *w UNUSED) { return false; }
void _glfwPlatformSetWindowMonitor(_GLFWwindow *w UNUSED, _GLFWmonitor *m UNUSED, int x UNUSED, int y UNUSED, int wid UNUSED, int h UNUSED, int r UNUSED) {}
int _glfwPlatformWindowOccluded(_GLFWwindow *w UNUSED) { return false; }
int _glfwPlatformFramebufferTransparent(_GLFWwindow *w) { return w->p9.transparent; }
float _glfwPlatformGetWindowOpacity(_GLFWwindow *w UNUSED) { return 1; }
void _glfwPlatformSetWindowOpacity(_GLFWwindow *w UNUSED, float o UNUSED) {}
void _glfwPlatformSetWindowResizable(_GLFWwindow *w UNUSED, bool on UNUSED) {}
void _glfwPlatformSetWindowDecorated(_GLFWwindow *w UNUSED, bool on UNUSED) {}
void _glfwPlatformSetWindowFloating(_GLFWwindow *w UNUSED, bool on UNUSED) {}
void _glfwPlatformSetWindowMousePassthrough(_GLFWwindow *w UNUSED, bool on UNUSED) {}
int _glfwPlatformSetWindowBlur(_GLFWwindow *w UNUSED, int v UNUSED) { return 0; }
void _glfwPlatformUpdateIMEState(_GLFWwindow *w UNUSED, const GLFWIMEUpdateEvent *ev UNUSED) {}
bool _glfwPlatformGrabKeyboard(bool grab UNUSED) { return false; }
void _glfwPlatformInputColorScheme(GLFWColorScheme s UNUSED) {}

// No drag and drop in p9wm.
void _glfwPlatformRequestDropUpdate(_GLFWwindow *w UNUSED) {}
ssize_t _glfwPlatformReadAvailableDropData(GLFWwindow *w UNUSED, GLFWDropEvent *ev UNUSED, char *b UNUSED, size_t n UNUSED) { return 0; }
void _glfwPlatformEndDrop(GLFWwindow *w UNUSED, GLFWDragOperationType op UNUSED) {}
int _glfwPlatformRequestDropData(_GLFWwindow *w UNUSED, const char *mime UNUSED) { return ENOTSUP; }
int _glfwPlatformStartDrag(_GLFWwindow *w UNUSED, const GLFWimage *i UNUSED) { return ENOTSUP; }
void _glfwPlatformCancelDrag(_GLFWwindow *w UNUSED) {}
void _glfwPlatformFreeDragSourceData(void) {}
int _glfwPlatformDragDataReady(const char *m UNUSED, const char *d UNUSED, size_t n UNUSED, int t UNUSED) { return ENOTSUP; }
int _glfwPlatformChangeDragImage(const GLFWimage *i UNUSED) { return 0; }

// No Vulkan.
void _glfwPlatformGetRequiredInstanceExtensions(char **e UNUSED) {}
int _glfwPlatformGetPhysicalDevicePresentationSupport(VkInstance i UNUSED, VkPhysicalDevice d UNUSED, uint32_t q UNUSED) { return false; }
VkResult _glfwPlatformCreateWindowSurface(VkInstance i UNUSED, _GLFWwindow *w UNUSED, const VkAllocationCallbacks *a UNUSED, VkSurfaceKHR *s UNUSED) { return VK_ERROR_EXTENSION_NOT_PRESENT; }

/* ---- pointer ---- */

void _glfwPlatformGetCursorPos(_GLFWwindow *w, double *x, double *y) {
    if (x) *x = w->p9.x;
    if (y) *y = w->p9.y;
}

void _glfwPlatformSetCursorPos(_GLFWwindow *w, double x, double y) { if (w->p9.win) p9win_warp(w->p9.win, (int)x, (int)y); }
void _glfwPlatformSetRawMouseMotion(_GLFWwindow *w UNUSED, bool on UNUSED) {}
bool _glfwPlatformRawMouseMotionSupported(void) { return false; }
void _glfwPlatformChangeCursorTheme(void) {}

int _glfwPlatformCreateCursor(_GLFWcursor *c, const GLFWimage *image, int x, int y, int count UNUSED) {
    const size_t n = (size_t)image->width * image->height;
    c->p9.argb = malloc(4 * n);
    if (!c->p9.argb) return false;
    for (size_t i = 0; i < n; i++) {
        const unsigned char *p = image->pixels + 4 * i;
        const uint32_t a = p[3];
        c->p9.argb[i] = a << 24 | (p[0] * a / 255) << 16 | (p[1] * a / 255) << 8 | p[2] * a / 255;
    }
    c->p9.w = image->width;
    c->p9.h = image->height;
    c->p9.x = x;
    c->p9.y = y;
    return true;
}

// The arrow is p9wm's own; of the others only the one over text is drawn here.
int _glfwPlatformCreateStandardCursor(_GLFWcursor *c, GLFWCursorShape shape) {
    static const char *const beam[16] = {
        "ooooooo", "o##o##o", "ooo#ooo", "  o#o", "  o#o", "  o#o", "  o#o", "  o#o",
        "  o#o", "  o#o", "  o#o", "  o#o", "  o#o", "ooo#ooo", "o##o##o", "ooooooo",
    };
    if (shape != GLFW_TEXT_CURSOR) return true;
    c->p9.argb = calloc(16 * 16, sizeof(uint32_t));
    if (!c->p9.argb) return false;
    for (int y = 0; y < 16; y++)
        for (int x = 0; beam[y][x]; x++)
            if (beam[y][x] != ' ') c->p9.argb[16 * y + x] = beam[y][x] == '#' ? 0xFF000000 : 0xFFFFFFFF;
    c->p9.w = c->p9.h = 16;
    c->p9.x = 3;
    c->p9.y = 8;
    return true;
}

void _glfwPlatformDestroyCursor(_GLFWcursor *c) { free(c->p9.argb); c->p9.argb = NULL; }

void _glfwPlatformSetCursor(_GLFWwindow *w, _GLFWcursor *c) {
    w->p9.cursorset = true;
    if (!w->p9.win) return;
    if (w->cursorMode != GLFW_CURSOR_NORMAL) p9win_cursor(w->p9.win, NULL, 0, 0, 0, 0);
    else if (c && c->p9.argb) p9win_cursor(w->p9.win, c->p9.argb, c->p9.w, c->p9.h, c->p9.x, c->p9.y);
    else p9win_arrow(w->p9.win);
}

void _glfwPlatformSetCursorMode(_GLFWwindow *w, int mode UNUSED) { _glfwPlatformSetCursor(w, w->cursor); }

/* ---- clipboard ---- */

void _glfwPlatformSetClipboard(GLFWClipboardType t) {
    const _GLFWClipboardData *cd = t == GLFW_CLIPBOARD ? &_glfw.clipboard : &_glfw.primary;
    static const char mime[] = "text/plain";
    char *s = NULL;
    size_t n = 0;

    if (!cd->get_data) return;
    GLFWDataChunk chunk = cd->get_data(mime, NULL, cd->ctype);
    void *iter = chunk.iter;
    if (!iter) return;
    while (true) {
        chunk = cd->get_data(mime, iter, cd->ctype);
        if (!chunk.sz) break;
        char *b = realloc(s, n + chunk.sz + 1);
        if (b) {
            s = b;
            memcpy(s + n, chunk.data, chunk.sz);
            n += chunk.sz;
            s[n] = 0;
        }
        if (chunk.free) chunk.free((void *)chunk.free_data);
    }
    cd->get_data(NULL, iter, cd->ctype);
    if (!s) return;
    if (t == GLFW_CLIPBOARD) {
        p9win_putsnarf(s, n);
        free(s);
    } else {
        free(_glfw.p9.primary);
        _glfw.p9.primary = s;
    }
}

void _glfwPlatformGetClipboard(GLFWClipboardType t, const char *mime, GLFWclipboardwritedatafun write_data, void *object) {
    static const char text[] = "text/plain";
    char *s = t == GLFW_CLIPBOARD ? p9win_getsnarf() : _glfw.p9.primary ? strdup(_glfw.p9.primary) : NULL;
    if (s && *s) {
        if (!mime) write_data(object, text, strlen(text));
        else if (strncmp(mime, text, strlen(text)) == 0) write_data(object, s, strlen(s));
    }
    free(s);
}

/* ---- monitors ---- */

void _glfwPlatformFreeMonitor(_GLFWmonitor *m UNUSED) {}

void _glfwPlatformGetMonitorPos(_GLFWmonitor *m, int *x, int *y) {
    if (x) *x = m->p9.r[0];
    if (y) *y = m->p9.r[1];
}

void _glfwPlatformGetMonitorContentScale(_GLFWmonitor *m UNUSED, float *x, float *y) { _glfwPlatformGetWindowContentScale(NULL, x, y); }

void _glfwPlatformGetMonitorWorkarea(_GLFWmonitor *m, int *x, int *y, int *w, int *h) {
    _glfwPlatformGetMonitorPos(m, x, y);
    if (w) *w = m->p9.r[2] - m->p9.r[0];
    if (h) *h = m->p9.r[3] - m->p9.r[1];
}

MonitorGeometry _glfwPlatformGetMonitorGeometry(_GLFWmonitor *m) {
    MonitorGeometry g = {0};
    if (m) _glfwPlatformGetMonitorWorkarea(m, &g.full.x, &g.full.y, &g.full.width, &g.full.height);
    g.workarea = g.full;
    return g;
}

bool _glfwPlatformGetVideoMode(_GLFWmonitor *m, GLFWvidmode *v) {
    *v = (GLFWvidmode){.redBits = 8, .greenBits = 8, .blueBits = 8, .refreshRate = 60};
    _glfwPlatformGetMonitorWorkarea(m, NULL, NULL, &v->width, &v->height);
    return true;
}

GLFWvidmode *_glfwPlatformGetVideoModes(_GLFWmonitor *m, int *count) {
    GLFWvidmode *v = calloc(1, sizeof(*v));
    if (v) _glfwPlatformGetVideoMode(m, v);
    *count = v ? 1 : 0;
    return v;
}

bool _glfwPlatformGetGammaRamp(_GLFWmonitor *m UNUSED, GLFWgammaramp *r UNUSED) { return false; }
void _glfwPlatformSetGammaRamp(_GLFWmonitor *m UNUSED, const GLFWgammaramp *r UNUSED) {}

/* ---- the library ---- */

GLFWAPI unsigned long long glfwDBusUserNotify(const GLFWDBUSNotificationData *n, GLFWDBusnotificationcreatedfun f, void *data) {
    return glfw_dbus_send_user_notification(n, f, data);
}

GLFWAPI void glfwDBusSetUserNotificationHandler(GLFWDBusnotificationactivatedfun f) { glfw_dbus_set_user_notification_activated_handler(f); }

// These differ too between systems, and have to be there.
GLFWAPI void glfwConfigureMomentumScroller(double f UNUSED, double min UNUSED, double max UNUSED, unsigned ms UNUSED) {}
GLFWAPI bool glfwIsLayerShellSupported(void) { return false; }
GLFWAPI GLFWColorScheme glfwGetCurrentSystemColorTheme(bool query_if_unintialized UNUSED) { return GLFW_COLOR_SCHEME_NO_PREFERENCE; }

const char *_glfwPlatformGetNativeKeyName(int k UNUSED) { return NULL; }
int _glfwPlatformGetNativeKeyForKey(uint32_t key) { return (int)key; }
const char *_glfwPlatformGetVersionString(void) { return "p9wm"; }

int _glfwPlatformInit(bool *supports_window_occlusion) {
    int r[8][4];

    *supports_window_occlusion = false;
    if (!p9win_here() && !p9win_new()) {
        _glfwInputError(GLFW_PLATFORM_ERROR, "p9: no p9wm here");
        return false;
    }
    _glfw.p9.nofd = eventfd(0, EFD_CLOEXEC);
    if (_glfw.p9.nofd < 0 || !initPollData(&_glfw.p9.eventLoopData, _glfw.p9.nofd)) {
        _glfwInputError(GLFW_PLATFORM_ERROR, "p9: no event loop");
        return false;
    }
    glfw_dbus_init(&_glfw.p9.dbus, &_glfw.p9.eventLoopData);
    const int n = p9win_outputs(r, arraysz(r));
    for (int i = 0; i < n; i++) {
        const int w = r[i][2] - r[i][0], h = r[i][3] - r[i][1];
        _GLFWmonitor *m = _glfwAllocMonitor("p9wm", w * 254 / 960, h * 254 / 960);     // at 96 DPI
        memcpy(m->p9.r, r[i], sizeof(r[i]));
        _glfwInputMonitor(m, GLFW_CONNECTED, _GLFW_INSERT_LAST);
    }
    return true;
}

GLFWAPI unsigned long glfwGetP9Window(GLFWwindow *handle) {
    _GLFWwindow *w = (_GLFWwindow*)handle;
    return w->p9.win ? p9win_id(w->p9.win) : 0;
}

void _glfwPlatformTerminate(void) {
    glfw_dbus_terminate(&_glfw.p9.dbus);
    removeAllTimers(&_glfw.p9.eventLoopData);
    free(_glfw.p9.primary);
    _glfw.p9.primary = NULL;
}
