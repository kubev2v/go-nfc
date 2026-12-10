#!/usr/bin/env bash
# Build the nbdkit-nfc plugin image from the current repository. Does not
# push or test.
#
# The image build is self-contained: the plugin's Go dependencies and the
# nbdkit headers are vendored in the repository (plugins/nbdkit-nfc/
# {vendor,include}), so the container only installs the compiler toolchain.
# In a Konflux hermetic build every RPM comes from the content prefetched
# out of build/rpms.lock.yaml; locally the RPMs come from the configured
# repositories (the public UBI repos cover them all).

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck disable=SC1091
source "${SCRIPT_DIR}/lib.sh"

usage() {
  cat <<EOF
Usage: $(basename "$0") [--config FILE]

Build the nbdkit-nfc plugin image from the current repository
(the build context is the repository root, the recipe is
${CONTAINERFILE}). The image is not pushed.

Options:
  --config FILE   Path to build-config.yaml (default: ${DEFAULT_CONFIG})
  -h, --help      Show this help
EOF
}

parse_common_args "$@"
load_config "${CONFIG_PATH}"
NFC_PLUGIN_REF="$(repo_ref)"
NFC_PLUGIN_COMMIT="$(repo_commit)"
IMAGE_TAG="${IMAGE_VERSION}-build"
build_plugin_image "${IMAGE_TAG}"
log "built ${QUAY_REPOSITORY}:${IMAGE_TAG} (ref ${NFC_PLUGIN_REF}, commit ${NFC_PLUGIN_COMMIT})"
