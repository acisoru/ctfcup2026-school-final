#!/bin/sh
set -eu
cd "$(dirname "$0")"
out="${1:-../../release/g1/firmware.wasm}"
clang --target=wasm32-wasip1 -O2 -fno-builtin -nostdlib \
  -Wl,--entry=_start -Wl,--export=_start -o "$out" grid.c
