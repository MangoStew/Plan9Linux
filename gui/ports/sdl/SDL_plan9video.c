/*
 * SDL 3 video driver for p9wm windows, part of Plan9Linux. Events, pictures,
 * their pace and the cursor go by p9win.c (../p9win.h), as for the other ports;
 * what is rare, by the window's files here ($WM, normally /wm; gui/p9wm/files.go
 * describes them): wctl, outputs, snarf.
 *
 * OpenGL draws off screen (EGL). The finished frame is copied, on the GPU,
 * to a buffer p9wm reads there too; if p9wm can't, it is read back into shared
 * memory. The window is the one the program was started in: there is
 * one, and it covers the terminal below until the program ends.
 *
 * gui/ports/sdl/patch.sh puts this file into an SDL source tree.
 */
#include "SDL_internal.h"

#ifdef SDL_PLATFORM_LINUX

#include "../SDL_sysvideo.h"
#include "../SDL_pixels_c.h"
#include "../SDL_egl_c.h"
#include "../../events/SDL_events_c.h"
#include "../../events/SDL_keyboard_c.h"
#include "../../events/SDL_keymap_c.h"
#include "../../events/SDL_mouse_c.h"
#include "../../events/SDL_windowevents_c.h"

#ifdef SDL_VIDEO_OPENGL_EGL
#include <SDL3/SDL_opengl.h>
#endif

#include <dlfcn.h>
#include <errno.h>
#include <fcntl.h>
#include <poll.h>
#include <sys/eventfd.h>
#include <unistd.h>

#include "p9win.h"

/* What a read of shm gives. Ask for just that much: the kernel's 9P client
 * takes files that were written to for longer than they are, and after a
 * short read would wait for the rest. */
#define SHMREC 36

#define P9_SLOTS 3   // one on the screen, one about to be, one to draw in

struct SDL_WindowData
{
    P9win *win;
    Uint8 *pixels;   // p9win's: x8r8g8b8, w * h
    int w, h, stride;
    int vsync;
    bool fullscreen;
    int restore[4];  // the outer rectangle before fullscreen
    bool relative;
    float rx, ry;    // relative mode: where the pointer was
    int wx, wy;      // ... and where we are moving it, if warping
    bool warping;
    int buttons;
#ifdef SDL_VIDEO_OPENGL_EGL
    EGLSurface surface;
    int sw, sh;
    Uint8 *readback;
    // the buffers p9wm has too, used in turn
    int gpu;         // 1: in use; -1: they don't work, read back
    int gw, gh, slot;
    SDL_GLContext gctx;
    GLuint tex[P9_SLOTS];
    EGLImage img[P9_SLOTS];
#endif
};

struct SDL_DisplayData
{
    SDL_Rect r;
};

struct SDL_CursorData
{
    Uint8 bits[72];
};

/* ---- files ---- */

static const char *P9_Path(const char *name, char *buf, size_t n)
{
    const char *dir = SDL_getenv("WM");
    SDL_snprintf(buf, n, "%s/%s", dir && *dir ? dir : "/wm", name);
    return buf;
}

static int P9_Open(const char *name, int mode)
{
    char path[1024];
    int fd = open(P9_Path(name, path, sizeof(path)), mode | O_CLOEXEC);
    if (fd < 0) {
        SDL_SetError("%s: %s", path, strerror(errno));
    }
    return fd;
}

static bool P9_Write(int fd, const void *p, size_t n)
{
    const char *s = p;
    while (n > 0) {
        ssize_t k = write(fd, s, n);
        if (k < 0 && errno == EINTR) {
            continue;
        }
        if (k <= 0) {
            return SDL_SetError("write to the window's files: %s", strerror(errno));
        }
        s += k;
        n -= k;
    }
    return true;
}

static bool P9_Put(const char *name, const void *p, size_t n)
{
    int fd = P9_Open(name, O_WRONLY);
    if (fd < 0) {
        return false;
    }
    bool ok = P9_Write(fd, p, n);
    if (close(fd) < 0) { // some files act when they are closed
        ok = false;
    }
    return ok;
}

// The whole of a file, with a 0 after it; SDL_free it.
static char *P9_Get(const char *name)
{
    size_t n = 0, max = 4096;
    char *b = SDL_malloc(max);
    int fd = P9_Open(name, O_RDONLY);
    while (fd >= 0 && b) {
        ssize_t k = read(fd, b + n, max - n - 1);
        if (k < 0 && errno == EINTR) {
            continue;
        }
        if (k <= 0) {
            break;
        }
        n += k;
        if (SDL_strcmp(name, "wctl") == 0) {
            break; // the next read waits for a change
        }
        if (max - n < 2048) {
            char *nb = SDL_realloc(b, max *= 2);
            if (!nb) {
                SDL_free(b);
            }
            b = nb;
        }
    }
    if (fd >= 0) {
        close(fd);
    } else {
        SDL_free(b);
        b = NULL;
    }
    if (b) {
        b[n] = 0;
    }
    return b;
}

/* ---- input ---- */

static P9win *win;   // for good, once it is open: p9win keeps the one we are in
static int wakefd = -1;

static bool P9_Start(void)
{
    if (!(win = p9win_open(0))) {
        return SDL_SetError("the window's files: %s", strerror(errno));
    }
    if (wakefd < 0) {
        wakefd = eventfd(0, EFD_CLOEXEC | EFD_NONBLOCK);
        // without p9wm's sockets p9win has threads, and they outlive SDL_Quit:
        // this library must not be unloaded
        Dl_info info;
        if (dladdr((void *)P9_Start, &info) && info.dli_fname) {
            dlopen(info.dli_fname, RTLD_NOW | RTLD_NODELETE | RTLD_NOLOAD);
        }
    }
    return true;
}

/* ---- keys ---- */

static SDL_Keymap *keymap; // SDL's from VideoInit on; it frees it

