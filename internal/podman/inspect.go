// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 UncleJS

package podman

import (
	"context"
	"sort"
	"strings"
	"time"
)

// Inspect is the part of `podman inspect` the info view shows: state,
// health, mounts and network attachments of one container.
type Inspect struct {
	ID   string
	Name string

	Status       string // running, exited, ...
	ExitCode     int
	OOMKilled    bool
	Error        string // last start error, "" if none
	StartedAt    time.Time
	FinishedAt   time.Time
	RestartCount int

	// NetworkMode is HostConfig.NetworkMode: "pasta", "slirp4netns",
	// "bridge", "host", "none" or "container:<id>" for pod members that
	// share the infra container's network namespace.
	NetworkMode string
	Networks    []NetAttach // sorted by name; empty for pasta/host/none
	Mounts      []Mount     // sorted by destination

	// Health is nil when the container has no health check.
	Health *Health
	// HealthCmd is the health check command (Config.Healthcheck.Test
	// without its CMD/CMD-SHELL marker), "" when none.
	HealthCmd string
}

// Mount is one mount of a container.
type Mount struct {
	Type        string // volume, bind, tmpfs, image, devpts, ...
	Name        string // volume name ("" for other types)
	Source      string // host path (bind) or volume mount point
	Destination string // path inside the container
	RW          bool
	Options     []string
	// External is set when the data lives outside Podman's volume
	// directory; HostPath is then where it lives when Source doesn't say
	// (a volume's device= directory or share).
	External bool
	HostPath string
}

// NetAttach is the container's address on one network.
type NetAttach struct {
	Name      string
	IP        string
	PrefixLen int
	IPv6      string
	MAC       string
	Gateway   string
	Aliases   []string
}

// Health is the health check state.
type Health struct {
	Status        string // healthy, unhealthy, starting
	FailingStreak int
	Log           []HealthLog // oldest first
}

// HealthLog is one health check run.
type HealthLog struct {
	Start    time.Time
	End      time.Time
	ExitCode int
	Output   string
}

type inspectEntry struct {
	ID    string `json:"Id"`
	Name  string `json:"Name"`
	State struct {
		Status     string       `json:"Status"`
		ExitCode   int          `json:"ExitCode"`
		OOMKilled  bool         `json:"OOMKilled"`
		Error      string       `json:"Error"`
		StartedAt  string       `json:"StartedAt"`
		FinishedAt string       `json:"FinishedAt"`
		Health     *healthEntry `json:"Health"`
		OldHealth  *healthEntry `json:"Healthcheck"` // podman < 4
	} `json:"State"`
	RestartCount int `json:"RestartCount"`
	Config       struct {
		Healthcheck *struct {
			Test []string `json:"Test"`
		} `json:"Healthcheck"`
	} `json:"Config"`
	HostConfig struct {
		NetworkMode string `json:"NetworkMode"`
		// Tmpfs maps destination -> options; podman lists tmpfs mounts
		// (--tmpfs, Quadlet Tmpfs=) here, not in Mounts.
		Tmpfs map[string]string `json:"Tmpfs"`
	} `json:"HostConfig"`
	NetworkSettings struct {
		Networks map[string]struct {
			IPAddress         string   `json:"IPAddress"`
			IPPrefixLen       int      `json:"IPPrefixLen"`
			GlobalIPv6Address string   `json:"GlobalIPv6Address"`
			MacAddress        string   `json:"MacAddress"`
			Gateway           string   `json:"Gateway"`
			Aliases           []string `json:"Aliases"`
		} `json:"Networks"`
	} `json:"NetworkSettings"`
	Mounts []struct {
		Type        string   `json:"Type"`
		Name        string   `json:"Name"`
		Source      string   `json:"Source"`
		Destination string   `json:"Destination"`
		RW          bool     `json:"RW"`
		Options     []string `json:"Options"`
	} `json:"Mounts"`
}

type healthEntry struct {
	Status        string `json:"Status"`
	FailingStreak int    `json:"FailingStreak"`
	Log           []struct {
		Start    string `json:"Start"`
		End      string `json:"End"`
		ExitCode int    `json:"ExitCode"`
		Output   string `json:"Output"`
	} `json:"Log"`
}

// Inspect runs one `podman inspect` for the containers ids and returns them
// by full ID. A container removed meanwhile is left out; the error is only
// returned when nothing could be read.
func (c *Client) Inspect(ctx context.Context, ids []string) (map[string]Inspect, error) {
	if len(ids) == 0 {
		return map[string]Inspect{}, nil
	}
	args := append([]string{"inspect", "--type", "container", "--format", "json"}, ids...)
	out, err := c.r.Run(ctx, args...)
	res, perr := ParseInspect(out)
	if len(res) == 0 {
		if err != nil {
			return nil, err
		}
		if perr != nil {
			return nil, perr
		}
	}
	c.markExternal(ctx, res)
	return res, nil
}

