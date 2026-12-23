/*
 * mpv in a p9wm window: --vo=p9. Frames are scaled in software into the
 * window's shared memory; input is the window's mouse and kbd files.
 * Part of Plan9Linux; doc/PORTING.org. MIT licence.
 */
#include <errno.h>
#include <fcntl.h>
#include <poll.h>
#include <string.h>
#include <unistd.h>

#include "common/msg.h"
#include "input/input.h"
#include "input/keycodes.h"
#include "options/m_config.h"
#include "options/options.h"
#include "osdep/timer.h"
#include "sub/osd.h"
#include "video/mp_image.h"
#include "video/sws_utils.h"
#include "vo.h"

#include "p9win.h"

struct priv {
    P9win *win;
    int wakeup[2];
    struct m_config_cache *cache;
    struct mp_vo_opts *opts;
    struct mp_sws_context *sws;
    struct mp_image_params params;  // the whole window; sws changes its own
    struct mp_rect src, dst;
    struct mp_osd_res osd;
    int buttons;
    int held;               // the special or modified key that is down, to repeat
    bool focused;
    bool gone;              // the window: its pipe would end every poll
    bool arrow_hidden;
};

static const struct { uint32_t rune; int key; } specials[] = {
    {P9Kup, MP_KEY_UP}, {P9Kdown, MP_KEY_DOWN}, {P9Kleft, MP_KEY_LEFT},
    {P9Kright, MP_KEY_RIGHT}, {P9Khome, MP_KEY_HOME}, {P9Kend, MP_KEY_END},
    {P9Kpgup, MP_KEY_PGUP}, {P9Kpgdown, MP_KEY_PGDWN}, {P9Kins, MP_KEY_INSERT},
    {P9Kdel, MP_KEY_DELETE}, {P9Kbs, MP_KEY_BACKSPACE}, {P9Kesc, MP_KEY_ESC},
    {P9Kprint, MP_KEY_PRINT}, {'\n', MP_KEY_ENTER}, {'\r', MP_KEY_ENTER},
    {'\t', MP_KEY_TAB},
};

static int special(uint32_t r)
{
    if (r >= P9KF1 && r < P9KF1 + 12)
        return MP_KEY_F + 1 + (r - P9KF1);
    for (int i = 0; i < MP_ARRAY_SIZE(specials); i++) {
        if (specials[i].rune == r)
            return specials[i].key;
    }
    return 0;
}

static int modifiers(int m)
{
    return (m & P9shift ? MP_KEY_MODIFIER_SHIFT : 0) |
           (m & P9ctrl ? MP_KEY_MODIFIER_CTRL : 0) |
           (m & P9alt ? MP_KEY_MODIFIER_ALT : 0) |
           (m & P9super ? MP_KEY_MODIFIER_META : 0);
}

// Characters come as P9text, whatever keys made them. Keys that make none,
// and keys with ctrl, alt or super, come as P9key.
static void key(struct vo *vo, const P9event *e)
{
    struct priv *p = vo->priv;
    if (!e->down) {
        p->held = 0;
        return;
    }
    int k = special(e->rune);
    int mods = modifiers(e->mods);
    if (!k && (e->mods & (P9ctrl | P9alt | P9super)) && e->rune >= ' ' &&
        (e->rune < 0xE000 || e->rune > 0xF8FF))
        k = e->rune;
    p->held = k ? k | mods : 0;
    if (k)
        mp_input_put_key(vo->input_ctx, p->held);
}

static void text(struct vo *vo, const P9event *e)
{
    struct priv *p = vo->priv;
    if (p->held) {
        if (e->repeat)
            mp_input_put_key(vo->input_ctx, p->held);
    } else if (special(e->rune)) {      // typed by a program, not a key
        mp_input_put_key(vo->input_ctx, special(e->rune));
    } else if (e->rune >= ' ') {
        mp_input_put_key(vo->input_ctx, e->rune);
    }
}

static void mouse(struct vo *vo, const P9event *e)
{
    static const struct { int bit, key; } b[] = {
        {P9left, MP_MBTN_LEFT}, {P9middle, MP_MBTN_MID}, {P9right, MP_MBTN_RIGHT},
    };
    struct priv *p = vo->priv;
    int changed = e->buttons ^ p->buttons;
    p->buttons = e->buttons;
    mp_input_set_mouse_pos(vo->input_ctx, e->x, e->y, false);
    for (int i = 0; i < MP_ARRAY_SIZE(b); i++) {
        if (changed & b[i].bit)
            mp_input_put_key(vo->input_ctx, b[i].key |
                (e->buttons & b[i].bit ? MP_KEY_STATE_DOWN : MP_KEY_STATE_UP));
    }
    if (e->buttons & P9up)
        mp_input_put_wheel(vo->input_ctx, MP_WHEEL_UP, 1);
    if (e->buttons & P9down)
        mp_input_put_wheel(vo->input_ctx, MP_WHEEL_DOWN, 1);
}

