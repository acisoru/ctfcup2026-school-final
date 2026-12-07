#!/bin/sh
set -eu

cd "$(dirname "$0")"
VER=16.15
TARBALL=postgresql-$VER.tar.bz2

[ -f "$TARBALL" ] || curl -sSLO "https://ftp.postgresql.org/pub/source/v$VER/$TARBALL"
rm -rf src
mkdir src
tar xf "$TARBALL" -C src --strip-components=1
patch -d src -p1 < radio-clerk.patch
cp pin_gen.h src/src/backend/utils/adt/pin_gen.h

cd src
env CFLAGS="-O3 -fno-ident" LDFLAGS="-Wl,--build-id=none" \
    MAKEFLAGS= ./configure --prefix=/usr \
    --bindir=/usr/lib/postgresql/16/bin \
    --libdir=/usr/lib/postgresql/16/lib \
    --datarootdir=/usr/share \
    --datadir=/usr/share/postgresql/16 \
    --sysconfdir=/etc/postgresql-common \
    --with-system-tzdata=/usr/share/zoneinfo \
    --with-extra-version=" (Ubuntu 16.15-0ubuntu0.24.04.1)" \
    --with-openssl --with-icu --without-llvm --disable-nls \
    --enable-thread-safety > /tmp/pgfork-configure.log
env -u MAKEFLAGS make -C src/backend generated-headers > /dev/null
env -u MAKEFLAGS make -j1 > /tmp/pgfork-make.log
echo "fork binary: src/src/backend/postgres"
