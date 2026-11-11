// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 UncleJS

package podman

import (
	"bufio"
	"bytes"
	"context"
	"os/exec"
	"strings"
	"time"
)

// UnitDescriber returns the Description= of each of the given systemd --user
// units, keyed by unit name as passed in. Units it can't describe are left
// out; nil means the lookup failed.
type UnitDescriber func(ctx context.Context, units []string) map[string]string

// unitRefresh is how often all cached unit descriptions are fetched again.
const unitRefresh = 60 * time.Second

// WithUnitDescriber enables unit descriptions (Pod.Description,
// Container.Description) using d, e.g. SystemctlDescriber.
func (c *Client) WithUnitDescriber(d UnitDescriber) *Client {
	c.describe = d
	return c
}

// fillDescriptions sets the Description of pods and containers that have a
// systemd unit. Descriptions are cached; the describer is called when a unit
// not seen before appears, and for all units every unitRefresh.
func (c *Client) fillDescriptions(ctx context.Context, snap *Snapshot) {
	if c.describe == nil {
		return
	}
	var units []string
	seen := make(map[string]struct{})
	add := func(u string) {
		if u == "" {
			return
		}
		if _, ok := seen[u]; !ok {
			seen[u] = struct{}{}
			units = append(units, u)
		}
	}
	for _, p := range snap.Pods {
		add(p.Unit)
		for _, ct := range p.Containers {
			add(ct.Unit)
		}
	}
	for _, ct := range snap.Standalone {
		add(ct.Unit)
	}
	if len(units) == 0 {
		return
	}

	c.unitMu.Lock()
	defer c.unitMu.Unlock()
	now := c.now()
	full := c.unitsAt.IsZero() || now.Sub(c.unitsAt) >= unitRefresh || now.Before(c.unitsAt)
	var need []string
	for _, u := range units {
		if _, ok := c.unitDesc[u]; full || !ok {
			need = append(need, u)
		}
	}
	cache := make(map[string]string, len(units))
	for _, u := range units { // keeps current units only
		if d, ok := c.unitDesc[u]; ok {
			cache[u] = d
		}
	}
	if len(need) > 0 {
		got := c.describe(ctx, need)
		for _, u := range need {
			if d, ok := got[u]; ok || got != nil {
				cache[u] = cleanDescription(u, d)
			} else if _, ok := cache[u]; !ok {
				cache[u] = "" // failed lookup: cached until the next full refresh
			}
		}
		if full {
			c.unitsAt = now
		}
	}
	c.unitDesc = cache

	for i := range snap.Pods {
		p := &snap.Pods[i]
		p.Description = cache[p.Unit]
		for j := range p.Containers {
			p.Containers[j].Description = cache[p.Containers[j].Unit]
		}
	}
	for i := range snap.Standalone {
		snap.Standalone[i].Description = cache[snap.Standalone[i].Unit]
	}
}

// cleanDescription returns d trimmed, or "" when it only repeats the unit
// name (systemd's fallback for units without a Description=).
func cleanDescription(unit, d string) string {
	d = strings.TrimSpace(d)
	base := strings.TrimSuffix(unit, ".service")
	if d == unit || d == base || d == base+".service" {
		return ""
	}
	return d
}

// SystemctlDescriber is a UnitDescriber that runs
// `systemctl --user show --property=Id,Description -- <units...>`.
func SystemctlDescriber(ctx context.Context, units []string) map[string]string {
	if len(units) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	args := append([]string{"--user", "show", "--property=Id,Description", "--"}, units...)
	out, _ := exec.CommandContext(ctx, "systemctl", args...).Output() // on error, use what was printed
	byID := parseUnitShow(out)
	if len(byID) == 0 {
		return nil
	}
	res := make(map[string]string, len(units))
	for _, u := range units {
		if d, ok := byID[u]; ok {
			res[u] = d
		} else if d, ok := byID[u+".service"]; ok {
			res[u] = d
		}
	}
	return res
}

// parseUnitShow parses `systemctl show --property=Id,Description` output:
// blocks separated by blank lines with "Id=" and "Description=" lines. It
// returns Id -> Description.
func parseUnitShow(out []byte) map[string]string {
	res := make(map[string]string)
	var id, desc string
	var hasDesc bool
	flush := func() {
		if id != "" && hasDesc {
			res[id] = desc
		}
		id, desc, hasDesc = "", "", false
	}
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		if strings.TrimSpace(line) == "" {
			flush()
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch k {
		case "Id":
			id = v
		case "Description":
			desc, hasDesc = v, true
		}
	}
	flush()
	return res
}
