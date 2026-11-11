#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-or-later
# Copyright (C) 2026 UncleJS
set -euo pipefail

usage() {
  cat <<USAGE
Usage: scripts/test.sh [-h|--help]

Run go vet and go test inside podman (Containerfile target "test").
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

log "Running tests (Containerfile target: test)"
podman build \
  --target test \
  --label "${LABEL}" \
  --build-arg "GO_IMAGE=${GO_IMAGE}" \
  -t "${TEST_IMAGE}:latest" \
  -f Containerfile .

# The test image is only a by-product; drop it so it does not pile up.
podman rmi -i "${TEST_IMAGE}:latest" >/dev/null || true
podman image prune -f --filter "label=${LABEL}" >/dev/null || true
log "Tests passed"
