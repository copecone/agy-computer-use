#define _GNU_SOURCE
#include <errno.h>
#include <pthread.h>
#include <stdbool.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>
#include <unistd.h>

#include <pipewire/pipewire.h>
#include <spa/param/video/format-utils.h>
#include <spa/debug/types.h>

typedef struct {
    struct pw_thread_loop *loop;
    struct pw_context *context;
    struct pw_core *core;
    struct pw_stream *stream;
    struct spa_hook stream_listener;
    struct spa_video_info_raw format;
    bool format_ready;

    pthread_mutex_t mu;
    pthread_cond_t cond;
    uint8_t *rgba;
    size_t rgba_cap;
    int width;
    int height;
    int64_t timestamp_ms;
    bool has_frame;
    bool stopped;
} PwCapture;

static int64_t now_ms(void) {
    struct timespec ts;
    clock_gettime(CLOCK_REALTIME, &ts);
    return (int64_t)ts.tv_sec * 1000 + ts.tv_nsec / 1000000;
}

static void on_param_changed(void *userdata, uint32_t id, const struct spa_pod *param) {
    PwCapture *cap = (PwCapture *)userdata;
    if (param == NULL || id != SPA_PARAM_Format) {
        return;
    }
    if (spa_format_video_raw_parse(param, &cap->format) < 0) {
        return;
    }
    cap->format_ready = true;
}

static void on_process(void *userdata) {
    PwCapture *cap = (PwCapture *)userdata;
    struct pw_buffer *b = pw_stream_dequeue_buffer(cap->stream);
    if (!b) {
        return;
    }
    if (!cap->format_ready) {
        pw_stream_queue_buffer(cap->stream, b);
        return;
    }

    struct spa_buffer *buf = b->buffer;
    if (buf->n_datas < 1 || buf->datas[0].data == NULL) {
        pw_stream_queue_buffer(cap->stream, b);
        return;
    }

    int w = (int)cap->format.size.width;
    int h = (int)cap->format.size.height;
    if (w <= 0 || h <= 0) {
        pw_stream_queue_buffer(cap->stream, b);
        return;
    }

    const uint8_t *src = (const uint8_t *)buf->datas[0].data;
    uint32_t offset = buf->datas[0].chunk ? buf->datas[0].chunk->offset : 0;
    int src_stride = (buf->datas[0].chunk && buf->datas[0].chunk->stride > 0)
        ? (int)buf->datas[0].chunk->stride
        : w * 4;
    size_t max_size = buf->datas[0].maxsize;
    if (offset + (size_t)src_stride * (size_t)h > max_size) {
        pw_stream_queue_buffer(cap->stream, b);
        return;
    }
    src += offset;

    size_t need = (size_t)w * (size_t)h * 4;
    pthread_mutex_lock(&cap->mu);
    if (cap->rgba_cap < need) {
        uint8_t *nb = (uint8_t *)realloc(cap->rgba, need);
        if (!nb) {
            pthread_mutex_unlock(&cap->mu);
            pw_stream_queue_buffer(cap->stream, b);
            return;
        }
        cap->rgba = nb;
        cap->rgba_cap = need;
    }

    bool swap_rb = (cap->format.format == SPA_VIDEO_FORMAT_BGRA ||
                    cap->format.format == SPA_VIDEO_FORMAT_BGRx);
    bool force_opaque = (cap->format.format == SPA_VIDEO_FORMAT_BGRx ||
                         cap->format.format == SPA_VIDEO_FORMAT_RGBx);

    for (int y = 0; y < h; y++) {
        const uint8_t *srow = src + (size_t)y * (size_t)src_stride;
        uint8_t *drow = cap->rgba + (size_t)y * (size_t)(w * 4);
        if (!swap_rb && !force_opaque) {
            memcpy(drow, srow, (size_t)w * 4);
        } else if (swap_rb) {
            for (int x = 0; x < w; x++) {
                drow[x * 4 + 0] = srow[x * 4 + 2];
                drow[x * 4 + 1] = srow[x * 4 + 1];
                drow[x * 4 + 2] = srow[x * 4 + 0];
                drow[x * 4 + 3] = force_opaque ? 255 : srow[x * 4 + 3];
            }
        } else {
            for (int x = 0; x < w; x++) {
                drow[x * 4 + 0] = srow[x * 4 + 0];
                drow[x * 4 + 1] = srow[x * 4 + 1];
                drow[x * 4 + 2] = srow[x * 4 + 2];
                drow[x * 4 + 3] = 255;
            }
        }
    }

    cap->width = w;
    cap->height = h;
    cap->timestamp_ms = now_ms();
    cap->has_frame = true;
    pthread_cond_broadcast(&cap->cond);
    pthread_mutex_unlock(&cap->mu);

    pw_stream_queue_buffer(cap->stream, b);
}