// /wm/kbd names keys by what they type unshifted. The scancode is where that
// is on a US keyboard; a key that isn't there gets one of those SDL keeps for
// such cases.
static SDL_Scancode P9_Scancode(Uint32 r)
{
    static const struct
    {
        Uint32 rune;
        SDL_Scancode code;
    } special[] = {
        { 0xF00D, SDL_SCANCODE_HOME }, { 0xF00E, SDL_SCANCODE_UP },
        { 0xF00F, SDL_SCANCODE_PAGEUP }, { 0xF010, SDL_SCANCODE_PRINTSCREEN },
        { 0xF011, SDL_SCANCODE_LEFT }, { 0xF012, SDL_SCANCODE_RIGHT },
        { 0x80, SDL_SCANCODE_DOWN }, { 0xF013, SDL_SCANCODE_PAGEDOWN },
        { 0xF014, SDL_SCANCODE_INSERT }, { 0xF018, SDL_SCANCODE_END },
        { 0xF015, SDL_SCANCODE_LALT }, { 0xF016, SDL_SCANCODE_LSHIFT },
        { 0xF017, SDL_SCANCODE_LCTRL }, { 0xF867, SDL_SCANCODE_RALT },
        { 0xF868, SDL_SCANCODE_LGUI }, { 0x08, SDL_SCANCODE_BACKSPACE },
        { 0x7F, SDL_SCANCODE_DELETE }, { 0x1B, SDL_SCANCODE_ESCAPE },
        { '\n', SDL_SCANCODE_RETURN }, { '\r', SDL_SCANCODE_RETURN },
        { '\t', SDL_SCANCODE_TAB }, { ' ', SDL_SCANCODE_SPACE },
        { '-', SDL_SCANCODE_MINUS }, { '=', SDL_SCANCODE_EQUALS },
        { '[', SDL_SCANCODE_LEFTBRACKET }, { ']', SDL_SCANCODE_RIGHTBRACKET },
        { '\\', SDL_SCANCODE_BACKSLASH }, { ';', SDL_SCANCODE_SEMICOLON },
        { '\'', SDL_SCANCODE_APOSTROPHE }, { '`', SDL_SCANCODE_GRAVE },
        { ',', SDL_SCANCODE_COMMA }, { '.', SDL_SCANCODE_PERIOD },
        { '/', SDL_SCANCODE_SLASH }, { '0', SDL_SCANCODE_0 },
    };
    SDL_Scancode c = SDL_SCANCODE_UNKNOWN;

    if (r >= 'a' && r <= 'z') {
        c = SDL_SCANCODE_A + (r - 'a');
    } else if (r >= '1' && r <= '9') {
        c = SDL_SCANCODE_1 + (r - '1');
    } else if (r >= 0xF001 && r <= 0xF00C) {
        c = SDL_SCANCODE_F1 + (r - 0xF001);
    } else {
        for (int i = 0; i < (int)SDL_arraysize(special); i++) {
            if (special[i].rune == r) {
                c = special[i].code;
            }
        }
    }
    if (c == SDL_SCANCODE_UNKNOWN && r < 0xE000) {
        static Uint32 extra[64];
        for (int i = 0; i < (int)SDL_arraysize(extra); i++) {
            if (extra[i] == 0 || extra[i] == r) {
                extra[i] = r;
                // SDL names a key after its shifted form
                const bool lower = r >= 0xE0 && r <= 0xFE && r != 0xF7;
                SDL_SetKeymapEntry(keymap, SDL_SCANCODE_RESERVED + i, SDL_KMOD_NONE, (SDL_Keycode)r);
                SDL_SetKeymapEntry(keymap, SDL_SCANCODE_RESERVED + i, SDL_KMOD_SHIFT, (SDL_Keycode)(lower ? r - 0x20 : r));
                return SDL_SCANCODE_RESERVED + i;
            }
        }
    }
    return c;
}

static Uint32 lastkey; // the key that went down last, if it still is

static void P9_Key(Uint32 r, bool down)
{
    SDL_SendKeyboardKey(0, SDL_DEFAULT_KEYBOARD_ID, (int)r, P9_Scancode(r), down);
}

static void P9_Kbd(const P9event *e)
{
    const Uint32 r = e->rune;
    char s[5];

    if (e->type == P9key) {
        if (e->down) {
            lastkey = r;
        } else if (r == lastkey) {
            lastkey = 0;
        }
        P9_Key(r, e->down != 0);
        return;
    }
    if (e->repeat && lastkey) {
        P9_Key(lastkey, true);
    }
    if (r >= ' ' && r != 0x7F && r != 0x80 && (r < 0xE000 || r > 0xF8FF) &&
        !(SDL_GetModState() & (SDL_KMOD_LCTRL | SDL_KMOD_LALT | SDL_KMOD_GUI))) {
        p9win_utf8(r, s);
        SDL_SendKeyboardText(s);
    }
}

/* ---- the window ---- */

// As it is now, for after a change we asked for; p9win_size goes by the events.
static ssize_t P9_ReadShm(int fd, char *b)
{
    ssize_t n;
    do {
        n = read(fd, b, SHMREC);
    } while (n < 0 && errno == EINTR);
    return n;
}

// The size of the window's picture: the first read of shm.
static bool P9_Size(int *w, int *h)
{
    char b[SHMREC + 1];
    int fd = P9_Open("shm", O_RDWR);
    if (fd < 0) {
        return false;
    }
    ssize_t n = P9_ReadShm(fd, b);
    close(fd);
    if (n <= 0) {
        return SDL_SetError("the window is gone");
    }
    b[n] = 0;
    return SDL_sscanf(b, "%d %d", w, h) == 2 && *w > 0 && *h > 0;
}

static bool P9_Rect(int r[4])
{
    char *s = P9_Get("wctl");
    bool ok = s && SDL_sscanf(s, "%d %d %d %d", &r[0], &r[1], &r[2], &r[3]) == 4;
    SDL_free(s);
    return ok;
}

static bool P9_Resize(int x0, int y0, int x1, int y1)
{
    char b[128];
    SDL_snprintf(b, sizeof(b), "resize %d %d %d %d", x0, y0, x1, y1);
    return P9_Put("wctl", b, SDL_strlen(b));
}

static void P9_SendSize(SDL_Window *window)
{
    int w, h;
    if (P9_Size(&w, &h)) {
        SDL_SendWindowEvent(window, SDL_EVENT_WINDOW_RESIZED, w, h);
    }
}

// Ask for a picture of w by h; what we get is told in a 'r' record too.
static void P9_AskSize(SDL_Window *window, int w, int h)
{
    int r[4], cw, ch;
    if (window->internal->fullscreen || w <= 0 || h <= 0 || !P9_Rect(r) || !P9_Size(&cw, &ch)) {
        return;
    }
    if (cw != w || ch != h) { // the border keeps its width
        P9_Resize(r[0], r[1], r[2] + w - cw, r[3] + h - ch);
    }
}

