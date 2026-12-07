#include "plst.h"
#include "rvm.h"
#include "txmon.h"

#include <dirent.h>
#include <errno.h>
#include <fcntl.h>
#include <poll.h>
#include <signal.h>
#include <stdatomic.h>
#include <stdbool.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/random.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/un.h>
#include <sys/wait.h>
#include <unistd.h>

#define FRAME_HDR 6
#define MAX_PAYLOAD (2u << 20)

enum msg_type {
    MSG_HELLO = 1,
    MSG_LIST = 2,
    MSG_GET = 3,
    MSG_PUT = 4,
    MSG_INGEST = 5,
    MSG_PLST = 6,
    MSG_SET_TX = 7,
    MSG_GET_TX = 8,
    MSG_STATS = 9,
    MSG_SET_NAME = 10,
    MSG_GET_NAME = 11,
    MSG_GET_RAW_TX = 12,
    MSG_STATION_SET = 13,
    MSG_STATION_TUNE = 14,
};

enum { ST_OK = 0, ST_ERR = 1, ST_MALFORMED = 2 };

static const char *g_socket_path = "/run/radio/core.sock";
static const char *g_home = "/var/lib/radio";
static const char *g_spool = "/var/spool/radio/inbox";
static const char *g_txmon_dev = "/dev/txmon";
static char g_onair[64] = "RD-114-RT";
static char g_station[257];
static uint16_t g_last_ident_len;
static int g_listen_fd = -1;
static volatile sig_atomic_t g_stop = 0;

static void on_signal(int sig) { (void)sig; g_stop = 1; }

static void sd_notify_watchdog(void) {
    const char *ns = getenv("NOTIFY_SOCKET");
    if (!ns || !*ns)
        return;
    int fd = socket(AF_UNIX, SOCK_DGRAM | SOCK_CLOEXEC, 0);
    if (fd < 0)
        return;
    struct sockaddr_un addr = {0};
    addr.sun_family = AF_UNIX;
    strncpy(addr.sun_path, ns, sizeof(addr.sun_path) - 1);
    const char msg[] = "WATCHDOG=1";
    ssize_t n = ns[0] == '@'
        ? sendto(fd, msg, sizeof(msg) - 1, 0, (struct sockaddr *)&addr,
                 offsetof(struct sockaddr_un, sun_path) + strlen(ns))
        : sendto(fd, msg, sizeof(msg) - 1, 0, (struct sockaddr *)&addr, sizeof(addr));
    (void)n;
    close(fd);
}

static void put_u16(uint8_t *p, uint16_t v) {
    p[0] = v & 0xff; p[1] = v >> 8;
}
static void put_u32(uint8_t *p, uint32_t v) {
    p[0] = v & 0xff; p[1] = (v >> 8) & 0xff;
    p[2] = (v >> 16) & 0xff; p[3] = (v >> 24) & 0xff;
}
static uint16_t get_u16(const uint8_t *p) {
    return (uint16_t)(p[0] | ((uint16_t)p[1] << 8));
}
static uint32_t get_u32(const uint8_t *p) {
    return (uint32_t)p[0] | ((uint32_t)p[1] << 8) |
           ((uint32_t)p[2] << 16) | ((uint32_t)p[3] << 24);
}

static bool read_full(int fd, void *buf, size_t n) {
    uint8_t *p = buf;
    while (n) {
        ssize_t r = read(fd, p, n);
        if (r <= 0)
            return false;
        p += r; n -= (size_t)r;
    }
    return true;
}

static bool write_full(int fd, const void *buf, size_t n) {
    const uint8_t *p = buf;
    while (n) {
        ssize_t r = write(fd, p, n);
        if (r <= 0)
            return false;
        p += r; n -= (size_t)r;
    }
    return true;
}

static int recv_frame(int fd, uint16_t *type, uint8_t **payload, uint32_t *plen) {
    uint8_t hdr[FRAME_HDR];
    if (!read_full(fd, hdr, sizeof(hdr)))
        return -1;
    *type = get_u16(hdr);
    uint32_t len = get_u32(hdr + 2);
    if (len > MAX_PAYLOAD)
        return -1;
    uint8_t *p = malloc(len ? len : 1);
    if (!p)
        return -1;
    if (len && !read_full(fd, p, len)) {
        free(p);
        return -1;
    }
    *payload = p;
    *plen = len;
    return 0;
}

