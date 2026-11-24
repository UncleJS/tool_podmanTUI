#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-or-later
# Copyright (C) 2026 UncleJS
set -euo pipefail

usage() {
  cat <<USAGE
Usage: scripts/start.sh [-h|--help]

Start the demo pod (podmantui-demo-pod.service) and print its URLs.
Requires the demo units: run scripts/install.sh --demo first.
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
require_systemd_user

systemctl --user cat "${DEMO_SERVICE}" >/dev/null 2>&1 \
  || die "${DEMO_SERVICE} not found; run scripts/install.sh --demo first"

log "Starting ${DEMO_SERVICE}"
# Starting the member services too makes this wait until they are up
# (the pod unit alone returns before its containers are running).
systemctl --user start "${DEMO_SERVICE}" "${DEMO_CONTAINER_SERVICES[@]}"

cat <<INFO

Demo pod '${DEMO_POD}' is running:
  HTTP frontend : http://localhost:${DEMO_WEB_PORT}/
  plain TCP     : tcp localhost:${DEMO_TCP_PORT}

Now run: ${BIN##*/}
INFO
