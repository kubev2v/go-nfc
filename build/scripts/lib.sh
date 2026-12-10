#!/usr/bin/env bash
# Shared helpers for build.sh, test.sh, and push.sh.

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
REPO_ROOT="$(cd "${ROOT_DIR}/.." && pwd)"
DEFAULT_CONFIG="${ROOT_DIR}/build-config.yaml"
CONTAINERFILE="${ROOT_DIR}/Containerfile"
TEST_CONTAINERFILE="${ROOT_DIR}/Containerfile-test"
PLUGIN_IMAGE_REF="${ROOT_DIR}/.build/plugin-image"
TEST_IMAGE="localhost/nbdkit-nfc-test:local"


log() { printf '==> %s\n' "$*"; }
err() { printf 'error: %s\n' "$*" >&2; }
die() { err "$*"; exit 1; }

CONFIG_PATH="${NFC_BUILD_CONFIG:-${DEFAULT_CONFIG}}"
PLUGIN_IMAGE_ARG=""

parse_common_args() {
  CONFIG_PATH="${NFC_BUILD_CONFIG:-${DEFAULT_CONFIG}}"
  PLUGIN_IMAGE_ARG=""
  while [[ $# -gt 0 ]]; do
    case "$1" in
      --config)
        [[ $# -ge 2 ]] || die "--config requires a path"
        CONFIG_PATH="$2"
        shift 2
        ;;
      --plugin-image)
        [[ "${ALLOW_PLUGIN_IMAGE:-0}" -eq 1 ]] || die "unknown argument: $1"
        [[ $# -ge 2 ]] || die "--plugin-image requires an image reference"
        PLUGIN_IMAGE_ARG="$2"
        shift 2
        ;;
      -h|--help)
        usage
        exit 0
        ;;
      *)
        die "unknown argument: $1"
        ;;
    esac
  done
}

resolve_plugin_image() {
  local ref=""
  if [[ -n "${PLUGIN_IMAGE_ARG}" ]]; then
    ref="${PLUGIN_IMAGE_ARG}"
  elif [[ -n "${PLUGIN_IMAGE:-}" ]]; then
    ref="${PLUGIN_IMAGE}"
  elif [[ -f "${PLUGIN_IMAGE_REF}" ]]; then
    ref="$(trim "$(cat "${PLUGIN_IMAGE_REF}")")"
  fi
  [[ -n "${ref}" ]] || die "plugin image not set: pass --plugin-image, set PLUGIN_IMAGE, or run make build first"
  printf '%s\n' "${ref}"
}

trim() {
  local s="$1"
  s="${s#"${s%%[![:space:]]*}"}"
  s="${s%"${s##*[![:space:]]}"}"
  printf '%s' "${s}"
}

unquote() {
  local s="$1"
  if [[ "${#s}" -ge 2 ]]; then
    local first="${s:0:1}" last="${s: -1}"
    if [[ "${first}" == "${last}" && ( "${first}" == '"' || "${first}" == "'" ) ]]; then
      s="${s:1:${#s}-2}"
    fi
  fi
  printf '%s' "${s}"
}

load_secrets_file() {
  local secrets="${ROOT_DIR}/.secrets.env"
  if [[ -f "${secrets}" ]]; then
    set -a
    # shellcheck disable=SC1090
    source "${secrets}"
    set +a
  fi
}

# Read the two-level YAML in build-config.yaml (no extra parsers).
load_config() {
  local config="${1:-${NFC_BUILD_CONFIG:-${DEFAULT_CONFIG}}}"
  [[ -f "${config}" ]] || die "config not found: ${config}"
  CONFIG_FILE="${config}"
  load_secrets_file

  local section="" line key value nested
  QUAY_REPOSITORY="" QUAY_SECRET_VAR=""
  IMAGE_NAME="" IMAGE_SUMMARY="" IMAGE_DESCRIPTION=""

  local raw stripped
  while IFS= read -r raw || [[ -n "${raw}" ]]; do
    stripped="${raw%%#*}"
    line="$(trim "${stripped}")"
    [[ -n "${line}" ]] || continue
    if [[ "${stripped}" =~ ^[[:space:]] ]]; then
      nested=1
    else
      nested=0
    fi
    if [[ "${nested}" -eq 0 ]]; then
      if [[ "${line}" =~ ^([A-Za-z0-9_]+):$ ]]; then
        section="${BASH_REMATCH[1]}"
        continue
      fi
      if [[ "${line}" =~ ^([A-Za-z0-9_]+):[[:space:]]+(.+)$ ]]; then
        key="${BASH_REMATCH[1]}"
        value="$(unquote "$(trim "${BASH_REMATCH[2]}")")"
        case "${key}" in
          name) IMAGE_NAME="${value}" ;;
          summary) IMAGE_SUMMARY="${value}" ;;
          description) IMAGE_DESCRIPTION="${value}" ;;
          *) die "unknown config key ${key} in ${config}" ;;
        esac
        continue
      fi
      die "invalid config line in ${config}: ${line}"
    fi
    if [[ "${line}" =~ ^([A-Za-z0-9_]+):[[:space:]]+(.+)$ ]]; then
      key="${BASH_REMATCH[1]}"
      value="$(unquote "$(trim "${BASH_REMATCH[2]}")")"
      case "${section}.${key}" in
        quay.repository) QUAY_REPOSITORY="${value}" ;;
        quay.secret) QUAY_SECRET_VAR="${value}" ;;
        *) die "unknown config key ${section}.${key} in ${config}" ;;
      esac
      continue
    fi
    die "invalid config line in ${config}: ${line}"
  done < "${config}"

  [[ -n "${IMAGE_NAME}" && -n "${IMAGE_SUMMARY}" && -n "${IMAGE_DESCRIPTION}" ]] \
    || die "name, summary, and description are required"
  [[ -n "${QUAY_REPOSITORY}" && -n "${QUAY_SECRET_VAR}" ]] || die "quay.repository and quay.secret are required"
  [[ "${QUAY_SECRET_VAR}" =~ ^[A-Za-z_][A-Za-z0-9_]*$ ]] \
    || die "quay.secret must be a valid environment variable name"

  IMAGE_VERSION="$(image_version_from_ref "$(repo_ref)")"
  [[ -n "${IMAGE_VERSION}" ]] || die "could not determine an image tag prefix from the repository"
}

