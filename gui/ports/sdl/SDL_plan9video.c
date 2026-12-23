/*
 * SDL 3 video driver for p9wm windows, part of Plan9Linux. It uses only the
 * window's files ($WM, normally /wm; gui/p9wm/files.go describes them):
 *
 *	shm	pictures in shared memory, and the pace of the screen
 *	window	pictures as writes, when p9wm is on another machine
 *	mouse, kbd, cursor, label, wctl, outputs, snarf
 *
 * OpenGL draws off screen (EGL). The finished frame is copied, on the GPU,
 * to a buffer p9wm reads there too (shm's "dmabuf"); if p9wm can't, it is
 * read back into the shared memory. The window is the one the program was started in: there is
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
#include <sys/mman.h>
#include <unistd.h>

#ifndef F_ADD_SEALS
#define F_ADD_SEALS   1033
#define F_SEAL_SHRINK 2
#endif

/* What a read of shm gives. Ask for just that much: the kernel's 9P client
 * takes files that were written to for longer than they are, and after a
 * short read would wait for the rest. */
#define SHMREC 36

#define P9_SLOTS 3   // one on the screen, one about to be, one to draw in

struct SDL_WindowData
{
    int shm;         // its open file, or -1
    int memfd;
    Uint8 *pixels;   // x8r8g8b8, w * h
    int w, h;
    bool remote;     // p9wm can't see our memory: write whole frames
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

/* ---- input: two threads that read, and a queue ---- */

/*
 * A read of mouse or kbd can't be interrupted (the kernel's 9P client waits
 * for its answer), so the threads and their files last until the process
 * ends, and a later window or SDL_Init finds them running.
 */
typedef struct P9_Event
{
    char type; // 'm' 'r' mouse; 'k' 'K' 'c' keyboard; 'x' the window is gone
    int x, y, b;
    char keys[128];
} P9_Event;

#define MAXQ 1024

static struct
{
    SDL_Mutex *lock;
    SDL_Condition *cond;
    bool running;
    bool wake;
    int mouse, kbd;
    int warp; // mouse, opened again: a write waits for a read of the same open file
    P9_Event q[MAXQ];
    int head, n;
} in;

static void P9_Queue(const P9_Event *e)
{
    SDL_LockMutex(in.lock);
    if (in.n > 0 && e->type == 'm') {
        P9_Event *last = &in.q[(in.head + in.n - 1) % MAXQ];
        if (in.n >= MAXQ / 2 && last->type == 'm' && last->b == e->b) {
            in.n--; // nobody pumps events: keep the last of the moves
        }
    }
    if (in.n == MAXQ) {
        in.head = (in.head + 1) % MAXQ;
        in.n--;
    }
    in.q[(in.head + in.n++) % MAXQ] = *e;
    SDL_SignalCondition(in.cond);
    SDL_UnlockMutex(in.lock);
}

static bool P9_Dequeue(P9_Event *e)
{
    bool ok = false;
    SDL_LockMutex(in.lock);
    if (in.n > 0) {
        *e = in.q[in.head];
        in.head = (in.head + 1) % MAXQ;
        in.n--;
        ok = true;
    }
    SDL_UnlockMutex(in.lock);
    return ok;
}

static int SDLCALL P9_MouseThread(void *arg)
{
    char b[50];
    P9_Event e;

    SDL_zero(e);
    for (;;) {
        ssize_t n = read(in.mouse, b, 49);
        if (n < 0 && errno == EINTR) {
            continue;
        }
        if (n <= 0) {
            break;
        }
        b[n] = 0;
        if (n == 49 && SDL_sscanf(b + 1, "%d %d %d", &e.x, &e.y, &e.b) == 3) {
            e.type = b[0];
            P9_Queue(&e);
        }
    }
    e.type = 'x';
    P9_Queue(&e);
    return 0;
}

static int SDLCALL P9_KbdThread(void *arg)
{
    char b[1024];
    P9_Event e;

    SDL_zero(e);
    for (;;) {
        ssize_t n = read(in.kbd, b, sizeof(b) - 1);
        if (n < 0 && errno == EINTR) {
            continue;
        }
        if (n <= 0) {
            return 0; // the mouse thread tells
        }
        b[n] = 0;
        for (char *s = b; s < b + n; s += SDL_strlen(s) + 1) {
            if (*s) {
                e.type = *s;
                SDL_strlcpy(e.keys, s + 1, sizeof(e.keys));
                P9_Queue(&e);
            }
        }
    }
}

static bool P9_StartInput(void)
{
    if (in.running) {
        return true;
    }
    in.kbd = P9_Open("kbd", O_RDONLY); // one program at a time has it
    if (in.kbd < 0) {
        return false;
    }
    in.mouse = P9_Open("mouse", O_RDONLY);
    if (in.mouse < 0) {
        close(in.kbd);
        return false;
    }
    in.warp = P9_Open("mouse", O_WRONLY);
    in.lock = SDL_CreateMutex();
    in.cond = SDL_CreateCondition();
    // the threads outlive SDL_Quit: this library must not be unloaded
    Dl_info info;
    if (dladdr((void *)P9_StartInput, &info) && info.dli_fname) {
        dlopen(info.dli_fname, RTLD_NOW | RTLD_NODELETE | RTLD_NOLOAD);
    }
    SDL_Thread *m = SDL_CreateThread(P9_MouseThread, "p9mouse", NULL);
    SDL_Thread *k = SDL_CreateThread(P9_KbdThread, "p9kbd", NULL);
    if (!m || !k) {
        return false;
    }
    SDL_DetachThread(m);
    SDL_DetachThread(k);
    in.running = true;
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

static struct
{
    Uint32 down[32];
    int n;
    Uint32 last;  // the key that went down last, if it still is
    bool typed;   // and its first character came
} keys;

static void P9_Key(Uint32 r, bool down)
{
    SDL_SendKeyboardKey(0, SDL_DEFAULT_KEYBOARD_ID, (int)r, P9_Scancode(r), down);
}

static void P9_Kbd(const P9_Event *e)
{
    const char *s = e->keys;
    Uint32 now[32], r;
    int n = 0, i, j;

    if (e->type == 'c') {
        r = SDL_StepUTF8(&s, NULL);
        // a character with no new key before it: the held key repeats
        if (keys.last && keys.typed) {
            P9_Key(keys.last, true);
        }
        keys.typed = true;
        if (r >= ' ' && r != 0x7F && r != 0x80 && (r < 0xE000 || r > 0xF8FF) &&
            !(SDL_GetModState() & (SDL_KMOD_LCTRL | SDL_KMOD_LALT | SDL_KMOD_GUI))) {
            SDL_SendKeyboardText(e->keys);
        }
        return;
    }
    while (n < (int)SDL_arraysize(now) && (r = SDL_StepUTF8(&s, NULL)) != 0) {
        now[n++] = r;
    }
    for (i = 0; i < keys.n; i++) {
        for (j = 0; j < n && now[j] != keys.down[i]; j++) {
        }
        if (j == n) {
            if (keys.down[i] == keys.last) {
                keys.last = 0;
            }
            P9_Key(keys.down[i], false);
        }
    }
    for (j = 0; j < n; j++) {
        for (i = 0; i < keys.n && now[j] != keys.down[i]; i++) {
        }
        if (i == keys.n) {
            keys.last = now[j];
            keys.typed = false;
            P9_Key(now[j], true);
        }
    }
    SDL_memcpy(keys.down, now, sizeof(now));
    keys.n = n;
}

/* ---- the window ---- */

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
        P9_Put("label", window->title, SDL_strlen(window->title));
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

static void P9_FreePixels(SDL_WindowData *d)
{
    if (d->pixels) {
        munmap(d->pixels, (size_t)4 * d->w * d->h);
        close(d->memfd);
        d->pixels = NULL;
        d->memfd = -1;
    }
}

static bool P9_AllocPixels(SDL_WindowData *d, int w, int h)
{
    char b[128];
    size_t len = (size_t)4 * w * h;

    P9_FreePixels(d);
    d->memfd = memfd_create("SDL", MFD_CLOEXEC | MFD_ALLOW_SEALING);
    if (d->memfd < 0) {
        return SDL_SetError("memfd_create: %s", strerror(errno));
    }
    if (ftruncate(d->memfd, len) < 0 || fcntl(d->memfd, F_ADD_SEALS, F_SEAL_SHRINK) < 0 ||
        (d->pixels = mmap(NULL, len, PROT_READ | PROT_WRITE, MAP_SHARED, d->memfd, 0)) == MAP_FAILED) {
        d->pixels = NULL;
        close(d->memfd);
        d->memfd = -1;
        return SDL_SetError("shared memory: %s", strerror(errno));
    }
    d->w = w;
    d->h = h;
    SDL_snprintf(b, sizeof(b), "buf %d %d %d %d %d", (int)getpid(), d->memfd, w, h, 4 * w);
    d->remote = !P9_Write(d->shm, b, SDL_strlen(b));
    SDL_ClearError();
    return true;
}

// Send a show message; with vsync, wait until it is on the screen.
static bool P9_SendShow(SDL_WindowData *d, const char *m)
{
    char b[SHMREC];

    if (!P9_Write(d->shm, m, SDL_strlen(m))) {
        return false;
    }
    for (int i = 0; i < d->vsync; i++) {
        if (i > 0 && !P9_Write(d->shm, m, SDL_strlen(m))) {
            return false;
        }
        if (P9_ReadShm(d->shm, b) < 0) {
            return SDL_SetError("the window is gone");
        }
    }
    return true;
}

// Show a part of the pixels.
static bool P9_Show(SDL_WindowData *d, const SDL_Rect *r)
{
    char b[128];

    if (d->remote) {
        size_t n = (size_t)4 * d->w * r->h;
        char *m = SDL_malloc(60 + n);
        if (!m) {
            return false;
        }
        SDL_snprintf(m, 61, "%11s %11d %11d %11d %11d ", "x8r8g8b8", 0, r->y, d->w, r->y + r->h);
        SDL_memcpy(m + 60, d->pixels + (size_t)4 * d->w * r->y, n);
        bool ok = P9_Put("window", m, 60 + n);
        SDL_free(m);
        return ok;
    }
    SDL_snprintf(b, sizeof(b), "show %d %d %d %d", r->x, r->y, r->x + r->w, r->y + r->h);
    return P9_SendShow(d, b);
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
    *pitch = 4 * w;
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
    return P9_Show(d, &r);
}

static void PLAN9_DestroyWindowFramebuffer(SDL_VideoDevice *_this, SDL_Window *window)
{
    if (window->internal) {
        P9_FreePixels(window->internal);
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
    P9_FreePixels(d);
#ifdef SDL_VIDEO_OPENGL_EGL
    if (_this->egl_data) {
        P9_FreeSlots(_this, d);
    }
    if (d->surface != EGL_NO_SURFACE) {
        SDL_EGL_DestroySurface(_this, d->surface);
    }
    SDL_free(d->readback);
#endif
    if (d->shm >= 0) {
        close(d->shm);
    }
    SDL_free(d);
    window->internal = NULL;
}

// p9wm ends it when the shm file closes, so it can't outlive the program
static bool PLAN9_SuspendScreenSaver(SDL_VideoDevice *_this)
{
    SDL_Window *w = _this->windows;

    if (w && w->internal && w->internal->shm >= 0) {
        P9_Write(w->internal->shm, _this->suspend_screensaver ? "awake 1" : "awake 0", 7);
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
    if (!P9_StartInput()) {
        return false;
    }
    SDL_WindowData *d = SDL_calloc(1, sizeof(*d));
    if (!d) {
        return false;
    }
    d->memfd = -1;
#ifdef SDL_VIDEO_OPENGL_EGL
    d->surface = EGL_NO_SURFACE;
#endif
    window->internal = d;
    d->shm = P9_Open("shm", O_RDWR);
    if (d->shm < 0) {
        PLAN9_DestroyWindow(_this, window);
        return false;
    }
    // A program that adapts gets the size the window has. One that doesn't
    // asks for its own; what a policy makes of that comes as a resize.
    if (!(window->flags & (SDL_WINDOW_RESIZABLE | SDL_WINDOW_FULLSCREEN))) {
        P9_AskSize(window, window->w, window->h);
    }
    if (!P9_Size(&w, &h)) {
        PLAN9_DestroyWindow(_this, window);
        return false;
    }
    if (_this->suspend_screensaver) { // SDL asked before there was a window
        P9_Write(d->shm, "awake 1", 7);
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
        SDL_memcpy(d->pixels + line * y, d->readback + line * (d->sh - 1 - y), line);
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
        char m[512];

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
            int k = SDL_snprintf(m, sizeof(m), "dmabuf %d %d %d %d %u %" SDL_PRIu64 " %d", i, (int)getpid(), d->sw, d->sh,
                                 (unsigned)fourcc, mod[0], n);
            for (int j = 0; j < n; j++) {
                k += SDL_snprintf(m + k, sizeof(m) - k, " %d %d %d", fd[j], (int)off[j], (int)stride[j]);
            }
            ok = P9_Write(d->shm, m, SDL_strlen(m)); // p9wm has its own descriptors now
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
    char m[32];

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
    SDL_snprintf(m, sizeof(m), "show %d", d->slot);
    if (!P9_SendShow(d, m)) {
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
        if (!d->pixels || d->w != d->sw || d->h != d->sh) {
            if (!P9_AllocPixels(d, d->sw, d->sh)) {
                return false;
            }
        }
        if (!P9_ReadBack(_this, d)) {
            return false;
        }
        SDL_Rect all = { 0, 0, d->w, d->h };
        if (!P9_Show(d, &all)) {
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
    char b[64];
    SDL_snprintf(b, sizeof(b), "m %d %d", x, y);
    return P9_Write(in.warp, b, SDL_strlen(b));
}

// Relative mode: count how far the pointer goes, and put it back in the
// middle before it reaches an edge. The move we make ourselves comes back as
// a record of its own, in order, and counts for nothing.
static void P9_Relative(SDL_Window *window, const P9_Event *e)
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

static void P9_Mouse(SDL_Window *window, const P9_Event *e)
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
    const int changed = e->b ^ d->buttons;
    d->buttons = e->b;
    for (int i = 0; i < (int)SDL_arraysize(buttons); i++) {
        if (changed & buttons[i].bit) {
            SDL_SendMouseButton(0, window, SDL_DEFAULT_MOUSE_ID, buttons[i].button, (e->b & buttons[i].bit) != 0);
        }
    }
    if (changed & e->b & 8) {
        SDL_SendMouseWheel(0, window, SDL_DEFAULT_MOUSE_ID, 0, 1, SDL_MOUSEWHEEL_NORMAL);
    }
    if (changed & e->b & 16) {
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
    if (!in.running) { // no window yet
        return true;
    }
    if (!c) {
        return P9_Put("cursor", none, sizeof(none));
    }
    if (!c->internal) {
        return P9_Put("cursor", "arrow", 5);
    }
    return P9_Put("cursor", c->internal->bits, sizeof(c->internal->bits));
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
    P9_Event e;
    SDL_Window *window = _this->windows;

    if (!in.running) {
        return;
    }
    while (window && !window->internal) {
        window = window->next;
    }
    while (P9_Dequeue(&e)) {
        if (!window) {
            continue;
        }
        switch (e.type) {
        case 'r':
            P9_SendSize(window);
            SDL_FALLTHROUGH;
        case 'm':
            P9_Mouse(window, &e);
            break;
        case 'x':
            SDL_SendWindowEvent(window, SDL_EVENT_WINDOW_CLOSE_REQUESTED, 0, 0);
            break;
        default:
            P9_Kbd(&e);
        }
    }
}

static int PLAN9_WaitEventTimeout(SDL_VideoDevice *_this, Sint64 timeoutNS)
{
    int got;

    if (!in.running) {
        return -1; // SDL polls
    }
    SDL_LockMutex(in.lock);
    if (in.n == 0 && !in.wake) {
        SDL_WaitConditionTimeout(in.cond, in.lock, timeoutNS < 0 ? -1 : (Sint32)SDL_min((timeoutNS + 999999) / 1000000, SDL_MAX_SINT32));
    }
    got = in.n > 0 || in.wake;
    in.wake = false;
    SDL_UnlockMutex(in.lock);
    return got; // SDL pumps
}

static void PLAN9_SendWakeupEvent(SDL_VideoDevice *_this, SDL_Window *window)
{
    SDL_LockMutex(in.lock);
    in.wake = true;
    SDL_SignalCondition(in.cond);
    SDL_UnlockMutex(in.lock);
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
