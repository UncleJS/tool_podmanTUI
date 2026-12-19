#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-or-later
# Copyright (C) 2026 UncleJS
#
# Shared names for the podmanTUI lifecycle scripts. Sourced, not executed.

# Repo root (this file lives in <repo>/scripts).
REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

PROJECT="podmantui"
LABEL_KEY="io.podmantui.project"

# Parallel instances: JOB=<slug> adds "-<slug>" to every name below and
# PORT_OFFSET=<n> shifts every published host port by n. Without JOB the
# names are the plain main-install names; PORT_OFFSET defaults to 0.
JOB="${JOB:-}"
PORT_OFFSET="${PORT_OFFSET:-0}"
if [[ -n "${JOB}" && ! "${JOB}" =~ ^[a-z0-9][a-z0-9-]*$ ]]; then
  printf 'ERROR: JOB must be lowercase letters, digits and dashes\n' >&2
  exit 2
fi
if [[ ! "${PORT_OFFSET}" =~ ^(0|[1-9][0-9]{0,4})$ ]]; then
  printf 'ERROR: PORT_OFFSET must be a non-negative integer without leading zeros\n' >&2
  exit 2
fi
if [[ -n "${JOB}" && "${PORT_OFFSET}" -eq 0 ]]; then
  printf 'ERROR: JOB=%s needs PORT_OFFSET > 0 (offset 0 is the main install ports)\n' "${JOB}" >&2
  exit 2
fi
SUFFIX="${JOB:+-${JOB}}"
INSTANCE="${PROJECT}${SUFFIX}"
LABEL="${LABEL_KEY}=${INSTANCE}"

# Build
BUILDER_IMAGE="localhost/podmantui-builder${SUFFIX}"
BUILDER_TAG="latest"
TEST_IMAGE="localhost/podmantui-test${SUFFIX}"
EXTRACT_CONTAINER="podmantui-extract${SUFFIX}"

# Installed host binary (user-level)
BIN_DIR="${HOME}/.local/bin"
BIN="${BIN_DIR}/podmantui${SUFFIX}"

# Quadlet
QUADLET_SRC="${REPO_ROOT}/quadlet"
UNIT_DIR="${HOME}/.config/containers/systemd"
# Source units in quadlet/ use the base names; install.sh renders them with
# the suffixed names (see QUADLET_NAMES) and the host ports below.
QUADLET_SRC_UNITS=(
  podmantui-demo.pod
  podmantui-demo-web.container
  podmantui-demo-tcp.container
  podmantui-demo-data.volume
)
# Base names in the source units, longest first (render order matters).
QUADLET_NAMES=(podmantui-demo-data podmantui-demo-web podmantui-demo-tcp podmantui-demo)
QUADLET_UNITS=(
  "podmantui-demo${SUFFIX}.pod"
  "podmantui-demo-web${SUFFIX}.container"
  "podmantui-demo-tcp${SUFFIX}.container"
  "podmantui-demo-data${SUFFIX}.volume"
)

# Demo pod
DEMO_POD="podmantui-demo${SUFFIX}"
DEMO_SERVICE="podmantui-demo${SUFFIX}-pod.service"
DEMO_CONTAINER_SERVICES=("podmantui-demo-web${SUFFIX}.service" "podmantui-demo-tcp${SUFFIX}.service")
DEMO_CONTAINERS=("podmantui-demo-web${SUFFIX}" "podmantui-demo-tcp${SUFFIX}")
# Named volume (quadlet/podmantui-demo-data.volume, VolumeName=) and the
# service Quadlet generates for it.
DEMO_VOLUME="podmantui-demo-data${SUFFIX}"
DEMO_VOLUME_SERVICE="podmantui-demo-data${SUFFIX}-volume.service"

# Host ports. Registered range (00_repoMan): 10220-10229.
# Published on all interfaces by quadlet/podmantui-demo.pod (PublishPort=).
# The container ports (nginx 80, nc 9000) stay fixed inside the pod.
DEMO_WEB_PORT=10220
DEMO_TCP_PORT=10221
DEMO_WEB_PORT=$((DEMO_WEB_PORT + PORT_OFFSET))
DEMO_TCP_PORT=$((DEMO_TCP_PORT + PORT_OFFSET))
if (( DEMO_TCP_PORT > 65535 )); then
  printf 'ERROR: PORT_OFFSET %s pushes the demo ports past 65535\n' "${PORT_OFFSET}" >&2
  exit 2
fi

# Base / third-party images pulled for this repo
GO_IMAGE="docker.io/library/golang:1.27-alpine"
NGINX_IMAGE="docker.io/library/nginx:1.30-alpine"
ALPINE_IMAGE="docker.io/library/alpine:3.25"
# Tags used by earlier versions of the repo, so uninstall.sh also removes
# what older installs pulled.
LEGACY_BASE_IMAGES=(
  "docker.io/library/golang:1.25-alpine"
  "docker.io/library/alpine:3.24"
)
BASE_IMAGES=("${GO_IMAGE}" "${NGINX_IMAGE}" "${ALPINE_IMAGE}" "${LEGACY_BASE_IMAGES[@]}")

log()  { printf '==> %s\n' "$*"; }
warn() { printf 'WARN: %s\n' "$*" >&2; }
die()  { printf 'ERROR: %s\n' "$*" >&2; exit 1; }

require_podman() {
  command -v podman >/dev/null 2>&1 || die "podman not found in PATH"
}

require_systemd_user() {
  command -v systemctl >/dev/null 2>&1 || die "systemctl not found in PATH"
  systemctl --user show-environment >/dev/null 2>&1 \
    || die "systemd user session not reachable (systemctl --user failed)"
}

# render_unit <source unit> <dest file>: writes the unit with the instance
# names (JOB suffix), the instance label and the host ports filled in.
render_unit() {
  local src="$1" dest="$2" name
  local -a args=()
  for name in "${QUADLET_NAMES[@]}"; do
    # Only whole names: followed by ".", whitespace, end of line, or the
    # generated "-pod.service" / "-volume.service" of the pod and volume.
    args+=(-e "s/${name}(-pod\\.service|-volume\\.service|[.[:space:]]|\$)/${name}${SUFFIX}\\1/g")
  done
  args+=(
    -e "s/^Label=${LABEL_KEY}=${PROJECT}\$/Label=${LABEL}/"
    -e "s/@DEMO_WEB_PORT@/${DEMO_WEB_PORT}/g"
    -e "s/@DEMO_TCP_PORT@/${DEMO_TCP_PORT}/g"
  )
  sed -E "${args[@]}" "${src}" > "${dest}.tmp"
  if grep -q '@[A-Z_]*@' "${dest}.tmp"; then
    rm -f "${dest}.tmp"
    die "unresolved placeholder in ${src}"
  fi
  chmod 0644 "${dest}.tmp"
  mv -f "${dest}.tmp" "${dest}"
}
