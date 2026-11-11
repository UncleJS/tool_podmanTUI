// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 UncleJS

package podman

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/UncleJS/podmanTUI/internal/traefik"
)

// TraefikHelperArg as the first argument makes podmantui run
// TraefikHelperMain instead of the TUI. It is used as
// `podman unshare <podmantui> __podmantui-traefik <pid> -- <traefik args...>`
// to read the config files of a Traefik container whose processes run as a
// subordinate UID.
const TraefikHelperArg = "__podmantui-traefik"

// traefikTTL is how long a container's file config is reused before it is
// read again. Failures are cached for the same time.
const traefikTTL = 15 * time.Second

// traefikDiscover is the file discovery used by the helper and as the
// Client default; tests replace it.
var traefikDiscover = traefik.DiscoverFiles

// traefikEntry caches the files part of a Traefik container's config.
type traefikEntry struct {
	pid int
	at  time.Time
	cfg traefik.Config // before Container and AddLabels
}

// fillTraefik sets Container.Traefik for every running Traefik container
// (detected with traefik.Detect) by reading its config files through
// /proc/<pid>/root, falling back to the unshare helper when access is denied,
// and adding the routes defined by the labels of the other containers.
// Problems never fail the snapshot; they end up in Config.Errors.
func (c *Client) fillTraefik(ctx context.Context, snap *Snapshot) {
	if c.procRoot == "" {
		return
	}
	var targets []*Container
	var labelled []*Container
	consider := func(ct *Container) {
		if ct.IsInfra || !strings.EqualFold(ct.State, "running") {
			return
		}
		labelled = append(labelled, ct)
		if ct.Pid > 0 && traefik.Detect(ct.Image, ct.Labels) {
			targets = append(targets, ct)
		}
	}
	for i := range snap.Pods {
		for j := range snap.Pods[i].Containers {
			consider(&snap.Pods[i].Containers[j])
		}
	}
	for i := range snap.Standalone {
		consider(&snap.Standalone[i])
	}

	c.traefikMu.Lock()
	defer c.traefikMu.Unlock()
	cache := make(map[string]traefikEntry, len(targets))
	defer func() { c.traefikCache = cache }() // drops containers that are gone
	now := c.now()
	for _, ct := range targets {
		e, ok := c.traefikCache[ct.ID]
		if !ok || e.pid != ct.Pid || now.Sub(e.at) >= traefikTTL || now.Before(e.at) {
			e = traefikEntry{pid: ct.Pid, at: now, cfg: c.traefikFiles(ctx, ct.Pid, ct.Command)}
		}
		cache[ct.ID] = e

		cfg := cloneConfig(e.cfg)
		cfg.Container = ct.Name
		ls := make([]traefik.Labelled, 0, len(labelled))
		for _, o := range labelled {
			ls = append(ls, traefik.Labelled{
				Name:    o.Name,
				SamePod: ct.PodID != "" && o.PodID == ct.PodID,
				Labels:  o.Labels,
			})
		}
		c.addLabels(&cfg, ls)
		ct.Traefik = &cfg
	}
}

// traefikFiles reads the file config of the Traefik process pid, using the
// unshare helper when the direct read is denied.
func (c *Client) traefikFiles(ctx context.Context, pid int, args []string) traefik.Config {
	dir := filepath.Join(c.procRoot, strconv.Itoa(pid), "root")
	cfg, denied := readTraefikFiles(c.openRoot, c.discoverFiles, dir, args)
	if !denied || c.helper == "" {
		return cfg
	}
	hc, err := c.helperTraefik(ctx, pid, args)
	if err != nil {
		cfg.Errors = append(cfg.Errors, "unshare helper: "+err.Error())
		return cfg
	}
	return hc
}

// readTraefikFiles opens dir (a container's /proc/<pid>/root) as an os.Root,
// so that symlinks and ".." inside the container cannot reach host files, and
// runs discover on it. denied reports a permission problem.
func readTraefikFiles(open func(string) (*os.Root, error), discover func(fs.FS, []string) traefik.Config,
	dir string, args []string) (cfg traefik.Config, denied bool) {
	root, err := open(dir)
	if err != nil {
		var pe *fs.PathError
		if errors.As(err, &pe) {
			err = pe.Err
		}
		return traefik.Config{Errors: []string{"reading config: " + err.Error()}}, errors.Is(err, fs.ErrPermission)
	}
	defer root.Close()
	cfg = discover(root.FS(), args)
	for _, e := range cfg.Errors {
		if strings.Contains(strings.ToLower(e), "permission denied") {
			denied = true
			break
		}
	}
	return cfg, denied
}

// helperTraefik runs readTraefikFiles as root of the rootless user namespace.
func (c *Client) helperTraefik(ctx context.Context, pid int, args []string) (traefik.Config, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := append([]string{"unshare", c.helper, TraefikHelperArg, strconv.Itoa(pid), "--"}, args...)
	out, err := c.r.Run(ctx, cmd...)
	if err != nil {
		var ee *exec.ExitError
		switch {
		case ctx.Err() != nil:
			return traefik.Config{}, errors.New("timed out")
		case errors.As(err, &ee):
			return traefik.Config{}, ee
		}
		return traefik.Config{}, err
	}
	var cfg traefik.Config
	if err := json.Unmarshal(out, &cfg); err != nil {
		return traefik.Config{}, fmt.Errorf("invalid output: %w", err)
	}
	return cfg, nil
}

// TraefikHelperMain parses "<pid> -- <traefik args...>", reads the Traefik
// file config from /proc/<pid>/root and writes it as JSON to w. It returns
// the process exit code.
func TraefikHelperMain(args []string, w io.Writer) int {
	return traefikHelperMain("/proc", args, w)
}

func traefikHelperMain(procRoot string, args []string, w io.Writer) int {
	if len(args) == 0 {
		return 2
	}
	pid, err := strconv.Atoi(args[0])
	if err != nil || pid <= 0 {
		return 2
	}
	rest := args[1:]
	if len(rest) > 0 && rest[0] == "--" {
		rest = rest[1:]
	}
	dir := filepath.Join(procRoot, strconv.Itoa(pid), "root")
	cfg, _ := readTraefikFiles(os.OpenRoot, traefikDiscover, dir, rest)
	if err := json.NewEncoder(w).Encode(cfg); err != nil {
		return 1
	}
	return 0
}

// cloneConfig copies cfg deeply enough that AddLabels on the copy cannot
// change the cached original.
func cloneConfig(cfg traefik.Config) traefik.Config {
	cfg.Sources = slices.Clone(cfg.Sources)
	cfg.EntryPoints = slices.Clone(cfg.EntryPoints)
	cfg.Errors = slices.Clone(cfg.Errors)
	cfg.Routes = slices.Clone(cfg.Routes)
	for i := range cfg.Routes {
		r := &cfg.Routes[i]
		r.EntryPoints = slices.Clone(r.EntryPoints)
		r.Hosts = slices.Clone(r.Hosts)
		r.Paths = slices.Clone(r.Paths)
		r.Backends = slices.Clone(r.Backends)
		r.Middlewares = slices.Clone(r.Middlewares)
		r.IPAllow = slices.Clone(r.IPAllow)
	}
	return cfg
}
