FROM rust:1-bookworm AS validator
WORKDIR /build/validator

COPY validator/ ./
RUN cargo build --release --locked

FROM erlang:29@sha256:a78e8a76fcd0618410c9b7590616c386d404278aa61d50b255f463912f2b80a5 AS erlang
WORKDIR /build

COPY rebar.config rebar.lock ./
COPY apps/ ./apps/
COPY priv/appups/ ./appups/
COPY --from=validator /build/validator/target/release/aether_validator_cli ./apps/aether/priv/aether_validator_cli

RUN mkdir -p apps/aether/ebin \
 && cp appups/aether-0.1.0.appup apps/aether/ebin/aether.appup \
 && rebar3 as v1 release -o /opt \
 && sed -i 's/{vsn, "0.1.0"}/{vsn, "0.2.0"}/' apps/aether/src/aether.app.src \
 && cp appups/aether-0.2.0.appup apps/aether/ebin/aether.appup \
 && rebar3 as v2 relup -o /opt -n aether -v v2 -u v1 \
 && sed -i 's/{vsn, "0.2.0"}/{vsn, "0.1.0"}/' apps/aether/src/aether.app.src \
 && cp appups/aether-0.1.0.appup apps/aether/ebin/aether.appup \
 && rebar3 as v1 relup -o /opt -n aether -v v1 -u v2 \
 && erl -noshell -pa /opt/aether/lib/aether-0.1.0/ebin -s aether_upgrade_journal build_boot -s init stop

FROM erlang:29-slim@sha256:548fb8fa9e0d627a1c58e398e949d68c46465f766ee5eac3ea406a861764f072
WORKDIR /opt/aether

RUN apt-get update \
 && apt-get install -y --no-install-recommends bubblewrap util-linux openssl bash \
 && rm -rf /var/lib/apt/lists/* \
 && useradd --system --uid 10001 --home-dir /opt/aether aether \
 && mkdir -p /data /opt/aether \
 && chown aether:aether /data /opt/aether

COPY --from=erlang --chown=aether:aether /opt/aether/ ./
COPY --chmod=755 docker/start_release.sh docker/healthcheck.escript ./bin/
COPY --chown=aether:aether --chmod=600 docker/certs/server.key ./docker/certs/server.key
COPY --chown=aether:aether --chmod=644 docker/certs/server.crt docker/certs/ca.crt ./docker/certs/

RUN chmod 755 docker docker/certs

ENV AETHER_PORT=6769 \
    AETHER_MNESIA_DIR=/data/mnesia \
    AETHER_STATE_DIR=/data/releases \
    AETHER_CERT_FILE=/opt/aether/docker/certs/server.crt \
    AETHER_KEY_FILE=/opt/aether/docker/certs/server.key

USER aether
VOLUME /data
EXPOSE 6769

HEALTHCHECK --interval=10s --timeout=10s --start-period=30s --retries=3 \
    CMD ["escript", "/opt/aether/bin/healthcheck.escript"]
ENTRYPOINT ["/opt/aether/bin/start_release.sh"]
