#!/usr/bin/env bash
set -eu

here=$(cd "$(dirname "$0")" && pwd)
tinygo=${TINYGO:-tinygo}
wasm_opt=${WASM_OPT:-$(command -v wasm-opt || true)}
if [ -z "$wasm_opt" ]; then
  echo "build.sh: wasm-opt not found; enter the Nix dev shell or set WASM_OPT" >&2
  exit 1
fi

(
  cd "$here"
  GOFLAGS="${GOFLAGS:+$GOFLAGS }-buildvcs=false" \
    "$tinygo" build -target "$here/target.json" -no-debug -opt=z \
    -buildvcs=false -trimpath -o "$here/plugin.raw.wasm" ./cmd/guest
)

"$wasm_opt" \
  --remove-exports='syscall.seek,fminimum,fminimumf,fmaximum,fmaximumf,f32.min,f32.max,f64.min,f64.max' \
  -o "$here/plugin.wasm" "$here/plugin.raw.wasm"
rm -f "$here/plugin.raw.wasm"

if command -v sha256sum >/dev/null 2>&1; then
  sum=$(sha256sum "$here/plugin.wasm" | cut -d' ' -f1)
else
  sum=$(shasum -a 256 "$here/plugin.wasm" | cut -d' ' -f1)
fi
echo "plugin.wasm sha256: $sum"