# The repository being built - its refs label the image.
repo_ref() {
  git -C "${REPO_ROOT}" describe --tags --always --dirty 2>/dev/null \
    || printf 'dev\n'
}

repo_commit() {
  git -C "${REPO_ROOT}" rev-parse HEAD 2>/dev/null \
    || printf 'unknown\n'
}

container_engine() {
  if [[ -n "${CONTAINER_ENGINE:-}" ]]; then
    printf '%s\n' "${CONTAINER_ENGINE}"
    return
  fi
  if command -v podman >/dev/null 2>&1; then
    printf 'podman\n'
  elif command -v docker >/dev/null 2>&1; then
    printf 'docker\n'
  elif command -v buildah >/dev/null 2>&1; then
    printf 'buildah\n'
  else
    die "need podman, docker, or buildah to build the image"
  fi
}

image_version_from_ref() {
  local ref="$1"
  local ver="${ref#v}"
  if [[ "${ver}" =~ ^[0-9]+\.[0-9]+\.[0-9]+ ]]; then
    ver="${BASH_REMATCH[0]}"
    printf '%s\n' "${ver}"
    return
  fi
  if [[ "${ref}" =~ ^[0-9a-fA-F]{7,40}$ ]]; then
    ver="$(printf '%s' "${ref}" | tr 'A-F' 'a-f')"
    printf '%s\n' "${ver:0:12}"
    return
  fi
  ver="$(printf '%s' "${ref}" | tr '/:_' '-' | tr -cd 'A-Za-z0-9_.-')"
  printf '%s\n' "${ver}"
}

ere_escape() {
  printf '%s' "$1" | sed -e 's/[][\\.^$*+?(){}|]/\\&/g'
}

require_env_secret() {
  local name="$1"
  local val="${!name:-}"
  val="$(trim "${val}")"
  [[ -n "${val}" ]] || return 1
  # GitLab File variables expand to a path; empty files are not usable secrets.
  if [[ -e "${val}" && ! -s "${val}" ]]; then
    return 1
  fi
  return 0
}

