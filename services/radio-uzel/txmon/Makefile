obj-m += txmon.o
ccflags-y += -O3 -fno-ident

KDIR ?= /lib/modules/$(shell uname -r)/build
PREFIX ?= /opt/radio

all: txmon.ko poc

txmon.ko: txmon.c
	$(MAKE) -C $(KDIR) M=$(CURDIR) modules

 poc: poc.c
	$(CC) -O2 -Wall -Wextra -o poc poc.c

clean:
	$(MAKE) -C $(KDIR) M=$(CURDIR) clean
	rm -f poc

install: txmon.ko
	install -D -m 0644 txmon.ko
	strip --strip-debug txmon.ko $(DESTDIR)$(PREFIX)/bin/txmon.ko

.PHONY: all clean install