static int resize(struct vo *vo)
{
    struct priv *p = vo->priv;
    int w, h;

    if (p9win_size(p->win, &w, &h) < 0)
        return -1;
    vo->dwidth = w;
    vo->dheight = h;
    vo->want_redraw = true;
    if (!p->sws->src.imgfmt)
        return 0;                       // no video yet
    vo_get_src_dst_rects(vo, &p->src, &p->dst, &p->osd);
    p->params = (struct mp_image_params) {
        .imgfmt = IMGFMT_BGR0, .w = w, .h = h, .p_w = 1, .p_h = 1,
    };
    mp_image_params_guess_csp(&p->params);
    p->sws->dst = p->params;
    mp_mutex_lock(&vo->params_mutex);
    vo->target_params = &p->params;
    mp_mutex_unlock(&vo->params_mutex);
    return mp_sws_reinit(p->sws);
}

static void check_events(struct vo *vo)
{
    struct priv *p = vo->priv;
    P9event e;

    while (p9win_event(p->win, &e)) {
        switch (e.type) {
        case P9mouse:
            mouse(vo, &e);
            break;
        case P9key:
            key(vo, &e);
            break;
        case P9text:
            text(vo, &e);
            break;
        case P9resize:
            resize(vo);
            vo_event(vo, VO_EVENT_RESIZE | VO_EVENT_EXPOSE);
            break;
        case P9focus:
            p->focused = e.down;
            vo_event(vo, VO_EVENT_FOCUS);
            break;
        case P9gone:
            p->gone = true;
            mp_input_put_key(vo->input_ctx, MP_KEY_CLOSE_WIN);
            break;
        }
    }
}

static void uninit(struct vo *vo)
{
    struct priv *p = vo->priv;

    mp_mutex_lock(&vo->params_mutex);
    vo->target_params = NULL;
    mp_mutex_unlock(&vo->params_mutex);
    p9win_close(p->win);
    for (int i = 0; i < 2; i++) {
        if (p->wakeup[i] >= 0)
            close(p->wakeup[i]);
    }
}

static int preinit(struct vo *vo)
{
    struct priv *p = vo->priv;

    p->wakeup[0] = p->wakeup[1] = -1;
    if (!p9win_here()) {
        MP_VERBOSE(vo, "not in a p9wm window\n");
        return -1;
    }
    if (pipe2(p->wakeup, O_CLOEXEC | O_NONBLOCK) < 0)
        goto err;
    p->win = p9win_open(0);
    if (!p->win) {
        MP_ERR(vo, "the window's files: %s\n", mp_strerror(errno));
        goto err;
    }
    p->cache = m_config_cache_alloc(vo, vo->global, &vo_sub_opts);
    p->opts = p->cache->opts;
    p->sws = mp_sws_alloc(vo);
    p->sws->log = vo->log;
    mp_sws_enable_cmdline_opts(p->sws, vo->global);
    return 0;
err:
    uninit(vo);
    return -1;
}

static int query_format(struct vo *vo, int format)
{
    struct priv *p = vo->priv;
    return mp_sws_supports_formats(p->sws, IMGFMT_BGR0, format) ? 1 : 0;
}

static int reconfig(struct vo *vo, struct mp_image_params *params)
{
    struct priv *p = vo->priv;

    // the window keeps its size: how big it is, is the window system's affair
    p->sws->src = *params;
    p9win_full(p->win, p->opts->fullscreen);
    return resize(vo) < 0 ? -1 : 0;
}