require_secrets() {
  local -a missing=()
  local name
  [[ $# -gt 0 ]] || die "require_secrets needs at least one variable name"
  for name in "$@"; do
    if ! require_env_secret "${name}"; then
      missing+=("${name}")
    fi
  done
  if [[ "${#missing[@]}" -gt 0 ]]; then
    die "missing required secret(s): ${missing[*]} (GitLab CI variables, env, or .secrets.env)"
  fi
}

# Populate AUTHFILE from the configured Quay secret, REGISTRY_AUTH_FILE, or
# the default containers/docker auth files.
resolve_authfile() {
  AUTHFILE="${REGISTRY_AUTH_FILE:-}"
  local secret_var="${QUAY_SECRET_VAR}"
  local secret_val=""
  if [[ -n "${secret_var}" && -n "${!secret_var:-}" ]]; then
    secret_val="${!secret_var}"
  fi

  mkdir -p "${ROOT_DIR}/.build"
  if [[ -n "${secret_val}" ]]; then
    if [[ -f "${secret_val}" ]]; then
      AUTHFILE="${secret_val}"
    elif [[ "${secret_val}" == \{* ]]; then
      AUTHFILE="${ROOT_DIR}/.build/auth.json"
      printf '%s\n' "${secret_val}" > "${AUTHFILE}"
      chmod 600 "${AUTHFILE}"
    elif [[ "${secret_val}" == *:* ]]; then
      local host user pass auth
      host="${QUAY_REPOSITORY%%/*}"
      user="${secret_val%%:*}"
      pass="${secret_val#*:}"
      auth="$(printf '%s' "${user}:${pass}" | base64 -w0 2>/dev/null || printf '%s' "${user}:${pass}" | base64)"
      AUTHFILE="${ROOT_DIR}/.build/auth.json"
      printf '{"auths":{"%s":{"auth":"%s"}}}\n' "${host}" "${auth}" > "${AUTHFILE}"
      chmod 600 "${AUTHFILE}"
    else
      die "${secret_var} must be a docker config JSON, a path to one, or username:password"
    fi
  fi

  if [[ -z "${AUTHFILE}" ]]; then
    if [[ -f "${XDG_RUNTIME_DIR:-/run/user/${UID}}/containers/auth.json" ]]; then
      AUTHFILE="${XDG_RUNTIME_DIR:-/run/user/${UID}}/containers/auth.json"
    elif [[ -f "${HOME}/.config/containers/auth.json" ]]; then
      AUTHFILE="${HOME}/.config/containers/auth.json"
    elif [[ -f "${HOME}/.docker/config.json" ]]; then
      AUTHFILE="${HOME}/.docker/config.json"
    fi
  fi
  if [[ -n "${AUTHFILE}" ]]; then
    export REGISTRY_AUTH_FILE="${AUTHFILE}"
  fi
}

apply_engine_auth() {
  [[ -n "${AUTHFILE:-}" && -f "${AUTHFILE}" ]] || return 0
  export REGISTRY_AUTH_FILE="${AUTHFILE}"
  local engine
  engine="$(container_engine)"
  if [[ "${engine}" == docker ]]; then
    local docker_cfg_dir="${ROOT_DIR}/.build/docker-config"
    mkdir -p "${docker_cfg_dir}"
    cp "${AUTHFILE}" "${docker_cfg_dir}/config.json"
    export DOCKER_CONFIG="${docker_cfg_dir}"
  fi
}

require_authfile() {
  resolve_authfile
  [[ -n "${AUTHFILE:-}" && -f "${AUTHFILE}" ]] \
    || die "Quay credentials not found: set ${QUAY_SECRET_VAR} (see build-config.yaml) or REGISTRY_AUTH_FILE"
  apply_engine_auth
}

engine_build() {
  local engine="$1"
  local image="$2"
  local tag="$3"
  local file="$4"
  local context="$5"
  shift 5
  local -a cmd
  case "${engine}" in
    buildah)
      cmd=(buildah bud)
      ;;
    docker)
      export DOCKER_BUILDKIT=1
      cmd=(docker build)
      ;;
    *)
      cmd=("${engine}" build)
      ;;
  esac
  "${cmd[@]}" "$@" -t "${image}:${tag}" -f "${file}" "${context}"
}

record_plugin_image() {
  local image_tag="$1"
  mkdir -p "${ROOT_DIR}/.build"
  printf '%s:%s\n' "${QUAY_REPOSITORY}" "${image_tag}" > "${PLUGIN_IMAGE_REF}"
}