static void PLAN9_SetWindowSize(SDL_VideoDevice *_this, SDL_Window *window)
{
    P9_AskSize(window, window->pending.w, window->pending.h);
    P9_SendSize(window);
}

static void PLAN9_SetWindowTitle(SDL_VideoDevice *_this, SDL_Window *window)
{
    if (window->title && *window->title) {
        p9win_title(window->internal->win, window->title);
    }
}

static void PLAN9_ShowWindow(SDL_VideoDevice *_this, SDL_Window *window)
{
    if (P9_Put("wctl", "unhide", 6)) {
        SDL_SetKeyboardFocus(window);
    } else { // another program has the focus, and keeps it
        P9_Put("wctl", "show", 4);
    }
}

static void PLAN9_HideWindow(SDL_VideoDevice *_this, SDL_Window *window)
{
    P9_Put("wctl", "hide", 4);
}

static void PLAN9_RaiseWindow(SDL_VideoDevice *_this, SDL_Window *window)
{
    P9_Put("wctl", "current", 7);
}

static SDL_FullscreenResult PLAN9_SetWindowFullscreen(SDL_VideoDevice *_this, SDL_Window *window, SDL_VideoDisplay *display, SDL_FullscreenOp op)
{
    SDL_WindowData *d = window->internal;
    int r[4], w, h;

    if (op == SDL_FULLSCREEN_OP_ENTER) {
        if (!P9_Rect(r) || !P9_Size(&w, &h)) {
            return SDL_FULLSCREEN_FAILED;
        }
        const int bw = (r[2] - r[0] - w) / 2;
        const SDL_Rect *o = &display->internal->r;
        if (!d->fullscreen) {
            SDL_memcpy(d->restore, r, sizeof(r));
        }
        if (!P9_Resize(o->x - bw, o->y - bw, o->x + o->w + bw, o->y + o->h + bw)) {
            return SDL_FULLSCREEN_FAILED;
        }
        P9_Put("wctl", "top", 3);
        d->fullscreen = true;
    } else if (d->fullscreen) {
        d->fullscreen = false;
        P9_Resize(d->restore[0], d->restore[1], d->restore[2], d->restore[3]);
    }
    P9_SendSize(window);
    return SDL_FULLSCREEN_SUCCEEDED;
}

static bool P9_AllocPixels(SDL_WindowData *d, int w, int h)
{
    d->pixels = (Uint8 *)p9win_pixels(d->win, w, h, &d->stride);
    if (!d->pixels) {
        return SDL_SetError("shared memory: %s", strerror(errno));
    }
    d->w = w;
    d->h = h;
    return true;
}

// Show slot, or if it is -1 r of the pixels; with vsync, wait until it is on
// the screen, and longer by showing it again.
static bool P9_Show(SDL_WindowData *d, int slot, const SDL_Rect *r)
{
    int i = 0;
    do {
        if ((slot >= 0 ? p9win_showbuf(d->win, slot) : p9win_show(d->win, r->x, r->y, r->x + r->w, r->y + r->h)) < 0) {
            return SDL_SetError("showing the window: %s", strerror(errno));
        }
        if (d->vsync > 0 && p9win_vsync(d->win) < 0) {
            return SDL_SetError("the window is gone");
        }
    } while (++i < d->vsync);
    return true;
}

static bool PLAN9_CreateWindowFramebuffer(SDL_VideoDevice *_this, SDL_Window *window, SDL_PixelFormat *format, void **pixels, int *pitch)
{
    SDL_WindowData *d = window->internal;
    int w, h;

    SDL_GetWindowSizeInPixels(window, &w, &h);
    if (!P9_AllocPixels(d, w, h)) {
        return false;
    }
    *format = SDL_PIXELFORMAT_XRGB8888;
    *pixels = d->pixels;
    *pitch = d->stride;
    return true;
}

static bool PLAN9_UpdateWindowFramebuffer(SDL_VideoDevice *_this, SDL_Window *window, const SDL_Rect *rects, int numrects)
{
    SDL_WindowData *d = window->internal;
    SDL_Rect all = { 0, 0, d->w, d->h }, r;

    if (!d->pixels) {
        return SDL_SetError("no framebuffer");
    }
    SDL_zero(r); // one frame, one show: the rectangles' union
    for (int i = 0; i < numrects; i++) {
        if (i == 0) {
            r = rects[0];
        } else {
            SDL_GetRectUnion(&r, &rects[i], &r);
        }
    }
    if (!SDL_GetRectIntersection(&r, &all, &r)) {
        return true;
    }
    return P9_Show(d, -1, &r);
}

static void PLAN9_DestroyWindowFramebuffer(SDL_VideoDevice *_this, SDL_Window *window)
{
    if (window->internal) {
        window->internal->pixels = NULL; // p9win frees them
    }
}

static bool PLAN9_SetWindowFramebufferVSync(SDL_VideoDevice *_this, SDL_Window *window, int vsync)
{
    if (vsync < 0) {
        return SDL_Unsupported(); // no adaptive sync
    }
    window->internal->vsync = vsync;
    return true;
}

static bool PLAN9_GetWindowFramebufferVSync(SDL_VideoDevice *_this, SDL_Window *window, int *vsync)
{
    *vsync = window->internal->vsync;
    return true;
}

#ifdef SDL_VIDEO_OPENGL_EGL
static void P9_FreeSlots(SDL_VideoDevice *_this, SDL_WindowData *d);
#endif

static void PLAN9_DestroyWindow(SDL_VideoDevice *_this, SDL_Window *window)
{
    SDL_WindowData *d = window->internal;
    if (!d) {
        return;
    }
#ifdef SDL_VIDEO_OPENGL_EGL
    if (_this->egl_data) {
        P9_FreeSlots(_this, d);
    }
    if (d->surface != EGL_NO_SURFACE) {
        SDL_EGL_DestroySurface(_this, d->surface);
    }
    SDL_free(d->readback);
#endif
    p9win_close(d->win); // open still, for what is under it to stay covered
    SDL_free(d);
    window->internal = NULL;
}

// p9wm ends it with the program
static bool PLAN9_SuspendScreenSaver(SDL_VideoDevice *_this)
{
    SDL_Window *w = _this->windows;

    if (w && w->internal && w->internal->win) {
        p9win_awake(w->internal->win, _this->suspend_screensaver);
    }
    return true;
}

