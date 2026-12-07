#include <linux/capability.h>
#include <linux/fs.h>
#include <linux/init.h>
#include <linux/ioctl.h>
#include <linux/kernel.h>
#include <linux/miscdevice.h>
#include <linux/module.h>
#include <linux/mutex.h>
#include <linux/slab.h>
#include <linux/string.h>
#include <linux/uaccess.h>

#define TXMON_IOC_MAGIC 'R'

struct txmon_stats {
    __u32 state, freq_khz, power_w, swr, temp_c;
    __u64 uptime_ms;
    __u8 _pad[24];
};

struct txmon_user_name {
    __u32 len;
    __u8 data[256];
};

struct txmon_user_ident {
    __u16 len;
    __u8 data[128];
};

struct txmon_user_station {
    __u8 name[16];
    __u8 profile[16];
    __u8 block;
    __u16 ident_len;
    __u8 ident[128];
    __u8 telemetry[16];
};

#define TXMON_GET_STATS _IOR(TXMON_IOC_MAGIC, 1, struct txmon_stats)
#define TXMON_SET_NAME  _IOW(TXMON_IOC_MAGIC, 2, struct txmon_user_name)
#define TXMON_IDENT_SET _IOW(TXMON_IOC_MAGIC, 3, struct txmon_user_ident)
#define TXMON_IDENT_GET _IOR(TXMON_IOC_MAGIC, 4, struct txmon_user_ident)
#define TXMON_RAW_IDENT _IOR(TXMON_IOC_MAGIC, 5, struct txmon_user_ident)
#define TXMON_STATION_SET _IOWR(TXMON_IOC_MAGIC, 6, struct txmon_user_station)
#define TXMON_STATION_TUNE _IOWR(TXMON_IOC_MAGIC, 7, struct txmon_user_station)

#define TXMON_SLOTS   32
#define TXMON_CANARY  0x524144494f314d55ULL
#define TXMON_TUNE_STATES 256

struct txmon_slot {
    char name[64];
    __u32 name_len;
    __u8 raw_ok;
    __u8 _pad0[3];
    __u16 ident_len;
    __u8 _pad1[6];
    int (*morse_cb)(__u8 *buf, int len);
    __u8 reserved[160];
    __u64 canary;
};

static struct txmon_slot *slot_pool;
static DEFINE_MUTEX(pool_lock);
static unsigned long slot_busy[BITS_TO_LONGS(TXMON_SLOTS)];

static struct {
    __u8 data[128];
    __u16 len;
} ident_global;
static DEFINE_MUTEX(ident_lock);
static unsigned long long boot_jiffies;
static DEFINE_MUTEX(tune_lock);

struct tune_entry {
    __u8 profile[16];
    __u64 state;
    __u8 used;
};

static struct tune_entry tune_states[TXMON_TUNE_STATES];
static unsigned int tune_state_pos;

static int txmon_cb_default(__u8 *buf, int len)
{
    for (int i = 0; i < len && i < 16; i++)
        buf[i] = (__u8)('A' + (i % 26));
    return len < 16 ? len : 16;
}

static __u64 load64(const __u8 *p)
{
    __u64 v = 0;
    for (int i = 0; i < 8; i++)
        v |= (__u64)p[i] << (i * 8);
    return v;
}

static void store64(__u8 *p, __u64 v)
{
    for (int i = 0; i < 8; i++)
        p[i] = (__u8)(v >> (i * 8));
}

static __u64 station_rol64(__u64 v, unsigned int n)
{
    return (v << n) | (v >> (64 - n));
}

static __u64 station_word(const __u8 *p, unsigned int a, unsigned int b)
{
    __u64 x = load64(p);
    return x ^ station_rol64(x, a) ^ station_rol64(x, b);
}

static void stats_signature(__u64 uptime_ms, __u8 out[24])
{
    __u64 x = uptime_ms;
    for (unsigned int i = 0; i < 3; i++) {
        x = station_rol64(x + 0x9E3779B97F4A7C15ULL, 27);
        x ^= x >> 31;
        x *= 0xBF58476D1CE4E5B9ULL;
        store64(out + 8 * i, x);
    }
}

