// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 UncleJS

package traefik

import (
	"strconv"
	"strings"
)

// labelDefs are the traefik.<kind>.<section>.<name>.<field> labels of one
// container, with field names lowercased: section → name → field → value.
type labelDefs map[string]map[string]map[string]string

// labelledCt is a container that takes part in the labels provider.
type labelledCt struct {
	ct   Labelled
	defs map[string]labelDefs // kind ("http", "tcp") → definitions
}

// section returns the definitions of kind/section ("http", "routers").
func (l *labelledCt) section(kind, section string) map[string]map[string]string {
	return l.defs[kind][section]
}

// parseLabels collects the traefik.* router, service and middleware labels.
// ok is false when the container has no traefik.* labels at all.
func parseLabels(labels map[string]string) (defs map[string]labelDefs, enable string, ok bool) {
	defs = map[string]labelDefs{}
	for _, key := range sortedKeys(labels) {
		val := labels[key]
		parts := strings.Split(key, ".")
		if len(parts) < 2 || !strings.EqualFold(parts[0], "traefik") {
			continue
		}
		ok = true
		if len(parts) == 2 && strings.EqualFold(parts[1], "enable") {
			enable = strings.TrimSpace(val)
			continue
		}
		if len(parts) < 5 {
			continue
		}
		kind, section := strings.ToLower(parts[1]), strings.ToLower(parts[2])
		if kind != "http" && kind != "tcp" {
			continue
		}
		switch section {
		case "routers", "services":
		case "middlewares":
			if kind != "http" {
				continue
			}
		default:
			continue
		}
		name, field := parts[3], strings.ToLower(strings.Join(parts[4:], "."))
		if defs[kind] == nil {
			defs[kind] = labelDefs{}
		}
		if defs[kind][section] == nil {
			defs[kind][section] = map[string]map[string]string{}
		}
		if defs[kind][section][name] == nil {
			defs[kind][section][name] = map[string]string{}
		}
		defs[kind][section][name][field] = val
	}
	return defs, enable, ok
}

// labelsProvider resolves label services and middlewares across containers.
type labelsProvider struct {
	ctx      *labelCtx
	services map[string]map[string][]string // kind → name → backends
	mws      map[string]map[string]string   // name → field → value
	eps      []EntryPoint
}

// addLabels implements AddLabels.
func (c *Config) addLabels(labelled []Labelled) {
	if !c.LabelsProvider {
		return
	}
	lp := &labelsProvider{
		ctx:      c.lp,
		services: map[string]map[string][]string{},
		mws:      map[string]map[string]string{},
		eps:      c.EntryPoints,
	}
	if lp.ctx == nil {
		lp.ctx = &labelCtx{}
	}
	var cts []labelledCt
	for _, l := range labelled {
		defs, enable, ok := parseLabels(l.Labels)
		if !ok || strings.EqualFold(enable, "false") ||
			(lp.ctx.NotExposedByDefault && !strings.EqualFold(enable, "true")) {
			continue
		}
		lc := labelledCt{ct: l, defs: defs}
		cts = append(cts, lc)
		for _, kind := range kinds {
			for name, f := range lc.section(kind, "services") {
				if b := labelBackend(kind, l, f); b != "" {
					if lp.services[kind] == nil {
						lp.services[kind] = map[string][]string{}
					}
					lp.services[kind][name] = dedupe(append(lp.services[kind][name], b))
				}
			}
		}
		for name, f := range lc.section("http", "middlewares") {
			lp.mws[name] = f
		}
	}
	added := false
	for _, lc := range cts {
		httpRouters := lc.section("http", "routers")
		tcpRouters := lc.section("tcp", "routers")
		if len(httpRouters) == 0 && len(tcpRouters) == 0 && len(lc.section("tcp", "services")) == 0 {
			// Traefik's default router for an exposed container.
			httpRouters = map[string]map[string]string{lc.ct.Name: {}}
		}
		for _, kind := range kinds {
			routers := httpRouters
			if kind == "tcp" {
				routers = tcpRouters
			}
			for _, name := range sortedKeys(routers) {
				c.Routes = append(c.Routes, lp.route(kind, name, routers[name], lc))
				added = true
			}
		}
	}
	if added {
		sortRoutes(c.Routes)
	}
}

