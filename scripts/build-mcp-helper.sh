#!/usr/bin/env bash
# Stage the natcatty-mcp stdio helper into MyGo's per-platform resource tree.
#
# MyGo copies resources/<goos>-<arch>/ into the matching desktop artifact:
# Contents/Resources on macOS, next to the executable on Windows and Linux. The
# helper must be staged before `go tool mygo build` because MyGo snapshots the
# resource tree while packaging each target.
#
# Usage:
#   scripts/build-mcp-helper.sh [--version VERSION] [--platform goos/goarch]...
#
# --version stamps internal/buildinfo.Version into the helper (it defaults to
# "dev"). --platform may be repeated; without it every desktop target is
# staged. CGO is disabled and the binary is trimmed and stripped, matching the
# release build. A console subsystem is kept: the helper speaks MCP on stdio.
set -euo pipefail

version=""
platforms=()

while [ "$#" -gt 0 ]; do
  case "$1" in
    --version)
      [ "$#" -ge 2 ] || { echo "build-mcp-helper: --version needs a value" >&2; exit 2; }
      version="$2"
      shift 2
      ;;
    --platform)
      [ "$#" -ge 2 ] || { echo "build-mcp-helper: --platform needs goos/goarch" >&2; exit 2; }
      platforms+=("$2")
      shift 2
      ;;
    -h | --help)
      sed -n '2,20p' "$0" | sed 's/^# \{0,1\}//'
      exit 0
      ;;
    *)
      echo "build-mcp-helper: unknown argument $1" >&2
      exit 2
      ;;
  esac
done

if [ "${#platforms[@]}" -eq 0 ]; then
  platforms=(darwin/arm64 darwin/amd64 windows/amd64 linux/amd64 linux/arm64)
fi

ldflags="-s -w"
if [ -n "${version}" ]; then
  ldflags="${ldflags} -X github.com/mslxl/natcatty/internal/buildinfo.Version=${version}"
fi

for target in "${platforms[@]}"; do
  goos="${target%%/*}"
  arch="${target##*/}"
  if [ -z "${goos}" ] || [ -z "${arch}" ] || [ "${goos}" = "${target}" ]; then
    echo "build-mcp-helper: ${target} is not goos/goarch" >&2
    exit 2
  fi
  case "${goos}" in
    darwin | linux | windows) ;;
    *)
      echo "build-mcp-helper: unsupported desktop target ${target}" >&2
      exit 2
      ;;
  esac
  extension=""
  if [ "${goos}" = "windows" ]; then
    extension=".exe"
  fi
  out="resources/${goos}-${arch}/natcatty-mcp${extension}"
  mkdir -p "$(dirname "${out}")"
  echo "staging ${out}"
  # The repo justfile exports CGO_ENABLED=1 for the lens decoders; the helper
  # never uses cgo, so override it and keep the binary portable.
  CGO_ENABLED=0 GOOS="${goos}" GOARCH="${arch}" \
    go build -trimpath -ldflags "${ldflags}" -o "${out}" ./cmd/natcatty-mcp
  test -s "${out}"
done