static int send_frame(int fd, uint16_t type, const uint8_t *payload, uint32_t len) {
    uint8_t hdr[FRAME_HDR];
    put_u16(hdr, type);
    put_u32(hdr + 2, len);
    if (!write_full(fd, hdr, sizeof(hdr)))
        return -1;
    return (len && !write_full(fd, payload, len)) ? -1 : 0;
}

static int send_status(int fd, uint16_t type, uint8_t status) {
    return send_frame(fd, type, &status, 1);
}

static void rand_hex(char *out, size_t n_chars) {
    static const char hex[] = "0123456789abcdef";
    uint8_t rb[64];
    size_t need = (n_chars + 1) / 2;
    if (need > sizeof(rb))
        need = sizeof(rb);
    if (getrandom(rb, need, 0) != (ssize_t)need) {
        for (size_t i = 0; i < need; i++)
            rb[i] = (uint8_t)rand();
    }
    for (size_t i = 0; i < n_chars; i++)
        out[i] = hex[rb[i / 2] >> (i % 2 ? 0 : 4) & 0xf];
    out[n_chars] = '\0';
}

static int write_file_mode(const char *path, const uint8_t *buf, size_t len,
                           mode_t mode) {
    int fd = open(path, O_WRONLY | O_CREAT | O_EXCL | O_CLOEXEC, mode);
    if (fd < 0)
        return -1;
    bool ok = write_full(fd, buf, len);
    close(fd);
    return ok ? 0 : -1;
}

uint8_t *read_file(const char *path, size_t *len) {
    int fd = open(path, O_RDONLY | O_CLOEXEC);
    if (fd < 0)
        return NULL;
    struct stat st;
    if (fstat(fd, &st) < 0 || st.st_size < 0 || (size_t)st.st_size > MAX_PAYLOAD) {
        close(fd);
        return NULL;
    }
    size_t n = (size_t)st.st_size;
    uint8_t *buf = malloc(n ? n : 1);
    if (!buf || (n && !read_full(fd, buf, n))) {
        free(buf);
        close(fd);
        return NULL;
    }
    close(fd);
    *len = n;
    return buf;
}

static void mail_path(char *dst, size_t cap, const char *home, const char *id) {
    snprintf(dst, cap, "%s/mail/%s.rvm", home, id);
}

static int percent_decode_path(const uint8_t *src, size_t len,
                               char *dst, size_t cap) {
    size_t i = 0;
    size_t o = 0;
    while (i < len && src[i]) {
        if (src[i] == '%' && i + 2 < len) {
            uint8_t h = src[i + 1];
            uint8_t l = src[i + 2];
            uint8_t hv = 0;
            uint8_t lv = 0;
            int ok = 1;
            if (h >= '0' && h <= '9') hv = h - '0';
            else if (h >= 'a' && h <= 'f') hv = h - 'a' + 10;
            else if (h >= 'A' && h <= 'F') hv = h - 'A' + 10;
            else ok = 0;
            if (l >= '0' && l <= '9') lv = l - '0';
            else if (l >= 'a' && l <= 'f') lv = l - 'a' + 10;
            else if (l >= 'A' && l <= 'F') lv = l - 'A' + 10;
            else ok = 0;
            if (ok) {
                if (o + 1 >= cap)
                    return -1;
                dst[o++] = (char)((hv << 4) | lv);
                i += 3;
                continue;
            }
        }
        if (o + 1 >= cap)
            return -1;
        dst[o++] = (char)src[i++];
    }
    if (o >= cap)
        return -1;
    dst[o] = '\0';
    return 0;
}

static int handle_hello(int fd) {
    uint8_t resp[3];
    resp[0] = ST_OK;
    put_u16(resp + 1, 1);
    return send_frame(fd, MSG_HELLO, resp, sizeof(resp));
}

struct list_row {
    uint32_t size;
    uint8_t title_len;
    char title[RVM_TITLE_MAX];
    char id[17];
};

