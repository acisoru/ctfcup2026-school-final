#ifndef RADIO_TXMON_H
#define RADIO_TXMON_H

#include <stddef.h>
#include <stdint.h>

#define TXMON_IOC_MAGIC 'R'

struct txmon_stats {
    uint32_t state, freq_khz, power_w, swr, temp_c;
    uint64_t uptime_ms;
    uint8_t _pad[24];
};

struct txmon_user_name {
    uint32_t len;
    uint8_t data[256];
};

struct txmon_user_ident {
    uint16_t len;
    uint8_t data[128];
};

struct txmon_user_station {
    uint8_t name[16];
    uint8_t profile[16];
    uint8_t block;
    uint16_t ident_len;
    uint8_t ident[128];
    uint8_t telemetry[16];
};

#define TXMON_GET_STATS  _IOR(TXMON_IOC_MAGIC, 1, struct txmon_stats)
#define TXMON_SET_NAME   _IOW(TXMON_IOC_MAGIC, 2, struct txmon_user_name)
#define TXMON_IDENT_SET  _IOW(TXMON_IOC_MAGIC, 3, struct txmon_user_ident)
#define TXMON_IDENT_GET  _IOR(TXMON_IOC_MAGIC, 4, struct txmon_user_ident)
#define TXMON_RAW_IDENT  _IOR(TXMON_IOC_MAGIC, 5, struct txmon_user_ident)
#define TXMON_STATION_SET _IOWR(TXMON_IOC_MAGIC, 6, struct txmon_user_station)
#define TXMON_STATION_TUNE _IOWR(TXMON_IOC_MAGIC, 7, struct txmon_user_station)

int txmon_open_dev(const char *path);
void txmon_close_dev(void);
int txmon_stats(struct txmon_stats *out);
int txmon_ident_set(const uint8_t *data, size_t len);
int txmon_ident_get(uint8_t *out, size_t cap, size_t *len);
int txmon_set_name(const uint8_t *data, size_t len);
int txmon_station_set(const uint8_t *payload, size_t ident_len);
int txmon_station_tune(const uint8_t *payload, uint8_t telemetry[16]);

#endif
