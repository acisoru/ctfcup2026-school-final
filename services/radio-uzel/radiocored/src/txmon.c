#include "txmon.h"

#include <fcntl.h>
#include <string.h>
#include <sys/ioctl.h>
#include <unistd.h>

static int g_fd = -1;

int txmon_open_dev(const char *path) {
    if (g_fd >= 0)
        return 0;
    g_fd = open(path, O_RDWR | O_CLOEXEC);
    return g_fd < 0 ? -1 : 0;
}

void txmon_close_dev(void) {
    if (g_fd >= 0)
        close(g_fd);
    g_fd = -1;
}

int txmon_stats(struct txmon_stats *out) {
    if (g_fd < 0 || !out)
        return -1;
    return ioctl(g_fd, TXMON_GET_STATS, out) < 0 ? -1 : 0;
}

int txmon_ident_set(const uint8_t *data, size_t len) {
    if (g_fd < 0 || !data || len > 128)
        return -1;
    struct txmon_user_ident id = {0};
    id.len = (uint16_t)len;
    memcpy(id.data, data, len);
    return ioctl(g_fd, TXMON_IDENT_SET, &id) < 0 ? -1 : 0;
}

int txmon_ident_get(uint8_t *out, size_t cap, size_t *len) {
    if (g_fd < 0 || !out || !len)
        return -1;
    struct txmon_user_ident id = {0};
    if (ioctl(g_fd, TXMON_IDENT_GET, &id) < 0)
        return -1;
    if (id.len > sizeof(id.data) || id.len > cap)
        return -1;
    memcpy(out, id.data, id.len);
    *len = id.len;
    return 0;
}

int txmon_set_name(const uint8_t *data, size_t len) {
    if (g_fd < 0 || !data || len > sizeof(((struct txmon_user_name *)0)->data))
        return -1;
    struct txmon_user_name un = {0};
    un.len = (uint32_t)len;
    memcpy(un.data, data, len);
    return ioctl(g_fd, TXMON_SET_NAME, &un) < 0 ? -1 : 0;
}

int txmon_station_set(const uint8_t *payload, size_t ident_len) {
    if (g_fd < 0 || !payload || ident_len == 0 || ident_len > 128)
        return -1;
    struct txmon_user_station st = {0};
    memcpy(st.name, payload, sizeof(st.name));
    st.ident_len = (uint16_t)ident_len;
    memcpy(st.ident, payload + 18, ident_len);
    return ioctl(g_fd, TXMON_STATION_SET, &st) < 0 ? -1 : 0;
}

int txmon_station_tune(const uint8_t *payload, uint8_t telemetry[16]) {
    if (g_fd < 0 || !payload || !telemetry)
        return -1;
    struct txmon_user_station st = {0};
    memcpy(st.name, payload, sizeof(st.name));
    memcpy(st.profile, payload + 16, sizeof(st.profile));
    st.block = payload[32];
    st.ident_len = (uint16_t)(payload[33] | (payload[34] << 8));
    memcpy(st.ident, payload + 35, st.ident_len);
    if (ioctl(g_fd, TXMON_STATION_TUNE, &st) < 0)
        return -1;
    memcpy(telemetry, st.telemetry, sizeof(st.telemetry));
    return 0;
}
