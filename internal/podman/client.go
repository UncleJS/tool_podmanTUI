// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 UncleJS

package podman

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/UncleJS/podmanTUI/internal/procnet"
	"github.com/UncleJS/podmanTUI/internal/traefik"
)

// ExecRunner runs the podman binary via os/exec.
type ExecRunner struct {
	Bin string // defaults to "podman"
}

// Run executes Bin with args and returns stdout. On failure the error includes stderr.
func (r ExecRunner) Run(ctx context.Context, args ...string) ([]byte, error) {
	bin := r.Bin
	if bin == "" {
		bin = "podman"
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			return stdout.Bytes(), fmt.Errorf("%s %s: %w", bin, strings.Join(args, " "), err)
		}
		return stdout.Bytes(), fmt.Errorf("%s %s: %w: %s", bin, strings.Join(args, " "), err, msg)
	}
	return stdout.Bytes(), nil
}

// Client builds Snapshots from podman CLI output.
type Client struct {
	r          Runner
	now        func() time.Time
	procRoot   string // "" disables port owner detection
	cgroupRoot string

	// helper is the podmantui binary run as `podman unshare <helper>
	// procnet.HelperArg ...` when fd tables can't be read directly; "" disables it.
	helper string
	lookup func(procRoot, cgroupRoot string, members []procnet.Member) procnet.Result

	mu         sync.Mutex
	ownerCache map[string]ownerEntry // pod ID -> last helper result

	// Traefik config discovery (see traefik_fill.go).
	openRoot      func(dir string) (*os.Root, error)
	discoverFiles func(fsys fs.FS, args []string) traefik.Config
	addLabels     func(cfg *traefik.Config, labelled []traefik.Labelled)
	traefikMu     sync.Mutex
	traefikCache  map[string]traefikEntry // container ID -> files config

	// systemd unit descriptions (see units.go).
	describe UnitDescriber
	unitMu   sync.Mutex
	unitDesc map[string]string // unit -> cleaned description ("" if none)
	unitsAt  time.Time         // last full refresh

	// Resource usage (see stats.go and disk.go).
	stats statsCache
	disk  diskScanner

	// Bind mount counts per container ID (see binds.go).
	bindMu    sync.Mutex
	bindCache map[string]int
}

// ownerEntry caches a helper lookup, valid while the pod's member PIDs and
// listening ports stay the same.
type ownerEntry struct {
	key    string
	owners map[string]string
}

// NewClient returns a Client using r (ExecRunner{} if nil).
func NewClient(r Runner) *Client {
	if r == nil {
		r = ExecRunner{}
	}
	return &Client{
		r: r, now: time.Now, procRoot: "/proc", cgroupRoot: "/sys/fs/cgroup", lookup: procnet.Lookup,
		openRoot: os.OpenRoot, discoverFiles: traefikDiscover, addLabels: (*traefik.Config).AddLabels,
	}
}

// WithUnshareHelper enables the `podman unshare` fallback for port owner
// detection, using exe (normally the running podmantui binary). See
// procnet.Result.Denied for when it is needed.
func (c *Client) WithUnshareHelper(exe string) *Client {
	c.helper = exe
	return c
}

type psPort struct {
	HostIP        string `json:"host_ip"`
	ContainerPort int    `json:"container_port"`
	HostPort      int    `json:"host_port"`
	Range         int    `json:"range"`
	Protocol      string `json:"protocol"`
}

type psEntry struct {
	ID      string            `json:"Id"`
	Names   []string          `json:"Names"`
	Image   string            `json:"Image"`
	State   string            `json:"State"`
	Status  string            `json:"Status"`
	Pod     string            `json:"Pod"`
	PodName string            `json:"PodName"`
	IsInfra bool              `json:"IsInfra"`
	Pid     int               `json:"Pid"`
	Labels  map[string]string `json:"Labels"`
	Created int64             `json:"Created"`
	Started int64             `json:"StartedAt"`
	Ports   []psPort          `json:"Ports"`
	Command []string          `json:"Command"`
}

