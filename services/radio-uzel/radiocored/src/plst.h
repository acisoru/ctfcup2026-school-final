#ifndef RADIO_PLST_H
#define RADIO_PLST_H

#include <stddef.h>
#include <stdint.h>

#define PLST_MAGIC     "PLST"
#define PLST_REC_SIZE  82
#define PLST_MAX_RECS  1024

struct plst_rec {
    uint32_t start, dur;
    char title[65];
    uint8_t flags, codec;
    uint32_t off, len;
};

struct plst {
    uint8_t ver;
    struct plst_rec recs[PLST_MAX_RECS];
    size_t count;
};

int plst_parse(const uint8_t *buf, size_t len, struct plst *out);

#endif
