#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-or-later
# Copyright (C) 2026 UncleJS
set -euo pipefail

usage() {
  cat <<USAGE
Usage: scripts/install.sh [--demo] [-h|--help]

Check prerequisites (rootless podman, systemd user session), then build and
install ~/.local/bin/podmantui.

  --demo  also copy the demo Quadlet units to ~/.config/containers/systemd/
          and run systemctl --user daemon-reload. The demo pod is not
          started; use scripts/start.sh for that.

Without --demo no Quadlet units are installed. Re-run with --demo to add
them later.

Parallel instance: JOB=<slug> PORT_OFFSET=<n> (also for every other
script) suffixes every name with -<slug> (binary ~/.local/bin/podmantui-<slug>,
pod podmantui-demo-<slug>, units, images) and adds n to the demo host ports.
USAGE
}

WITH_DEMO=0
for arg in "$@"; do
  case "${arg}" in
    -h|--help) usage; exit 0 ;;
    --demo) WITH_DEMO=1 ;;
    *) usage >&2; exit 2 ;;
  esac
done

# shellcheck source=scripts/common.sh
source "$(dirname "${BASH_SOURCE[0]}")/common.sh"
cd "${REPO_ROOT}"

log "Checking prerequisites"
require_podman
[[ "$(podman info --format '{{.Host.Security.Rootless}}')" == "true" ]] \
  || die "podman is not running rootless; run as a normal user (no sudo)"
require_systemd_user

"${REPO_ROOT}/scripts/build.sh"

if [[ ${WITH_DEMO} -eq 1 ]]; then
  log "Installing demo Quadlet units to ${UNIT_DIR} (--demo)"
  mkdir -p "${UNIT_DIR}"
  for i in "${!QUADLET_SRC_UNITS[@]}"; do
    render_unit "${QUADLET_SRC}/${QUADLET_SRC_UNITS[$i]}" "${UNIT_DIR}/${QUADLET_UNITS[$i]}"
  done
  systemctl --user daemon-reload
  log "Done. Run '${BIN##*/}', or 'scripts/start.sh' to start the demo pod."
else
  log "Done. Run '${BIN##*/}'. (Demo Quadlet units not installed; use 'scripts/install.sh --demo' for them.)"
fi
