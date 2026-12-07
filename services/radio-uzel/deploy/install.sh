#!/bin/sh
set -eu

ROOT=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
PREFIX=${PREFIX:-/opt/radio}
RADIO_BUILD_DIR=
PROMPT_DIR=
BUILD_ENV_CONSUMED=0

cleanup_install_tmp() {
    [ -z "$RADIO_BUILD_DIR" ] || rm -rf -- "$RADIO_BUILD_DIR"
    [ -z "$PROMPT_DIR" ] || rm -rf -- "$PROMPT_DIR"
    rm -f "$PREFIX/src/radio-api/build.env"
    if [ "$BUILD_ENV_CONSUMED" = 1 ]; then
        rm -f "$ROOT/build.env"
    fi
}
trap cleanup_install_tmp EXIT
trap 'exit 1' HUP INT TERM

[ "$(id -u)" = 0 ] || { echo "run as root"; exit 1; }
[ -x "$ROOT/bin/radiocored" ] && [ -f "$ROOT/radio-api/Cargo.toml" ] \
    && [ -f "$ROOT/bin/txmon.ko" ] && [ -f "$ROOT/bin/postgres" ] \
    && [ -x "$ROOT/bin/supportagi" ] || {
    echo "dist package incomplete (bin/ or radio-api/ missing); run 'make dist' first"
    exit 1
}
command -v cargo >/dev/null 2>&1 || { echo "cargo is required to build radio-api"; exit 1; }

PG_VERSION=${PG_VERSION:-$(ls /etc/postgresql 2>/dev/null | sort -V | tail -1)}
[ -n "$PG_VERSION" ] || { echo "postgresql not found"; exit 1; }

gen_secret() {
    tr -dc 'A-HJ-NP-Za-km-z2-9' < /dev/urandom | head -c "$1"
}
HMAC_SECRET=${RADIO_HMAC_SECRET:-$(gen_secret 32)}
PG_PASSWORD=${RADIO_PG_PASSWORD:-$(gen_secret 24)}

echo "==> users and directories"
id radio >/dev/null 2>&1 || useradd --system --home-dir /var/lib/radio --shell /usr/sbin/nologin radio
getent group radio >/dev/null || groupadd --system radio
getent group citysupport >/dev/null || groupadd --system citysupport
usermod -a -G radio asterisk 2>/dev/null || true
usermod -a -G citysupport asterisk 2>/dev/null || true
usermod -a -G citysupport radio 2>/dev/null || true

install -d -m 0770 -o asterisk -g radio /var/spool/radio/inbox
install -d -m 0770 -o asterisk -g citysupport /var/spool/radio/support
for d in incoming processing done failed; do
    install -d -m 0770 -o asterisk -g citysupport "/var/spool/radio/support/$d"
done
install -d -m 0750 -o radio -g radio /var/lib/radio /var/lib/radio/mail /var/lib/radio/boxes /var/lib/radio/sched /var/lib/radio/air
install -d -m 0770 -o radio -g radio /run/radio
install -d -m 0755 "$PREFIX/bin" /etc/radio /opt/radio/sounds

