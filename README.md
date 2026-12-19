# podmanTUI

[![License: AGPL v3](https://img.shields.io/badge/License-AGPL_v3-blue.svg)](LICENSE)
[![Go 1.27](https://img.shields.io/badge/Go-1.27-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![Podman rootless](https://img.shields.io/badge/Podman-rootless-892CA0?logo=podman&logoColor=white)](https://podman.io/)
[![Bubble Tea v2](https://img.shields.io/badge/TUI-Bubble_Tea_v2-FF5F87)](https://github.com/charmbracelet/bubbletea)

A terminal UI that lists your rootless Podman pods and containers and turns their published ports into clickable, probed URLs, with open-in-browser, start/stop/restart and logs.

> **Executable:** `~/.local/bin/podmantui`. Run it with `podmantui` (with `~/.local/bin` on your `PATH`). `scripts/install.sh` or `scripts/build.sh` builds it in a container and puts it there; a `JOB=<slug>` copy is `~/.local/bin/podmantui-<slug>`.

## Table of Contents

- [Features](#features)
- [Requirements](#requirements)
- [Install](#install)
- [Usage](#usage)
  - [Resource usage](#resource-usage)
  - [Keybindings](#keybindings)
  - [Mouse](#mouse)
  - [Info view](#info-view)
  - [Logs, events and inspect JSON](#logs-events-and-inspect-json)
  - [Flags](#flags)
- [Scripts](#scripts)
  - [Uninstall flags](#uninstall-flags)
  - [Demo pod](#demo-pod)
  - [Ports and parallel instances](#ports-and-parallel-instances)
- [How it works](#how-it-works)
- [Development](#development)
- [License](#license)

## Features

- Tree view of pods with their member containers nested, plus standalone containers, with state, image, ports and creation time (`yyyy-MM-dd HH:mm:ss`, local time).
- CPU, memory and disk use per pod and per container (`CPU`, `MEM` and `DISK` columns) plus an `UPTIME` column, with totals in the header, a usage line in the details and a full breakdown (block I/O, network, PIDs, writable layer, every volume) in the info view. `S` sorts by name, CPU, memory or disk.
- Collapsible pods (`space`, `←` / `→`, `-` / `+` for all, or click the `▾` / `▸` marker) to keep long lists short. Pods start collapsed (`--collapsed=false` starts expanded).
- Reverse-proxy routes: when a port belongs to a Traefik container, the details say what it does (`traefik websecure · https · 17 routes (i)`, or `traefik web → https :39043` when its plain HTTP only redirects), and the info view (`i`) lists every route split into plain HTTP and TLS: path or host, service, `[login]` / `[ip …]` / `[blocked]` badges, backend, the container that serves it and its description.
- Descriptions: each pod and container shows its systemd unit `Description=`, or else the OCI image title and description labels.
- Mouse support: click to select, double-click to open a URL or fold a pod, scroll with the wheel, click a URL in the details to open it.
- One URL per published TCP port (port ranges expanded); UDP ports are listed without a link.
- Pod URLs name the member container that listens on each port (for example `→ 80/tcp  podmantui-demo-web`), detected from `/proc`; `?` when no listener was found.
- HTTP probe of every port: `HTTP 200`, `HTTPS 302`, `TCP` (open but not HTTP) or `closed`. HTTP(S) ports are marked as frontends and sorted first.
- URLs are OSC 8 hyperlinks (Ctrl-click in modern terminals); open one in the browser with `xdg-open`, or copy it with OSC 52 (no clipboard tool needed).
- URL host switches between `localhost`, the LAN IP and the hostname.
- Start, stop and restart pods and containers. Quadlet-managed ones go through `systemctl --user` so systemd state stays consistent.
- Live log view (`podman logs -f`) with timestamps in `yyyy-MM-dd HH:mm:ss`; `t` switches the window (last 200 lines, since 10m, 1h, 24h, all).
- Mounts, networks and state from `podman inspect` in the info view: every volume, bind and tmpfs mount with its destination, `rw`/`ro`, options and volume size, plus the host directory of each volume and bind mount (select the line and press `y` to copy it); network IPs, gateway and MAC (a pod member shows its pod's shared network); exit code, OOM kill, restart count and finish time.
- Health checks: a mark in the `STATE` column (`♥` healthy, `✗` unhealthy, `…` starting; a pod shows its worst member), the check command and its last runs in the info view, and `H` to run the check now.
- Outside-storage warning: a red `◆` after the name marks a container with a mount whose data lives outside rootless Podman's volume directory (`podman info --format {{.Store.VolumePath}}`, normally `~/.local/share/containers/storage/volumes`), and a pod with such a member. That covers bind mounts of host paths, volumes created with a `device=` option (a host directory or a network share), volumes of a non-`local` driver and local volumes whose mount point is elsewhere. Ordinary named volumes, tmpfs and image mounts are not flagged. The detail pane shows the count (`◆ 1 mount outside podman storage`). In the info view the mount line says `◆ outside podman storage`, and `└ host` shows where the data really lives (for a `device=` volume the device, not the `_data` directory). Container mounts are read once per container ID with `podman inspect` and cached, since they only change when the container is re-created; the volume list is re-read at most every 30 s.
- Event stream (`podman events`): `e` for the selected pod or container, `E` for everything, with a category filter (`f`) and a time window (`t`).
- Raw `podman inspect` JSON (`J`) in a scrollable pager; `y` copies it.
- Filter by text, or toggle between running-only and all.

[↑ Back to TOC](#table-of-contents)

## Requirements

- Linux with rootless Podman 5.x (`podman info --format '{{.Host.Security.Rootless}}'` prints `true`).
- A systemd user session (`systemctl --user` works) for the Quadlet demo and for Quadlet-managed units.
- `xdg-open` for opening URLs in the browser (optional).
- A terminal with OSC 8 / OSC 52 support for clickable links and copy (optional).

No Go toolchain is needed on the host: the binary is built inside a container.

[↑ Back to TOC](#table-of-contents)

## Install

```bash
scripts/install.sh
```

This checks the prerequisites, runs the tests and the static build inside Podman and copies the binary to `~/.local/bin/podmantui`. Make sure `~/.local/bin` is on your `PATH` (the script warns if it is not).

To also get the [demo pod](#demo-pod), add `--demo`. This copies the demo Quadlet units to `~/.config/containers/systemd/` and reloads the systemd user daemon. You can run it later too, to add the demo to an existing install:

```bash
scripts/install.sh --demo
```

To rebuild after a code change, run `scripts/build.sh`.

[↑ Back to TOC](#table-of-contents)

## Usage

```bash
podmantui
```

Optionally install and start the demo pod first (`scripts/install.sh --demo`, then `scripts/start.sh`) to have something to look at.

### Resource usage

The list has `CPU`, `MEM`, `DISK` and `UPTIME` columns between `STATE` and `IMAGE`. Pod rows show the sums over all of the pod's containers (the infra container included); member and standalone rows show their own use. Sizes use the decimal units Podman uses (`12k`, `99.7M`, `1.49G`; `kB`, `MB`, `GB` elsewhere).

- **CPU** is in percent of one core, like `podman stats` and `top`: `100%` is one full core, so a busy container can show more than `100%` (up to the number of CPUs × 100%). It is shown dim below `1%`, yellow from `80%` and orange from `200%`.
- **MEM** is the memory in use; yellow from `80%` of the container's limit (or of the host RAM when it has none), orange from `95%`.
- **DISK** is the writable layer plus the named volumes mounted (the image layers are shared, so they aren't counted).
- **UPTIME** is the time since the container was last started (`45s`, `12m`, `5h03m`, `12d04h`, `152d`). For a pod it is the time since its infra container started (or, without one, its earliest running member).
- `–` means no data: CPU, MEM and UPTIME for anything that isn't running, DISK until the first background scan (about a minute after start).

On narrow terminals the columns are dropped in this order until the ports column is wide enough again: `CREATED`, `UPTIME`, `DISK`, `MEM`, `IMAGE`, `CPU`.

The header shows the totals over all running containers, for example `cpu 6.2% · mem 4.1 GB/30.3 GB · disk 17.6 GB`: CPU in percent of one core, memory against the host RAM, and disk as Podman's storage (images + containers + volumes, as `podman system df` counts it). When the header doesn't fit, `disk`, then `mem`, then `cpu` are left out first.

The details show one usage line for the selected pod or container, for example `cpu 4.6% · mem 1.49 GB / 30.3 GB (4.9%) · pids 10 · io r 1.2 MB/s w 0 B/s · net ↓ 12 kB/s ↑ 3 kB/s · disk 1.21 GB (rw 12 kB, vol 1.2 GB)`. Right after start, CPU is the average since the container started and reads `cpu 4.6% avg`; from the second refresh on it is the current use. In a short details pane the line gives way to the first URL, but stays above the labels and the other URLs.

`S` cycles the sort order: name → CPU → memory → disk → name. It sorts the pods, the containers within each pod and the standalone containers, highest first, and the header shows `sort: cpu` (or `mem`, `disk`) while it isn't by name. The selection stays on the same pod or container.

### Keybindings

| Key | Action |
|-----|--------|
| `↑` / `↓`, `k` / `j` | Move the selection |
| `pgup` / `pgdn` | Page up / down |
| `space` | Collapse / expand the selected pod (on a member: collapse its pod) |
| `←` / `→` | Collapse / expand the selected pod |
| `-` / `+` | Collapse / expand all pods |
| `enter` / `o` | Open the first frontend URL in the browser (a picker appears if there are several) |
| `y` | Copy the URL to the clipboard (OSC 52) |
| `s` | Start the pod / container |
| `x` | Stop the pod / container (asks for confirmation) |
| `R` | Restart the pod / container (asks for confirmation) |
| `l` | Show logs |
| `e` | Show events of the selected pod / container |
| `E` | Show all events |
| `J` | Show `podman inspect` JSON (`podman pod inspect` for a pod) |
| `H` | Run the health check now (on a pod: every member that has one) |
| `i` | Info view: description, state, health, mounts, networks, proxy routes, members and ports of the selected pod / container |
| `h` | Cycle the URL host: localhost, LAN IP, hostname |
| `a` | Toggle running-only / all |
| `S` | Cycle the sort order: name, CPU, memory, disk |
| `/` | Filter |
| `esc` | Clear the filter / close the current view |
| `r` | Refresh now |
| `m` | Release / capture the mouse |
| `?` | Help |
| `q` | Quit |

While a filter is set, pods stay expanded so matching containers are never hidden.

### Mouse

| Action | Effect |
|--------|--------|
| Click a row | Select it |
| Click the `▾` / `▸` marker | Collapse / expand the pod |
| Double-click a pod | Collapse / expand it |
| Double-click a container | Open its URL (like `enter`) |
| Wheel | Move the selection (scrolls the log view) |
| Click a URL in the details or the picker | Open it (copy it in the copy picker) |

While podmanTUI captures the mouse, the terminal's own text selection and Ctrl-click on links need `Shift` held in most terminals. Press `m` to hand the mouse back to the terminal (and again to take it back), or start with `--no-mouse`.

### Info view

Press `i` on a pod or container to open a full-screen, scrollable view of it. It updates on every refresh and keeps the selected line.

- **Header:** kind and name, description, state, unit and ID (image for containers).
- **Usage** (when there is data): CPU now and on average since start, `of 16 CPUs` (100% = one core); memory use, limit and percent; PIDs; block I/O and network totals with their rates; disk: the total (writable layer + volumes), the writable layer, the image + writable layer, and each named volume with its size (largest first, `?` when unknown), plus when it was scanned (`scanned 2026-11-11 20:01:05`, local time). A pod shows its sums and all of its volumes.
- **State** (from `podman inspect`, read when the view opens and on every refresh): status, exit code (in red when non-zero), restart count, start and finish time, an OOM-kill note and podman's error text. **Health**: status, failing streak, the check command and its last three runs (time, exit code, duration, output). A pod shows one line per member: name, state, exit code (`137 OOM`), restarts and health.
- **Mounts:** one line per mount: type (`volume`, `bind`, `tmpfs`), source (volume name or host path), `→` destination, `rw` / `ro`, the volume size from the disk scan, and the options that matter (`size=16m`, `nosuid`, …). Under a named volume, `└ host` shows where its data lives on the host (for rootless Podman usually `~/.local/share/containers/storage/volumes/<name>/_data`). Volume and bind mount lines are selectable like URLs: `enter` or `y` copies the host path (OSC 52). A pod lists the mounts of each member under its name.
- **Network:** each network with its IP/prefix, IPv6, gateway, MAC and aliases. Pod members share their pod's network namespace, so they show the infra container's networks (`shared with pod …`). `pasta`, `slirp4netns`, `host` and `none` modes have no addresses of their own and show the mode with a short explanation.
- **Routes**, for each running Traefik container, sorted by port. Traefik serves TLS routers over TLS and the others over plain HTTP on the same port, so each entrypoint is split into a plain block (`http://…`) and a TLS block (`https://…`, marked `(TLS)` when the port has both). The block header is the URL that reaches it from this host (the published host port, so `39043` → `https://127.0.0.1:39043/` when the port is pinned to `127.0.0.1`) and the entrypoint name, plus an entrypoint-wide redirect such as `→ https :39043`. When two entrypoints carry exactly the same TLS routes (routers on both `web` and `websecure`), they are listed once, under the entrypoint that has no plain routes (else `websecure`, else the lowest port), and the other shows a single line such as `https://127.0.0.1:39080/  web (TLS)  same 17 routes as websecure`. Under each header, one line per route, highest priority first:
  - the path (or `host <name>` for a `Host()` rule that needs DNS);
  - the service: `traefik dashboard`, `traefik noop`, or `→ … (redirect)` for redirect-only routes. A redirectRegex replacement drops its leading `${1}` (the original scheme and host) and shows other captures as `…`, so `${1}/idp/if/user/` reads `→ /idp/if/user/ (redirect)`;
  - access badges: `[login]` when a forwardAuth/basicAuth/digestAuth middleware applies, `[ip 10.0.0.0/8,192.168.0.0/16]` for an ipAllowList, or `[blocked]` when the list admits nobody (`255.255.255.255/32`, `0.0.0.0/32`);
  - the backend `host:port`, the container that listens on it, `(needs DNS)` where it applies, and that container's description.

  Entrypoints that aren't published show `:port/tcp · not published` and have no URLs. Problems reading the config are listed with `!`.
- On a pod: the routes of its Traefik members, then its **members** (name, state, CPU, memory, disk, uptime, description, image). On a Traefik container: its own routes. On any other container: the routes whose backend it serves (`routes to <name>`).
- **Ports:** every published port with its URL and listener, as in the details. For a container without routes this is the main content.

| Key / mouse | Action |
|-------------|--------|
| `↑` / `↓`, `k` / `j`, wheel | Move between URL lines (entrypoints, routes, ports) |
| `pgup` / `pgdn`, `home` / `end` | Scroll a page, jump to the top / bottom |
| `enter` / `o` | Open the selected URL |
| `y` | Copy the selected URL (OSC 52) |
| `J` | Show the `podman inspect` JSON |
| `l` / `e` | Show the logs / events |
| `H` | Run the health check now |
| Click a URL line | Select it; click it again (or double-click) to open it |
| `esc` / `q` / `i` | Back to the list |

`esc` in the JSON, log or event view opened from here returns to the info view.

[↑ Back to TOC](#table-of-contents)

### Logs, events and inspect JSON

`l`, `e`, `E` and `J` open a full-screen pager. The header shows what it follows, the window and the line or event count.

| View | Command | Keys |
|------|---------|------|
| Logs (`l`) | `podman [pod] logs -f --timestamps` | `t` cycles the window: last 200 lines (default), since 10m, 1h, 24h, all. `end` / `f` follows the tail. |
| Events (`e`, `E`) | `podman events --format json --since 30m [--filter container=<name>\|pod=<name>]` | `t` cycles `--since`: 10m, 30m (default), 1h, 24h. `f` cycles the filter: all but health checks (default), lifecycle (create, start, stop, died, oom, remove, …), health checks, images/volumes/networks, all. `end` follows. |
| Inspect (`J`) | `podman inspect --type container` / `podman pod inspect` | `home` jumps to the top, `y` copies the whole JSON (OSC 52). |

Each event is one line: `2026-11-08 14:05:09  container  died           web  exit 137` (local time), coloured by what happened (red for `died`/`oom`/`kill` and failed health checks). Health checks run every interval on every container that has one, so the default filter hides them; the count in the header (`5 of 12 events`) says how many are hidden. Events are filtered by name, so a container or pod that Quadlet re-creates on restart (with a new ID) stays in view. All views scroll with the arrow keys, `pgup` / `pgdn` and the wheel; `esc` / `q` goes back.

[↑ Back to TOC](#table-of-contents)

### Flags

| Flag | Default | Description |
|------|---------|-------------|
| `--interval` | `2s` | Refresh interval |
| `--all` | off | Show stopped pods and containers too |
| `--host` | `localhost` | URL host: `localhost`, `lan` or `hostname` |
| `--collapsed` | on | Start with all pods collapsed; `--collapsed=false` starts expanded |
| `--no-mouse` | off | Don't capture the mouse |
| `--version` | | Print the version and exit |

[↑ Back to TOC](#table-of-contents)

## Scripts

All lifecycle scripts live in `scripts/`. They only call `podman` and `systemctl --user`, work from any directory, are idempotent and accept `-h` / `--help`. Shared names (image, pod, units, ports, paths) are in `scripts/common.sh`.

| Script | Does |
|--------|------|
| `scripts/install.sh` | Check rootless Podman and the systemd user session, run `build.sh`. With `--demo`, also render `quadlet/*` (instance names and host ports from `common.sh`) into `~/.config/containers/systemd/` and run `systemctl --user daemon-reload`. |
| `scripts/build.sh` | Build `localhost/podmantui-builder:latest` (vet, test and static build in the container), extract `/podmantui` to `~/.local/bin/podmantui`, prune dangling project images. |
| `scripts/test.sh` | Run `go vet` and `go test` inside Podman (`podman build --target test`). |
| `scripts/start.sh` | `systemctl --user start` the demo pod and print its URLs (needs `install.sh --demo`). |
| `scripts/stop.sh` | `systemctl --user stop` the demo pod. |
| `scripts/restart.sh` | Run `stop.sh`, then `start.sh`. |
| `scripts/uninstall.sh` | Stop the services and remove everything the repo created (see below). |

`scripts/uninstall.sh` by default stops the demo services and runs `reset-failed`, then removes the project's containers, the demo pod, the built images with their intermediate and dangling layers, the base images pulled for the repo (`golang:1.27-alpine`, `nginx:1.30-alpine`, `alpine:3.25`, plus `golang:1.25-alpine` and `alpine:3.24` left by older versions; skipped and reported if another container still uses them), project networks and secrets, and `~/.local/bin/podmantui`. Volumes and Quadlet units are kept unless a flag asks for them. At the end it checks `podman ps -a`, `pod ls`, `images`, `volume ls`, `network ls`, `secret ls`, the unit directory, the binary and the demo systemd user units for the install's exact names and its `io.podmantui.project` label, reports what it finds, and exits non-zero if something that should be gone remains.

### Uninstall flags

| Flag | Effect |
|------|--------|
| `--purge` | Also remove the repo's volumes and their data. |
| `--remove-quadlets` | Also remove the repo's units from `~/.config/containers/systemd/` and run `systemctl --user daemon-reload`. |

`scripts/uninstall.sh --purge --remove-quadlets` leaves the host as if podmanTUI had never been installed; only the repo checkout remains.

### Demo pod

The units in `quadlet/` define a small pod (`podmantui-demo`, systemd unit `podmantui-demo-pod.service`) to try podmanTUI against:

| Unit | Container | Published port |
|------|-----------|----------------|
| `podmantui-demo.pod` | pod `podmantui-demo` | `10220` -> `80`, `10221` -> `9000` |
| `podmantui-demo-web.container` | `nginx:1.30-alpine` with the `podmantui-demo-data` volume on `/usr/share/nginx/html`, a 16 MB tmpfs on `/tmp` and a `wget` health check every 30 s | `http://localhost:10220/` (shows as `HTTP 200`, listener `podmantui-demo-web`) |
| `podmantui-demo-tcp.container` | `alpine:3.25` running `nc` | `localhost:10221` (plain TCP, shows as `TCP`, listener `podmantui-demo-tcp`) |
| `podmantui-demo-data.volume` | named volume `podmantui-demo-data` (nginx web root; Podman copies the image's files into it on first use) | – |

The demo units have no `[Install]` section, so they never start on login; use `scripts/start.sh`. They are only installed by `scripts/install.sh --demo`. The volume is kept by `scripts/uninstall.sh` unless `--purge` is given (with `JOB=<slug>`, only that instance's `podmantui-demo-data-<slug>`).

[↑ Back to TOC](#table-of-contents)

### Ports and parallel instances

podmanTUI itself opens no ports. Only the demo pod publishes host ports, through the `PublishPort=` lines of `quadlet/podmantui-demo.pod`. The numbers live in one place, `scripts/common.sh` (`DEMO_WEB_PORT`, `DEMO_TCP_PORT`), inside the repo's registered range **10220-10229**. The unit holds `@DEMO_WEB_PORT@` / `@DEMO_TCP_PORT@` placeholders that `install.sh --demo` fills in. The ports are published on all interfaces, so the TUI's LAN URLs work for the demo. The container ports (80, 9000) never change.

| Port | Use |
|------|-----|
| `10220` | demo HTTP frontend (nginx, container port 80) |
| `10221` | demo plain TCP listener (`nc`, container port 9000) |
| `10222`-`10229` | free, reserved for this repo |

Every script also takes `JOB=<slug>` and `PORT_OFFSET=<n>` to run a second, separate copy next to the main install. Every name gets the suffix `-<slug>` (binary `~/.local/bin/podmantui-<slug>`, pod `podmantui-demo-<slug>`, units, images, label), and `n` is added to each host port. A job needs `PORT_OFFSET` > 0, since offset 0 means the main install's ports, so job ports fall outside the registered range on purpose (the batch convention is range + 1000). `JOB=<slug> scripts/uninstall.sh --purge --remove-quadlets` removes only that copy and keeps the shared base images. A plain `scripts/uninstall.sh` matches only the main install's exact names, so it leaves job copies alone.

```bash
JOB=try PORT_OFFSET=1000 scripts/install.sh --demo
JOB=try PORT_OFFSET=1000 scripts/start.sh
JOB=try PORT_OFFSET=1000 scripts/uninstall.sh --purge --remove-quadlets
```

[↑ Back to TOC](#table-of-contents)

## How it works

- **Data:** podmanTUI shells out to the Podman CLI with JSON output (`podman pod ps --format json`, `podman ps -a --format json`) every refresh interval. It uses no Podman Go bindings, which need cgo and would break the static build. Ports published on a pod are shown on the pod row.
- **Which container serves a pod port:** Podman publishes a pod's ports on its infra container, so `podman ps` doesn't say which member listens. podmanTUI reads the pod's socket table from `/proc/<pid>/net/{tcp,tcp6,udp,udp6}` of a member (all members share the network namespace). It then matches the listening socket inodes against the `/proc/<pid>/fd` links of each member's processes (from the container's `cgroup.procs`). For containers that run as root inside the container this needs no extra Podman calls, because their processes run under your own UID. Containers that run as a non-root user (for example MariaDB or a `USER app` image) map to subordinate UIDs on the host, and the kernel won't let you read their `/proc/<pid>/fd`. For those pods podmanTUI re-runs the lookup as `podman unshare podmantui __podmantui-owners name=pid …`, which is root inside your rootless user namespace, and caches the result until the pod's processes or listening ports change. If the listener still can't be found (for example the container is stopped), the port shows `?`.
- **Reverse-proxy routes:** for a running Traefik container podmanTUI reads its static and dynamic configuration through `/proc/<pid>/root` with Go's `os.Root`, so symlinks inside the container can't escape to host files. When Traefik runs as a non-root user and its files aren't readable that way, it falls back to `podman unshare`. It understands the file provider (YAML), the CLI flags and `traefik.*` container labels. TOML config, Go templates and the Kubernetes/Consul providers aren't supported; TOML files and templates it finds are listed with `!` in the info view. Traefik's live API isn't used, because it is normally behind authentication. A route's backend on `127.0.0.1` is matched to the pod member listening on that port; any other backend host is matched to a container name.
- **Resource usage:** every refresh runs `podman stats --no-stream`. CPU is the delta of the container's CPU time between two refreshes divided by the time between them, in percent of one core; the first refresh has no previous sample, so it shows the average since the container started (marked `avg`). Block I/O and network rates are deltas the same way. Disk use comes from `podman ps --size` (the writable layer and image + writable layer), `podman inspect` (which named volumes a container mounts) and `podman system df -v` (volume sizes and the storage totals). That scan is slow on large stores, so it runs in the background about every 60 s and the last result is shown meanwhile. The host filesystem size comes from `statfs` on Podman's graph root.
- **Inspect, health and events:** the info view runs one `podman inspect --type container` for the row (for a pod: its members plus the infra container, whose network namespace they share) when it opens and on every refresh while it is open; the list itself costs no extra calls, because the health mark comes from the `(healthy)` / `(unhealthy)` / `(starting)` suffix of `podman ps` `Status`. Podman lists `--tmpfs` / Quadlet `Tmpfs=` mounts under `HostConfig.Tmpfs`, not `Mounts`, so both are read. `H` runs `podman healthcheck run`. The event view streams `podman events --format json` and filters categories in podmanTUI, so changing the filter needs no new stream.
- **Descriptions:** from `systemctl --user show -p Description <unit>` for Quadlet-managed pods and containers, else from the OCI image labels `org.opencontainers.image.title` and `org.opencontainers.image.description`.
- **Quadlet awareness:** containers started by Quadlet carry the `PODMAN_SYSTEMD_UNIT` label. For those, start/stop/restart run `systemctl --user <verb> <unit>`; everything else uses `podman [pod] start|stop|restart`.
- **HTTP probe:** a small worker pool tries `GET http://` and then `https://` (certificate not verified) on each port with a 1 s timeout and caches the result for 30 s. Ports that answer HTTP(S) are frontends; open ports that do not are `TCP`.
- **Host binary built in a container:** the TUI has to run as you, on the host, to drive your rootless Podman and systemd user session and to open your browser. Running it in a container would need the Podman socket and host paths mounted in. So the `Containerfile` builds a static binary (`CGO_ENABLED=0`, `scratch` final stage) and `scripts/build.sh` copies it to `~/.local/bin`. No Go toolchain touches the host.
- **No `.build` Quadlet unit:** a Quadlet `.build` unit needs a build context. After the units are copied to `~/.config/containers/systemd/` that would have to be a host path to the checkout (or a remote Git URL that needs credentials for a private repo), so `scripts/build.sh` runs `podman build` from the repo instead.
- **No Go cache volume:** `podman build --volume` takes host directories, not named volumes, and bind mounts are not used here. Module downloads are cached by the image layer for `go.mod`/`go.sum` instead.

[↑ Back to TOC](#table-of-contents)

## Development

```bash
scripts/test.sh     # go vet + go test inside Podman
scripts/build.sh    # rebuild and reinstall ~/.local/bin/podmantui
scripts/start.sh    # start the demo pod as a test target (after install.sh --demo)
```

The `Containerfile` has these stages: `deps` (module download), `test` (`go vet` + `go test`), `build` (static binary with the version from `git describe`) and `final` (`scratch` with `/podmantui`). All Go sources carry an SPDX `AGPL-3.0-or-later` header.

Branches: `main` is the default branch and holds the reviewed code. All work is committed and pushed to `development`; changes reach `main` only through a pull request from `development` into `main`, which is merged by a person on GitHub.

[↑ Back to TOC](#table-of-contents)

## License

Copyright (C) 2026 UncleJS. This program is free software: you can redistribute it and/or modify it under the terms of the GNU Affero General Public License as published by the Free Software Foundation, either version 3 of the License, or (at your option) any later version.

See [LICENSE](LICENSE) for the full text.

[↑ Back to TOC](#table-of-contents)

---

© 2026 UncleJS — Licensed under [AGPL-3.0-or-later](https://www.gnu.org/licenses/agpl-3.0.txt)