static int handle_list(int fd, const uint8_t *payload, uint32_t plen) {
    if (plen < 1 || memchr(payload, '\0', plen) != payload + plen - 1)
        return send_status(fd, MSG_LIST, ST_MALFORMED);
    char dir[4096];
    if (percent_decode_path(payload, plen, dir, sizeof(dir)) != 0)
        return send_status(fd, MSG_LIST, ST_MALFORMED);

    DIR *d = opendir(dir);
    if (!d)
        return send_status(fd, MSG_LIST, ST_ERR);

    struct list_row *rows = malloc(sizeof(struct list_row) * 256);
    size_t count = 0;
    int rc = -1;
    struct dirent *de;
    while ((de = readdir(d)) != NULL) {
        size_t n = strlen(de->d_name);
        if (n < 5 || n > 16 + 4 || strcmp(de->d_name + n - 4, ".rvm") != 0)
            continue;
        char path[8192];
        snprintf(path, sizeof(path), "%s/%s", dir, de->d_name);
        size_t flen;
        uint8_t *fb = read_file(path, &flen);
        if (!fb)
            continue;
        struct list_row *row = &rows[count];
        struct rvm_file lf = {0};
        if (rvm_parse(fb, flen, &lf) == 0 && lf.msg_count > 0) {
            row->size = 41 + lf.msgs[0].title_len + 2 + (uint32_t)lf.msgs[0].audio_len;
            row->title_len = lf.msgs[0].title_len;
            memcpy(row->title, lf.msgs[0].title, lf.msgs[0].title_len);
            size_t idlen = n - 4;
            memcpy(row->id, de->d_name, idlen);
            row->id[idlen] = '\0';
            count++;
        }
        free(fb);
        if (count >= 256)
            break;
    }
    closedir(d);

    uint8_t resp[5 + 256 * sizeof(struct list_row)];
    resp[0] = ST_OK;
    put_u32(resp + 1, (uint32_t)count);
    if (count)
        memcpy(resp + 5, rows, count * sizeof(struct list_row));
    rc = send_frame(fd, MSG_LIST, resp,
                    (uint32_t)(5 + count * sizeof(struct list_row)));
    free(rows);
    return rc;
}

static int handle_get(int fd, const uint8_t *payload, uint32_t plen) {
    if (plen < 1 || memchr(payload, '\0', plen) != payload + plen - 1)
        return send_status(fd, MSG_GET, ST_MALFORMED);
    char path[4096];
    if (percent_decode_path(payload, plen, path, sizeof(path)) != 0)
        return send_status(fd, MSG_GET, ST_MALFORMED);
    size_t flen;
    uint8_t *fb = read_file(path, &flen);
    if (!fb)
        return send_status(fd, MSG_GET, ST_ERR);
    struct rvm_file f = {0};
    if (rvm_parse(fb, flen, &f) != 0 || f.msg_count == 0) {
        free(fb);
        return send_status(fd, MSG_GET, ST_MALFORMED);
    }
    struct rvm_msg *m = &f.msgs[0];
    uint8_t dec_buf[4096];
    int dn = m->codec->decode(m->audio, m->audio_len, dec_buf, sizeof(dec_buf));
    (void)dn;
    uint32_t rl = 1 + 1 + m->title_len + 2 + (uint32_t)m->audio_len;
    uint8_t *resp = malloc(rl);
    if (!resp) {
        free(fb); rvm_free(&f);
        return send_status(fd, MSG_GET, ST_ERR);
    }
    size_t o = 0;
    resp[o++] = ST_OK;
    resp[o++] = m->title_len;
    memcpy(resp + o, m->title, m->title_len); o += m->title_len;
    put_u16(resp + o, (uint16_t)m->audio_len); o += 2;
    memcpy(resp + o, m->audio, m->audio_len); o += m->audio_len;
    int rc = send_frame(fd, MSG_GET, resp, (uint32_t)o);
    free(resp);
    rvm_free(&f);
    free(fb);
    return rc;
}

