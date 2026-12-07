#!/usr/bin/env bash
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
export RELDIR="$root/releases"
if [[ -n "${AETHER_STATE_DIR:-}" && ! "$RELDIR" -ef "$AETHER_STATE_DIR" ]]; then
    mkdir -p "$AETHER_STATE_DIR"
    cp -an "$RELDIR"/. "$AETHER_STATE_DIR"/
    rm -rf "$RELDIR"
    ln -s "$AETHER_STATE_DIR" "$RELDIR"
fi
export AETHER_RELEASES_DIR="$RELDIR"
export AETHER_MNESIA_DIR="${AETHER_MNESIA_DIR:-$root/data/mnesia}"

reconcile() {
    erl -noshell -noinput -pa "$root/lib/aether-0.1.0/ebin" \
        -s aether_upgrade_journal reconcile -s init stop
}

if [[ -f "$RELDIR/upgrade.pending" || ! -s "$RELDIR/start_erl.data" || ! -s "$RELDIR/RELEASES" ]]; then
    reconcile
fi

retried=0
while true; do
    read -r erts version <<<"$(<"$RELDIR/start_erl.data")"
    [[ "$version" == v1 || "$version" == v2 ]]
    if [[ -f "$RELDIR/upgrade.failed" ]]; then
        export AETHER_UPGRADE_FAILED=1
    else
        unset AETHER_UPGRADE_FAILED
    fi
    erl -boot "$RELDIR/$version/start" -boot_var AETHER_LIB "$root/lib" \
        -noshell -noinput "$@" &
    child=$!
    trap 'kill -TERM "$child" 2>/dev/null || true; wait "$child" || true; exit 143' TERM INT
    rc=0
    wait "$child" || rc=$?
    trap - TERM INT
    if [[ -f "$RELDIR/upgrade.pending" ]]; then
        reconcile
        [[ "$rc" != 0 && "$retried" == 0 ]] || exit "$rc"
    elif [[ "$version" == v1 && "$rc" == 75 && "$retried" == 0 && ! -f "$RELDIR/upgrade.failed" ]]; then
        touch "$RELDIR/upgrade.failed"
        sync --file-system "$RELDIR"
    else
        exit "$rc"
    fi
    retried=1
done