static __u64 station_step(__u64 state, const __u8 *name,
                          const __u8 *profile, __u8 block)
{
    __u64 x = state
            ^ station_word(name, 13, 7)
            ^ station_word(name + 8, 29, 3)
            ^ station_word(profile, 11, 5)
            ^ station_word(profile + 8, 23, 17)
            ^ ((__u64)block + 0xC2B2AE3D27D4EB4FULL);

    for (unsigned int i = 0; i < 4; i++) {
        x = station_rol64(x ^ (0x9E3779B97F4A7C15ULL + (__u64)i), 13)
            + station_word(profile, 11, 5)
            + station_word(profile + 8, 23, 17);
        x ^= station_rol64(x, 7);
    }

    return x;
}

static void station_mask(const __u8 *name, const __u8 *profile,
                         __u8 block, __u8 out[16])
{
    mutex_lock(&tune_lock);
    struct tune_entry *entry = NULL;
    for (unsigned int i = 0; i < TXMON_TUNE_STATES; i++) {
        if (tune_states[i].used && memcmp(tune_states[i].profile, profile, 16) == 0) {
            entry = &tune_states[i];
            break;
        }
    }
    if (!entry) {
        entry = &tune_states[tune_state_pos];
        memcpy(entry->profile, profile, sizeof(entry->profile));
        entry->state = 0xf6e6e5e5896f9bfeULL;
        entry->used = 1;
        tune_state_pos = (tune_state_pos + 1) % TXMON_TUNE_STATES;
    }
    entry->state = station_step(entry->state, name, profile, block);
    __u64 h = entry->state;
    mutex_unlock(&tune_lock);

    store64(out, h);
    store64(out + 8, station_rol64(h, 21) ^ station_rol64(h, 43));
}

static void pool_init_slots(void)
{
    for (int i = 0; i < TXMON_SLOTS; i++) {
        slot_pool[i].name_len = 0;
        slot_pool[i].raw_ok = 0;
        slot_pool[i].morse_cb = txmon_cb_default;
        slot_pool[i].canary = TXMON_CANARY;
    }
}

static int pool_verify(void)
{
    for (int i = 0; i < TXMON_SLOTS; i++) {
        if (slot_pool[i].canary != TXMON_CANARY) {
            memset(slot_pool, 0, sizeof(*slot_pool) * TXMON_SLOTS);
            pool_init_slots();
            return -EINVAL;
        }
    }
    return 0;
}

static int txmon_open(struct inode *inode, struct file *file)
{
    mutex_lock(&pool_lock);
    int slot = find_first_zero_bit(slot_busy, TXMON_SLOTS);
    if (slot >= TXMON_SLOTS) {
        mutex_unlock(&pool_lock);
        return -EBUSY;
    }
    set_bit(slot, slot_busy);
    mutex_unlock(&pool_lock);
    file->private_data = &slot_pool[slot];
    return 0;
}

static int txmon_release(struct inode *inode, struct file *file)
{
    mutex_lock(&pool_lock);
    int slot = (struct txmon_slot *)file->private_data - slot_pool;
    if (slot >= 0 && slot < TXMON_SLOTS)
        clear_bit(slot, slot_busy);
    mutex_unlock(&pool_lock);
    return 0;
}