// ParseInspect decodes `podman inspect --format json` container output.
func ParseInspect(out []byte) (map[string]Inspect, error) {
	entries, err := decodeList[inspectEntry](out, "inspect")
	if err != nil {
		return nil, err
	}
	res := make(map[string]Inspect, len(entries))
	for _, e := range entries {
		if e.ID == "" {
			continue
		}
		in := Inspect{
			ID:           e.ID,
			Name:         strings.TrimPrefix(e.Name, "/"),
			Status:       e.State.Status,
			ExitCode:     e.State.ExitCode,
			OOMKilled:    e.State.OOMKilled,
			Error:        e.State.Error,
			StartedAt:    parseInspectTime(e.State.StartedAt),
			FinishedAt:   parseInspectTime(e.State.FinishedAt),
			RestartCount: e.RestartCount,
			NetworkMode:  e.HostConfig.NetworkMode,
		}
		for name, n := range e.NetworkSettings.Networks {
			in.Networks = append(in.Networks, NetAttach{
				Name: name, IP: n.IPAddress, PrefixLen: n.IPPrefixLen, IPv6: n.GlobalIPv6Address,
				MAC: n.MacAddress, Gateway: n.Gateway, Aliases: n.Aliases,
			})
		}
		sort.Slice(in.Networks, func(a, b int) bool { return in.Networks[a].Name < in.Networks[b].Name })
		for _, m := range e.Mounts {
			in.Mounts = append(in.Mounts, Mount{
				Type: m.Type, Name: m.Name, Source: m.Source, Destination: m.Destination,
				RW: m.RW, Options: m.Options,
			})
		}
		for dest, opts := range e.HostConfig.Tmpfs {
			if hasMount(in.Mounts, dest) {
				continue
			}
			mt := Mount{Type: "tmpfs", Source: "tmpfs", Destination: dest, RW: true}
			for _, o := range strings.Split(opts, ",") {
				switch o = strings.TrimSpace(o); o {
				case "":
				case "ro":
					mt.RW = false
				default:
					mt.Options = append(mt.Options, o)
				}
			}
			in.Mounts = append(in.Mounts, mt)
		}
		sort.SliceStable(in.Mounts, func(a, b int) bool { return in.Mounts[a].Destination < in.Mounts[b].Destination })
		if hc := e.Config.Healthcheck; hc != nil {
			in.HealthCmd = healthTest(hc.Test)
		}
		h := e.State.Health
		if h == nil {
			h = e.State.OldHealth
		}
		if h != nil && (h.Status != "" || len(h.Log) > 0) && in.HealthCmd != "" {
			hl := &Health{Status: h.Status, FailingStreak: h.FailingStreak}
			for _, l := range h.Log {
				hl.Log = append(hl.Log, HealthLog{
					Start: parseInspectTime(l.Start), End: parseInspectTime(l.End),
					ExitCode: l.ExitCode, Output: l.Output,
				})
			}
			in.Health = hl
		} else if in.HealthCmd != "" {
			in.Health = &Health{Status: "starting"}
		}
		res[e.ID] = in
	}
	return res, nil
}

func hasMount(mounts []Mount, dest string) bool {
	for _, m := range mounts {
		if m.Destination == dest {
			return true
		}
	}
	return false
}

// healthTest turns Config.Healthcheck.Test into a command line. "NONE"
// means the check is disabled.
func healthTest(test []string) string {
	if len(test) == 0 {
		return ""
	}
	switch strings.ToUpper(test[0]) {
	case "NONE":
		return ""
	case "CMD", "CMD-SHELL":
		test = test[1:]
	}
	return strings.TrimSpace(strings.Join(test, " "))
}

// parseInspectTime parses podman's RFC 3339 times; the zero time
// (0001-01-01...) and unparsable values give a zero time.Time.
func parseInspectTime(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		// podman health logs use "2006-01-02 15:04:05.999999999 -0700 MST" in some versions.
		if t2, err2 := time.Parse("2006-01-02 15:04:05.999999999 -0700 MST", s); err2 == nil {
			t = t2
		} else {
			return time.Time{}
		}
	}
	if t.Year() <= 1 {
		return time.Time{}
	}
	return t
}

// HealthFromStatus extracts the health state podman ps appends to the
// status text ("Up 5 minutes (healthy)"): healthy, unhealthy, starting, or
// "" when the container has no health check.
func HealthFromStatus(status string) string {
	s := strings.ToLower(status)
	for _, h := range []string{"unhealthy", "healthy", "starting"} {
		if strings.HasSuffix(s, "("+h+")") {
			return h
		}
	}
	return ""
}
