PREFIX ?= /opt/radio
DIST := dist/radio-dist
DIST_TGZ := dist/radio-dist.tar.gz

.PHONY: all clean install prompts secrets dist

all:
	$(MAKE) -C radiocored all
	$(MAKE) -C txmon all
	$(MAKE) -C radio-api release

release:
	$(MAKE) -C radiocored all
	$(MAKE) -C txmon all
	$(MAKE) -C radio-api release

prompts:
	go run ./tools/gen_prompts.go deploy/sounds

secrets:
	@if [ -f shared-aead-key.env ]; then \
		set -a; . ./shared-aead-key.env; set +a; \
	fi; \
	go run ./tools/gensecrets -env secrets.env -header pgfork/pin_gen.h

dist: secrets
	$(MAKE) -C radiocored
	$(MAKE) -C txmon txmon.ko
	$(MAKE) -C radio-api RADIO_AEAD_KEY=$$(. ./secrets.env && printf %s "$$RADIO_AEAD_KEY") release
	sh pgfork/build.sh
	go run ./tools/gen_prompts.go deploy/sounds
	rm -rf dist-vendor
	cd radio-api && cargo vendor ../dist-vendor >/dev/null
	rm -rf dist
	install -d $(DIST)/bin $(DIST)/sql $(DIST)/deploy/udev $(DIST)/deploy/sysctl \
		$(DIST)/deploy/asterisk $(DIST)/sounds/air \
		$(DIST)/radio-api/src $(DIST)/radio-api/.cargo $(DIST)/radio-api/vendor
	install -m 0755 radiocored/radiocored $(DIST)/bin/radiocored
	install -m 0644 txmon/txmon.ko $(DIST)/bin/txmon.ko
	install -m 0755 pgfork/src/src/backend/postgres $(DIST)/bin/postgres
	go build -trimpath -buildvcs=false -ldflags='-s -w -buildid=' \
		-o $(DIST)/bin/supportagi ./tools/supportagi
	strip $(DIST)/bin/radiocored
	strip --strip-debug $(DIST)/bin/txmon.ko
	strip $(DIST)/bin/postgres
	install -m 0644 radio-api/Cargo.toml radio-api/Cargo.lock $(DIST)/radio-api/
	install -m 0644 radio-api/build.rs $(DIST)/radio-api/
	install -m 0644 radio-api/src/*.rs $(DIST)/radio-api/src/
	install -d $(DIST)/radio-api/static
	install -m 0644 radio-api/static/index.html $(DIST)/radio-api/static/
	printf '[source.crates-io]\nreplace-with = "vendored-sources"\n\n[source.vendored-sources]\ndirectory = "vendor"\n' \
		> $(DIST)/radio-api/.cargo/config.toml
	cp -R dist-vendor/. $(DIST)/radio-api/vendor/
	find $(DIST) \( -type f -o -type l \) \( -iname '*.md' -o -iname '*.markdown' \) -delete
	. ./secrets.env && printf 'RADIO_AEAD_KEY=%s\n' "$$RADIO_AEAD_KEY" > $(DIST)/build.env
	install -m 0644 pgfork/sql/001_init.sql $(DIST)/sql/
	install -m 0755 deploy/install.sh $(DIST)/install.sh
	install -m 0644 deploy/txmon.service deploy/radiocored.service \
		deploy/radio-api.service deploy/pgclerk.service $(DIST)/deploy/
	install -m 0644 deploy/udev/99-txmon.rules $(DIST)/deploy/udev/
	install -m 0644 deploy/sysctl/99-radio.conf $(DIST)/deploy/sysctl/
	install -m 0644 deploy/asterisk/extensions.conf deploy/asterisk/pjsip.conf \
		deploy/asterisk/musiconhold.conf $(DIST)/deploy/asterisk/
	install -d $(DIST)/deploy/ssl
	install -m 0644 deploy/ssl/radiouzel.cup.crt deploy/ssl/radiouzel.cup.key $(DIST)/deploy/ssl/
	cp deploy/sounds/*.wav $(DIST)/sounds/
	cp deploy/sounds/air/*.wav $(DIST)/sounds/air/
	chmod 0600 $(DIST)/build.env
	tar -C dist -czf $(DIST_TGZ) radio-dist
	@if tar -tzf $(DIST_TGZ) | grep -Eiq '\.(md|markdown)$$'; then \
		echo "Markdown files are forbidden in $(DIST_TGZ)" >&2; exit 1; \
	fi
	@echo "dist package: $(DIST_TGZ)"

install:
	$(MAKE) -C radiocored install DESTDIR=$(DESTDIR)
	$(MAKE) -C txmon install DESTDIR=$(DESTDIR)
	install -D -m 0755 radio-api/target/release/radio-api $(DESTDIR)$(PREFIX)/bin/radio-api

clean:
	$(MAKE) -C radiocored clean
	$(MAKE) -C txmon clean
	$(MAKE) -C radio-api clean
