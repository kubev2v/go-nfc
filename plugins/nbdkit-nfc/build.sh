#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
PLUGIN_DIR="$(cd "$(dirname "$0")" && pwd)"
OUT="${1:-${PLUGIN_DIR}/nbdkit-nfc-plugin.so}"

export PKG_CONFIG_PATH="${PLUGIN_DIR}/pkgconfig${PKG_CONFIG_PATH:+:$PKG_CONFIG_PATH}"

if ! pkg-config --exists nbdkit 2>/dev/null; then
  echo "pkg-config not found or the bundled nbdkit.pc is broken." >&2
  echo "The headers are vendored: expected ${PLUGIN_DIR}/include/nbdkit-plugin.h" >&2
  exit 1
fi

version="$(git describe --tags --always --dirty)"

cd "${PLUGIN_DIR}"
go build -buildmode=c-shared -ldflags="-X main.version=$version" -o "${OUT}" .

echo "built ${OUT}"
