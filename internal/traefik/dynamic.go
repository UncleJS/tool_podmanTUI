// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 UncleJS

package traefik

import (
	"bytes"
	"fmt"
	"io/fs"
	"path"
	"strings"
)

// maxDirFiles caps the files read from a file provider directory.
const maxDirFiles = 50

// kinds are the router kinds read from the file provider, in output order.
var kinds = []string{"http", "tcp"}

// dynCfg is the merged dynamic configuration of the file provider.
type dynCfg struct {
	routers     map[string]map[string]map[string]any // kind → name → definition
	services    map[string]map[string]map[string]any // kind → name → definition
	middlewares map[string]map[string]any            // http middlewares
}

func newDynCfg() *dynCfg {
	d := &dynCfg{
		routers:     map[string]map[string]map[string]any{},
		services:    map[string]map[string]map[string]any{},
		middlewares: map[string]map[string]any{},
	}
	for _, k := range kinds {
		d.routers[k] = map[string]map[string]any{}
		d.services[k] = map[string]map[string]any{}
	}
	return d
}

// merge adds the definitions of one decoded file; later files win on a name
// clash.
func (d *dynCfg) merge(m map[string]any) {
	put := func(dst map[string]map[string]any, src map[string]any) {
		for name, v := range src {
			def, _ := asMap(v)
			if def == nil {
				def = map[string]any{}
			}
			dst[name] = def
		}
	}
	for _, k := range kinds {
		put(d.routers[k], getMap(m, k, "routers"))
		put(d.services[k], getMap(m, k, "services"))
	}
	put(d.middlewares, getMap(m, "http", "middlewares"))
}

// loadDynamicFile reads one file provider file into d.
func (c *Config) loadDynamicFile(fsys fs.FS, abs string, d *dynCfg) {
	if isTOML(abs) {
		c.Errors = append(c.Errors, abs+": TOML config is not supported")
		return
	}
	data, err := readCapped(fsys, abs)
	if err != nil {
		c.Errors = append(c.Errors, fileError(abs, err))
		return
	}
	if bytes.Contains(data, []byte("{{")) {
		c.Errors = append(c.Errors, abs+": Go template, not evaluated")
		return
	}
	var m map[string]any
	if err := decodeYAML(data, &m); err != nil {
		c.Errors = append(c.Errors, abs+": "+err.Error())
		return
	}
	d.merge(m)
	c.Sources = append(c.Sources, abs)
}

// loadDynamicDir reads the *.yml/*.yaml files of a file provider directory
// (not recursive), in name order.
func (c *Config) loadDynamicDir(fsys fs.FS, dir string, d *dynCfg) {
	entries, err := fs.ReadDir(fsys, fsPath(dir))
	if err != nil {
		c.Errors = append(c.Errors, fileError(dir, err))
		return
	}
	var files []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		switch name := e.Name(); {
		case isYAML(name):
			files = append(files, path.Join(dir, name))
		case isTOML(name):
			c.Errors = append(c.Errors, path.Join(dir, name)+": TOML config is not supported")
		}
	}
	if len(files) > maxDirFiles {
		c.Errors = append(c.Errors, fmt.Sprintf("%s: %d config files, only the first %d read", dir, len(files), maxDirFiles))
		files = files[:maxDirFiles]
	}
	for _, f := range files {
		c.loadDynamicFile(fsys, f, d)
	}
}

// service resolves a router's service: Internal for @internal services,
// else the backends of a file provider service (following weighted,
// mirroring and failover services one level).
func (d *dynCfg) service(kind, name string) (internal string, backends []string) {
	base, prov := splitProvider(name)
	switch prov {
	case "internal":
		return internalName(base), nil
	case "", "file":
	default:
		return "", nil
	}
	def := d.services[kind][base]
	backends = lbBackends(kind, def)
	for _, ref := range serviceRefs(def) {
		rb, rp := splitProvider(ref)
		if rp != "" && rp != "file" {
			continue
		}
		backends = append(backends, lbBackends(kind, d.services[kind][rb])...)
	}
	return "", dedupe(backends)
}

