#ifndef RADIO_RVM_H
#define RADIO_RVM_H

#include <stddef.h>
#include <stdint.h>

#define RVM_MAGIC       "RVM1"
#define RVM_MAGIC_LEN   4
#define RVM_MAX_MSGS    4096
#define RVM_TITLE_MAX   255
#define RVM_CALLER_LEN  16

struct audio_codec {
    const char *name;
    int (*decode)(const uint8_t *in, size_t in_len, uint8_t *out, size_t out_cap);
};

struct rvm_msg {
    char title[32];
    uint8_t title_len;
    uint8_t _pad[7];
    uint8_t *audio;
    size_t audio_len;
    struct audio_codec *codec;
    char caller[RVM_CALLER_LEN];
    uint32_t ts;
};

struct rvm_file {
    uint8_t *bytes;
    size_t size;
    struct rvm_msg *msgs;
    size_t msg_count;
};

int rvm_build(uint8_t **out, size_t *out_len, const char *title,
              uint8_t title_len, const uint8_t *audio, size_t audio_len,
              const char *caller);
int rvm_parse(const uint8_t *buf, size_t len, struct rvm_file *out);
void rvm_free(struct rvm_file *f);

const char *rvm_codec_name(const struct rvm_msg *m);
uint8_t *read_file(const char *path, size_t *len);
int audio_ref_load(const uint8_t *in, size_t len, uint8_t *out, size_t cap);

int rvm_peek(const uint8_t *buf, size_t len, uint8_t *title_len,
             char title[RVM_TITLE_MAX], uint32_t *size);

#endif
