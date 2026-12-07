#include "rvm.h"

#include <stdlib.h>
#include <string.h>
#include <time.h>
#include <fcntl.h>
#include <unistd.h>

static int pcm_decode(const uint8_t *in, size_t in_len, uint8_t *out,
                      size_t out_cap);
static int adpcm_decode(const uint8_t *in, size_t in_len, uint8_t *out,
                        size_t out_cap);
static int muza_decode(const uint8_t *in, size_t in_len, uint8_t *out,
                       size_t out_cap);
int audio_ref_load(const uint8_t *in, size_t len, uint8_t *out,
                            size_t cap);

static struct audio_codec g_codecs[] = {
    { .name = "PCMA",  .decode = pcm_decode },
    { .name = "ADPCM", .decode = adpcm_decode },
    { .name = "MUZA",  .decode = muza_decode },
    { .name = "REF",   .decode = audio_ref_load },
};

static void put_u16le(uint8_t *p, uint16_t v) { p[0] = v & 0xff; p[1] = v >> 8; }
static void put_u32le(uint8_t *p, uint32_t v) {
    p[0] = v & 0xff; p[1] = (v >> 8) & 0xff;
    p[2] = (v >> 16) & 0xff; p[3] = (v >> 24) & 0xff;
}
static uint16_t get_u16le(const uint8_t *p) {
    return (uint16_t)(p[0] | ((uint16_t)p[1] << 8));
}
static uint32_t get_u32le(const uint8_t *p) {
    return (uint32_t)p[0] | ((uint32_t)p[1] << 8) |
           ((uint32_t)p[2] << 16) | ((uint32_t)p[3] << 24);
}

int rvm_build(uint8_t **out, size_t *out_len, const char *title,
              uint8_t title_len, const uint8_t *audio, size_t audio_len,
              const char *caller) {
    if (!out || !out_len || (!title && title_len) || (!audio && audio_len))
        return -1;
    if (audio_len > 0xffff)
        return -1;

    size_t index_off = RVM_MAGIC_LEN + 4 + 4;
    size_t index_size = 4 + 1 + RVM_CALLER_LEN + 4 + 4;
    size_t msg_off = index_off + index_size;
    size_t total = msg_off + title_len + 2 + audio_len;

    uint8_t *buf = calloc(1, total);
    if (!buf)
        return -1;

    memcpy(buf, RVM_MAGIC, RVM_MAGIC_LEN);
    put_u32le(buf + 4, 1);
    put_u32le(buf + 8, (uint32_t)index_off);

    uint8_t *idx = buf + index_off;
    put_u32le(idx, (uint32_t)msg_off);
    idx[4] = title_len;
    if (caller) {
        size_t n = strlen(caller);
        if (n > RVM_CALLER_LEN)
            n = RVM_CALLER_LEN;
        memcpy(idx + 5, caller, n);
    }
    put_u32le(idx + 5 + RVM_CALLER_LEN, (uint32_t)time(NULL));
    put_u32le(idx + 5 + RVM_CALLER_LEN + 4,
              (uint32_t)(title_len + 2 + audio_len));

    uint8_t *msg = buf + msg_off;
    memcpy(msg, title, title_len);
    put_u16le(msg + title_len, (uint16_t)audio_len);
    memcpy(msg + title_len + 2, audio, audio_len);

    *out = buf;
    *out_len = total;
    return 0;
}

