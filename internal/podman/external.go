// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 UncleJS

package podman

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"time"
)

// External mounts are mounts whose data lives outside rootless Podman's
// own volume directory (normally ~/.local/share/containers/storage/volumes):
// bind mounts of host paths, volumes created with a device= option (a host
// directory or a network share), volumes of a non-local driver, and local
// volumes with a mount point elsewhere. tmpfs and image mounts are never
// external.

// inspectMountsFormat prints "<id> <mounts as JSON>" per container.
const inspectMountsFormat = `{{.Id}} {{json .Mounts}}`

// volumeTTL is how long the volume list is reused; a mount of a volume
// that isn't in the list refreshes it at once.
const volumeTTL = 30 * time.Second

// mountRef is the part of an inspect mount that external() needs.
type mountRef struct {
	Type   string `json:"Type"`
	Name   string `json:"Name"`
	Source string `json:"Source"`
}

// volumeEntry is one line of `podman volume ls --format json`.
type volumeEntry struct {
	Name       string            `json:"Name"`
	Driver     string            `json:"Driver"`
	Mountpoint string            `json:"Mountpoint"`
	Options    map[string]string `json:"Options"`
}

// extState caches what external mount detection reads. Guarded by mu.
type extState struct {
	mounts       map[string][]mountRef // container ID -> mounts (fixed per ID)
	vols         map[string]volumeEntry
	volsAt       time.Time
	volPath      string // podman's volume directory, "" when unknown
	volPathTried bool
}

// fillExternal sets Container.External: the number of its mounts whose data
// lives outside Podman's volume directory. A container's mounts are fixed
// when it is created (a re-created container has a new ID), so each ID is
// inspected once and kept while the container exists.
func (c *Client) fillExternal(ctx context.Context, snap *Snapshot) {
	var all []*Container
	for i := range snap.Pods {
		for j := range snap.Pods[i].Containers {
			all = append(all, &snap.Pods[i].Containers[j])
		}
	}
	for i := range snap.Standalone {
		all = append(all, &snap.Standalone[i])
	}

	c.extMu.Lock()
	defer c.extMu.Unlock()
	e := &c.ext
	var missing []string
	for _, ct := range all {
		if _, ok := e.mounts[ct.ID]; !ok && ct.ID != "" {
			missing = append(missing, ct.ID)
		}
	}
	if len(missing) > 0 {
		args := append([]string{"inspect", "--type", "container", "--format", inspectMountsFormat}, missing...)
		// A container removed meanwhile fails the call but leaves the others.
		out, _ := c.r.Run(ctx, args...)
		if e.mounts == nil {
			e.mounts = map[string][]mountRef{}
		}
		for id, ms := range parseInspectMounts(out) {
			e.mounts[id] = ms
		}
	}
	keep := make(map[string][]mountRef, len(all))
	for _, ct := range all {
		if ms, ok := e.mounts[ct.ID]; ok {
			keep[ct.ID] = ms
		}
	}
	e.mounts = keep

	c.loadVolumes(ctx, keep)
	for _, ct := range all {
		n := 0
		for _, m := range keep[ct.ID] {
			if ext, _ := e.external(m.Type, m.Name, m.Source); ext {
				n++
			}
		}
		ct.External = n
	}
}

// loadVolumes refreshes the volume list when it is old or lacks a volume
// that one of mounts uses, and reads the volume directory once. Called
// with extMu held.
func (c *Client) loadVolumes(ctx context.Context, mounts map[string][]mountRef) {
	e := &c.ext
	if !e.volPathTried {
		e.volPathTried = true
		if out, err := c.r.Run(ctx, "info", "--format", "{{.Store.VolumePath}}"); err == nil {
			e.volPath = strings.TrimSpace(string(out))
		}
	}
	need := e.vols == nil || c.now().Sub(e.volsAt) > volumeTTL
	if !need {
	scan:
		for _, ms := range mounts {
			for _, m := range ms {
				if _, ok := e.vols[m.Name]; m.Type == "volume" && !ok {
					need = true
					break scan
				}
			}
		}
	}
	if !need {
		return
	}
	any := false
	for _, ms := range mounts {
		for _, m := range ms {
			any = any || m.Type == "volume"
		}
	}
	if !any {
		return // nothing to look up
	}
	out, err := c.r.Run(ctx, "volume", "ls", "--format", "json")
	if err != nil {
		return
	}
	list, err := decodeList[volumeEntry](out, "volume ls")
	if err != nil {
		return
	}
	e.vols = make(map[string]volumeEntry, len(list))
	for _, v := range list {
		e.vols[v.Name] = v
	}
	e.volsAt = c.now()
}

// external reports whether a mount's data lives outside Podman's volume
// directory, and where it lives on the host when that differs from source
// (a volume's device= directory or share).
func (e *extState) external(typ, name, source string) (bool, string) {
	switch typ {
	case "bind":
		return !e.inVolPath(source), ""
	case "volume":
		v, ok := e.vols[name]
		if !ok {
			return false, "" // unknown: don't guess
		}
		if dev := v.Options["device"]; dev != "" {
			return true, dev
		}
		if v.Driver != "" && v.Driver != "local" {
			return true, ""
		}
		mp := v.Mountpoint
		if mp == "" {
			mp = source
		}
		return mp != "" && !e.inVolPath(mp), ""
	}
	return false, ""
}

// inVolPath reports whether p is inside Podman's volume directory; false
// when that directory is unknown.
func (e *extState) inVolPath(p string) bool {
	if e.volPath == "" || p == "" {
		return false
	}
	rel, err := filepath.Rel(e.volPath, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, "../") && !filepath.IsAbs(rel)
}

// markExternal sets Mount.External and Mount.HostPath for the mounts of an
// info-view inspect, reusing the volume list.
func (c *Client) markExternal(ctx context.Context, res map[string]Inspect) {
	c.extMu.Lock()
	defer c.extMu.Unlock()
	mounts := map[string][]mountRef{}
	for id, in := range res {
		for _, m := range in.Mounts {
			mounts[id] = append(mounts[id], mountRef{Type: m.Type, Name: m.Name, Source: m.Source})
		}
	}
	c.loadVolumes(ctx, mounts)
	for id, in := range res {
		for i := range in.Mounts {
			m := &in.Mounts[i]
			m.External, m.HostPath = c.ext.external(m.Type, m.Name, m.Source)
		}
		res[id] = in
	}
}

// parseInspectMounts reads inspectMountsFormat output: full ID -> mounts.
func parseInspectMounts(out []byte) map[string][]mountRef {
	res := map[string][]mountRef{}
	for _, line := range strings.Split(string(out), "\n") {
		id, js, ok := strings.Cut(strings.TrimSpace(line), " ")
		if !ok || strings.ContainsAny(id, ":=") {
			continue // not an ID line (e.g. an error message)
		}
		var ms []mountRef
		if json.Unmarshal([]byte(js), &ms) != nil {
			continue
		}
		res[id] = ms
	}
	return res
}
