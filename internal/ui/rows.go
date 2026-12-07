// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 UncleJS

package ui

import (
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/UncleJS/podmanTUI/internal/actions"
	"github.com/UncleJS/podmanTUI/internal/podman"
	"github.com/UncleJS/podmanTUI/internal/probe"
	"github.com/UncleJS/podmanTUI/internal/urls"
)

// RowKind is the kind of a list row.
type RowKind int

const (
	// RowPod is a pod.
	RowPod RowKind = iota
	// RowMember is a container inside a pod.
	RowMember
	// RowContainer is a standalone container.
	RowContainer
)

// Row is one selectable line of the tree list.
type Row struct {
	Kind   RowKind
	ID     string
	Name   string
	State  string // pod status or container state
	Status string // container human status ("Up 8 hours")
	// Health is healthy, unhealthy, starting or "" (no health check); on a
	// pod row it is the worst of its members.
	Health string
	// External is the number of mounts stored outside Podman's volume
	// directory; on a pod row the sum over its members.
	External int
	Image    string
	Unit     string
	PodID    string
	PodName  string
	Created  time.Time
	Started  time.Time // last start (pods: see podman.Pod.Started); zero if never
	Labels   map[string]string
	// Description is the systemd unit's Description= or, for containers
	// without one, the OCI image title/description ("" when none).
	Description string
	// Ports are shown in the Ports column (nil for pod members).
	Ports []podman.Port
	// LinkPorts are used for opening/copying and the detail pane; for a pod
	// member these are the pod's ports.
	LinkPorts []podman.Port
	// Owners maps PortKey of a pod port to the member listening on it (pod
	// and member rows; nil when unknown).
	Owners    map[string]string
	Last      bool // last member of its pod (draws └─)
	Members   int  // pods: number of member containers
	Collapsed bool // pods: members are hidden
	// Stats and Disk are the resource usage (the pod's sums on pod rows);
	// nil when there is no data.
	Stats *podman.Stats
	Disk  *podman.DiskUsage
}

// PortKey is the key of p in Pod.Owners, e.g. "tcp/80".
func PortKey(p podman.Port) string {
	proto := strings.ToLower(p.Protocol)
	if proto == "" {
		proto = "tcp"
	}
	return proto + "/" + strconv.Itoa(p.ContainerPort)
}

// Key identifies a row across refreshes.
func (r Row) Key() string {
	if r.Kind == RowPod {
		return "pod:" + r.ID
	}
	return "ctr:" + r.ID
}

// Target is what lifecycle/log actions act on.
func (r Row) Target() actions.Target {
	t := actions.Target{Kind: actions.KindContainer, ID: r.ID, Name: r.Name, Unit: r.Unit}
	if r.Kind == RowPod {
		t.Kind = actions.KindPod
	}
	return t
}

// KindLabel is "pod" or "container".
func (r Row) KindLabel() string {
	if r.Kind == RowPod {
		return "pod"
	}
	return "container"
}

// Filter selects which rows are shown.
type Filter struct {
	All   bool   // false: running only
	Query string // case-insensitive substring of name/image/pod name
	// Sort orders the pods, the members within each pod and the standalone
	// containers (SortName keeps the snapshot's name order).
	Sort SortBy
}

// PodRunning reports whether a pod counts as running (status not Exited/Created/Stopped).
func PodRunning(status string) bool {
	switch strings.ToLower(status) {
	case "exited", "created", "stopped", "":
		return false
	}
	return true
}

// ContainerRunning reports whether a container state counts as running.
func ContainerRunning(state string) bool {
	switch strings.ToLower(state) {
	case "running", "paused", "restarting", "stopping":
		return true
	}
	return false
}

func containerMatches(c podman.Container, q string) bool {
	return q == "" ||
		strings.Contains(strings.ToLower(c.Name), q) ||
		strings.Contains(strings.ToLower(c.Image), q) ||
		strings.Contains(strings.ToLower(c.PodName), q)
}