type podEntry struct {
	ID      string            `json:"Id"`
	Name    string            `json:"Name"`
	Status  string            `json:"Status"`
	InfraID string            `json:"InfraId"`
	Labels  map[string]string `json:"Labels"`
	Created string            `json:"Created"`
}

// Snapshot queries podman for pods and containers.
func (c *Client) Snapshot(ctx context.Context) (Snapshot, error) {
	podOut, err := c.r.Run(ctx, "pod", "ps", "--format", "json")
	if err != nil {
		return Snapshot{}, err
	}
	psOut, err := c.r.Run(ctx, "ps", "-a", "--pod", "--format", "json")
	if err != nil {
		return Snapshot{}, err
	}
	snap, err := build(podOut, psOut, c.now())
	if err != nil {
		return Snapshot{}, err
	}
	c.fillOwners(ctx, snap.Pods)
	c.fillBinds(ctx, &snap)
	c.fillTraefik(ctx, &snap)
	c.fillDescriptions(ctx, &snap)
	c.fillStats(ctx, &snap)
	c.fillDisk(ctx, &snap)
	return snap, nil
}

// fillOwners sets Pod.Owners for pods with published ports by inspecting
// /proc for the running member containers. Ports it can't attribute because
// the member processes run as subordinate UIDs are resolved through the
// unshare helper, if enabled; those results are cached per pod until its
// member PIDs or listening ports change.
func (c *Client) fillOwners(ctx context.Context, pods []Pod) {
	if c.procRoot == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	cache := make(map[string]ownerEntry)
	defer func() { c.ownerCache = cache }()
	for i := range pods {
		p := &pods[i]
		if len(p.Ports) == 0 {
			continue
		}
		var members []procnet.Member
		for _, ct := range p.Containers {
			if ct.IsInfra || ct.Pid <= 0 || !strings.EqualFold(ct.State, "running") {
				continue
			}
			members = append(members, procnet.Member{Name: ct.Name, Pid: ct.Pid})
		}
		if len(members) == 0 {
			continue
		}
		res := c.lookup(c.procRoot, c.cgroupRoot, members)
		p.Owners = res.Owners
		if !res.Denied || c.helper == "" {
			continue
		}
		key := strings.Join(procnet.HelperArgs(members), " ") + "|" + strings.Join(res.Listening, " ")
		e, ok := c.ownerCache[p.ID]
		if !ok || e.key != key {
			e = ownerEntry{key: key, owners: c.helperOwners(ctx, members)}
		}
		cache[p.ID] = e // failed lookups are cached too, so they aren't retried every refresh
		if len(e.owners) > len(p.Owners) {
			p.Owners = e.owners
		}
	}
}

// helperOwners runs the owner lookup as root of the rootless user namespace.
// It returns nil on any error.
func (c *Client) helperOwners(ctx context.Context, members []procnet.Member) map[string]string {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	args := append([]string{"unshare", c.helper, procnet.HelperArg}, procnet.HelperArgs(members)...)
	out, err := c.r.Run(ctx, args...)
	if err != nil {
		return nil
	}
	var owners map[string]string
	if json.Unmarshal(out, &owners) != nil || len(owners) == 0 {
		return nil
	}
	return owners
}

func decodeList[T any](data []byte, what string) ([]T, error) {
	data = bytes.TrimSpace(data)
	if len(data) == 0 || bytes.Equal(data, []byte("null")) {
		return nil, nil
	}
	var out []T
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("decode %s json: %w", what, err)
	}
	return out, nil
}

