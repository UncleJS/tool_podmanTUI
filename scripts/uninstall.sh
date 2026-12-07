#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-or-later
# Copyright (C) 2026 UncleJS
set -euo pipefail

usage() {
  cat <<USAGE
Usage: scripts/uninstall.sh [--purge] [--remove-quadlets] [-h|--help]

Stop the demo services and remove everything this repo created or used to
build and run: containers, the demo pod, built images (plus intermediate and
dangling layers), base images pulled for the repo (unless another container
uses them), networks, secrets and ~/.local/bin/podmantui (podmantui-<slug>
with JOB set).

Volumes and Quadlet units are kept unless asked for:
  --purge            also remove the repo's volumes and their data
  --remove-quadlets  also remove the repo's units from ~/.config/containers/systemd/
                     and run systemctl --user daemon-reload
  -h, --help         show this help

'--purge --remove-quadlets' leaves no trace of the repo outside the checkout.
With JOB=<slug> only that instance (its exact -<slug> names and label) is
removed, and the shared base images are kept. Without JOB only the main
install's own names are matched, so JOB copies are left alone.
Exits non-zero if anything that should be gone is still there.
USAGE
}

PURGE=0
REMOVE_QUADLETS=0
for arg in "$@"; do
  case "${arg}" in
    --purge) PURGE=1 ;;
    --remove-quadlets) REMOVE_QUADLETS=1 ;;
    -h|--help) usage; exit 0 ;;
    *) usage >&2; exit 2 ;;
  esac
done

# shellcheck source=scripts/common.sh
source "$(dirname "${BASH_SOURCE[0]}")/common.sh"
cd "${REPO_ROOT}"
require_podman

KEPT=()
SKIPPED_IMAGES=()

ALL_SERVICES=("${DEMO_SERVICE}" "${DEMO_CONTAINER_SERVICES[@]}" "${DEMO_VOLUME_SERVICE}")

# Lists names (one per line) of podman objects that belong to this instance:
# matched by the instance label (exact value) or by the instance's exact
# names. Exact names keep the main install and every JOB copy apart, so
# uninstalling one never removes another.
OWN_NAMES=("${DEMO_POD}" "${DEMO_POD}-infra" "${DEMO_CONTAINERS[@]}" "${EXTRACT_CONTAINER}")
NAME_RE="^($(IFS='|'; echo "${OWN_NAMES[*]}"))\$"
# The repo defines no networks or secrets; these catch any that carry the
# instance name (Quadlet prefixes its own with "systemd-").
ANY_NAME_RE="^(systemd-)?${INSTANCE}\$"
# Volumes: the demo data volume, plus any that carry the instance name.
VOLUME_NAME_RE="^((systemd-)?${INSTANCE}|${DEMO_VOLUME})\$"
project_containers() {
  {
    podman ps -a --filter "label=${LABEL}" --format '{{.Names}}'
    podman ps -a --format '{{.Names}}' | grep -E "${NAME_RE}" || true
  } | sort -u | sed '/^$/d'
}
project_pods() {
  {
    podman pod ls --filter "label=${LABEL}" --format '{{.Name}}'
    podman pod ls --format '{{.Name}}' | grep -E "${NAME_RE}" || true
  } | sort -u | sed '/^$/d'
}
project_images() {
  {
    podman images -a --filter "label=${LABEL}" --format '{{.ID}}'
    podman images --format '{{.ID}} {{.Repository}}' \
      | awk -v b="${BUILDER_IMAGE}" -v t="${TEST_IMAGE}" '$2 == b || $2 == t {print $1}'
  } | sort -u | sed '/^$/d'
}
project_volumes() {
  {
    podman volume ls --filter "label=${LABEL}" --format '{{.Name}}'
    podman volume ls --format '{{.Name}}' | grep -E "${VOLUME_NAME_RE}" || true
  } | sort -u | sed '/^$/d'
}
project_networks() {
  {
    podman network ls --filter "label=${LABEL}" --format '{{.Name}}'
    podman network ls --format '{{.Name}}' | grep -E "${ANY_NAME_RE}" || true
  } | sort -u | sed '/^$/d'
}
project_secrets() {
  podman secret ls --format '{{.Name}}' | grep -E "${ANY_NAME_RE}" || true
}
project_unit_files() {
  local unit
  for unit in "${QUADLET_UNITS[@]}"; do
    [[ -e "${UNIT_DIR}/${unit}" ]] && echo "${UNIT_DIR}/${unit}"
  done
  return 0
}

# --- services --------------------------------------------------------------
if command -v systemctl >/dev/null 2>&1 && systemctl --user show-environment >/dev/null 2>&1; then
  log "Stopping services: ${ALL_SERVICES[*]}"
  systemctl --user stop "${ALL_SERVICES[@]}" 2>/dev/null || true
  systemctl --user reset-failed "${ALL_SERVICES[@]}" 2>/dev/null || true
else
  warn "systemd user session not reachable; skipping service stop"
fi

# --- containers and pod ----------------------------------------------------
log "Removing containers"
podman rm -f -i "${EXTRACT_CONTAINER}" "${DEMO_CONTAINERS[@]}" >/dev/null 2>&1 || true
while read -r name; do
  [[ -n "${name}" ]] && podman rm -f -i "${name}" >/dev/null || true
done < <(project_containers)

log "Removing pods"
podman pod rm -f -i "${DEMO_POD}" >/dev/null 2>&1 || true
while read -r name; do
  [[ -n "${name}" ]] && podman pod rm -f -i "${name}" >/dev/null || true
done < <(project_pods)

