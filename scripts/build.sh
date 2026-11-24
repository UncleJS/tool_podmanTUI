#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-or-later
# Copyright (C) 2026 UncleJS
set -euo pipefail

usage() {
  cat <<USAGE
Usage: scripts/build.sh [-h|--help]

Build the podmanTUI image (go vet + go test + static go build, all inside
podman) and copy the resulting binary to ~/.local/bin/podmantui
(~/.local/bin/podmantui-<slug> with JOB=<slug>).
USAGE
}

case "${1:-}" in
  -h|--help) usage; exit 0 ;;
  "") ;;
  *) usage >&2; exit 2 ;;
esac

# shellcheck source=scripts/common.sh
source "$(dirname "${BASH_SOURCE[0]}")/common.sh"
cd "${REPO_ROOT}"
require_podman

VERSION="$(git describe --tags --always --dirty 2>/dev/null || echo dev)"

log "Building ${BUILDER_IMAGE}:${BUILDER_TAG} (version ${VERSION})"
podman build \
  --target final \
  --label "${LABEL}" \
  --build-arg "GO_IMAGE=${GO_IMAGE}" \
  --build-arg "VERSION=${VERSION}" \
  -t "${BUILDER_IMAGE}:${BUILDER_TAG}" \
  -f Containerfile .

log "Extracting binary to ${BIN}"
mkdir -p "${BIN_DIR}"
podman rm -f -i "${EXTRACT_CONTAINER}" >/dev/null
podman create --name "${EXTRACT_CONTAINER}" --label "${LABEL}" \
  "${BUILDER_IMAGE}:${BUILDER_TAG}" >/dev/null
trap 'podman rm -f -i "${EXTRACT_CONTAINER}" >/dev/null 2>&1 || true' EXIT
podman cp "${EXTRACT_CONTAINER}:/podmantui" "${BIN}.tmp"
chmod +x "${BIN}.tmp"
mv -f "${BIN}.tmp" "${BIN}"
podman rm -f -i "${EXTRACT_CONTAINER}" >/dev/null

log "Pruning dangling ${PROJECT} images"
podman image prune -f --filter "label=${LABEL}" >/dev/null || true

log "Installed ${BIN}"
case ":${PATH}:" in
  *":${BIN_DIR}:"*) ;;
  *) warn "${BIN_DIR} is not on your PATH; add it or run ${BIN} directly" ;;
esac