static int handle_put(int fd, const uint8_t *payload, uint32_t plen,
                      const char *home) {
    size_t o = 0;
    if (plen < 6)
        return send_status(fd, MSG_PUT, ST_MALFORMED);
    uint8_t target = payload[o++];
    uint8_t box_len = payload[o++];
    if (target > 1 || box_len > 128 || o + box_len + 1 > plen)
        return send_status(fd, MSG_PUT, ST_MALFORMED);
    char box[65];
    memcpy(box, payload + o, box_len);
    box[box_len] = '\0';
    o += box_len;
    uint8_t title_len = payload[o++];
    if (o + title_len + 2 > plen)
        return send_status(fd, MSG_PUT, ST_MALFORMED);
    const char *title = (const char *)payload + o;
    o += title_len;
    uint16_t audio_len = get_u16(payload + o);
    o += 2;
    if (o + audio_len > plen)
        return send_status(fd, MSG_PUT, ST_MALFORMED);

    uint8_t *rvm = NULL;
    size_t rvm_len = 0;
    if (rvm_build(&rvm, &rvm_len, title, title_len, payload + o, audio_len,
                  "api") != 0)
        return send_status(fd, MSG_PUT, ST_ERR);

    char id[17];
    rand_hex(id, 16);
    char path[4096];
    if (target == 0) {
        mail_path(path, sizeof(path), home, id);
    } else {
        snprintf(path, sizeof(path), "%s/boxes/%s/%s.rvm", home, box, id);
    }
    if (write_file_mode(path, rvm, rvm_len, target == 0 ? 0600 : 0640) != 0) {
        free(rvm);
        return send_status(fd, MSG_PUT, ST_ERR);
    }
    free(rvm);

    uint8_t resp[17];
    resp[0] = ST_OK;
    memcpy(resp + 1, id, 16);
    return send_frame(fd, MSG_PUT, resp, sizeof(resp));
}

static int ingest_one(const char *path, const char *home, char *new_id,
                      size_t id_cap) {
    size_t flen;
    uint8_t *fb = read_file(path, &flen);
    if (!fb)
        return -1;
    unlink(path);

    if (memcmp(fb, RVM_MAGIC, RVM_MAGIC_LEN) == 0) {
        pid_t pid = fork();
        if (pid < 0) {
            free(fb);
            return -1;
        }
        if (pid == 0) {
            struct rvm_file f = {0};
            int bad = rvm_parse(fb, flen, &f) != 0 || f.msg_count == 0;
            if (!bad) {
                volatile const char *cn = rvm_codec_name(&f.msgs[0]);
                (void)cn;
            }
            rvm_free(&f);
            _exit(bad ? 1 : 0);
        }
        int status = 0;
        waitpid(pid, &status, 0);
        if (!WIFEXITED(status) || WEXITSTATUS(status) != 0) {
            free(fb);
            return -1;
        }
    } else {
        uint8_t *rvm = NULL;
        size_t rvm_len = 0;
        const char *base = strrchr(path, '/');
        base = base ? base + 1 : path;
        size_t tl = strlen(base);
        if (tl > 32)
            tl = 32;
        if (rvm_build(&rvm, &rvm_len, base, (uint8_t)tl, fb, flen,
                      "phone") != 0) {
            free(fb);
            return -1;
        }
        free(fb);
        fb = rvm;
        flen = rvm_len;
    }

    rand_hex(new_id, 16);
    char dst[4096];
    mail_path(dst, sizeof(dst), home, new_id);
    int rc = write_file_mode(dst, fb, flen, 0600);
    free(fb);
    (void)id_cap;
    return rc;
}

static int handle_ingest(int fd, const uint8_t *payload, uint32_t plen,
                         const char *home) {
    if (plen < 1 || memchr(payload, '\0', plen) != payload + plen - 1)
        return send_status(fd, MSG_INGEST, ST_MALFORMED);
    DIR *d = opendir((const char *)payload);
    if (!d)
        return send_status(fd, MSG_INGEST, ST_ERR);
    uint32_t count = 0;
    char ids[256][16];
    struct dirent *de;
    while ((de = readdir(d)) != NULL) {
        size_t n = strlen(de->d_name);
        if (n < 5 || n > 200)
            continue;
        char path[4096];
        snprintf(path, sizeof(path), "%s/%s", (const char *)payload, de->d_name);
        char id[17];
        if (ingest_one(path, home, id, sizeof(id)) == 0) {
            memcpy(ids[count], id, 16);
            count++;
        }
    }
    closedir(d);
    uint8_t resp[5 + 256 * 16];
    resp[0] = ST_OK;
    put_u32(resp + 1, count);
    memcpy(resp + 5, ids, (size_t)count * 16);
    return send_frame(fd, MSG_INGEST, resp, sizeof(resp));
}

static int handle_plst(int fd, const uint8_t *payload, uint32_t plen,
                       const char *home) {
    struct plst p;
    if (plst_parse(payload, plen, &p) != 0)
        return send_status(fd, MSG_PLST, ST_MALFORMED);
    char id[17];
    rand_hex(id, 16);
    char path[4096];
    snprintf(path, sizeof(path), "%s/sched/%s.plst", home, id);
    if (write_file_mode(path, payload, plen, 0640) != 0)
        return send_status(fd, MSG_PLST, ST_ERR);
    uint8_t resp[17];
    resp[0] = ST_OK;
    memcpy(resp + 1, id, 16);
    return send_frame(fd, MSG_PLST, resp, sizeof(resp));
}