// lbBackends returns the loadBalancer server URLs (http) or addresses (tcp)
// of a service definition.
func lbBackends(kind string, def map[string]any) []string {
	key := "url"
	if kind == "tcp" {
		key = "address"
	}
	var out []string
	servers, _ := getv(getMap(def, "loadbalancer"), "servers").([]any)
	for _, s := range servers {
		m, _ := asMap(s)
		if v := strings.TrimSpace(asString(getv(m, key))); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// serviceRefs returns the services a weighted, mirroring or failover
// service refers to.
func serviceRefs(def map[string]any) []string {
	var out []string
	add := func(v any) {
		if s := strings.TrimSpace(asString(v)); s != "" {
			out = append(out, s)
		}
	}
	addList := func(v any) {
		list, _ := v.([]any)
		for _, e := range list {
			m, _ := asMap(e)
			add(getv(m, "name"))
		}
	}
	if w := getMap(def, "weighted"); w != nil {
		addList(getv(w, "services"))
	}
	if m := getMap(def, "mirroring"); m != nil {
		add(getv(m, "service"))
		addList(getv(m, "mirrors"))
	}
	if f := getMap(def, "failover"); f != nil {
		add(getv(f, "service"))
		add(getv(f, "fallback"))
	}
	return out
}

// mwEffect is what a middleware (chain) means for a route.
type mwEffect struct {
	Auth     bool     `json:"auth,omitempty"`
	Redirect string   `json:"redirect,omitempty"`
	IPAllow  []string `json:"ipAllow,omitempty"`
}

// add merges e into m: any auth counts, the first redirect wins, IP allow
// ranges are united (deduplicated, first seen first). It never writes into
// e's slices, which may be shared with the labels context.
func (m *mwEffect) add(e mwEffect) {
	m.Auth = m.Auth || e.Auth
	if m.Redirect == "" {
		m.Redirect = e.Redirect
	}
	if len(e.IPAllow) > 0 {
		merged := make([]string, 0, len(m.IPAllow)+len(e.IPAllow))
		m.IPAllow = dedupe(append(append(merged, m.IPAllow...), e.IPAllow...))
	}
}

// zero reports an effect that changes nothing.
func (m mwEffect) zero() bool { return !m.Auth && m.Redirect == "" && len(m.IPAllow) == 0 }

// ipRanges cleans a sourceRange list.
func ipRanges(in []string) mwEffect { return mwEffect{IPAllow: dedupe(in)} }

// schemeRedirect describes a redirectScheme middleware ("https :39043").
func schemeRedirect(scheme, port string) string {
	scheme, port = strings.TrimSpace(scheme), strings.TrimSpace(port)
	if scheme == "" {
		scheme = "https"
	}
	if port != "" {
		return scheme + " :" + port
	}
	return scheme
}

// effect resolves the file provider middleware name, expanding chains.
// seen guards against cycles.
func (d *dynCfg) effect(name string, seen map[string]bool) mwEffect {
	var e mwEffect
	base, prov := splitProvider(name)
	if (prov != "" && prov != "file") || seen[base] {
		return e
	}
	seen[base] = true
	defer delete(seen, base)
	def := d.middlewares[base]
	for _, k := range sortedKeys(def) {
		m, _ := asMap(def[k])
		switch strings.ToLower(k) {
		case "forwardauth", "basicauth", "digestauth":
			e.Auth = true
		case "redirectscheme":
			e.add(mwEffect{Redirect: schemeRedirect(asString(getv(m, "scheme")), asString(getv(m, "port")))})
		case "redirectregex":
			e.add(mwEffect{Redirect: asString(getv(m, "replacement"))})
		case "ipallowlist", "ipwhitelist":
			e.add(ipRanges(asStrings(getv(m, "sourcerange"))))
		case "chain":
			for _, sub := range asStrings(getv(m, "middlewares")) {
				e.add(d.effect(sub, seen))
			}
		}
	}
	return e
}

// routes builds the file provider routes.
func (d *dynCfg) routes(eps []EntryPoint) []Route {
	var out []Route
	for _, kind := range kinds {
		for _, name := range sortedKeys(d.routers[kind]) {
			out = append(out, d.route(kind, name, d.routers[kind][name], eps))
		}
	}
	return out
}

// route builds one file provider route.
func (d *dynCfg) route(kind, name string, def map[string]any, eps []EntryPoint) Route {
	r := Route{Name: name, Provider: "file", Kind: kind}
	r.Rule = strings.TrimSpace(asString(getv(def, "rule")))
	r.EntryPoints = asStrings(getv(def, "entrypoints"))
	r.Hosts, r.Paths = parseRule(r.Rule)
	if p, ok := asInt(getv(def, "priority")); ok && p != 0 {
		r.Priority = p
	} else {
		r.Priority = len(r.Rule)
	}
	if v, ok := get(def, "tls"); on(v, ok) {
		r.TLS = true
	} else if kind == "http" {
		r.TLS = allTLS(r.EntryPoints, eps)
	}
	if svc := strings.TrimSpace(asString(getv(def, "service"))); svc != "" {
		r.Service = stripFile(svc)
		r.Internal, r.Backends = d.service(kind, svc)
	}
	var eff mwEffect
	for _, mw := range asStrings(getv(def, "middlewares")) {
		r.Middlewares = append(r.Middlewares, stripFile(mw))
		if kind == "http" {
			eff.add(d.effect(mw, map[string]bool{}))
		}
	}
	r.Auth, r.Redirect, r.IPAllow = eff.Auth, eff.Redirect, eff.IPAllow
	return r
}

// labelCtx is what the labels provider needs from the static and file
// config. It travels through JSON (see json.go).
type labelCtx struct {
	// NotExposedByDefault is providers.docker.exposedByDefault: false.
	NotExposedByDefault bool `json:"notExposedByDefault,omitempty"`
	// Middlewares are the effects of the file provider's middlewares, for
	// "x@file" references in labels.
	Middlewares map[string]mwEffect `json:"middlewares,omitempty"`
	// Services are the backends of the file provider's services, per kind,
	// for "x@file" references in labels.
	Services map[string]map[string][]string `json:"services,omitempty"`
}

// labelCtx builds the labels provider context.
func (d *dynCfg) labelCtx(notExposed bool) *labelCtx {
	lc := &labelCtx{NotExposedByDefault: notExposed}
	for name := range d.middlewares {
		if e := d.effect(name, map[string]bool{}); !e.zero() {
			if lc.Middlewares == nil {
				lc.Middlewares = map[string]mwEffect{}
			}
			lc.Middlewares[name] = e
		}
	}
	for _, kind := range kinds {
		for name := range d.services[kind] {
			if _, b := d.service(kind, name); len(b) > 0 {
				if lc.Services == nil {
					lc.Services = map[string]map[string][]string{}
				}
				if lc.Services[kind] == nil {
					lc.Services[kind] = map[string][]string{}
				}
				lc.Services[kind][name] = b
			}
		}
	}
	return lc
}