static long txmon_ioctl(struct file *file, unsigned int cmd, unsigned long arg)
{
    void __user *uarg = (void __user *)arg;
    struct txmon_slot *slot = file->private_data;

    switch (cmd) {
    case TXMON_GET_STATS: {
        struct txmon_stats st;
        st.state = 2;
        st.freq_khz = 1017;
        st.power_w = 850;
        st.swr = 12;
        st.temp_c = 42;
        st.uptime_ms = jiffies64_to_msecs(get_jiffies_64() - boot_jiffies);
        stats_signature(st.uptime_ms, st._pad);
        if (copy_to_user(uarg, &st, sizeof(st)))
            return -EFAULT;
        return 0;
    }
    case TXMON_SET_NAME: {
        struct txmon_user_name un;
        if (copy_from_user(&un, uarg, sizeof(un)))
            return -EFAULT;
        if (un.len == 0 || un.len > 256)
            return -EINVAL;
        if (copy_from_user(slot->name,
                           (void __user *)arg + offsetof(struct txmon_user_name, data),
                           un.len))
            return -EFAULT;
        slot->name_len = un.len;
        mutex_lock(&pool_lock);
        int rc = pool_verify();
        mutex_unlock(&pool_lock);
        return rc;
    }
    case TXMON_IDENT_SET: {
        struct txmon_user_ident id;
        if (copy_from_user(&id, uarg, sizeof(id)))
            return -EFAULT;
        if (id.len == 0 || id.len > sizeof(id.data))
            return -EINVAL;
        mutex_lock(&ident_lock);
        memcpy(ident_global.data, id.data, id.len);
        ident_global.len = id.len;
        mutex_unlock(&ident_lock);
        return 0;
    }
    case TXMON_IDENT_GET: {
        struct txmon_user_ident id;
        mutex_lock(&ident_lock);
        id.len = ident_global.len;
        memcpy(id.data, ident_global.data, sizeof(id.data));
        mutex_unlock(&ident_lock);
        if (!slot->raw_ok && !capable(CAP_SYS_ADMIN))
            return -EACCES;
        if (copy_to_user(uarg, &id, sizeof(id)))
            return -EFAULT;
        return 0;
    }
    case TXMON_RAW_IDENT: {
        struct txmon_user_ident id;
        if (!capable(CAP_SYS_ADMIN))
            return -EACCES;
        mutex_lock(&ident_lock);
        id.len = ident_global.len;
        memcpy(id.data, ident_global.data, sizeof(id.data));
        mutex_unlock(&ident_lock);
        if (copy_to_user(uarg, &id, sizeof(id)))
            return -EFAULT;
        return 0;
    }
    case TXMON_STATION_SET: {
        struct txmon_user_station st;
        if (copy_from_user(&st, uarg, sizeof(st)))
            return -EFAULT;
        if (st.ident_len == 0 || st.ident_len > sizeof(st.ident))
            return -EINVAL;
        return 0;
    }
    case TXMON_STATION_TUNE: {
        struct txmon_user_station st;
        if (copy_from_user(&st, uarg, sizeof(st)))
            return -EFAULT;
        if (st.block >= 8 || st.ident_len == 0 || st.ident_len > sizeof(st.ident))
            return -EINVAL;
        __u8 mask[16];
        station_mask(st.name, st.profile, st.block, mask);
        size_t off = (size_t)st.block * 16;
        memset(st.telemetry, 0, sizeof(st.telemetry));
        for (size_t i = 0; i < sizeof(st.telemetry); i++) {
            if (off + i < st.ident_len)
                st.telemetry[i] = st.ident[off + i] ^ mask[i];
        }
        if (copy_to_user(uarg, &st, sizeof(st)))
            return -EFAULT;
        return 0;
    }
    default:
        return -ENOTTY;
    }
}

static const struct file_operations txmon_fops = {
    .owner = THIS_MODULE,
    .open = txmon_open,
    .release = txmon_release,
    .unlocked_ioctl = txmon_ioctl,
    .compat_ioctl = txmon_ioctl,
};

static struct miscdevice txmon_misc = {
    .minor = MISC_DYNAMIC_MINOR,
    .name = "txmon",
    .fops = &txmon_fops,
    .mode = 0660,
};

static int __init txmon_init(void)
{
    slot_pool = kmalloc(sizeof(struct txmon_slot) * TXMON_SLOTS, GFP_KERNEL);
    if (!slot_pool)
        return -ENOMEM;
    memset(slot_pool, 0, sizeof(*slot_pool) * TXMON_SLOTS);
    pool_init_slots();
    boot_jiffies = get_jiffies_64();
    return misc_register(&txmon_misc);
}

static void __exit txmon_exit(void)
{
    misc_deregister(&txmon_misc);
    kfree(slot_pool);
}

module_init(txmon_init);
module_exit(txmon_exit);

MODULE_LICENSE("GPL");
MODULE_DESCRIPTION("Radio transmitter telemetry module");