static bool PLAN9_CreateWindow(SDL_VideoDevice *_this, SDL_Window *window, SDL_PropertiesID props)
{
    int w, h;

    for (SDL_Window *o = _this->windows; o; o = o->next) {
        if (o != window && o->internal) {
            return SDL_SetError("a program in a p9wm window has only that window");
        }
    }
    if (!P9_Start()) {
        return false;
    }
    SDL_WindowData *d = SDL_calloc(1, sizeof(*d));
    if (!d) {
        return false;
    }
    d->win = win;
#ifdef SDL_VIDEO_OPENGL_EGL
    d->surface = EGL_NO_SURFACE;
#endif
    window->internal = d;
    if (p9win_size(win, &w, &h) < 0) {
        PLAN9_DestroyWindow(_this, window);
        return SDL_SetError("the window is gone");
    }
    // A program that adapts gets the size the window has. One that doesn't
    // asks for its own; what a policy makes of that comes as a resize.
    if (!(window->flags & (SDL_WINDOW_RESIZABLE | SDL_WINDOW_FULLSCREEN))) {
        P9_AskSize(window, window->w, window->h);
        if (!P9_Size(&w, &h)) {
            PLAN9_DestroyWindow(_this, window);
            return false;
        }
    }
    if (_this->suspend_screensaver) { // SDL asked before there was a window
        p9win_awake(win, 1);
    }
    window->x = window->y = 0;
#ifdef SDL_VIDEO_OPENGL_EGL
    if (window->flags & SDL_WINDOW_OPENGL) {
        if (!_this->egl_data) {
            PLAN9_DestroyWindow(_this, window);
            return SDL_SetError("no EGL for an OpenGL window");
        }
        d->surface = SDL_EGL_CreateOffscreenSurface(_this, w, h);
        d->sw = w;
        d->sh = h;
        if (d->surface == EGL_NO_SURFACE) {
            PLAN9_DestroyWindow(_this, window);
            return SDL_SetError("no off-screen surface for OpenGL");
        }
    }
#endif
    SDL_SendWindowEvent(window, SDL_EVENT_WINDOW_RESIZED, w, h);
    SDL_SetKeyboardFocus(window);
    return true;
}

/* ---- OpenGL ---- */

#ifdef SDL_VIDEO_OPENGL_EGL
static bool PLAN9_GL_LoadLibrary(SDL_VideoDevice *_this, const char *path)
{
    bool ok;

    if (!SDL_EGL_LoadLibraryOnly(_this, path)) {
        return false;
    }
    _this->gl_config.driver_loaded++; // SDL_EGL_InitializeOffscreen checks it
    ok = SDL_EGL_InitializeOffscreen(_this, 0);
    _this->gl_config.driver_loaded--;
    return ok && SDL_EGL_ChooseConfig(_this);
}

static SDL_GLContext PLAN9_GL_CreateContext(SDL_VideoDevice *_this, SDL_Window *window)
{
    return SDL_EGL_CreateContext(_this, window->internal->surface);
}

static bool PLAN9_GL_MakeCurrent(SDL_VideoDevice *_this, SDL_Window *window, SDL_GLContext context)
{
    return SDL_EGL_MakeCurrent(_this, window ? window->internal->surface : EGL_NO_SURFACE, window ? context : NULL);
}

static bool PLAN9_GL_SetSwapInterval(SDL_VideoDevice *_this, int interval)
{
    if (interval < 0) {
        return SDL_Unsupported();
    }
    for (SDL_Window *w = _this->windows; w; w = w->next) {
        if (w->internal) {
            w->internal->vsync = interval;
        }
    }
    return true;
}

static bool PLAN9_GL_GetSwapInterval(SDL_VideoDevice *_this, int *interval)
{
    SDL_Window *w = SDL_GL_GetCurrentWindow();
    *interval = w && w->internal ? w->internal->vsync : 0;
    return true;
}

typedef void (APIENTRY *P9_GetIntegerv)(GLenum, GLint *);
typedef void (APIENTRY *P9_PixelStorei)(GLenum, GLint);
typedef void (APIENTRY *P9_ReadPixels)(GLint, GLint, GLsizei, GLsizei, GLenum, GLenum, GLvoid *);
typedef void (APIENTRY *P9_Bind)(GLenum, GLuint);

// Read the finished frame back, as the program may have left any state.
static bool P9_ReadBack(SDL_VideoDevice *_this, SDL_WindowData *d)
{
    static const GLenum packs[] = { GL_PACK_ALIGNMENT, GL_PACK_ROW_LENGTH, GL_PACK_SKIP_ROWS, GL_PACK_SKIP_PIXELS };
    P9_GetIntegerv getint = (P9_GetIntegerv)SDL_GL_GetProcAddress("glGetIntegerv");
    P9_PixelStorei store = (P9_PixelStorei)SDL_GL_GetProcAddress("glPixelStorei");
    P9_ReadPixels readpixels = (P9_ReadPixels)SDL_GL_GetProcAddress("glReadPixels");
    P9_Bind bindfb = (P9_Bind)SDL_GL_GetProcAddress("glBindFramebuffer");
    P9_Bind bindbuf = (P9_Bind)SDL_GL_GetProcAddress("glBindBuffer");
    const bool es2 = _this->gl_config.profile_mask == SDL_GL_CONTEXT_PROFILE_ES && _this->gl_config.major_version < 3;
    const GLenum target = es2 ? GL_FRAMEBUFFER : GL_READ_FRAMEBUFFER;
    GLint fb = 0, pbo = 0, old[SDL_arraysize(packs)];
    const size_t line = (size_t)4 * d->sw;

    if (!getint || !store || !readpixels) {
        return SDL_SetError("OpenGL lacks glReadPixels");
    }
    if (!d->readback && !(d->readback = SDL_malloc(line * d->sh))) {
        return false;
    }
    getint(es2 ? GL_FRAMEBUFFER_BINDING : GL_READ_FRAMEBUFFER_BINDING, &fb);
    if (!es2) {
        getint(GL_PIXEL_PACK_BUFFER_BINDING, &pbo);
    }
    if (fb && bindfb) {
        bindfb(target, 0);
    }
    if (pbo && bindbuf) {
        bindbuf(GL_PIXEL_PACK_BUFFER, 0);
    }
    for (int i = 0; i < (es2 ? 1 : (int)SDL_arraysize(packs)); i++) {
        getint(packs[i], &old[i]);
        store(packs[i], i == 0 ? 4 : 0);
    }
    readpixels(0, 0, d->sw, d->sh, GL_BGRA, GL_UNSIGNED_BYTE, d->readback);
    for (int i = 0; i < (es2 ? 1 : (int)SDL_arraysize(packs)); i++) {
        store(packs[i], old[i]);
    }
    if (pbo && bindbuf) {
        bindbuf(GL_PIXEL_PACK_BUFFER, pbo);
    }
    if (fb && bindfb) {
        bindfb(target, fb);
    }
    for (int y = 0; y < d->sh; y++) { // OpenGL's first row is the lowest
        SDL_memcpy(d->pixels + (size_t)d->stride * y, d->readback + line * (d->sh - 1 - y), line);
    }
    return true;
}