// labelBackend is the server of a label service: "<scheme>://<host>:<port>"
// for http, "<host>:<port>" for tcp; "" without a port label.
func labelBackend(kind string, l Labelled, f map[string]string) string {
	port := strings.TrimSpace(f["loadbalancer.server.port"])
	if port == "" {
		return ""
	}
	host := l.Name
	if l.SamePod {
		host = "127.0.0.1"
	}
	if kind == "tcp" {
		return host + ":" + port
	}
	scheme := strings.TrimSpace(f["loadbalancer.server.scheme"])
	if scheme == "" {
		scheme = "http"
	}
	return scheme + "://" + host + ":" + port
}

// stripLabelProvider removes the "@file" and "@docker" suffixes for display.
func stripLabelProvider(name string) string {
	if base, p := splitProvider(name); p == "file" || p == "docker" {
		return base
	}
	return name
}

// route builds one labels provider route.
func (lp *labelsProvider) route(kind, name string, f map[string]string, lc labelledCt) Route {
	r := Route{Name: name, Provider: "labels", Kind: kind}
	r.Rule = strings.TrimSpace(f["rule"])
	if r.Rule == "" && kind == "http" {
		r.Rule = "Host(`" + lc.ct.Name + "`)"
	}
	r.EntryPoints = splitComma(f["entrypoints"])
	r.Hosts, r.Paths = parseRule(r.Rule)
	if p, err := strconv.Atoi(strings.TrimSpace(f["priority"])); err == nil && p != 0 {
		r.Priority = p
	} else {
		r.Priority = len(r.Rule)
	}
	if v, ok := f["tls"]; ok && !strings.EqualFold(strings.TrimSpace(v), "false") {
		r.TLS = true
	}
	for k := range f {
		if strings.HasPrefix(k, "tls.") {
			r.TLS = true
		}
	}
	if !r.TLS && kind == "http" {
		r.TLS = allTLS(r.EntryPoints, lp.eps)
	}

	svc := strings.TrimSpace(f["service"])
	if svc == "" {
		switch own := lc.section(kind, "services"); len(own) {
		case 0:
			svc = lc.ct.Name // implicit service
		case 1:
			for n := range own {
				svc = n
			}
		}
	}
	if svc != "" {
		r.Service = svc
		base, prov := splitProvider(svc)
		switch prov {
		case "internal":
			r.Internal = internalName(base)
		case "file":
			r.Backends = append([]string(nil), lp.ctx.Services[kind][base]...)
		case "", "docker":
			r.Backends = append([]string(nil), lp.services[kind][base]...)
		}
		if len(r.Backends) == 0 {
			r.Backends = nil
		}
	}

	var eff mwEffect
	for _, mw := range splitComma(f["middlewares"]) {
		r.Middlewares = append(r.Middlewares, stripLabelProvider(mw))
		if kind == "http" {
			eff.add(lp.effect(mw, map[string]bool{}))
		}
	}
	r.Auth, r.Redirect, r.IPAllow = eff.Auth, eff.Redirect, eff.IPAllow
	return r
}

// effect resolves a middleware referenced from a label router: "x@file"
// from the file provider, "x" or "x@docker" from the labels.
func (lp *labelsProvider) effect(name string, seen map[string]bool) mwEffect {
	var e mwEffect
	base, prov := splitProvider(name)
	switch prov {
	case "file":
		return lp.ctx.Middlewares[base]
	case "", "docker":
	default:
		return e
	}
	if seen[base] {
		return e
	}
	seen[base] = true
	defer delete(seen, base)
	f := lp.mws[base]
	var scheme, port string
	hasScheme := false
	for _, k := range sortedKeys(f) {
		switch {
		case strings.HasPrefix(k, "forwardauth."), strings.HasPrefix(k, "basicauth."), strings.HasPrefix(k, "digestauth."):
			e.Auth = true
		case k == "redirectscheme.scheme":
			scheme, hasScheme = f[k], true
		case k == "redirectscheme.port":
			port, hasScheme = f[k], true
		case strings.HasPrefix(k, "redirectscheme."):
			hasScheme = true
		case k == "redirectregex.replacement":
			e.add(mwEffect{Redirect: f[k]})
		case k == "ipallowlist.sourcerange", k == "ipwhitelist.sourcerange":
			e.add(ipRanges(splitComma(f[k])))
		case k == "chain.middlewares":
			for _, sub := range splitComma(f[k]) {
				e.add(lp.effect(sub, seen))
			}
		}
	}
	if hasScheme {
		e.add(mwEffect{Redirect: schemeRedirect(scheme, port)})
	}
	return e
}