build_plugin_image() {
  local image_tag="$1"
  local engine
  engine="$(container_engine)"
  apply_engine_auth
  [[ -f "${CONTAINERFILE}" ]] || die "missing ${CONTAINERFILE}"

  log "building ${QUAY_REPOSITORY}:${image_tag} with ${engine}"
  log "repository ref ${NFC_PLUGIN_REF:-} (commit ${NFC_PLUGIN_COMMIT:-})"
  engine_build "${engine}" "${QUAY_REPOSITORY}" "${image_tag}" \
    "${CONTAINERFILE}" "${REPO_ROOT}" \
    --build-arg "NFC_PLUGIN_REF=${NFC_PLUGIN_REF:-}" \
    --build-arg "NFC_PLUGIN_COMMIT=${NFC_PLUGIN_COMMIT:-}" \
    --build-arg "IMAGE_VERSION=${image_tag}" \
    --build-arg "IMAGE_NAME=${IMAGE_NAME}" \
    --build-arg "IMAGE_SUMMARY=${IMAGE_SUMMARY}" \
    --build-arg "IMAGE_DESCRIPTION=${IMAGE_DESCRIPTION}"
  record_plugin_image "${image_tag}"
}

run_plugin_test() {
  local plugin_image="${1:-}"
  local engine
  [[ -n "${plugin_image}" ]] || die "PLUGIN_IMAGE is required"
  engine="$(container_engine)"
  apply_engine_auth
  [[ -f "${TEST_CONTAINERFILE}" ]] || die "missing ${TEST_CONTAINERFILE}"

  log "building test image from ${plugin_image}"
  engine_build "${engine}" "localhost/nbdkit-nfc-test" "local" \
    "${TEST_CONTAINERFILE}" "${ROOT_DIR}" \
    --build-arg "PLUGIN_IMAGE=${plugin_image}"

  log "running nbdkit nfc --dump-plugin"
  case "${engine}" in
    buildah)
      local cid
      cid="$(buildah from "${TEST_IMAGE}")"
      buildah run "${cid}" nbdkit nfc --dump-plugin
      buildah rm "${cid}" >/dev/null
      ;;
    *)
      "${engine}" run --rm "${TEST_IMAGE}"
      ;;
  esac
}

next_image_tag() {
  require_authfile
  command -v skopeo >/dev/null 2>&1 || die "skopeo is required to list tags in ${QUAY_REPOSITORY}"

  local out rc
  set +e
  out="$(skopeo list-tags --authfile "${AUTHFILE}" "docker://${QUAY_REPOSITORY}" 2>&1)"
  rc=$?
  set -e
  if [[ "${rc}" -ne 0 ]]; then
    if grep -qiE 'name unknown|not found|does not exist' <<< "${out}"; then
      printf '%s-1\n' "${IMAGE_VERSION}"
      return
    fi
    die "failed to list tags from ${QUAY_REPOSITORY}: ${out}"
  fi

  local prefix_re max=0 n tag
  prefix_re="$(ere_escape "${IMAGE_VERSION}")"
  while IFS= read -r tag; do
    [[ "${tag}" =~ ^${prefix_re}-([0-9]+)$ ]] || continue
    n="${BASH_REMATCH[1]}"
    if (( n > max )); then
      max="${n}"
    fi
  done < <(grep -oE "${prefix_re}-[0-9]+" <<< "${out}" || true)

  printf '%s-%s\n' "${IMAGE_VERSION}" "$((max + 1))"
}

engine_retag() {
  local src="$1"
  local dest="$2"
  [[ "${src}" != "${dest}" ]] || return 0
  local engine
  engine="$(container_engine)"
  log "tagging ${src} -> ${dest}"
  case "${engine}" in
    buildah) buildah tag "${src}" "${dest}" ;;
    *) "${engine}" tag "${src}" "${dest}" ;;
  esac
}

push_plugin_image() {
  local image_tag="$1"
  local engine
  engine="$(container_engine)"
  require_authfile
  log "pushing ${QUAY_REPOSITORY}:${image_tag}"
  case "${engine}" in
    buildah)
      buildah push --authfile "${AUTHFILE}" "${QUAY_REPOSITORY}:${image_tag}" \
        "docker://${QUAY_REPOSITORY}:${image_tag}"
      ;;
    docker)
      docker push "${QUAY_REPOSITORY}:${image_tag}"
      ;;
    *)
      "${engine}" push --authfile "${AUTHFILE}" "${QUAY_REPOSITORY}:${image_tag}"
      ;;
  esac
}
