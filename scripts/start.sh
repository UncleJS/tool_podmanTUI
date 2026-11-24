#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-or-later
# Copyright (C) 2026 UncleJS
set -euo pipefail

usage() {
  cat <<USAGE
Usage: scripts/start.sh [-h|--help]

Start the demo pod (podmantui-demo-pod.service; podmantui-demo-<slug>-pod.service
with JOB=<slug>) and print its URLs.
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

# Show the ports the installed unit really publishes (it may have been
# installed with another PORT_OFFSET than the current environment).
POD_UNIT="${UNIT_DIR}/${QUADLET_UNITS[0]}"
if [[ -r "${POD_UNIT}" ]]; then
  web="$(sed -n 's/^PublishPort=\([0-9]*\):80$/\1/p' "${POD_UNIT}" | head -n1)"
  tcp="$(sed -n 's/^PublishPort=\([0-9]*\):9000$/\1/p' "${POD_UNIT}" | head -n1)"
  DEMO_WEB_PORT="${web:-${DEMO_WEB_PORT}}"
  DEMO_TCP_PORT="${tcp:-${DEMO_TCP_PORT}}"
fi

cat <<INFO

Demo pod '${DEMO_POD}' is running:
  HTTP frontend : http://localhost:${DEMO_WEB_PORT}/
  plain TCP     : tcp localhost:${DEMO_TCP_PORT}

Now run: ${BIN##*/}
INFO
