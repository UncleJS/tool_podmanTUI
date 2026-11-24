#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-or-later
# Copyright (C) 2026 UncleJS
set -euo pipefail

usage() {
  cat <<USAGE
Usage: scripts/restart.sh [-h|--help]

Restart the demo pod: runs scripts/stop.sh, then scripts/start.sh.
Honours JOB=<slug> and PORT_OFFSET=<n> like the other scripts.
USAGE
}

case "${1:-}" in
  -h|--help) usage; exit 0 ;;
  "") ;;
  *) usage >&2; exit 2 ;;
esac

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "${SCRIPT_DIR}/.."
"${SCRIPT_DIR}/stop.sh"
"${SCRIPT_DIR}/start.sh"