func build(podOut, psOut []byte, now time.Time) (Snapshot, error) {
	pods, err := decodeList[podEntry](podOut, "pod ps")
	if err != nil {
		return Snapshot{}, err
	}
	ctrs, err := decodeList[psEntry](psOut, "ps")
	if err != nil {
		return Snapshot{}, err
	}

	snap := Snapshot{Taken: now, Pods: []Pod{}, Standalone: []Container{}}
	index := make(map[string]int, len(pods))
	for _, p := range pods {
		created, _ := time.Parse(time.RFC3339Nano, p.Created)
		index[p.ID] = len(snap.Pods)
		snap.Pods = append(snap.Pods, Pod{
			ID:      p.ID,
			Name:    p.Name,
			Status:  p.Status,
			InfraID: p.InfraID,
			Labels:  p.Labels,
			Created: created,
			Unit:    p.Labels[SystemdUnitLabel],
		})
	}

	for _, e := range ctrs {
		ct := toContainer(e)
		i, ok := index[ct.PodID]
		if ct.PodID == "" || !ok {
			snap.Standalone = append(snap.Standalone, ct)
			continue
		}
		p := &snap.Pods[i]
		p.Ports = append(p.Ports, ct.Ports...)
		if ct.IsInfra || ct.ID == p.InfraID {
			if isUp(ct.State) {
				p.Started = ct.Started
			}
			continue
		}
		p.Containers = append(p.Containers, ct)
	}

	for i := range snap.Pods {
		p := &snap.Pods[i]
		p.Ports = DedupPorts(p.Ports)
		if p.Started.IsZero() {
			p.Started = earliestStart(p.Containers)
		}
		sort.SliceStable(p.Containers, func(a, b int) bool { return p.Containers[a].Name < p.Containers[b].Name })
	}
	sort.SliceStable(snap.Pods, func(a, b int) bool { return snap.Pods[a].Name < snap.Pods[b].Name })
	sort.SliceStable(snap.Standalone, func(a, b int) bool { return snap.Standalone[a].Name < snap.Standalone[b].Name })
	return snap, nil
}

func toContainer(e psEntry) Container {
	name := ""
	if len(e.Names) > 0 {
		name = e.Names[0]
	}
	var ports []Port
	for _, pp := range e.Ports {
		n := pp.Range
		if n < 1 {
			n = 1
		}
		proto := strings.ToLower(pp.Protocol)
		if proto == "" {
			proto = "tcp"
		}
		for i := 0; i < n; i++ {
			ports = append(ports, Port{
				HostIP:        pp.HostIP,
				HostPort:      pp.HostPort + i,
				ContainerPort: pp.ContainerPort + i,
				Protocol:      proto,
			})
		}
	}
	var created, started time.Time
	if e.Created > 0 {
		created = time.Unix(e.Created, 0)
	}
	if e.Started > 0 {
		started = time.Unix(e.Started, 0)
	}
	return Container{
		ID:      e.ID,
		Name:    name,
		Image:   e.Image,
		State:   e.State,
		Status:  e.Status,
		Health:  HealthFromStatus(e.Status),
		PodID:   e.Pod,
		PodName: e.PodName,
		IsInfra: e.IsInfra,
		Pid:     e.Pid,
		Ports:   DedupPorts(ports),
		Labels:  e.Labels,
		Created: created,
		Started: started,
		Unit:    e.Labels[SystemdUnitLabel],
		Command: e.Command,
	}
}

// isUp reports whether a container in state has been started and not
// stopped since (so its Started time is its uptime start).
func isUp(state string) bool {
	switch strings.ToLower(state) {
	case "running", "paused":
		return true
	}
	return false
}

// earliestStart is the earliest start time of the running containers; zero
// when none is running.
func earliestStart(ctrs []Container) time.Time {
	var t time.Time
	for _, c := range ctrs {
		if !isUp(c.State) || c.Started.IsZero() {
			continue
		}
		if t.IsZero() || c.Started.Before(t) {
			t = c.Started
		}
	}
	return t
}

// DedupPorts returns ports without duplicates, sorted by HostPort, then
// protocol, host IP and container port. Empty protocol is treated as "tcp".
func DedupPorts(in []Port) []Port {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[Port]struct{}, len(in))
	out := make([]Port, 0, len(in))
	for _, p := range in {
		if p.Protocol == "" {
			p.Protocol = "tcp"
		}
		if _, ok := seen[p]; ok {
			continue
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	sort.Slice(out, func(a, b int) bool {
		x, y := out[a], out[b]
		if x.HostPort != y.HostPort {
			return x.HostPort < y.HostPort
		}
		if x.Protocol != y.Protocol {
			return x.Protocol < y.Protocol
		}
		if x.HostIP != y.HostIP {
			return x.HostIP < y.HostIP
		}
		return x.ContainerPort < y.ContainerPort
	})
	return out
}