# --- images ----------------------------------------------------------------
log "Removing built images (${BUILDER_IMAGE}, ${TEST_IMAGE}, intermediate layers)"
podman rmi -f -i "${BUILDER_IMAGE}:${BUILDER_TAG}" "${TEST_IMAGE}:latest" >/dev/null 2>&1 || true
# Intermediate stage images carry the project label; remove until none are left
# (parents only become removable once their children are gone).
for _ in 1 2 3 4 5 6 7 8 9 10; do
  mapfile -t ids < <(project_images)
  [[ ${#ids[@]} -eq 0 ]] && break
  podman rmi -f -i "${ids[@]}" >/dev/null 2>&1 || true
done
podman image prune -f --filter "label=${LABEL}" >/dev/null 2>&1 || true

log "Removing base images pulled for this repo"
for img in "${BASE_IMAGES[@]}"; do
  podman image exists "${img}" || continue
  if [[ -n "${JOB}" ]]; then
    # Shared with the main install and other JOB copies.
    SKIPPED_IMAGES+=("${img}")
    continue
  fi
  users="$(podman ps -a --filter "ancestor=${img}" --format '{{.Names}}' | paste -sd, -)"
  if [[ -n "${users}" ]]; then
    warn "kept ${img}: used by other container(s): ${users}"
    SKIPPED_IMAGES+=("${img}")
    continue
  fi
  if ! podman rmi "${img}" >/dev/null 2>&1; then
    warn "kept ${img}: podman could not remove it (in use elsewhere)"
    SKIPPED_IMAGES+=("${img}")
  fi
done

# --- networks and secrets --------------------------------------------------
log "Removing networks and secrets"
while read -r name; do
  [[ -n "${name}" ]] && podman network rm -f "${name}" >/dev/null || true
done < <(project_networks)
while read -r name; do
  [[ -n "${name}" ]] && podman secret rm "${name}" >/dev/null || true
done < <(project_secrets)

# --- files under $HOME -----------------------------------------------------
log "Removing ${BIN}"
rm -f "${BIN}" "${BIN}.tmp"

# --- volumes (--purge) -----------------------------------------------------
if [[ ${PURGE} -eq 1 ]]; then
  log "Removing volumes (--purge)"
  while read -r name; do
    [[ -n "${name}" ]] && podman volume rm -f "${name}" >/dev/null || true
  done < <(project_volumes)
else
  mapfile -t vols < <(project_volumes)
  [[ ${#vols[@]} -gt 0 ]] && KEPT+=("volumes: ${vols[*]} (use --purge)")
fi

# --- Quadlet units (--remove-quadlets) -------------------------------------
if [[ ${REMOVE_QUADLETS} -eq 1 ]]; then
  log "Removing Quadlet units from ${UNIT_DIR} (--remove-quadlets)"
  for unit in "${QUADLET_UNITS[@]}"; do
    rm -f "${UNIT_DIR}/${unit}"
  done
  if systemctl --user show-environment >/dev/null 2>&1; then
    systemctl --user daemon-reload
    systemctl --user reset-failed "${ALL_SERVICES[@]}" 2>/dev/null || true
  fi
else
  mapfile -t units < <(project_unit_files)
  [[ ${#units[@]} -gt 0 ]] && KEPT+=("Quadlet units in ${UNIT_DIR} (use --remove-quadlets)")
fi

# --- leftover check --------------------------------------------------------
log "Checking for leftovers"
LEFTOVERS=()
add_leftovers() { # <kind> <lines...>
  local kind="$1"; shift
  local item
  for item in "$@"; do
    [[ -n "${item}" ]] && LEFTOVERS+=("${kind}: ${item}")
  done
  return 0
}

mapfile -t found < <(project_containers);  add_leftovers container "${found[@]}"
mapfile -t found < <(project_pods);        add_leftovers pod "${found[@]}"
mapfile -t found < <(project_images);      add_leftovers image "${found[@]}"
for img in "${BASE_IMAGES[@]}"; do
  if podman image exists "${img}" && [[ ! " ${SKIPPED_IMAGES[*]} " == *" ${img} "* ]]; then
    add_leftovers image "${img}"
  fi
done
mapfile -t found < <(project_networks);    add_leftovers network "${found[@]}"
mapfile -t found < <(project_secrets);     add_leftovers secret "${found[@]}"
if [[ ${PURGE} -eq 1 ]]; then
  mapfile -t found < <(project_volumes);   add_leftovers volume "${found[@]}"
fi
if [[ ${REMOVE_QUADLETS} -eq 1 ]]; then
  mapfile -t found < <(project_unit_files); add_leftovers unit "${found[@]}"
fi
[[ -e "${BIN}" ]] && add_leftovers file "${BIN}"
if systemctl --user show-environment >/dev/null 2>&1; then
  mapfile -t found < <(systemctl --user list-units --all --no-legend --plain "${ALL_SERVICES[@]}" \
    | awk '$3 == "active" || $3 == "failed" || $3 == "activating" {print $1 " (" $3 ")"}')
  add_leftovers service "${found[@]}"
fi

if [[ ${#SKIPPED_IMAGES[@]} -gt 0 ]]; then
  if [[ -n "${JOB}" ]]; then
    printf 'Kept shared base images (JOB uninstall): %s\n' "${SKIPPED_IMAGES[*]}"
  else
    printf 'Skipped base images (still in use): %s\n' "${SKIPPED_IMAGES[*]}"
  fi
fi
if [[ ${#KEPT[@]} -gt 0 ]]; then
  printf 'Kept on purpose:\n'
  printf '  - %s\n' "${KEPT[@]}"
fi
if [[ ${#LEFTOVERS[@]} -gt 0 ]]; then
  printf 'Leftovers found:\n' >&2
  printf '  - %s\n' "${LEFTOVERS[@]}" >&2
  exit 1
fi
log "Clean: nothing from ${INSTANCE} remains that should have been removed"