// BuildRows flattens a Snapshot into tree rows: each pod followed by its
// members, then the standalone containers. collapsed (may be nil) reports
// whether a pod's members are hidden; it is ignored while a query is set so
// matches are never hidden.
func BuildRows(s podman.Snapshot, f Filter, collapsed func(podID string) bool) []Row {
	q := strings.ToLower(strings.TrimSpace(f.Query))
	var rows []Row
	for _, p := range sortPods(s.Pods, f.Sort) {
		if !f.All && !PodRunning(p.Status) {
			continue
		}
		podHit := q == "" || strings.Contains(strings.ToLower(p.Name), q)
		var members []podman.Container
		for _, c := range sortContainers(p.Containers, f.Sort) {
			if c.IsInfra {
				continue
			}
			if podHit || containerMatches(c, q) {
				members = append(members, c)
			}
		}
		if !podHit && len(members) == 0 {
			continue
		}
		total := 0
		for _, c := range p.Containers {
			if !c.IsInfra {
				total++
			}
		}
		hide := q == "" && total > 0 && collapsed != nil && collapsed(p.ID)
		rows = append(rows, Row{
			Kind: RowPod, ID: p.ID, Name: p.Name, State: p.Status, Unit: p.Unit,
			Description: p.Description, Created: p.Created, Started: p.Started, Labels: p.Labels, Ports: p.Ports, LinkPorts: p.Ports,
			Owners: p.Owners, Members: total, Collapsed: hide, Stats: p.Stats, Disk: p.Disk,
			Health: PodHealth(p.Containers), External: PodExternal(p.Containers),
		})
		if hide {
			continue
		}
		for i, c := range members {
			rows = append(rows, Row{
				Kind: RowMember, ID: c.ID, Name: c.Name, State: c.State, Status: c.Status, Health: c.Health, External: c.External,
				Image: c.Image, Unit: c.Unit, PodID: p.ID, PodName: p.Name,
				Description: ContainerDescription(c), Created: c.Created, Started: c.Started, Labels: c.Labels, LinkPorts: p.Ports, Owners: p.Owners,
				Last: i == len(members)-1, Stats: c.Stats, Disk: c.Disk,
			})
		}
	}
	for _, c := range sortContainers(s.Standalone, f.Sort) {
		if c.IsInfra {
			continue
		}
		if !f.All && !ContainerRunning(c.State) {
			continue
		}
		if !containerMatches(c, q) {
			continue
		}
		rows = append(rows, Row{
			Kind: RowContainer, ID: c.ID, Name: c.Name, State: c.State, Status: c.Status, Health: c.Health, External: c.External,
			Image: c.Image, Unit: c.Unit, Created: c.Created, Started: c.Started, Labels: c.Labels,
			Description: ContainerDescription(c), Ports: c.Ports, LinkPorts: c.Ports,
			Stats: c.Stats, Disk: c.Disk,
		})
	}
	return rows
}

// healthRank orders health states from best to worst.
func healthRank(h string) int {
	switch h {
	case "healthy":
		return 1
	case "starting":
		return 2
	case "unhealthy":
		return 3
	}
	return 0
}

// PodExternal is the number of external mounts of the pod's members (infra
// excluded).
func PodExternal(ctrs []podman.Container) int {
	n := 0
	for _, c := range ctrs {
		if !c.IsInfra {
			n += c.External
		}
	}
	return n
}

// PodHealth is the worst health of the pod's member containers ("" when
// none has a health check).
func PodHealth(ctrs []podman.Container) string {
	worst := ""
	for _, c := range ctrs {
		if !c.IsInfra && healthRank(c.Health) > healthRank(worst) {
			worst = c.Health
		}
	}
	return worst
}

// OCI image labels used for descriptions.
const (
	labelTitle       = "org.opencontainers.image.title"
	labelDescription = "org.opencontainers.image.description"
)

// ContainerDescription is the unit's Description=, else the OCI image
// description from labels (see OCIDescription).
func ContainerDescription(c podman.Container) string {
	if d := strings.TrimSpace(c.Description); d != "" {
		return d
	}
	return OCIDescription(c.Labels)
}

// OCIDescription is "title: description" from the OCI image labels, or the
// one that is set (just the title when both are equal).
func OCIDescription(labels map[string]string) string {
	title := oneLine(labels[labelTitle])
	desc := oneLine(labels[labelDescription])
	switch {
	case title == "":
		return desc
	case desc == "" || strings.EqualFold(title, desc):
		return title
	}
	return title + ": " + desc
}

// FindRow returns the index of the row with key, or fallback clamped to the
// row range when it is gone (-1 for no rows).
func FindRow(rows []Row, key string, fallback int) int {
	if len(rows) == 0 {
		return -1
	}
	if key != "" {
		for i, r := range rows {
			if r.Key() == key {
				return i
			}
		}
	}
	return max(0, min(fallback, len(rows)-1))
}

// Counts summarises a Snapshot (infra containers excluded).
type Counts struct {
	Pods, PodsRunning, Containers, Running int
}

