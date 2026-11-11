// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 UncleJS

// Package traefik reads a Traefik container's static and dynamic
// configuration (file provider YAML, CLI flags and traefik.* container
// labels) and describes where each entrypoint routes: path or host, service,
// backend servers, middlewares. It does no I/O except through the fs.FS it is
// given, which is rooted at the container's filesystem.
package traefik

import (
	"io/fs"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Config is what Discover found for one Traefik container.
type Config struct {
	Container   string       `json:"container,omitempty"` // traefik container name (filled by the caller)
	Sources     []string     `json:"sources,omitempty"`   // files read, absolute in-container paths
	EntryPoints []EntryPoint `json:"entryPoints,omitempty"`
	Routes      []Route      `json:"routes,omitempty"`
	// Errors are non-fatal problems: TOML config (unsupported), Go templates
	// (not evaluated), unreadable files or directories, YAML parse errors.
	Errors []string `json:"errors,omitempty"`
	// LabelsProvider is set when the static config enables the docker (or
	// swarm-less podman socket) provider, so container labels define routes.
	LabelsProvider bool `json:"labelsProvider,omitempty"`

	// lp is what AddLabels needs from the static and file config
	// (exposedByDefault, @file middlewares and services). It is carried
	// through JSON under "labelsContext" (see json.go), so a Config decoded
	// from the unshare helper's output still resolves labels correctly.
	lp *labelCtx
}

// EntryPoint is a Traefik entrypoint.
type EntryPoint struct {
	Name  string `json:"name"`
	Port  int    `json:"port"`  // container port from the address (":39043" → 39043)
	Proto string `json:"proto"` // "tcp" or "udp"
	TLS   bool   `json:"tls,omitempty"`
	// Redirect is set from entryPoints.<n>.http.redirections.entryPoint,
	// e.g. "https :39043" (scheme and target entrypoint port).
	Redirect string `json:"redirect,omitempty"`
}

// PathMatch is a Path() (exact) or PathPrefix() matcher value.
type PathMatch struct {
	Value  string `json:"value"`
	Prefix bool   `json:"prefix,omitempty"`
}

// Route is one HTTP or TCP router.
type Route struct {
	Name     string `json:"name"`
	Provider string `json:"provider"` // "file" or "labels"
	Kind     string `json:"kind"`     // "http" or "tcp"
	// EntryPoints the router listens on; empty means all entrypoints.
	EntryPoints []string    `json:"entryPoints,omitempty"`
	Rule        string      `json:"rule,omitempty"`
	Hosts       []string    `json:"hosts,omitempty"` // positive Host()/HostSNI() values
	Paths       []PathMatch `json:"paths,omitempty"` // positive Path()/PathPrefix() values
	Priority    int         `json:"priority"`        // explicit, else len(Rule) like Traefik
	TLS         bool        `json:"tls,omitempty"`
	Service     string      `json:"service,omitempty"`
	// Internal is "dashboard" for api@internal, "noop" for noop@internal,
	// the service name without "@internal" for other internal services, or "".
	Internal string `json:"internal,omitempty"`
	// Backends are the service's server URLs ("http://127.0.0.1:3000") or,
	// for TCP, addresses ("127.0.0.1:5432").
	Backends    []string `json:"backends,omitempty"`
	Middlewares []string `json:"middlewares,omitempty"`
	Auth        bool     `json:"auth,omitempty"` // a forwardAuth/basicAuth/digestAuth middleware applies
	// Redirect describes a redirect middleware: redirectScheme →
	// "https :39043", redirectRegex → its replacement.
	Redirect string `json:"redirect,omitempty"`
	// IPAllow is the union of sourceRange of ipAllowList / ipWhiteList (v2 name) middlewares that apply.
	IPAllow []string `json:"ipAllow,omitempty"`
}

// Labelled is a container whose traefik.* labels may define routes (labels
// provider).
type Labelled struct {
	Name    string            `json:"name"`
	SamePod bool              `json:"samePod,omitempty"` // in the Traefik container's pod: backend is 127.0.0.1
	Labels  map[string]string `json:"labels,omitempty"`
}

// Detect reports whether a container with this image and these labels runs
// Traefik.
func Detect(image string, labels map[string]string) bool {
	if strings.EqualFold(labels["org.opencontainers.image.title"], "traefik") {
		return true
	}
	img := strings.ToLower(image)
	if i := strings.LastIndexByte(img, '/'); i >= 0 {
		img = img[i+1:]
	}
	name, _, _ := strings.Cut(img, ":")
	name, _, _ = strings.Cut(name, "@")
	return name == "traefik"
}

// Discover reads the static configuration (from args, else the default
// locations), the file provider's dynamic configuration and, when a
// docker/podman provider is configured, the labels of labelled. fsys is
// rooted at the container's filesystem ("etc/traefik/traefik.yml").
// It never fails; problems are reported in Config.Errors.
func Discover(fsys fs.FS, args []string, labelled []Labelled) Config {
	c := DiscoverFiles(fsys, args)
	c.AddLabels(labelled)
	return c
}

// DiscoverFiles is the file part of Discover: static config (args or default
// locations) and the file provider. It sets LabelsProvider when a
// docker/podman provider is configured. It is what the `podman unshare`
// helper runs when the container's files can't be read directly.
func DiscoverFiles(fsys fs.FS, args []string) Config {
	return discoverFiles(fsys, args)
}

// AddLabels adds the routes defined by traefik.* labels of labelled
// containers. It does nothing unless c.LabelsProvider is set.
func (c *Config) AddLabels(labelled []Labelled) {
	c.addLabels(labelled)
}

// decodeYAML is the YAML entry point used by the parser.
func decodeYAML(data []byte, v any) error { return yaml.Unmarshal(data, v) }