static int control(struct vo *vo, uint32_t request, void *data)
{
    struct priv *p = vo->priv;

    switch (request) {
    case VOCTRL_CHECK_EVENTS:
        check_events(vo);
        return VO_TRUE;
    case VOCTRL_SET_PANSCAN:
        resize(vo);
        return VO_TRUE;
    case VOCTRL_VO_OPTS_CHANGED: {
        void *opt;
        while (m_config_cache_get_next_changed(p->cache, &opt)) {
            if (opt == &p->opts->fullscreen)
                p9win_full(p->win, p->opts->fullscreen); // a P9resize follows
        }
        return VO_TRUE;
    }
    case VOCTRL_UPDATE_WINDOW_TITLE:
        p9win_title(p->win, data);
        return VO_TRUE;
    case VOCTRL_SET_CURSOR_VISIBILITY: {
        bool show = *(bool *)data;
        if (show == p->arrow_hidden) {
            if (show)
                p9win_arrow(p->win);
            else
                p9win_cursor(p->win, NULL, 0, 0, 0, 0);
            p->arrow_hidden = !show;
        }
        return VO_TRUE;
    }
    case VOCTRL_KILL_SCREENSAVER:
        p9win_awake(p->win, 1);
        return VO_TRUE;
    case VOCTRL_RESTORE_SCREENSAVER:
        p9win_awake(p->win, 0);
        return VO_TRUE;
    case VOCTRL_GET_FOCUSED:
        *(bool *)data = p->focused;
        return VO_TRUE;
    case VOCTRL_GET_UNFS_WINDOW_SIZE:
        ((int *)data)[0] = vo->dwidth;
        ((int *)data)[1] = vo->dheight;
        return VO_TRUE;
    case VOCTRL_SET_UNFS_WINDOW_SIZE:
        p9win_ask(p->win, ((int *)data)[0], ((int *)data)[1]);
        return VO_TRUE;
    }
    return VO_NOTIMPL;
}

static bool draw_frame(struct vo *vo, struct vo_frame *frame)
{
    struct priv *p = vo->priv;
    struct mp_image all = {0}, part;
    int stride;
    uint32_t *pix = p9win_pixels(p->win, vo->dwidth, vo->dheight, &stride);

    if (!pix)
        return false;
    mp_image_set_params(&all, &p->params);
    all.planes[0] = (uint8_t *)pix;
    all.stride[0] = stride;

    if (!frame->current) {
        mp_image_clear(&all, 0, 0, all.w, all.h);
        osd_draw_on_image(vo->osd, p->osd, 0, 0, &all);
        return true;
    }

    struct mp_image *img = frame->current;
    struct mp_rect s = p->src, d = p->dst;
    s.x0 = MP_ALIGN_DOWN(s.x0, img->fmt.align_x);   // whole chroma samples
    s.y0 = MP_ALIGN_DOWN(s.y0, img->fmt.align_y);
    mp_image_crop_rc(img, s);
    part = all;
    mp_image_crop_rc(&part, d);
    mp_sws_scale(p->sws, &part, img);
    // black around it
    mp_image_clear(&all, 0, 0, all.w, d.y0);
    mp_image_clear(&all, 0, d.y1, all.w, all.h);
    mp_image_clear(&all, 0, d.y0, d.x0, d.y1);
    mp_image_clear(&all, d.x1, d.y0, all.w, d.y1);
    osd_draw_on_image(vo->osd, p->osd, img->pts, 0, &all);
    return true;
}

static void flip_page(struct vo *vo)
{
    struct priv *p = vo->priv;

    if (p9win_show(p->win, 0, 0, vo->dwidth, vo->dheight) == 0)
        p9win_vsync(p->win);
}

static void wakeup(struct vo *vo)
{
    struct priv *p = vo->priv;
    (void)!write(p->wakeup[1], "", 1);
}

static void wait_events(struct vo *vo, int64_t until_time_ns)
{
    struct priv *p = vo->priv;
    struct pollfd f[2] = {
        {.fd = p->gone ? -1 : p9win_fd(p->win), .events = POLLIN},
        {.fd = p->wakeup[0], .events = POLLIN},
    };
    int64_t ns = MPCLAMP(until_time_ns - mp_time_ns(), 0, MP_TIME_S_TO_NS(10));
    char b[64];

    poll(f, 2, (ns + 999999) / 1000000);
    while (read(p->wakeup[0], b, sizeof(b)) > 0) {
    }
    check_events(vo);
}

const struct vo_driver video_out_p9 = {
    .description = "p9wm window files (software scaling)",
    .name = "p9",
    .preinit = preinit,
    .query_format = query_format,
    .reconfig = reconfig,
    .control = control,
    .draw_frame = draw_frame,
    .flip_page = flip_page,
    .wakeup = wakeup,
    .wait_events = wait_events,
    .uninit = uninit,
    .priv_size = sizeof(struct priv),
};