// CountSnapshot counts pods and containers in s.
func CountSnapshot(s podman.Snapshot) Counts {
	var c Counts
	add := func(ct podman.Container) {
		if ct.IsInfra {
			return
		}
		c.Containers++
		if ContainerRunning(ct.State) {
			c.Running++
		}
	}
	for _, p := range s.Pods {
		c.Pods++
		if PodRunning(p.Status) {
			c.PodsRunning++
		}
		for _, ct := range p.Containers {
			add(ct)
		}
	}
	for _, ct := range s.Standalone {
		add(ct)
	}
	return c
}

// LinkInfo is a urls.Link with its probe result.
type LinkInfo struct {
	urls.Link
	Probe  probe.Result
	Probed bool
	// InPod is set for pod ports; Owner is then the listening member
	// container ("" when it could not be detected).
	InPod bool
	Owner string
}

// WithOwners returns links with InPod/Owner set from owners (pod ports).
func WithOwners(links []LinkInfo, owners map[string]string) []LinkInfo {
	for i := range links {
		links[i].InPod = true
		links[i].Owner = owners[PortKey(links[i].Port)]
	}
	return links
}

// Frontend reports whether the port answered HTTP(S).
func (l LinkInfo) Frontend() bool { return l.Probed && l.Probe.Frontend() }

// Badge is the probe badge ("…" while unknown).
func (l LinkInfo) Badge() string {
	if !l.Probed {
		return "…"
	}
	return l.Probe.Badge()
}

// BuildLinks creates links for ports using cached probe results from get
// (may be nil). Frontends come first, then other TCP ports, then UDP; each
// group by host port.
func BuildLinks(ports []podman.Port, mode urls.HostMode, hosts urls.Hosts, get func(string) (probe.Result, bool)) []LinkInfo {
	if len(ports) == 0 {
		return nil
	}
	lookup := func(p podman.Port) (probe.Result, bool) {
		if get == nil || strings.EqualFold(p.Protocol, "udp") {
			return probe.Result{}, false
		}
		r, ok := get(urls.ProbeAddr(p))
		if ok && r.Kind == probe.Unknown {
			ok = false
		}
		return r, ok
	}
	scheme := func(p podman.Port) string {
		if r, ok := lookup(p); ok {
			return r.Scheme()
		}
		return "http"
	}
	base := urls.Build(ports, mode, hosts, scheme)
	out := make([]LinkInfo, len(base))
	for i, l := range base {
		r, ok := lookup(l.Port)
		out[i] = LinkInfo{Link: l, Probe: r, Probed: ok}
	}
	rank := func(l LinkInfo) int {
		switch {
		case l.URL == "":
			return 2
		case l.Frontend():
			return 0
		default:
			return 1
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		ri, rj := rank(out[i]), rank(out[j])
		if ri != rj {
			return ri < rj
		}
		return out[i].Port.HostPort < out[j].Port.HostPort
	})
	return out
}

// URLLinks returns the links that have a URL (TCP ports).
func URLLinks(links []LinkInfo) []LinkInfo {
	var out []LinkInfo
	for _, l := range links {
		if l.URL != "" {
			out = append(out, l)
		}
	}
	return out
}

// DirectLink picks the link to act on without asking: the only frontend, or
// the only URL. ok is false when the user must choose (or nothing exists).
func DirectLink(links []LinkInfo) (LinkInfo, bool) {
	cands := URLLinks(links)
	var fronts []LinkInfo
	for _, l := range cands {
		if l.Frontend() {
			fronts = append(fronts, l)
		}
	}
	if len(fronts) == 1 {
		return fronts[0], true
	}
	if len(cands) == 1 {
		return cands[0], true
	}
	return LinkInfo{}, false
}

// ProbeAddrs lists the distinct TCP addresses to probe for a Snapshot: the
// ports of every pod and standalone container.
func ProbeAddrs(s podman.Snapshot) []string {
	seen := map[string]bool{}
	var out []string
	add := func(ports []podman.Port) {
		for _, p := range ports {
			if strings.EqualFold(p.Protocol, "udp") || p.HostPort <= 0 {
				continue
			}
			a := urls.ProbeAddr(p)
			if !seen[a] {
				seen[a] = true
				out = append(out, a)
			}
		}
	}
	for _, p := range s.Pods {
		add(p.Ports)
	}
	for _, c := range s.Standalone {
		add(c.Ports)
	}
	return out
}
