#!/usr/bin/env bash
# Tag the built plugin image with the next x.y.z-b and push it to Quay.

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck disable=SC1091
source "${SCRIPT_DIR}/lib.sh"

usage() {
  cat <<EOF
Usage: $(basename "$0") [--config FILE] [--plugin-image IMAGE]

Allocate the next x.y.z-b tag from the target Quay repository and push
the plugin image.

The source image is --plugin-image, PLUGIN_IMAGE, or the last image
written by make build (.build/plugin-image).

Options:
  --config FILE         Path to build-config.yaml (default: ${DEFAULT_CONFIG})
  --plugin-image IMAGE  Plugin image to push (repo:tag)
  -h, --help            Show this help
EOF
}

ALLOW_PLUGIN_IMAGE=1
parse_common_args "$@"
load_config "${CONFIG_PATH}"
require_secrets "${QUAY_SECRET_VAR}"
src="$(resolve_plugin_image)"
IMAGE_TAG="$(next_image_tag)"
dest="${QUAY_REPOSITORY}:${IMAGE_TAG}"
engine_retag "${src}" "${dest}"
push_plugin_image "${IMAGE_TAG}"
record_plugin_image "${IMAGE_TAG}"
log "published ${dest}"
