#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-or-later
# Copyright (C) 2026 UncleJS
set -euo pipefail

usage() {
  cat <<USAGE
Usage: scripts/stop.sh [-h|--help]

Stop the demo pod (podmantui-demo-pod.service; podmantui-demo-<slug>-pod.service
with JOB=<slug>). Does nothing if it is not running.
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

log "Stopping ${DEMO_SERVICE}"
systemctl --user stop "${DEMO_SERVICE}" 2>/dev/null || true
log "Stopped"
