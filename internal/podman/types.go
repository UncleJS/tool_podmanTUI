// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 UncleJS

// Package podman reads pod and container state from the rootless podman CLI.
package podman

import (
	"context"
	"time"

	"github.com/UncleJS/podmanTUI/internal/traefik"
)

// SystemdUnitLabel is set by Quadlet/podman-generate-systemd on managed objects.
const SystemdUnitLabel = "PODMAN_SYSTEMD_UNIT"

// Port is one published port mapping (a range is expanded into several Ports).
type Port struct {
	HostIP        string // "" / "0.0.0.0" / "::" means all interfaces
	HostPort      int
	ContainerPort int
	Protocol      string // "tcp" or "udp"
}

// Container is a container as shown in the TUI.
type Container struct {
	ID      string
	Name    string
	Image   string
	State   string // running, exited, created, paused, ...
	Status  string // human status, e.g. "Up 8 hours"
	PodID   string
	PodName string
	IsInfra bool
	Pid     int // host PID of the main process, 0 if not running
	Ports   []Port
	Labels  map[string]string
	Created time.Time
	Unit    string   // systemd --user unit from SystemdUnitLabel, "" if none
	Command []string // container command arguments (podman ps "Command")
	// Description is the systemd unit's Description= ("" when unknown or
	// equal to the unit name).
	Description string
	// Traefik is the routing configuration read from a running Traefik
	// container, nil for other containers.
	Traefik *traefik.Config
}

// Pod is a pod with its member containers (infra container excluded from Containers).
type Pod struct {
	ID      string
	Name    string
	Status  string // Running, Exited, Degraded, ...
	InfraID string
	Labels  map[string]string
	Created time.Time
	Unit    string // systemd --user unit, "" if none
	// Description is the pod unit's Description= ("" when unknown).
	Description string
	Ports       []Port // deduplicated ports published by the pod
	Containers  []Container
	// Owners maps "<proto>/<containerPort>" (lowercase proto, e.g. "tcp/80",
	// "udp/53") to the name of the member container listening on that port,
	// several names joined with ", " in sorted order. Detected from /proc;
	// nil when unknown. Ports without an entry have no known owner.
	Owners map[string]string
}

// Snapshot is the full state at one point in time.
type Snapshot struct {
	Pods       []Pod       // sorted by name
	Standalone []Container // containers not in any pod, sorted by name
	Taken      time.Time
}

// Runner executes a podman command and returns its stdout. Tests stub it.
type Runner interface {
	Run(ctx context.Context, args ...string) ([]byte, error)
}

// Source produces Snapshots. *Client implements it.
type Source interface {
	Snapshot(ctx context.Context) (Snapshot, error)
}