static const struct pw_stream_events stream_events = {
    PW_VERSION_STREAM_EVENTS,
    .param_changed = on_param_changed,
    .process = on_process,
};

PwCapture *pw_cap_start(int pw_fd, uint32_t node_id) {
    pw_init(NULL, NULL);

    PwCapture *cap = (PwCapture *)calloc(1, sizeof(PwCapture));
    if (!cap) {
        return NULL;
    }
    pthread_mutex_init(&cap->mu, NULL);
    pthread_cond_init(&cap->cond, NULL);

    cap->loop = pw_thread_loop_new("agy-pw-cap", NULL);
    if (!cap->loop) {
        goto fail;
    }
    cap->context = pw_context_new(pw_thread_loop_get_loop(cap->loop), NULL, 0);
    if (!cap->context) {
        goto fail;
    }

    pw_thread_loop_lock(cap->loop);
    if (pw_thread_loop_start(cap->loop) < 0) {
        pw_thread_loop_unlock(cap->loop);
        goto fail;
    }

    int dup_fd = dup(pw_fd);
    if (dup_fd < 0) {
        pw_thread_loop_unlock(cap->loop);
        goto fail;
    }
    cap->core = pw_context_connect_fd(cap->context, dup_fd, NULL, 0);
    if (!cap->core) {
        close(dup_fd);
        pw_thread_loop_unlock(cap->loop);
        goto fail;
    }

    struct pw_properties *props = pw_properties_new(
        PW_KEY_MEDIA_TYPE, "Video",
        PW_KEY_MEDIA_CATEGORY, "Capture",
        PW_KEY_MEDIA_ROLE, "Screen",
        NULL);
    cap->stream = pw_stream_new(cap->core, "agy-computer-use", props);
    if (!cap->stream) {
        pw_thread_loop_unlock(cap->loop);
        goto fail;
    }

    pw_stream_add_listener(cap->stream, &cap->stream_listener, &stream_events, cap);

    uint8_t buffer[1024];
    struct spa_pod_builder b = SPA_POD_BUILDER_INIT(buffer, sizeof(buffer));
    struct spa_rectangle def_size = SPA_RECTANGLE(1920, 1080);
    struct spa_rectangle min_size = SPA_RECTANGLE(1, 1);
    struct spa_rectangle max_size = SPA_RECTANGLE(8192, 8192);
    struct spa_fraction def_fps = SPA_FRACTION(30, 1);
    struct spa_fraction min_fps = SPA_FRACTION(0, 1);
    struct spa_fraction max_fps = SPA_FRACTION(60, 1);

    const struct spa_pod *params[1];
    params[0] = spa_pod_builder_add_object(
        &b,
        SPA_TYPE_OBJECT_Format, SPA_PARAM_EnumFormat,
        SPA_FORMAT_mediaType, SPA_POD_Id(SPA_MEDIA_TYPE_video),
        SPA_FORMAT_mediaSubtype, SPA_POD_Id(SPA_MEDIA_SUBTYPE_raw),
        SPA_FORMAT_VIDEO_format, SPA_POD_CHOICE_ENUM_Id(
            5,
            SPA_VIDEO_FORMAT_BGRx,
            SPA_VIDEO_FORMAT_BGRA,
            SPA_VIDEO_FORMAT_RGBA,
            SPA_VIDEO_FORMAT_RGBx,
            SPA_VIDEO_FORMAT_BGRx),
        SPA_FORMAT_VIDEO_size, SPA_POD_CHOICE_RANGE_Rectangle(&def_size, &min_size, &max_size),
        SPA_FORMAT_VIDEO_framerate, SPA_POD_CHOICE_RANGE_Fraction(&def_fps, &min_fps, &max_fps));

    if (pw_stream_connect(
            cap->stream,
            PW_DIRECTION_INPUT,
            node_id,
            PW_STREAM_FLAG_AUTOCONNECT | PW_STREAM_FLAG_MAP_BUFFERS,
            params,
            1) < 0) {
        pw_thread_loop_unlock(cap->loop);
        goto fail;
    }

    pw_thread_loop_unlock(cap->loop);
    return cap;

fail:
    if (cap->loop) {
        pw_thread_loop_stop(cap->loop);
    }
    if (cap->stream) {
        pw_stream_destroy(cap->stream);
    }
    if (cap->core) {
        pw_core_disconnect(cap->core);
    }
    if (cap->context) {
        pw_context_destroy(cap->context);
    }
    if (cap->loop) {
        pw_thread_loop_destroy(cap->loop);
    }
    pthread_mutex_destroy(&cap->mu);
    pthread_cond_destroy(&cap->cond);
    free(cap->rgba);
    free(cap);
    return NULL;
}

