#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-or-later
# Copyright (C) 2026 UncleJS
#
# Shared names for the podmanTUI lifecycle scripts. Sourced, not executed.

# Repo root (this file lives in <repo>/scripts).
REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

PROJECT="podmantui"
LABEL_KEY="io.podmantui.project"
LABEL="${LABEL_KEY}=${PROJECT}"

# Build
BUILDER_IMAGE="localhost/podmantui-builder"
BUILDER_TAG="latest"
TEST_IMAGE="localhost/podmantui-test"
EXTRACT_CONTAINER="podmantui-extract"

# Installed host binary (user-level)
BIN_DIR="${HOME}/.local/bin"
BIN="${BIN_DIR}/podmantui"

# Quadlet
QUADLET_SRC="${REPO_ROOT}/quadlet"
UNIT_DIR="${HOME}/.config/containers/systemd"
QUADLET_UNITS=(
  podmantui-demo.pod
  podmantui-demo-web.container
  podmantui-demo-tcp.container
)

# Demo pod
DEMO_POD="podmantui-demo"
DEMO_SERVICE="podmantui-demo-pod.service"
DEMO_CONTAINER_SERVICES=(podmantui-demo-web.service podmantui-demo-tcp.service)
DEMO_CONTAINERS=(podmantui-demo-web podmantui-demo-tcp)
DEMO_WEB_PORT=18080
DEMO_TCP_PORT=18081

# Base / third-party images pulled for this repo
GO_IMAGE="docker.io/library/golang:1.25-alpine"
NGINX_IMAGE="docker.io/library/nginx:1.30-alpine"
ALPINE_IMAGE="docker.io/library/alpine:3.24"
BASE_IMAGES=("${GO_IMAGE}" "${NGINX_IMAGE}" "${ALPINE_IMAGE}")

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