echo "==> installing binaries"
install -m 0755 "$ROOT/bin/radiocored" "$PREFIX/bin/radiocored"
install -m 0755 "$ROOT/bin/supportagi" "$PREFIX/bin/supportagi"
install -d -m 0755 /lib/modules/"$(uname -r)"/extra
install -m 0644 "$ROOT/bin/txmon.ko" /lib/modules/"$(uname -r)"/extra/txmon.ko
depmod -a
cp "$ROOT"/sounds/*.wav /opt/radio/sounds/ 2>/dev/null || true
install -d -m 0755 /opt/radio/sounds/air
cp "$ROOT"/sounds/air/*.wav /opt/radio/sounds/air/ 2>/dev/null || true
install -m 0644 "$ROOT/sounds/air/carrier.wav" /var/lib/radio/air/current.wav
printf 'carrier' > /var/lib/radio/air/current.txt
chown radio:radio /var/lib/radio/air/current.wav /var/lib/radio/air/current.txt

echo "==> building radio-api from source"
install -d -m 0755 "$PREFIX/src/radio-api"
cp -R "$ROOT"/radio-api/. "$PREFIX/src/radio-api/"
rm -rf "$PREFIX/src/radio-api/target"
RADIO_BUILD_DIR=$(mktemp -d /tmp/radio-api-build.XXXXXX)
BUILD_ENV_CONSUMED=1
(cd "$PREFIX/src/radio-api" && set -a && . "$ROOT/build.env" && set +a \
    && CARGO_TARGET_DIR="$RADIO_BUILD_DIR" cargo build --release --offline)
install -o radio -g radio -m 0500 "$RADIO_BUILD_DIR/release/radio-api" "$PREFIX/bin/radio-api"
rm -f "$ROOT/build.env" "$PREFIX/src/radio-api/build.env"
rm -rf -- "$RADIO_BUILD_DIR"
RADIO_BUILD_DIR=

echo "==> vendor postgres binary"
PGBIN=/usr/lib/postgresql/$PG_VERSION/bin/postgres
[ -f "$PGBIN.stock" ] || cp "$PGBIN" "$PGBIN.stock"
install -m 0755 "$ROOT/bin/postgres" "$PGBIN"
sudo -u postgres psql -p "$(pg_lsclusters | awk -v c=radio '$2==c {print $3}')" -d radio \
    -c "DROP EXTENSION IF EXISTS pg_clerk" 2>/dev/null || true
rm -f "$(pg_config --pkglibdir)/pg_clerk.so" \
    "$(pg_config --sharedir)/extension/pg_clerk.control" \
    "$(pg_config --sharedir)/extension/pg_clerk--1.0.sql" 2>/dev/null || true

echo "==> postgres cluster"
if [ ! -d "/var/lib/postgresql/$PG_VERSION/radio" ]; then
    pg_createcluster "$PG_VERSION" radio
fi
pg_ctlcluster "$PG_VERSION" radio start || true
PGPORT=$(pg_lsclusters | awk -v c=radio '$2==c {print $3}')
sudo -u postgres psql -p "$PGPORT" -d radio -c "DROP EXTENSION IF EXISTS pg_clerk" 2>/dev/null || true
cat > "/etc/postgresql/$PG_VERSION/radio/pg_hba.conf" <<EOF
local   all     postgres                    peer
local   radio   radio_app                   scram-sha-256
host    radio   radio_app    0.0.0.0/0    scram-sha-256
local   all     all                         reject
EOF
chown postgres:postgres "/etc/postgresql/$PG_VERSION/radio/pg_hba.conf"
chmod 0640 "/etc/postgresql/$PG_VERSION/radio/pg_hba.conf"
sed -i "s/^#listen_addresses.*/listen_addresses = '*'/" "/etc/postgresql/$PG_VERSION/radio/postgresql.conf"
grep -q "^listen_addresses" "/etc/postgresql/$PG_VERSION/radio/postgresql.conf" || echo "listen_addresses = '*'" >> "/etc/postgresql/$PG_VERSION/radio/postgresql.conf"
pg_ctlcluster "$PG_VERSION" radio reload
if sudo -u postgres psql -p "$PGPORT" -tc "SELECT 1 FROM pg_roles WHERE rolname='radio_app'" | grep -q 1; then
    sudo -u postgres psql -p "$PGPORT" -c "ALTER ROLE radio_app PASSWORD '$PG_PASSWORD'"
else
    sudo -u postgres psql -p "$PGPORT" -c "CREATE ROLE radio_app LOGIN PASSWORD '$PG_PASSWORD'"
fi
sudo -u postgres psql -p "$PGPORT" -tc "SELECT 1 FROM pg_database WHERE datname='radio'" | grep -q 1 ||
    sudo -u postgres createdb -p "$PGPORT" -O radio_app radio
sudo -u postgres psql -p "$PGPORT" -d radio -f "$ROOT/sql/001_init.sql"
sudo -u postgres psql -p "$PGPORT" -d radio -c \
    "ALTER TABLE public.correspondents, public.requests, public.schedules, public.secret_locker, public.stations OWNER TO radio_app;
     ALTER SEQUENCE public.correspondents_id_seq, public.schedules_id_seq, public.secret_locker_id_seq, public.stations_id_seq OWNER TO radio_app;"
sudo -u postgres psql -p "$PGPORT" -d radio -c "GRANT SELECT,INSERT ON ALL TABLES IN SCHEMA public TO radio_app"
sudo -u postgres psql -p "$PGPORT" -d radio -c "GRANT USAGE,SELECT ON ALL SEQUENCES IN SCHEMA public TO radio_app"
sudo -u postgres psql -p "$PGPORT" -d radio -c "REVOKE UPDATE,DELETE,TRUNCATE ON ALL TABLES IN SCHEMA public FROM radio_app"

cat > /etc/radio/radio.env <<EOF
RADIO_LISTEN=0.0.0.0:8080
RADIO_HOME=/var/lib/radio
RADIO_SPOOL=/var/spool/radio/inbox
RADIO_CORE_SOCKET=/run/radio/core.sock
RADIO_PG_DSN=host=/var/run/postgresql port=$PGPORT user=radio_app password=$PG_PASSWORD dbname=radio
RADIO_HMAC_SECRET=$HMAC_SECRET
EOF
chown root:radio /etc/radio/radio.env
chmod 0640 /etc/radio/radio.env
echo "==> systemd, udev, sysctl"
grep -q "radiouzel.cup" /etc/hosts 2>/dev/null || \
    echo "127.0.0.1 radiouzel.cup" >> /etc/hosts