typedef EGLImage (EGLAPIENTRY *P9_CreateImage)(EGLDisplay, EGLContext, EGLenum, EGLClientBuffer, const EGLint *);
typedef EGLBoolean (EGLAPIENTRY *P9_DestroyImage)(EGLDisplay, EGLImage);
typedef EGLBoolean (EGLAPIENTRY *P9_ExportQuery)(EGLDisplay, EGLImage, int *, int *, Uint64 *);
typedef EGLBoolean (EGLAPIENTRY *P9_Export)(EGLDisplay, EGLImage, int *, EGLint *, EGLint *);
typedef void (APIENTRY *P9_GenDelete)(GLsizei, GLuint *);
typedef void (APIENTRY *P9_TexParameteri)(GLenum, GLenum, GLint);
typedef void (APIENTRY *P9_TexImage2D)(GLenum, GLint, GLint, GLsizei, GLsizei, GLint, GLenum, GLenum, const void *);
typedef void (APIENTRY *P9_FramebufferTexture2D)(GLenum, GLenum, GLenum, GLuint, GLint);
typedef void (APIENTRY *P9_BlitFramebuffer)(GLint, GLint, GLint, GLint, GLint, GLint, GLint, GLint, GLbitfield, GLenum);
typedef GLenum (APIENTRY *P9_GetError)(void);
typedef void (APIENTRY *P9_Enable)(GLenum);
typedef GLboolean (APIENTRY *P9_IsEnabled)(GLenum);
typedef void (APIENTRY *P9_Flush)(void);
#define GLFN(type, name) ((type)SDL_GL_GetProcAddress(name))
#define EGLFN(type, name) ((type)SDL_EGL_GetProcAddressInternal(_this, name))

static void P9_FreeSlots(SDL_VideoDevice *_this, SDL_WindowData *d)
{
    P9_DestroyImage destroy = EGLFN(P9_DestroyImage, "eglDestroyImageKHR");
    const bool ours = d->gctx && SDL_GL_GetCurrentContext() == d->gctx;

    for (int i = 0; i < P9_SLOTS; i++) {
        if (d->img[i] && destroy) {
            destroy(_this->egl_data->egl_display, d->img[i]);
        }
        if (d->tex[i] && ours) { // else they go with their context
            GLFN(P9_GenDelete, "glDeleteTextures")(1, &d->tex[i]);
        }
        d->img[i] = NULL;
        d->tex[i] = 0;
    }
    d->gw = d->gh = 0;
    d->gctx = NULL;
}

// Textures of the window's size that p9wm has as well.
static bool P9_AllocSlots(SDL_VideoDevice *_this, SDL_WindowData *d)
{
    P9_CreateImage create = EGLFN(P9_CreateImage, "eglCreateImageKHR");
    P9_ExportQuery query = EGLFN(P9_ExportQuery, "eglExportDMABUFImageQueryMESA");
    P9_Export export = EGLFN(P9_Export, "eglExportDMABUFImageMESA");
    P9_Bind bindtex = GLFN(P9_Bind, "glBindTexture");
    P9_Bind bindbuf = GLFN(P9_Bind, "glBindBuffer");
    P9_TexParameteri param = GLFN(P9_TexParameteri, "glTexParameteri");
    EGLDisplay dpy = _this->egl_data->egl_display;
    GLint old = 0, pbo = 0;
    bool ok = true;

    P9_FreeSlots(_this, d);
    if (!create || !query || !export || !bindtex || !bindbuf ||
        !SDL_EGL_HasExtension(_this, SDL_EGL_DISPLAY_EXTENSION, "EGL_MESA_image_dma_buf_export")) {
        return false;
    }
    GLFN(P9_GetIntegerv, "glGetIntegerv")(GL_TEXTURE_BINDING_2D, &old);
    GLFN(P9_GetIntegerv, "glGetIntegerv")(GL_PIXEL_UNPACK_BUFFER_BINDING, &pbo);
    if (pbo) {
        bindbuf(GL_PIXEL_UNPACK_BUFFER, 0);
    }
    d->gctx = SDL_GL_GetCurrentContext();
    for (int i = 0; i < P9_SLOTS && ok; i++) {
        int fourcc, n = 0, fd[4] = { -1, -1, -1, -1 };
        EGLint stride[4], off[4];
        Uint64 mod[4];

        GLFN(P9_GenDelete, "glGenTextures")(1, &d->tex[i]);
        bindtex(GL_TEXTURE_2D, d->tex[i]);
        param(GL_TEXTURE_2D, GL_TEXTURE_MIN_FILTER, GL_NEAREST);
        param(GL_TEXTURE_2D, GL_TEXTURE_MAG_FILTER, GL_NEAREST);
        GLFN(P9_TexImage2D, "glTexImage2D")(GL_TEXTURE_2D, 0, GL_RGBA8, d->sw, d->sh, 0, GL_RGBA, GL_UNSIGNED_BYTE, NULL);
        d->img[i] = create(dpy, (EGLContext)d->gctx, EGL_GL_TEXTURE_2D_KHR, (EGLClientBuffer)(uintptr_t)d->tex[i], NULL);
        ok = d->img[i] && query(dpy, d->img[i], &fourcc, &n, mod) && n >= 1 && n <= 4 &&
             export(dpy, d->img[i], fd, stride, off);
        if (ok) {
            for (int j = 1; j < n; j++) { // planes in one buffer may share a descriptor
                if (fd[j] < 0) {
                    fd[j] = fd[0];
                }
            }
            ok = p9win_dmabuf(d->win, i, d->sw, d->sh, (uint32_t)fourcc, mod[0], n, fd, off, stride) == 0; // p9wm has its own descriptors now
        }
        for (int j = 0; j < n && j < 4; j++) {
            if (fd[j] >= 0 && (j == 0 || fd[j] != fd[0])) {
                close(fd[j]);
            }
        }
    }
    bindtex(GL_TEXTURE_2D, old);
    if (pbo) {
        bindbuf(GL_PIXEL_UNPACK_BUFFER, pbo);
    }
    d->gw = d->sw;
    d->gh = d->sh;
    d->slot = 0;
    return ok;
}

