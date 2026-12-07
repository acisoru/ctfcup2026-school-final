CC      ?= cc
CFLAGS  ?= -O3 -flto -fno-plt -fno-ident -Wall -Wextra -Werror \
           -Wno-unused-command-line-argument -fPIE \
           -fstack-protector-strong -D_FORTIFY_SOURCE=3 -D_GNU_SOURCE
LDFLAGS ?= -flto -pie -Wl,-z,relro,-z,now -Wl,--build-id=none -s
PREFIX  ?= /opt/radio

BIN := radiocored
SRC := src/main.c src/rvm.c src/plst.c src/txmon.c
HDR := src/rvm.h src/plst.h src/txmon.h

all: $(BIN)

$(BIN): $(SRC) $(HDR)
	$(CC) $(CFLAGS) -o $@ $(SRC) $(LDFLAGS)

install: $(BIN)
	install -D -m 0755 $(BIN) $(DESTDIR)$(PREFIX)/bin/$(BIN)

clean:
	rm -f $(BIN)

.PHONY: all install clean
