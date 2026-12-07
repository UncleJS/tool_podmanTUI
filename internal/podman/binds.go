// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 UncleJS

package podman

import (
	"context"
	"strings"
)

// inspectBindsFormat prints "<id>" followed by one " b" per bind mount.
const inspectBindsFormat = `{{.Id}}{{range .Mounts}}{{if eq .Type "bind"}} b{{end}}{{end}}`

// fillBinds sets Container.Binds. A container's mounts are fixed when it is
// created (a re-created container has a new ID), so each ID is inspected
// once and the count is cached while the container exists.
func (c *Client) fillBinds(ctx context.Context, snap *Snapshot) {
	var all []*Container
	for i := range snap.Pods {
		for j := range snap.Pods[i].Containers {
			all = append(all, &snap.Pods[i].Containers[j])
		}
	}
	for i := range snap.Standalone {
		all = append(all, &snap.Standalone[i])
	}

	c.bindMu.Lock()
	defer c.bindMu.Unlock()
	var missing []string
	for _, ct := range all {
		if _, ok := c.bindCache[ct.ID]; !ok && ct.ID != "" {
			missing = append(missing, ct.ID)
		}
	}
	if len(missing) > 0 {
		args := append([]string{"inspect", "--type", "container", "--format", inspectBindsFormat}, missing...)
		// A container removed meanwhile fails the call but leaves the others.
		out, _ := c.r.Run(ctx, args...)
		if c.bindCache == nil {
			c.bindCache = map[string]int{}
		}
		for id, n := range parseInspectBinds(out) {
			c.bindCache[id] = n
		}
	}
	keep := make(map[string]int, len(all))
	for _, ct := range all {
		if n, ok := c.bindCache[ct.ID]; ok {
			ct.Binds = n
			keep[ct.ID] = n
		}
	}
	c.bindCache = keep
}

// parseInspectBinds reads inspectBindsFormat output: full ID -> bind count.
func parseInspectBinds(out []byte) map[string]int {
	res := map[string]int{}
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) == 0 || strings.ContainsAny(f[0], ":=") {
			continue // not an ID line (e.g. an error message)
		}
		n := 0
		for _, x := range f[1:] {
			if x == "b" {
				n++
			}
		}
		res[f[0]] = n
	}
	return res
}