static int handle_set_tx(int fd, const uint8_t *payload, uint32_t plen) {
    if (plen < 1 || plen > 128)
        return send_status(fd, MSG_SET_TX, ST_MALFORMED);
    if (txmon_ident_set(payload, plen) != 0)
        return send_status(fd, MSG_SET_TX, ST_ERR);
    snprintf(g_onair, sizeof(g_onair), "RD-%03u-RT", (unsigned)(plen % 900 + 100));
    g_last_ident_len = (uint16_t)plen;
    uint8_t resp[2];
    resp[0] = ST_OK;
    resp[1] = (uint8_t)plen;
    return send_frame(fd, MSG_SET_TX, resp, sizeof(resp));
}

static int handle_get_tx(int fd) {
    const char *ident = g_onair;
    size_t n = strlen(g_onair);
    if (n > sizeof(g_onair))
        n = sizeof(g_onair);
    uint8_t resp[2 + 128 + 2];
    resp[0] = ST_OK;
    resp[1] = (uint8_t)n;
    memcpy(resp + 2, ident, n);
    put_u16(resp + 2 + n, g_last_ident_len);
    return send_frame(fd, MSG_GET_TX, resp, (uint32_t)(2 + n + 2));
}

static int handle_stats(int fd) {
    struct txmon_stats st;
    if (txmon_stats(&st) != 0)
        return send_status(fd, MSG_STATS, ST_ERR);
    uint8_t resp[1 + sizeof(st)];
    resp[0] = ST_OK;
    memcpy(resp + 1, &st, sizeof(st));
    return send_frame(fd, MSG_STATS, resp, sizeof(resp));
}

static int handle_set_name(int fd, const uint8_t *payload, uint32_t plen) {
    if (plen < 1 || plen > 256)
        return send_status(fd, MSG_SET_NAME, ST_MALFORMED);
    if (txmon_set_name(payload, plen) != 0)
        return send_status(fd, MSG_SET_NAME, ST_ERR);
    memcpy(g_station, payload, plen);
    g_station[plen] = '\0';
    return send_status(fd, MSG_SET_NAME, ST_OK);
}

static int handle_get_name(int fd) {
    size_t n = strlen(g_station);
    uint8_t resp[2 + sizeof(g_station)];
    resp[0] = ST_OK;
    resp[1] = (uint8_t)n;
    memcpy(resp + 2, g_station, n);
    return send_frame(fd, MSG_GET_NAME, resp, (uint32_t)(2 + n));
}

static int handle_get_raw_tx(int fd) {
    uint8_t raw_ident[128];
    size_t raw_len = 0;
    if (txmon_ident_get(raw_ident, sizeof(raw_ident), &raw_len) != 0)
        return send_status(fd, MSG_GET_RAW_TX, ST_ERR);
    uint8_t resp[2 + sizeof(raw_ident)];
    resp[0] = ST_OK;
    resp[1] = (uint8_t)raw_len;
    memcpy(resp + 2, raw_ident, raw_len);
    return send_frame(fd, MSG_GET_RAW_TX, resp, (uint32_t)(2 + raw_len));
}

static int handle_station_set(int fd, const uint8_t *payload, uint32_t plen) {
    if (plen < 18)
        return send_status(fd, MSG_STATION_SET, ST_MALFORMED);
    uint16_t ident_len = get_u16(payload + 16);
    if (ident_len == 0 || ident_len > 128 || 18u + ident_len != plen)
        return send_status(fd, MSG_STATION_SET, ST_MALFORMED);
    if (txmon_station_set(payload, ident_len) != 0)
        return send_status(fd, MSG_STATION_SET, ST_ERR);
    return send_status(fd, MSG_STATION_SET, ST_OK);
}

