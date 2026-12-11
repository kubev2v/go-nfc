#!/usr/bin/env bash
# Re-vendor the nbdkit sources committed in this repository:
#
#   plugins/nbdkit-nfc/vendor/   Go dependencies of the plugin module,
#                                including the nbdkit golang bindings
#                                (libguestfs.org/nbdkit).
#   plugins/nbdkit-nfc/include/  the nbdkit C plugin headers.
#
# Why a pinned nbdkit: the plugin uses golang bindings APIs that only exist
# from upstream nbdkit 1.49 on (nbdkit.ReadPassword, nbdkit.ParseBool,
# nbdkit.Extent). RHEL 10 / UBI 10 ships nbdkit 1.47.6 and released Fedora
# branches carry 1.48.1 (and the Go module proxy only serves release tags),
# so 1.49.x can only come from a rawhide build. koji keeps every package
# build forever, so the source RPM of the exact nbdkit the vendoring came
# from is pinned by URL + checksum below. This script is the only place
# that still knows where the vendored material came from - image and local
# builds never touch the SRPM.
#
# Moving to a newer nbdkit (version >= 1.49):
#   1. pick a build from https://kojipkgs.fedoraproject.org/packages/nbdkit/
#   2. update NBDKIT_SRPM_URL and NBDKIT_SRPM_SHA256 below,
#   3. run `make -C build vendor`,
#   4. review the vendor/ and include/ diffs and commit them together with
#      the script change.
#
# A run needs internet access (the pinned SRPM plus the Go module proxy for
# the non-replaced requirements of the plugin module), Go, and the usual RPM
# packaging tools.

set -euo pipefail

NBDKIT_SRPM_URL="https://kojipkgs.fedoraproject.org/packages/nbdkit/1.49.3/1.fc46/src/nbdkit-1.49.3-1.fc46.src.rpm"
NBDKIT_SRPM_SHA256="f947f855e3bb28c814b2a01fd7d42b426e6265ae78c24573ec81edba9b870c6c"

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck disable=SC1091
source "${SCRIPT_DIR}/lib.sh"

usage() {
  cat <<EOF
Usage: $(basename "$0")

Re-vendor the nbdkit golang bindings and C plugin headers committed in this
repository (plugins/nbdkit-nfc/{vendor,include}) from the source RPM pinned
at the top of the script. Also re-snapshots the repository's own packages
into vendor/ (go mod vendor).

Procedure for moving to a newer nbdkit: update the URL and checksum at the
top of $(basename "$0"), run it, review the vendor/ and include/ diffs, and
commit everything together.
EOF
}

if [[ "${1:-}" == "-h" || "${1:-}" == "--help" ]]; then
  usage
  exit 0
fi
if [[ $# -ne 0 ]]; then
  usage >&2
  die "unexpected argument: $1"
fi

for tool in go curl sha256sum tar rpm2cpio cpio; do
  command -v "${tool}" >/dev/null 2>&1 || die "need ${tool} in PATH"
done

PLUGIN_DIR="${REPO_ROOT}/plugins/nbdkit-nfc"
[[ -f "${PLUGIN_DIR}/go.mod" ]] || die "expected the plugin module at ${PLUGIN_DIR}"

# plugins/nbdkit-nfc/go.mod resolves the bindings through
#   replace libguestfs.org/nbdkit => ../../../nbdkit/...
# so the pinned sources have to sit next to this repository for go mod
# vendor to pick them up. Provision that tree from the pinned SRPM, guarded
# by a marker so the cleanup below can never delete anything it did not
# create.
#
# (If you keep a persistent nbdkit checkout there for development - see
# the plugin README - this script refuses to run; plain
# `go mod vendor` in plugins/nbdkit-nfc does the same refresh without
# the download. Keep that checkout at the pinned version.)
TREE="${REPO_ROOT}/../nbdkit"
MARKER=".vendored-by-vendor-nbdkit-sh"
[[ ! -e "${TREE}" ]] || die "${TREE} already exists - move it away and re-run, or keep it and run go mod vendor in plugins/nbdkit-nfc yourself"

work="$(mktemp -d)"
cleanup() {
  rm -rf "${work}"
  if [[ -f "${TREE}/${MARKER}" ]]; then
    rm -rf "${TREE}"
  fi
}
trap cleanup EXIT

log "fetching ${NBDKIT_SRPM_URL}"
curl -fsSL "${NBDKIT_SRPM_URL}" -o "${work}/nbdkit.src.rpm"
echo "${NBDKIT_SRPM_SHA256}  ${work}/nbdkit.src.rpm" \
  | sha256sum --check --strict --status \
  || die "checksum mismatch: expected ${NBDKIT_SRPM_SHA256}"

log "unpacking the nbdkit source tree"
(cd "${work}" && rpm2cpio nbdkit.src.rpm | cpio -idm --quiet)
tarball="$(echo "${work}"/nbdkit-*.tar.gz)"
[[ -f "${tarball}" ]] || die "no nbdkit tarball inside the source RPM"
tree_src="$(tar -tzf "${tarball}" | sed -n '1s,/.*$,,p')"
[[ -n "${tree_src}" ]] || die "could not determine the source tree directory inside ${tarball}"
tar -C "${work}" -xzf "${tarball}"
mv "${work}/${tree_src}" "${TREE}"
touch "${TREE}/${MARKER}"

log "running go mod tidy && go mod vendor (bindings + repository snapshots)"
# tidy is a no-op for plain library edits (verified), and it is what keeps
# the plugin's go.mod/go.sum correct when the library's requirements moved.
(cd "${PLUGIN_DIR}" && go mod tidy && go mod vendor)

log "copying the plugin headers from ${TREE}/include"
mkdir -p "${PLUGIN_DIR}/include"
for header in nbdkit-plugin.h nbdkit-common.h nbdkit-version.h; do
  cp "${TREE}/include/${header}" "${PLUGIN_DIR}/include/${header}"
done

version="$(sed -n 's/^Version: //p' "${work}"/nbdkit.spec | head -n1)"
log "vendored from nbdkit ${version:-unknown}"
git -C "${REPO_ROOT}" status --short -- plugins/nbdkit-nfc/vendor plugins/nbdkit-nfc/include
echo "review the diffs and commit them together with any pin change in $(basename "$0")"