// Copy the finished frame to the next buffer, right way up, and show it.
static bool P9_ShowSlot(SDL_VideoDevice *_this, SDL_WindowData *d)
{
    P9_GetIntegerv getint = GLFN(P9_GetIntegerv, "glGetIntegerv");
    P9_GetError geterror = GLFN(P9_GetError, "glGetError");
    P9_Bind bindfb = GLFN(P9_Bind, "glBindFramebuffer");
    P9_BlitFramebuffer blit = GLFN(P9_BlitFramebuffer, "glBlitFramebuffer");
    P9_FramebufferTexture2D attach = GLFN(P9_FramebufferTexture2D, "glFramebufferTexture2D");
    P9_IsEnabled enabled = GLFN(P9_IsEnabled, "glIsEnabled");
    P9_Enable enable = GLFN(P9_Enable, "glEnable"), disable = GLFN(P9_Enable, "glDisable");
    const bool es = _this->gl_config.profile_mask == SDL_GL_CONTEXT_PROFILE_ES;
    GLint oldr = 0, oldd = 0;
    GLuint fb;

    if (d->gpu < 0 || (es && _this->gl_config.major_version < 3) || !bindfb || !blit || !attach) {
        return false;
    }
    if ((d->gw != d->sw || d->gh != d->sh || d->gctx != SDL_GL_GetCurrentContext()) && !P9_AllocSlots(_this, d)) {
        return false;
    }
    for (int i = 0; i < 16 && geterror() != GL_NO_ERROR; i++) {
    }
    const bool scissor = enabled(GL_SCISSOR_TEST), srgb = !es && enabled(GL_FRAMEBUFFER_SRGB);
    getint(GL_READ_FRAMEBUFFER_BINDING, &oldr);
    getint(GL_DRAW_FRAMEBUFFER_BINDING, &oldd);
    if (scissor) {
        disable(GL_SCISSOR_TEST);
    }
    if (srgb) {
        disable(GL_FRAMEBUFFER_SRGB);
    }
    GLFN(P9_GenDelete, "glGenFramebuffers")(1, &fb); // contexts don't share these
    bindfb(GL_READ_FRAMEBUFFER, 0);
    bindfb(GL_DRAW_FRAMEBUFFER, fb);
    attach(GL_DRAW_FRAMEBUFFER, GL_COLOR_ATTACHMENT0, GL_TEXTURE_2D, d->tex[d->slot], 0);
    blit(0, 0, d->sw, d->sh, 0, d->sh, d->sw, 0, GL_COLOR_BUFFER_BIT, GL_NEAREST);
    bindfb(GL_READ_FRAMEBUFFER, oldr);
    bindfb(GL_DRAW_FRAMEBUFFER, oldd);
    GLFN(P9_GenDelete, "glDeleteFramebuffers")(1, &fb);
    if (scissor) {
        enable(GL_SCISSOR_TEST);
    }
    if (srgb) {
        enable(GL_FRAMEBUFFER_SRGB);
    }
    GLFN(P9_Flush, "glFlush")();
    if (geterror() != GL_NO_ERROR) {
        return false;
    }
    if (!P9_Show(d, d->slot, NULL)) {
        return false;
    }
    d->slot = (d->slot + 1) % P9_SLOTS;
    return true;
}

static bool PLAN9_GL_SwapWindow(SDL_VideoDevice *_this, SDL_Window *window)
{
    SDL_WindowData *d = window->internal;
    int w, h;

    if (P9_ShowSlot(_this, d)) {
        d->gpu = 1;
    } else {
        if (d->gpu >= 0) { // not here, or not any more
            P9_FreeSlots(_this, d);
            d->gpu = -1;
            SDL_ClearError();
        }
        if (!P9_AllocPixels(d, d->sw, d->sh)) { // the same ones, if they have the size
            return false;
        }
        if (!P9_ReadBack(_this, d)) {
            return false;
        }
        SDL_Rect all = { 0, 0, d->w, d->h };
        if (!P9_Show(d, -1, &all)) {
            return false;
        }
    }
    SDL_GetWindowSizeInPixels(window, &w, &h);
    if (w != d->sw || h != d->sh) { // the next frame has the new size
        EGLSurface s = SDL_EGL_CreateOffscreenSurface(_this, w, h);
        if (s != EGL_NO_SURFACE) {
            EGLSurface old = d->surface;
            SDL_EGL_MakeCurrent(_this, s, SDL_GL_GetCurrentContext());
            SDL_EGL_DestroySurface(_this, old);
            SDL_free(d->readback);
            d->readback = NULL;
            d->surface = s;
            d->sw = w;
            d->sh = h;
        }
    }
    return true;
}
#endif // SDL_VIDEO_OPENGL_EGL

/* ---- pointer and cursor ---- */

static bool P9_Warp(int x, int y)
{
    if (win) {
        p9win_warp(win, x, y);
    }
    return win != NULL;
}

// Relative mode: count how far the pointer goes, and put it back in the
// middle before it reaches an edge. The move we make ourselves comes back as
// a record of its own, in order, and counts for nothing.
static void P9_Relative(SDL_Window *window, const P9event *e)
{
    SDL_WindowData *d = window->internal;

    if (d->warping && e->x == d->wx && e->y == d->wy) {
        d->warping = false;
    } else if (e->x != d->rx || e->y != d->ry) {
        SDL_SendMouseMotion(0, window, SDL_DEFAULT_MOUSE_ID, true, e->x - d->rx, e->y - d->ry);
    }
    d->rx = (float)e->x;
    d->ry = (float)e->y;
    // a quarter off the middle; if a move seems lost, further off
    const int part = d->warping ? 3 : 2;
    if (SDL_abs(e->x - window->w / 2) > window->w * part / 8 || SDL_abs(e->y - window->h / 2) > window->h * part / 8) {
        d->wx = window->w / 2;
        d->wy = window->h / 2;
        d->warping = P9_Warp(d->wx, d->wy);
    }
}