static int handle_station_tune(int fd, const uint8_t *payload, uint32_t plen) {
    if (plen < 35)
        return send_status(fd, MSG_STATION_TUNE, ST_MALFORMED);
    uint16_t ident_len = get_u16(payload + 33);
    if (ident_len == 0 || ident_len > 128 || 35u + ident_len != plen)
        return send_status(fd, MSG_STATION_TUNE, ST_MALFORMED);
    uint8_t telemetry[16];
    if (txmon_station_tune(payload, telemetry) != 0)
        return send_status(fd, MSG_STATION_TUNE, ST_ERR);
    uint8_t resp[17];
    resp[0] = ST_OK;
    memcpy(resp + 1, telemetry, sizeof(telemetry));
    return send_frame(fd, MSG_STATION_TUNE, resp, sizeof(resp));
}

static void handle_conn(int fd, const char *home) {
    uint16_t type;
    uint8_t *payload = NULL;
    uint32_t plen = 0;
    if (recv_frame(fd, &type, &payload, &plen) != 0)
        goto out;
    switch (type) {
    case MSG_HELLO: handle_hello(fd); break;
    case MSG_LIST:  handle_list(fd, payload, plen); break;
    case MSG_GET:   handle_get(fd, payload, plen); break;
    case MSG_PUT:   handle_put(fd, payload, plen, home); break;
    case MSG_INGEST:handle_ingest(fd, payload, plen, home); break;
    case MSG_PLST:  handle_plst(fd, payload, plen, home); break;
    case MSG_SET_TX:handle_set_tx(fd, payload, plen); break;
    case MSG_GET_TX:handle_get_tx(fd); break;
    case MSG_STATS: handle_stats(fd); break;
    case MSG_SET_NAME: handle_set_name(fd, payload, plen); break;
    case MSG_GET_NAME: handle_get_name(fd); break;
    case MSG_GET_RAW_TX: handle_get_raw_tx(fd); break;
    case MSG_STATION_SET: handle_station_set(fd, payload, plen); break;
    case MSG_STATION_TUNE: handle_station_tune(fd, payload, plen); break;
    default:        send_status(fd, 0, ST_MALFORMED); break;
    }
out:
    free(payload);
    close(fd);
}

int main(int argc, char **argv) {
    if (argc > 1)
        g_socket_path = argv[1];
    if (argc > 2)
        g_home = argv[2];
    if (argc > 3)
        g_spool = argv[3];
    if (argc > 4)
        g_txmon_dev = argv[4];

    signal(SIGPIPE, SIG_IGN);
    signal(SIGTERM, on_signal);
    signal(SIGINT, on_signal);

    char dir[4096];
    snprintf(dir, sizeof(dir), "%s/mail", g_home); mkdir(dir, 0750);
    snprintf(dir, sizeof(dir), "%s/boxes", g_home); mkdir(dir, 0750);
    snprintf(dir, sizeof(dir), "%s/sched", g_home); mkdir(dir, 0750);
    mkdir("/run/radio", 0770);

    if (txmon_open_dev(g_txmon_dev) != 0) {
        fprintf(stderr, "radiocored: cannot open %s: %s\n", g_txmon_dev,
                strerror(errno));
    }

    unlink(g_socket_path);
    g_listen_fd = socket(AF_UNIX, SOCK_STREAM, 0);
    if (g_listen_fd < 0) {
        perror("socket");
        return 1;
    }
    struct sockaddr_un addr = {0};
    addr.sun_family = AF_UNIX;
    if (strlen(g_socket_path) >= sizeof(addr.sun_path)) {
        fprintf(stderr, "socket path too long\n");
        return 1;
    }
    strcpy(addr.sun_path, g_socket_path);
    if (bind(g_listen_fd, (struct sockaddr *)&addr, sizeof(addr)) != 0 ||
        listen(g_listen_fd, 16) != 0) {
        perror("bind/listen");
        return 1;
    }
    chmod(g_socket_path, 0660);
    fcntl(g_listen_fd, F_SETFL, fcntl(g_listen_fd, F_GETFL, 0) | O_NONBLOCK);

    while (!g_stop) {
        struct pollfd pfd = { .fd = g_listen_fd, .events = POLLIN };
        int pr = poll(&pfd, 1, 10000);
        if (pr < 0) {
            if (errno == EINTR)
                continue;
            perror("poll");
            break;
        }
        if (pr == 0) {
            sd_notify_watchdog();
            continue;
        }
        int c = accept4(g_listen_fd, NULL, NULL, SOCK_CLOEXEC);
        if (c >= 0)
            handle_conn(c, g_home);
        sd_notify_watchdog();
    }
    unlink(g_socket_path);
    txmon_close_dev();
    return 0;
}
