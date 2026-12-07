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
	ID     string
	Name   string
	Image  string
	State  string // running, exited, created, paused, ...
	Status string // human status, e.g. "Up 8 hours"
	// Health is the health check state from Status: healthy, unhealthy,
	// starting, or "" when the container has no health check.
	Health  string
	PodID   string
	PodName string
	IsInfra bool
	Pid     int // host PID of the main process, 0 if not running
	// External is the number of mounts whose data lives outside Podman's
	// volume directory: bind mounts and volumes backed by another host
	// directory or share (see external.go).
	External int
	Ports    []Port
	Labels   map[string]string
	Created  time.Time
	// Started is when the container was last started (podman ps StartedAt);
	// zero when it never ran.
	Started time.Time
	Unit    string   // systemd --user unit from SystemdUnitLabel, "" if none
	Command []string // container command arguments (podman ps "Command")
	// Description is the systemd unit's Description= ("" when unknown or
	// equal to the unit name).
	Description string
	// Traefik is the routing configuration read from a running Traefik
	// container, nil for other containers.
	Traefik *traefik.Config
	// Stats is the live resource usage from `podman stats`; nil when the
	// container isn't running or no sample is available yet.
	Stats *Stats
	// Disk is the disk space used (writable layer, image, volumes), refreshed
	// in the background about once a minute; nil until the first scan.
	Disk *DiskUsage
}

// Stats is one resource usage sample of a container, or the sum over a pod's
// containers (infra included).
type Stats struct {
	// CPUPercent is the current CPU use in percent of one CPU (100 = one
	// full core, like podman stats/top; may exceed 100), computed from the
	// CPU time delta between the last two samples. On the first sample it is
	// the average since the container started (CPUAvg).
	CPUPercent float64
	CPUAvg     float64 // average CPU percent since start
	CPUCurrent bool    // CPUPercent is a delta, not the average fallback

	MemUsage   uint64  // bytes
	MemLimit   uint64  // bytes (container limit, or host RAM when unlimited)
	MemPercent float64 // MemUsage/MemLimit in percent

	BlockRead, BlockWrite         uint64  // cumulative bytes since start
	BlockReadRate, BlockWriteRate float64 // bytes/s over the last interval, 0 on the first sample

	// Network counters. Pod members share one network namespace, so for a
	// pod these are the namespace's counters (not summed per member).
	NetRx, NetTx         uint64
	NetRxRate, NetTxRate float64

	PIDs int
}

// DiskUsage is the disk space used by a container, or by a pod (members and
// infra summed, each volume counted once).
type DiskUsage struct {
	RW      int64         // writable layer bytes (podman ps --size rwSize)
	RootFS  int64         // image + writable layer bytes (rootFsSize)
	Volumes []VolumeUsage // named volumes mounted, sorted by name
	Scanned time.Time     // when the sizes were measured
}

// VolumeUsage is the size of one named volume.
type VolumeUsage struct {
	Name string
	Size int64 // bytes; -1 when unknown
}

// Total is RW plus the volume sizes (the image layers are shared and not
// counted).
func (d *DiskUsage) Total() int64 {
	if d == nil {
		return 0
	}
	t := d.RW
	for _, v := range d.Volumes {
		if v.Size > 0 {
			t += v.Size
		}
	}
	return t
}

// HostUsage is the usage of all containers together plus Podman's storage.
type HostUsage struct {
	NCPU     int    // online CPUs
	MemTotal uint64 // host RAM bytes
	// Containers is the sum over all running containers; nil when there is
	// no stats sample.
	Containers *Stats
	// Storage is Podman's rootless storage as `podman system df` reports it;
	// zero until the first background scan.
	ImagesSize, ContainersSize, VolumesSize int64
	// FS is the filesystem holding Podman's graph root (statfs).
	FSUsed, FSTotal uint64
	Scanned         time.Time // when the storage sizes were measured
}

// Pod is a pod with its member containers (infra container excluded from Containers).
type Pod struct {
	ID      string
	Name    string
	Status  string // Running, Exited, Degraded, ...
	InfraID string
	Labels  map[string]string
	Created time.Time
	// Started is when the pod's infra container was started, or (without a
	// running infra container) the earliest start of a running member; zero
	// when nothing is running.
	Started time.Time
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
	// Stats sums the running containers' Stats (infra included); nil when
	// none has a sample.
	Stats *Stats
	// Disk sums the containers' DiskUsage (infra included, volumes counted
	// once); nil until the first scan.
	Disk *DiskUsage
}

// Snapshot is the full state at one point in time.
type Snapshot struct {
	Pods       []Pod       // sorted by name
	Standalone []Container // containers not in any pod, sorted by name
	Taken      time.Time
	Host       HostUsage
}

// Runner executes a podman command and returns its stdout. Tests stub it.
type Runner interface {
	Run(ctx context.Context, args ...string) ([]byte, error)
}

// Source produces Snapshots. *Client implements it.
type Source interface {
	Snapshot(ctx context.Context) (Snapshot, error)
}
