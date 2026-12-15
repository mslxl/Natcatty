#!/usr/bin/env bash
set -eu

here=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$here/../../.." && pwd)
clang=${CLANG:-${NATCATTY_CLANG:-clang}}
lld=${WASM_LD:-${NATCATTY_WASM_LD:-$(command -v wasm-ld || true)}}
if [ -z "$lld" ]; then
  echo "build.sh: wasm-ld not found; enter the Nix dev shell or set WASM_LD" >&2
  exit 1
fi

"$clang" --target=wasm32 -O2 -nostdlib -ffreestanding -fno-builtin \
  -fuse-ld="$lld" -I"$root/sdk/c" \
  -Wl,--no-entry -Wl,--export-memory \
  -Wl,--initial-memory=262144 -Wl,--max-memory=67108864 \
  -o "$here/plugin.wasm" "$here/src/main.c" "$root/sdk/c/natcatty_v1.c"

shasum -a 256 "$here/plugin.wasm"
