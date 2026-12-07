// Generation 1: feeder dispatch controller. Compiled to WASI, one JSON request per process.
typedef struct { unsigned char *buf; unsigned int len; } IOVec;
__attribute__((import_module("wasi_snapshot_preview1"), import_name("fd_read")))
extern int fd_read(int, const IOVec *, int, int *);
__attribute__((import_module("wasi_snapshot_preview1"), import_name("fd_write")))
extern int fd_write(int, const IOVec *, int, int *);

static unsigned char input[16384];
static char output[512];
static int pos;

static int eq(const char *a, const char *b) {
  while (*a && *b && *a == *b) { a++; b++; }
  return *a == *b;
}
static int prefix_eq(const char *a, const char *b, int n) {
  for (int i = 0; i < n; i++) if (!a[i] || !b[i] || a[i] != b[i]) return 0;
  return 1;
}
static int key_at(const char *p, const char *key) {
  if (*p++ != '"') return 0;
  while (*key && *p == *key) { p++; key++; }
  if (*key || *p++ != '"') return 0;
  while (*p == ' ' || *p == '\t') p++;
  return *p == ':';
}
static const char *field(const char *key) {
  const char *p = (const char *)input;
  while (*p) {
    if (key_at(p, key)) {
      while (*p && *p != ':') p++;
      p++;
      while (*p == ' ' || *p == '\t') p++;
      return p;
    }
    p++;
  }
  return 0;
}
static void str(const char *key, char *out, int limit) {
  const char *p = field(key);
  int i = 0;
  if (p && *p++ == '"') {
    while (*p && *p != '"' && i < limit - 1) out[i++] = *p++;
  }
  out[i] = 0;
}
static int num(const char *key, int fallback) {
  const char *p = field(key);
  if (!p) return fallback;
  int sign = 1, value = 0;
  if (*p == '-') { sign = -1; p++; }
  if (*p < '0' || *p > '9') return fallback;
  while (*p >= '0' && *p <= '9') { value = value * 10 + *p - '0'; p++; }
  return sign * value;
}
static void append(const char *s) { while (*s && pos < 500) output[pos++] = *s++; }
static void number(int v) {
  char tmp[16]; int n = 0;
  if (v < 0) { output[pos++] = '-'; v = -v; }
  do { tmp[n++] = '0' + v % 10; v /= 10; } while (v && n < 15);
  while (n) output[pos++] = tmp[--n];
}
void _start(void) {
  IOVec in = { input, sizeof(input) - 1 }; int read_n = 0;
  if (fd_read(0, &in, 1, &read_n) != 0) return;
  input[read_n < 16383 ? read_n : 16383] = 0;
  char op[32], secret[160], supplied[160];
  str("op", op, sizeof(op));
  if (eq(op, "dispatch")) {
    int target = num("target_kw", -1), capacity = num("capacity_kw", 0);
    if (target < 0 || target > capacity) append("{\"ok\":false,\"error\":\"outside feeder capacity\"}");
    else { append("{\"ok\":true,\"load_kw\":"); number(target);
      append(",\"voltage_v\":"); number(230 - target * 12 / (capacity ? capacity : 1));
      append(",\"mode\":\"manual dispatch\"}"); }
  } else if (eq(op, "forecast")) {
    int load = num("load_kw", -1), solar = num("solar_kw", -1);
    int capacity = num("capacity_kw", 0), hours = num("horizon_h", 0);
    int cloud = num("cloud_pct", -1);
    if (load < 0 || solar < 0 || capacity < 1 || hours < 1 || hours > 6 || cloud < 0 || cloud > 100) {
      append("{\"ok\":false,\"error\":\"invalid forecast inputs\"}");
    } else {
      int peak = 0;
      for (int hour = 1; hour <= hours; hour++) {
        int expected = load + hour * 4;
        int solar_output = solar * (100 - cloud) / 100;
        int grid = expected - solar_output;
        if (grid < 0) grid = 0;
        if (grid > peak) peak = grid;
      }
      append("{\"ok\":true,\"peak_grid_kw\":"); number(peak);
      append(",\"reserve_kw\":"); number(capacity - peak);
      append(",\"warning\":"); append(capacity - peak < 20 ? "true" : "false");
      append(",\"mode\":\"linear forecast\"}");
    }
  } else if (eq(op, "authorize")) {
    str("stored_key", secret, sizeof(secret)); str("provided_key", supplied, sizeof(supplied));
    int length = num("proof_bytes", 32);
    int allow = length >= 0 && length <= 128 && prefix_eq(secret, supplied, length);
    append(allow ? "{\"allow\":true}" : "{\"allow\":false}");
  } else append("{\"ok\":false,\"error\":\"unknown operation\"}");
  IOVec out = { (unsigned char *)output, (unsigned int)pos }; int written = 0;
  fd_write(1, &out, 1, &written);
}
