#include "plst.h"

#include <string.h>

static uint16_t get_u16le(const uint8_t *p) {
    return (uint16_t)(p[0] | ((uint16_t)p[1] << 8));
}
static uint32_t get_u32le(const uint8_t *p) {
    return (uint32_t)p[0] | ((uint32_t)p[1] << 8) |
           ((uint32_t)p[2] << 16) | ((uint32_t)p[3] << 24);
}

int plst_parse(const uint8_t *buf, size_t len, struct plst *out) {
    if (!buf || !out || len < 7 || memcmp(buf, PLST_MAGIC, 4) != 0)
        return -1;
    uint8_t ver = buf[4];
    uint16_t count = get_u16le(buf + 5);
    if (ver != 1 || count == 0 || count > PLST_MAX_RECS)
        return -1;
    if ((size_t)7 + (size_t)count * PLST_REC_SIZE > len)
        return -1;

    out->ver = ver;
    out->count = count;
    for (size_t i = 0; i < count; i++) {
        const uint8_t *r = buf + 7 + i * PLST_REC_SIZE;
        struct plst_rec *rec = &out->recs[i];
        rec->start = get_u32le(r);
        rec->dur = get_u32le(r + 4);
        memcpy(rec->title, r + 8, 64);
        rec->title[64] = '\0';
        rec->flags = r[72];
        rec->codec = r[73];
        rec->off = get_u32le(r + 74);
        rec->len = get_u32le(r + 78);
        if (rec->dur == 0 || rec->dur > 86400)
            return -1;
    }
    return 0;
}