static bool PLAN9_SetRelativeMouseMode(bool enabled)
{
    SDL_Window *window = SDL_GetKeyboardFocus();
    SDL_WindowData *d = window ? window->internal : NULL;

    if (!d) {
        return SDL_SetError("no window");
    }
    if (enabled) {
        SDL_GetMouseState(&d->rx, &d->ry);
        d->wx = window->w / 2;
        d->wy = window->h / 2;
        d->warping = P9_Warp(d->wx, d->wy); // if not, maybe later
    }
    d->relative = enabled;
    return true;
}

static bool PLAN9_WarpMouse(SDL_Window *window, float x, float y)
{
    return P9_Warp((int)x, (int)y);
}

static void P9_Mouse(SDL_Window *window, const P9event *e)
{
    static const struct
    {
        int bit;
        Uint8 button;
    } buttons[] = { { 1, SDL_BUTTON_LEFT }, { 2, SDL_BUTTON_MIDDLE }, { 4, SDL_BUTTON_RIGHT } };
    SDL_WindowData *d = window->internal;

    SDL_SetMouseFocus(window);
    if (d->relative) {
        P9_Relative(window, e);
    } else {
        SDL_SendMouseMotion(0, window, SDL_DEFAULT_MOUSE_ID, false, (float)e->x, (float)e->y);
    }
    const int changed = e->buttons ^ d->buttons;
    d->buttons = e->buttons;
    for (int i = 0; i < (int)SDL_arraysize(buttons); i++) {
        if (changed & buttons[i].bit) {
            SDL_SendMouseButton(0, window, SDL_DEFAULT_MOUSE_ID, buttons[i].button, (e->buttons & buttons[i].bit) != 0);
        }
    }
    if (changed & e->buttons & 8) {
        SDL_SendMouseWheel(0, window, SDL_DEFAULT_MOUSE_ID, 0, 1, SDL_MOUSEWHEEL_NORMAL);
    }
    if (changed & e->buttons & 16) {
        SDL_SendMouseWheel(0, window, SDL_DEFAULT_MOUSE_ID, 0, -1, SDL_MOUSEWHEEL_NORMAL);
    }
}

// Plan 9's cursors are 16 by 16 in black and white: larger ones shrink.
static SDL_Cursor *PLAN9_CreateCursor(SDL_Surface *surface, int hx, int hy)
{
    SDL_Cursor *c = SDL_calloc(1, sizeof(*c));
    SDL_CursorData *d = SDL_calloc(1, sizeof(*d));
    const int size = SDL_max(SDL_max(surface->w, surface->h), 16);

    if (!c || !d) {
        SDL_free(c);
        SDL_free(d);
        return NULL;
    }
    const Sint32 off[2] = { -(hx * 16 / size), -(hy * 16 / size) };
    for (int i = 0; i < 2; i++) {
        const Uint32 v = SDL_Swap32LE((Uint32)off[i]);
        SDL_memcpy(d->bits + 4 * i, &v, 4);
    }
    for (int y = 0; y < 16; y++) {
        for (int x = 0; x < 16; x++) {
            Uint8 r, g, b, a;
            const int sx = x * size / 16, sy = y * size / 16;
            if (sx >= surface->w || sy >= surface->h ||
                !SDL_ReadSurfacePixel(surface, sx, sy, &r, &g, &b, &a) || a < 128) {
                continue;
            }
            // clr (white) first, then set (black)
            const int o = (r * 2 + g * 5 + b < 8 * 128) ? 40 : 8;
            d->bits[o + 2 * y + x / 8] |= 0x80 >> (x % 8);
            if (o == 40) { // Plan 9 draws clr's shape below set's
                d->bits[8 + 2 * y + x / 8] |= 0x80 >> (x % 8);
            }
        }
    }
    c->internal = d;
    return c;
}

static SDL_Cursor *PLAN9_CreateSystemCursor(SDL_SystemCursor id)
{
    return SDL_calloc(1, sizeof(SDL_Cursor)); // no picture: the arrow
}

static void PLAN9_FreeCursor(SDL_Cursor *c)
{
    SDL_free(c->internal);
    SDL_free(c);
}

static bool PLAN9_ShowCursor(SDL_Cursor *c)
{
    static const Uint8 none[72];
    if (win) { // else there is no window yet
        p9win_setcursor(win, !c ? none : c->internal ? c->internal->bits : NULL);
    }
    return true;
}

/* ---- clipboard ---- */

static bool PLAN9_SetClipboardText(SDL_VideoDevice *_this, const char *text)
{
    return P9_Put("snarf", text, SDL_strlen(text));
}

static char *PLAN9_GetClipboardText(SDL_VideoDevice *_this)
{
    char *s = P9_Get("snarf");
    return s ? s : SDL_strdup("");
}

static bool PLAN9_HasClipboardText(SDL_VideoDevice *_this)
{
    char *s = P9_Get("snarf");
    bool ok = s && *s;
    SDL_free(s);
    return ok;
}

/* ---- the driver ---- */

static void PLAN9_PumpEvents(SDL_VideoDevice *_this)
{
    P9event e;
    SDL_Window *window = _this->windows;
    int w, h;

    if (!win) {
        return;
    }
    while (window && !window->internal) {
        window = window->next;
    }
    while (p9win_event(win, &e)) {
        if (!window) {
            continue;
        }
        switch (e.type) {
        case P9resize:
            if (p9win_size(win, &w, &h) == 0) {
                SDL_SendWindowEvent(window, SDL_EVENT_WINDOW_RESIZED, w, h);
            }
            break;
        case P9mouse:
            P9_Mouse(window, &e);
            break;
        case P9key:
        case P9text:
            P9_Kbd(&e);
            break;
        case P9gone:
            SDL_SendWindowEvent(window, SDL_EVENT_WINDOW_CLOSE_REQUESTED, 0, 0);
            break;
        }
    }
}

static int PLAN9_WaitEventTimeout(SDL_VideoDevice *_this, Sint64 timeoutNS)
{
    Uint64 n;

    if (!win || wakefd < 0) {
        return -1; // SDL polls
    }
    struct pollfd p[2] = { { p9win_fd(win), POLLIN, 0 }, { wakefd, POLLIN, 0 } };
    const int got = poll(p, 2, timeoutNS < 0 ? -1 : (int)SDL_min((timeoutNS + 999999) / 1000000, SDL_MAX_SINT32));
    if (p[1].revents && read(wakefd, &n, sizeof(n)) < 0) {
        return 0;
    }
    return got > 0; // SDL pumps
}

