#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
PLUGIN_DIR="$(cd "$(dirname "$0")" && pwd)"
OUT="${1:-${PLUGIN_DIR}/nbdkit-nfc-plugin.so}"

export PKG_CONFIG_PATH="${PLUGIN_DIR}/pkgconfig${PKG_CONFIG_PATH:+:$PKG_CONFIG_PATH}"

if ! pkg-config --exists nbdkit 2>/dev/null; then
  echo "nbdkit headers not found. Clone nbdkit next to go-nfc or install nbdkit-devel." >&2
  echo "Expected: ${PLUGIN_DIR}/../../../../nbdkit/include/nbdkit-plugin.h" >&2
  exit 1
fi

version="$(git describe --tags --always --dirty)"

cd "${PLUGIN_DIR}"
go build -buildmode=c-shared -ldflags="-X main.version=$version" -o "${OUT}" .

echo "built ${OUT}"