install -d -m 0755 /etc/nginx/ssl
install -m 0644 "$ROOT/deploy/ssl/radiouzel.cup.crt" /etc/nginx/ssl/radiouzel.cup.crt
install -m 0600 "$ROOT/deploy/ssl/radiouzel.cup.key" /etc/nginx/ssl/radiouzel.cup.key
install -d -m 0755 /etc/nginx/sites-available /etc/nginx/sites-enabled
tee /etc/nginx/sites-available/radiouzel << 'NGINXCONF'
server {
    listen 8443 ssl;
    server_name radiouzel.cup;
    client_max_body_size 10m;
    ssl_certificate /etc/nginx/ssl/radiouzel.cup.crt;
    ssl_certificate_key /etc/nginx/ssl/radiouzel.cup.key;
    ssl_protocols TLSv1.2 TLSv1.3;
    location / {
        proxy_pass http://127.0.0.1:8080;
        proxy_set_header Host \$host;
        proxy_set_header X-Real-IP \$remote_addr;
    }
}
NGINXCONF
ln -sf /etc/nginx/sites-available/radiouzel /etc/nginx/sites-enabled/radiouzel
rm -f /etc/nginx/sites-enabled/default
nginx -t 2>/dev/null && systemctl reload nginx 2>/dev/null || true
sed -e "s/@PG_VERSION@/$PG_VERSION/" -e "s/@PG_PORT@/$PGPORT/" \
    "$ROOT/deploy/pgclerk.service" > /etc/systemd/system/pgclerk.service
for u in txmon radiocored radio-api; do cp "$ROOT/deploy/$u.service" /etc/systemd/system/; done
cp "$ROOT/deploy/udev/99-txmon.rules" /etc/udev/rules.d/
cp "$ROOT/deploy/sysctl/99-radio.conf" /etc/sysctl.d/
modprobe txmon || { rmmod txmon 2>/dev/null || true; insmod /lib/modules/"$(uname -r)"/extra/txmon.ko; }
udevadm control --reload-rules && udevadm trigger || true
sysctl --system >/dev/null

echo "==> asterisk"
install -d -m 0755 /var/lib/asterisk/sounds/radio
DEBIAN_FRONTEND=noninteractive apt-get install -y -qq espeak-ng sox >/dev/null 2>&1 || true
PROMPT_DIR=$(mktemp -d /tmp/radio-prompts.XXXXXX)
gen_prompt() {
    espeak-ng -v ru -s 130 -p 20 -a 180 -w "$PROMPT_DIR/tmp.wav" "$2" 2>/dev/null
    sox "$PROMPT_DIR/tmp.wav" -r 8000 -c 1 "$PROMPT_DIR/$1.wav" 2>/dev/null
}
gen_prompt menu "Радиоузел. Для оставления заявки нажмите один. Для прослушивания эфира нажмите два. Для редакции нажмите три. Для частот нажмите четыре. Для службы поддержки города нажмите восемь."
gen_prompt welcome "Добро пожаловать на радиотрансляционный узел."
gen_prompt record "Говорите после сигнала. Запись до тридцати секунд."
gen_prompt pin "Введите пин редактора"
gen_prompt granted "Доступ разрешён"
gen_prompt goodbye "Спасибо за звонок"
gen_prompt frequencies "Частота вещания сто один и семь мегагерц. Мощность передатчика восемьсот пятьдесят ватт."
gen_prompt messageid "Введите номер заявки"
sox -n -b 16 -r 8000 -c 1 "$PROMPT_DIR/support-code-short.wav" synth 0.25 sine 880 vol 0.4 2>/dev/null
cp "$PROMPT_DIR"/*.wav /var/lib/asterisk/sounds/radio/
espeak-ng -v ru -s 110 -p 15 -a 150 -w "$PROMPT_DIR/carrier_tmp.wav" "Это радиотрансляционный узел. В настоящий момент идёт тестовая передача." 2>/dev/null
sox "$PROMPT_DIR/carrier_tmp.wav" -r 8000 -c 1 "$PROMPT_DIR/carrier.wav" 2>/dev/null
install -d -m 0755 /opt/radio/sounds/air
cp "$PROMPT_DIR/carrier.wav" /opt/radio/sounds/air/
rm -rf -- "$PROMPT_DIR"
PROMPT_DIR=
install -d -m 0755 /usr/share/asterisk/sounds/radio
cp /opt/radio/sounds/*.wav /usr/share/asterisk/sounds/radio/
cp "$ROOT/deploy/asterisk/extensions.conf" /etc/asterisk/extensions.conf
cp "$ROOT/deploy/asterisk/pjsip.conf" /etc/asterisk/pjsip.conf
cp "$ROOT/deploy/asterisk/musiconhold.conf" /etc/asterisk/musiconhold.conf
chown asterisk:asterisk /etc/asterisk/extensions.conf \
    /etc/asterisk/pjsip.conf /etc/asterisk/musiconhold.conf
chmod 0640 /etc/asterisk/extensions.conf \
    /etc/asterisk/pjsip.conf /etc/asterisk/musiconhold.conf
systemctl enable --now pgclerk radiocored radio-api txmon >/dev/null
systemctl restart asterisk || true

echo "==> done; api on :8080, sip on :5060/udp"