static void PLAN9_SendWakeupEvent(SDL_VideoDevice *_this, SDL_Window *window)
{
    const Uint64 one = 1;
    if (write(wakefd, &one, sizeof(one)) < 0) {
        return; // it is awake
    }
}

static bool PLAN9_GetDisplayBounds(SDL_VideoDevice *_this, SDL_VideoDisplay *display, SDL_Rect *r)
{
    *r = display->internal->r;
    return true;
}

static bool PLAN9_SetDisplayMode(SDL_VideoDevice *_this, SDL_VideoDisplay *display, SDL_DisplayMode *mode)
{
    return true; // there is only the one it has
}

static bool PLAN9_VideoInit(SDL_VideoDevice *_this)
{
    char *s = P9_Get("outputs"), *save = NULL;
    int n = 0;

    if (!s) {
        return false;
    }
    for (char *l = SDL_strtok_r(s, "\n", &save); l; l = SDL_strtok_r(NULL, "\n", &save)) {
        char name[64];
        int x0, y0, x1, y1;
        SDL_VideoDisplay display;
        if (SDL_sscanf(l, "%63s %d %d %d %d", name, &x0, &y0, &x1, &y1) != 5) {
            continue;
        }
        SDL_zero(display);
        display.name = name;
        display.desktop_mode.format = SDL_PIXELFORMAT_XRGB8888;
        display.desktop_mode.w = x1 - x0;
        display.desktop_mode.h = y1 - y0;
        display.internal = SDL_calloc(1, sizeof(*display.internal));
        if (!display.internal) {
            break;
        }
        display.internal->r = (SDL_Rect){ x0, y0, x1 - x0, y1 - y0 };
        if (SDL_AddVideoDisplay(&display, false) != 0) {
            n++;
        }
    }
    SDL_free(s);
    if (n == 0) {
        return SDL_SetError("p9wm has no monitors");
    }

    keymap = SDL_CreateKeymap(true);
    SDL_SetKeymap(keymap, false);

    SDL_Mouse *mouse = SDL_GetMouse();
    mouse->CreateCursor = PLAN9_CreateCursor;
    mouse->CreateSystemCursor = PLAN9_CreateSystemCursor;
    mouse->ShowCursor = PLAN9_ShowCursor;
    mouse->FreeCursor = PLAN9_FreeCursor;
    mouse->WarpMouse = PLAN9_WarpMouse;
    mouse->SetRelativeMouseMode = PLAN9_SetRelativeMouseMode;
    SDL_SetDefaultCursor(PLAN9_CreateSystemCursor(SDL_SYSTEM_CURSOR_DEFAULT));
    SDL_AddMouse(SDL_DEFAULT_MOUSE_ID, NULL);
    SDL_AddKeyboard(SDL_DEFAULT_KEYBOARD_ID, NULL);
    return true;
}

static void PLAN9_VideoQuit(SDL_VideoDevice *_this)
{
}

static void PLAN9_DeleteDevice(SDL_VideoDevice *device)
{
    SDL_free(device);
}

static SDL_VideoDevice *PLAN9_CreateDevice(void)
{
    static const char *const files[] = { "shm", "mouse", "kbd", "wctl" };
    char path[1024];
    SDL_VideoDevice *d;

    for (int i = 0; i < (int)SDL_arraysize(files); i++) {
        if (access(P9_Path(files[i], path, sizeof(path)), F_OK) != 0) {
            return NULL;
        }
    }
    d = SDL_calloc(1, sizeof(*d));
    if (!d) {
        return NULL;
    }
    d->VideoInit = PLAN9_VideoInit;
    d->VideoQuit = PLAN9_VideoQuit;
    d->GetDisplayBounds = PLAN9_GetDisplayBounds;
    d->SetDisplayMode = PLAN9_SetDisplayMode;
    d->PumpEvents = PLAN9_PumpEvents;
    d->WaitEventTimeout = PLAN9_WaitEventTimeout;
    d->SendWakeupEvent = PLAN9_SendWakeupEvent;
    d->CreateSDLWindow = PLAN9_CreateWindow;
    d->DestroyWindow = PLAN9_DestroyWindow;
    d->SetWindowSize = PLAN9_SetWindowSize;
    d->SetWindowTitle = PLAN9_SetWindowTitle;
    d->ShowWindow = PLAN9_ShowWindow;
    d->HideWindow = PLAN9_HideWindow;
    d->RaiseWindow = PLAN9_RaiseWindow;
    d->SetWindowFullscreen = PLAN9_SetWindowFullscreen;
    d->SuspendScreenSaver = PLAN9_SuspendScreenSaver;
    d->CreateWindowFramebuffer = PLAN9_CreateWindowFramebuffer;
    d->UpdateWindowFramebuffer = PLAN9_UpdateWindowFramebuffer;
    d->DestroyWindowFramebuffer = PLAN9_DestroyWindowFramebuffer;
    d->SetWindowFramebufferVSync = PLAN9_SetWindowFramebufferVSync;
    d->GetWindowFramebufferVSync = PLAN9_GetWindowFramebufferVSync;
#ifdef SDL_VIDEO_OPENGL_EGL
    d->GL_LoadLibrary = PLAN9_GL_LoadLibrary;
    d->GL_UnloadLibrary = SDL_EGL_UnloadLibrary;
    d->GL_GetProcAddress = SDL_EGL_GetProcAddressInternal;
    d->GL_CreateContext = PLAN9_GL_CreateContext;
    d->GL_DestroyContext = SDL_EGL_DestroyContext;
    d->GL_MakeCurrent = PLAN9_GL_MakeCurrent;
    d->GL_SetSwapInterval = PLAN9_GL_SetSwapInterval;
    d->GL_GetSwapInterval = PLAN9_GL_GetSwapInterval;
    d->GL_SwapWindow = PLAN9_GL_SwapWindow;
#endif
    d->SetClipboardText = PLAN9_SetClipboardText;
    d->GetClipboardText = PLAN9_GetClipboardText;
    d->HasClipboardText = PLAN9_HasClipboardText;
    d->free = PLAN9_DeleteDevice;
    return d;
}

VideoBootStrap PLAN9_bootstrap = {
    "plan9", "p9wm window files",
    PLAN9_CreateDevice,
    NULL, // no ShowMessageBox implementation
    false
};

#endif // SDL_PLATFORM_LINUX