int pw_cap_latest_frame(
    PwCapture *cap,
    int timeout_ms,
    uint8_t **out_data,
    size_t *out_len,
    int *out_width,
    int *out_height,
    int64_t *out_timestamp_ms) {
    if (!cap) {
        return -1;
    }
    pthread_mutex_lock(&cap->mu);
    if (!cap->has_frame && !cap->stopped && timeout_ms > 0) {
        struct timespec ts;
        clock_gettime(CLOCK_REALTIME, &ts);
        ts.tv_sec += timeout_ms / 1000;
        ts.tv_nsec += (long)(timeout_ms % 1000) * 1000000L;
        if (ts.tv_nsec >= 1000000000L) {
            ts.tv_sec += 1;
            ts.tv_nsec -= 1000000000L;
        }
        while (!cap->has_frame && !cap->stopped) {
            if (pthread_cond_timedwait(&cap->cond, &cap->mu, &ts) == ETIMEDOUT) {
                break;
            }
        }
    }
    if (!cap->has_frame || cap->width <= 0 || cap->height <= 0) {
        pthread_mutex_unlock(&cap->mu);
        return -2;
    }
    size_t len = (size_t)cap->width * (size_t)cap->height * 4;
    uint8_t *copy = (uint8_t *)malloc(len);
    if (!copy) {
        pthread_mutex_unlock(&cap->mu);
        return -3;
    }
    memcpy(copy, cap->rgba, len);
    *out_data = copy;
    *out_len = len;
    *out_width = cap->width;
    *out_height = cap->height;
    *out_timestamp_ms = cap->timestamp_ms;
    pthread_mutex_unlock(&cap->mu);
    return 0;
}

void pw_cap_free_buffer(uint8_t *buf) {
    free(buf);
}

void pw_cap_stop(PwCapture *cap) {
    if (!cap) {
        return;
    }
    pthread_mutex_lock(&cap->mu);
    cap->stopped = true;
    pthread_cond_broadcast(&cap->cond);
    pthread_mutex_unlock(&cap->mu);

    if (cap->loop) {
        pw_thread_loop_lock(cap->loop);
        if (cap->stream) {
            pw_stream_disconnect(cap->stream);
            pw_stream_destroy(cap->stream);
            cap->stream = NULL;
        }
        if (cap->core) {
            pw_core_disconnect(cap->core);
            cap->core = NULL;
        }
        pw_thread_loop_unlock(cap->loop);
        pw_thread_loop_stop(cap->loop);
    }
    if (cap->context) {
        pw_context_destroy(cap->context);
    }
    if (cap->loop) {
        pw_thread_loop_destroy(cap->loop);
    }
    pthread_mutex_destroy(&cap->mu);
    pthread_cond_destroy(&cap->cond);
    free(cap->rgba);
    free(cap);
}
