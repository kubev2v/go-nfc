#!/usr/bin/env bash
# Load the plugin image into nbdkit-server and run nbdkit nfc --dump-plugin.

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck disable=SC1091
source "${SCRIPT_DIR}/lib.sh"

usage() {
  cat <<EOF
Usage: $(basename "$0") [--config FILE] [--plugin-image IMAGE]

Build Containerfile-test from a plugin image and run
nbdkit nfc --dump-plugin.

The plugin image is --plugin-image, PLUGIN_IMAGE, or the last image
written by make build (.build/plugin-image).

Options:
  --config FILE         Path to build-config.yaml (default: ${DEFAULT_CONFIG})
  --plugin-image IMAGE  Plugin image (repo:tag)
  -h, --help            Show this help
EOF
}

ALLOW_PLUGIN_IMAGE=1
parse_common_args "$@"
load_config "${CONFIG_PATH}"
resolve_authfile || true
PLUGIN_REF="$(resolve_plugin_image)"
run_plugin_test "${PLUGIN_REF}"
log "plugin test passed (${PLUGIN_REF})"