int rvm_parse(const uint8_t *buf, size_t len, struct rvm_file *out) {
    if (!buf || !out || len < RVM_MAGIC_LEN + 8)
        return -1;
    if (memcmp(buf, RVM_MAGIC, RVM_MAGIC_LEN) != 0)
        return -1;

    uint32_t count = get_u32le(buf + 4);
    uint32_t index_off = get_u32le(buf + 8);
    if (count == 0 || count > RVM_MAX_MSGS)
        return -1;
    if (index_off < RVM_MAGIC_LEN + 8 || (size_t)index_off + 29ULL * count > len)
        return -1;

    struct rvm_file f = {0};
    f.bytes = malloc(len);
    f.msgs = calloc(count, sizeof(struct rvm_msg));
    if (!f.bytes || !f.msgs)
        goto bad;
    memcpy(f.bytes, buf, len);
    f.size = len;

    for (uint32_t i = 0; i < count; i++) {
        const uint8_t *idx = buf + index_off + 29ULL * i;
        uint32_t off = get_u32le(idx);
        uint8_t title_len = idx[4];
        uint32_t size = get_u32le(idx + 25);
        if ((size_t)off + size > len || size < 2)
            goto bad;
        if ((size_t)off + title_len + 2ULL > len)
            goto bad;

        const uint8_t *p = buf + off;
        struct rvm_msg *m = &f.msgs[i];
        m->codec = &g_codecs[i % 3];
        memcpy(m->caller, idx + 5, RVM_CALLER_LEN);
        m->ts = get_u32le(idx + 21);

        memcpy(m->title, p, title_len);
        m->title_len = title_len;
        p += title_len;

        uint16_t chunk = get_u16le(p);
        p += 2;
        if ((size_t)(p - buf) + chunk > len)
            goto bad;
        m->audio = malloc(chunk ? chunk : 1);
        if (!m->audio)
            goto bad;
        memcpy(m->audio, p, chunk);
        m->audio_len = chunk;
    }

    f.msg_count = count;
    *out = f;
    return 0;

bad:
    for (uint32_t i = 0; i < count; i++) {
        if (f.msgs)
            free(f.msgs[i].audio);
    }
    free(f.msgs);
    free(f.bytes);
    return -1;
}

int rvm_peek(const uint8_t *buf, size_t len, uint8_t *title_len,
             char title[RVM_TITLE_MAX], uint32_t *size) {
    if (len < RVM_MAGIC_LEN + 8 || memcmp(buf, RVM_MAGIC, RVM_MAGIC_LEN) != 0)
        return -1;
    uint32_t count = get_u32le(buf + 4);
    uint32_t index_off = get_u32le(buf + 8);
    if (count == 0 || count > RVM_MAX_MSGS)
        return -1;
    if (index_off < RVM_MAGIC_LEN + 8 ||
        (size_t)index_off + 29ULL * count > len)
        return -1;
    const uint8_t *idx = buf + index_off;
    uint32_t off = get_u32le(idx);
    uint8_t tl = idx[4];
    uint32_t sz = get_u32le(idx + 25);
    if ((size_t)off + sz > len || (size_t)off + 1ULL + tl > len)
        return -1;
    *title_len = tl;
    memset(title, 0, RVM_TITLE_MAX);
    memcpy(title, buf + off, tl);
    *size = sz;
    return 0;
}

void rvm_free(struct rvm_file *f) {
    if (!f)
        return;
    for (size_t i = 0; i < f->msg_count; i++)
        free(f->msgs[i].audio);
    free(f->msgs);
    free(f->bytes);
    memset(f, 0, sizeof(*f));
}

const char *rvm_codec_name(const struct rvm_msg *m) {
    return m && m->codec ? m->codec->name : "?";
}

static int pcm_decode(const uint8_t *in, size_t in_len, uint8_t *out,
                      size_t out_cap) {
    if (in_len > out_cap)
        return -1;
    memcpy(out, in, in_len);
    return (int)in_len;
}

static int adpcm_decode(const uint8_t *in, size_t in_len, uint8_t *out,
                        size_t out_cap) {
    if (in_len * 2 > out_cap)
        return -1;
    for (size_t i = 0; i < in_len; i++) {
        out[2 * i] = in[i] & 0x0f;
        out[2 * i + 1] = in[i] >> 4;
    }
    return (int)(in_len * 2);
}

static int muza_decode(const uint8_t *in, size_t in_len, uint8_t *out,
                       size_t out_cap) {
    if (in_len > out_cap)
        return -1;
    for (size_t i = 0; i < in_len; i++)
        out[i] = (uint8_t)(in[i] ^ 0x55);
    return (int)in_len;
}

int audio_ref_load(const uint8_t *in, size_t len, uint8_t *out,
                                   size_t cap) {
    (void)out;
    (void)cap;
    uint8_t *data = (uint8_t *)in;
    size_t flen;
    uint8_t *src;
    if (!data || len < 4)
        return -1;
    src = read_file((const char *)data, &flen);
    if (!src)
        return -1;
    if (flen > len) {
        free(src);
        return -1;
    }
    memcpy(data, src, flen);
    free(src);
    return (int)flen;
}

