// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 UncleJS

package podman

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"sort"
	"strings"
	"time"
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
	r   Runner
	now func() time.Time
}

// NewClient returns a Client using r (ExecRunner{} if nil).
func NewClient(r Runner) *Client {
	if r == nil {
		r = ExecRunner{}
	}
	return &Client{r: r, now: time.Now}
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
	Labels  map[string]string `json:"Labels"`
	Created int64             `json:"Created"`
	Ports   []psPort          `json:"Ports"`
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
	return build(podOut, psOut, c.now())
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
			continue
		}
		p.Containers = append(p.Containers, ct)
	}

	for i := range snap.Pods {
		p := &snap.Pods[i]
		p.Ports = DedupPorts(p.Ports)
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
	var created time.Time
	if e.Created > 0 {
		created = time.Unix(e.Created, 0)
	}
	return Container{
		ID:      e.ID,
		Name:    name,
		Image:   e.Image,
		State:   e.State,
		Status:  e.Status,
		PodID:   e.Pod,
		PodName: e.PodName,
		IsInfra: e.IsInfra,
		Ports:   DedupPorts(ports),
		Labels:  e.Labels,
		Created: created,
		Unit:    e.Labels[SystemdUnitLabel],
	}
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
