// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 UncleJS

package ui

import (
	"net"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/UncleJS/podmanTUI/internal/podman"
	"github.com/UncleJS/podmanTUI/internal/probe"
	"github.com/UncleJS/podmanTUI/internal/traefik"
	"github.com/UncleJS/podmanTUI/internal/urls"
)

// RouteLink is one Traefik route on one entrypoint, resolved to the URL that
// reaches it from this host and the container that serves it.
type RouteLink struct {
	Entry traefik.EntryPoint
	// Base is the published port of the entrypoint (zero when unpublished).
	Base  LinkInfo
	Route traefik.Route
	// URL opens the route ("" when the entrypoint is not published or the
	// route is not HTTP).
	URL string
	// Path is the first path matcher value ("/" when the route has none).
	Path string
	// Hosts are the route's Host() values; NeedsDNS is set when all of them
	// are names other than this host, so the URL only works with DNS (or an
	// /etc/hosts entry) for Hosts[0].
	Hosts    []string
	NeedsDNS bool
	// Backend is the first backend as host:port ("" for internal services).
	Backend string
	// Loopback is set when Backend is on 127.0.0.1/localhost/::1.
	Loopback bool
	// Owner is the container serving Backend ("" when unknown), OwnerDesc
	// its description.
	Owner     string
	OwnerDesc string
}

// Key identifies the route across refreshes.
func (r RouteLink) Key() string {
	return r.Entry.Name + "/" + r.Route.Provider + "/" + r.Route.Name
}

// IsRedirect reports whether the route only redirects (noop service).
func (r RouteLink) IsRedirect() bool {
	return r.Route.Redirect != "" && (r.Route.Internal == "noop" || (r.Route.Service == "" && r.Route.Internal == ""))
}

// RouteGroup is the plain-HTTP or the TLS half of an entrypoint with its
// routes. Traefik serves TLS routers over TLS on any entrypoint and the
// others over plain HTTP, so one port can carry both.
type RouteGroup struct {
	Entry traefik.EntryPoint
	// Base is the published link of the entrypoint; Published is false when
	// no published port maps to it.
	Base      LinkInfo
	Published bool
	// TLS is set for the TLS routes (URL scheme https).
	TLS bool
	// URL is the group's root URL ("" when unpublished).
	URL    string
	Routes []RouteLink
	// SameAs names the entrypoint that has exactly the same TLS routes and
	// lists them; Routes is then empty and SameCount is their number.
	SameAs    string
	SameCount int
}

// Count is the number of routes the group stands for.
func (g RouteGroup) Count() int {
	if g.SameAs != "" {
		return g.SameCount
	}
	return len(g.Routes)
}

// CatchAllRedirect reports whether the group is a single redirect of every
// path (PathPrefix(`/`) or no path), like an http → https router.
func (g RouteGroup) CatchAllRedirect() bool {
	if len(g.Routes) != 1 || g.Routes[0].Route.Redirect == "" {
		return false
	}
	for _, p := range g.Routes[0].Route.Paths {
		if p.Value != "/" || !p.Prefix {
			return false
		}
	}
	return true
}

var reCapture = regexp.MustCompile(`\$\{\d+\}|\$\d+`)

// RedirectText makes a redirect readable: a redirectRegex replacement loses
// its leading ${1} (scheme://host in practice) and shows other captures as
// "…" ("${1}/idp/flows/${2}" → "/idp/flows/…"); "https :39043" stays.
func RedirectText(s string) string {
	if !strings.Contains(s, "$") {
		return s
	}
	for _, p := range []string{"${1}", "$1"} {
		if strings.HasPrefix(s, p) {
			s = strings.TrimPrefix(s, p)
			if s == "" {
				s = "/"
			}
			break
		}
	}
	return reCapture.ReplaceAllString(s, "…")
}

// IPBadge is the badge of an ipAllowList: "[blocked]" when it only admits
// nobody (255.255.255.255/32, 0.0.0.0/32 and the like), else
// "[ip a,b]"; "" without one.
func IPBadge(ranges []string) string {
	if len(ranges) == 0 {
		return ""
	}
	nobody := true
	for _, r := range ranges {
		switch strings.TrimSpace(r) {
		case "255.255.255.255/32", "255.255.255.255", "0.0.0.0/32", "0.0.0.0", "::/128":
		default:
			nobody = false
		}
	}
	if nobody {
		return "[blocked]"
	}
	return "[ip " + strings.Join(ranges, ",") + "]"
}

// epProto is the entrypoint protocol, "tcp" by default.
func epProto(ep traefik.EntryPoint) string {
	if p := strings.ToLower(ep.Proto); p != "" {
		return p
	}
	return "tcp"
}

// linkFor finds the published link whose container port is the entrypoint's.
func linkFor(links []LinkInfo, ep traefik.EntryPoint) (LinkInfo, bool) {
	for _, l := range links {
		proto := strings.ToLower(l.Port.Protocol)
		if proto == "" {
			proto = "tcp"
		}
		if l.Port.ContainerPort == ep.Port && proto == epProto(ep) {
			return l, true
		}
	}
	return LinkInfo{}, false
}

// RoutesOn lists the routes attached to ep, ordered by priority (highest
// first), then path. Routes without entrypoints attach to every entrypoint,
// except one that redirects as a whole (they would all be redirected).
func RoutesOn(cfg traefik.Config, ep traefik.EntryPoint) []traefik.Route {
	var out []traefik.Route
	for _, r := range cfg.Routes {
		if len(r.EntryPoints) == 0 {
			if ep.Redirect != "" {
				continue
			}
		} else if !slices.Contains(r.EntryPoints, ep.Name) {
			continue
		}
		out = append(out, r)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Priority != out[j].Priority {
			return out[i].Priority > out[j].Priority
		}
		return firstPath(out[i]) < firstPath(out[j])
	})
	return out
}

func firstPath(r traefik.Route) string {
	if len(r.Paths) > 0 && r.Paths[0].Value != "" {
		return r.Paths[0].Value
	}
	return "/"
}

// localHost reports whether h names this host.
func localHost(h string, hosts urls.Hosts) bool {
	h = strings.ToLower(strings.Trim(strings.TrimSpace(h), "[]"))
	switch h {
	case "localhost", "127.0.0.1", "::1":
		return true
	}
	if strings.HasSuffix(h, ".localhost") {
		return true
	}
	return (hosts.LAN != "" && h == strings.ToLower(hosts.LAN)) ||
		(hosts.Hostname != "" && h == strings.ToLower(hosts.Hostname))
}

func isLoopback(h string) bool {
	h = strings.ToLower(strings.Trim(h, "[]"))
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// splitBackend turns "http://127.0.0.1:3000/x" or "127.0.0.1:5432" into
// host and port (port 0 when it can't be told).
func splitBackend(b string) (string, int) {
	b = strings.TrimSpace(b)
	hostport := b
	defPort := 0
	if strings.Contains(b, "://") {
		u, err := url.Parse(b)
		if err != nil {
			return b, 0
		}
		hostport = u.Host
		switch strings.ToLower(u.Scheme) {
		case "http", "h2c":
			defPort = 80
		case "https":
			defPort = 443
		}
	}
	host, ps, err := net.SplitHostPort(hostport)
	if err != nil {
		return strings.Trim(hostport, "[]"), defPort
	}
	p, err := strconv.Atoi(ps)
	if err != nil {
		return host, defPort
	}
	return host, p
}

// findContainer looks up a container by name in s.
func findContainer(s podman.Snapshot, name string) (podman.Container, bool) {
	for _, p := range s.Pods {
		for _, c := range p.Containers {
			if c.Name == name && !c.IsInfra {
				return c, true
			}
		}
	}
	for _, c := range s.Standalone {
		if c.Name == name {
			return c, true
		}
	}
	return podman.Container{}, false
}

// ownersDesc is the description of the owner container ("" for several
// owners or unknown ones).
func ownersDesc(s podman.Snapshot, owner string) string {
	if owner == "" || strings.Contains(owner, ", ") {
		return ""
	}
	if c, ok := findContainer(s, owner); ok {
		return ContainerDescription(c)
	}
	return ""
}

// BuildRoutes groups cfg's routes by entrypoint (sorted by port) and splits
// each entrypoint into its plain-HTTP routes and its TLS routes (Traefik
// serves TLS routers over TLS on any entrypoint), plain first. An entrypoint
// with no routes keeps one group. When several entrypoints carry exactly the
// same TLS routes, only one lists them (the one without plain routes, then
// websecure, then the lowest port); the others get SameAs. Each route is
// resolved to a URL through links (the published ports of the Traefik
// container, from BuildLinks) and to the backend container: a loopback
// backend via owners (the pod's listeners, nil for standalone), any other
// host by container name in s.
func BuildRoutes(cfg traefik.Config, links []LinkInfo, owners map[string]string, s podman.Snapshot, hosts urls.Hosts) []RouteGroup {
	eps := slices.Clone(cfg.EntryPoints)
	sort.SliceStable(eps, func(i, j int) bool {
		if eps[i].Port != eps[j].Port {
			return eps[i].Port < eps[j].Port
		}
		return eps[i].Name < eps[j].Name
	})
	type split struct {
		plain, tls []traefik.Route
		key        string
	}
	splits := make([]split, len(eps))
	for i, ep := range eps {
		var sp split
		for _, r := range RoutesOn(cfg, ep) {
			if r.TLS || ep.TLS {
				sp.tls = append(sp.tls, r)
			} else {
				sp.plain = append(sp.plain, r)
			}
		}
		if len(sp.tls) > 0 {
			keys := make([]string, 0, len(sp.tls))
			for _, r := range sp.tls {
				keys = append(keys, r.Kind+"\x00"+r.Provider+"\x00"+r.Name)
			}
			sort.Strings(keys)
			sp.key = strings.Join(keys, "\x01")
		}
		splits[i] = sp
	}
	// better reports whether entrypoint i should list a shared TLS route set
	// rather than j.
	better := func(i, j int) bool {
		pi, pj := len(splits[i].plain) == 0, len(splits[j].plain) == 0
		if pi != pj {
			return pi
		}
		wi, wj := eps[i].Name == "websecure", eps[j].Name == "websecure"
		if wi != wj {
			return wi
		}
		return eps[i].Port < eps[j].Port
	}
	canon := map[string]int{}
	for i, sp := range splits {
		if sp.key == "" {
			continue
		}
		if c, ok := canon[sp.key]; !ok || better(i, c) {
			canon[sp.key] = i
		}
	}

	groups := make([]RouteGroup, 0, len(eps))
	for i, ep := range eps {
		base, published := linkFor(links, ep)
		mk := func(tls bool) RouteGroup {
			g := RouteGroup{Entry: ep, Base: base, Published: published, TLS: tls}
			if published && base.URL != "" {
				g.URL = schemeFor(tls) + "://" + base.Host + ":" + strconv.Itoa(base.Port.HostPort) + "/"
			}
			return g
		}
		sp := splits[i]
		if len(sp.plain) == 0 && len(sp.tls) == 0 {
			groups = append(groups, mk(epScheme(ep, base) == "https"))
			continue
		}
		if len(sp.plain) > 0 {
			g := mk(false)
			for _, r := range sp.plain {
				g.Routes = append(g.Routes, buildRoute(ep, g, r, owners, s, hosts))
			}
			groups = append(groups, g)
		}
		if len(sp.tls) > 0 {
			g := mk(true)
			if c := canon[sp.key]; c != i {
				g.SameAs, g.SameCount = eps[c].Name, len(sp.tls)
			} else {
				for _, r := range sp.tls {
					g.Routes = append(g.Routes, buildRoute(ep, g, r, owners, s, hosts))
				}
			}
			groups = append(groups, g)
		}
	}
	return groups
}

func schemeFor(tls bool) string {
	if tls {
		return "https"
	}
	return "http"
}

// epScheme is https when the entrypoint terminates TLS or its port answered
// HTTPS, else http.
func epScheme(ep traefik.EntryPoint, base LinkInfo) string {
	if ep.TLS || (base.Probed && base.Probe.Scheme() == "https") {
		return "https"
	}
	return "http"
}

// buildRoute resolves r in group g (whose TLS flag gives the URL scheme).
func buildRoute(ep traefik.EntryPoint, g RouteGroup, r traefik.Route, owners map[string]string, s podman.Snapshot, hosts urls.Hosts) RouteLink {
	rl := RouteLink{Entry: ep, Base: g.Base, Route: r, Path: firstPath(r)}
	for _, h := range r.Hosts {
		if h = strings.TrimSpace(h); h != "" && h != "*" {
			rl.Hosts = append(rl.Hosts, h)
		}
	}
	if len(rl.Hosts) > 0 {
		rl.NeedsDNS = true
		for _, h := range rl.Hosts {
			if localHost(h, hosts) {
				rl.NeedsDNS = false
				break
			}
		}
	}
	kind := strings.ToLower(r.Kind)
	if g.Published && g.Base.URL != "" && (kind == "" || kind == "http") {
		host := g.Base.Host
		if rl.NeedsDNS {
			host = rl.Hosts[0]
		}
		rl.URL = schemeFor(g.TLS) + "://" + host + ":" + strconv.Itoa(g.Base.Port.HostPort) + rl.Path
	}
	if len(r.Backends) > 0 {
		host, port := splitBackend(r.Backends[0])
		rl.Backend = host
		if port > 0 {
			rl.Backend = net.JoinHostPort(host, strconv.Itoa(port))
		}
		switch {
		case isLoopback(host):
			rl.Loopback = true
			if port > 0 {
				rl.Owner = owners["tcp/"+strconv.Itoa(port)]
			}
		default:
			if c, ok := findContainer(s, host); ok {
				rl.Owner = c.Name
			}
		}
		rl.OwnerDesc = ownersDesc(s, rl.Owner)
	}
	return rl
}

// TraefikHost is a running Traefik container with the published ports and
// listener map its entrypoints are reached through.
type TraefikHost struct {
	Ctr podman.Container
	// Ports are the pod's ports for a pod member, else the container's.
	Ports []podman.Port
	// Owners are the pod's listeners (nil for a standalone container).
	Owners map[string]string
	PodID  string
}

// TraefikHosts lists the Traefik containers in s (those with a config).
func TraefikHosts(s podman.Snapshot) []TraefikHost {
	var out []TraefikHost
	for _, p := range s.Pods {
		for _, c := range p.Containers {
			if c.Traefik != nil && !c.IsInfra {
				out = append(out, TraefikHost{Ctr: c, Ports: p.Ports, Owners: p.Owners, PodID: p.ID})
			}
		}
	}
	for _, c := range s.Standalone {
		if c.Traefik != nil {
			out = append(out, TraefikHost{Ctr: c, Ports: c.Ports})
		}
	}
	return out
}

// Links are the TraefikHost's published links (pod links carry owners).
func (t TraefikHost) Links(mode urls.HostMode, hosts urls.Hosts, get func(string) (probe.Result, bool)) []LinkInfo {
	links := BuildLinks(t.Ports, mode, hosts, get)
	if t.PodID != "" {
		links = WithOwners(links, t.Owners)
	}
	return links
}

// traefikFor returns the Traefik container that receives connections on the
// published link l: the pod member owning a pod port, or the standalone
// container publishing it.
func traefikFor(s podman.Snapshot, l LinkInfo) (podman.Container, bool) {
	if l.InPod {
		if l.Owner == "" {
			return podman.Container{}, false
		}
		for _, name := range strings.Split(l.Owner, ", ") {
			for _, t := range TraefikHosts(s) {
				if t.PodID != "" && t.Ctr.Name == name && slices.Contains(t.Ports, l.Port) {
					return t.Ctr, true
				}
			}
		}
		return podman.Container{}, false
	}
	for _, t := range TraefikHosts(s) {
		if t.PodID == "" && slices.Contains(t.Ports, l.Port) {
			return t.Ctr, true
		}
	}
	return podman.Container{}, false
}

// TraefikSummary is the one-line description of what the Traefik container
// does with connections to l: "traefik websecure · https · 17 routes (i)",
// "traefik web → https :39043" for a port whose plain HTTP only redirects,
// or "traefik web · http · 2 routes + https · same 17 routes as websecure (i)".
// "" when l isn't a Traefik entrypoint.
func TraefikSummary(s podman.Snapshot, l LinkInfo) string {
	c, ok := traefikFor(s, l)
	if !ok {
		return ""
	}
	proto := strings.ToLower(l.Port.Protocol)
	if proto == "" {
		proto = "tcp"
	}
	var ep traefik.EntryPoint
	found := false
	for _, e := range c.Traefik.EntryPoints {
		if e.Port == l.Port.ContainerPort && epProto(e) == proto {
			ep, found = e, true
			break
		}
	}
	if !found {
		return ""
	}
	if ep.Redirect != "" {
		return "traefik " + ep.Name + " → " + RedirectText(ep.Redirect)
	}
	var plain, tls *RouteGroup
	for _, g := range BuildRoutes(*c.Traefik, []LinkInfo{l}, nil, s, urls.Hosts{}) {
		if g.Entry.Name != ep.Name {
			continue
		}
		g := g
		if g.TLS {
			tls = &g
		} else {
			plain = &g
		}
	}
	if plain != nil && plain.CatchAllRedirect() {
		out := "traefik " + ep.Name + " → " + RedirectText(plain.Routes[0].Route.Redirect)
		if tls != nil && tls.SameAs == "" && tls.Count() > 0 {
			out += " (+" + strconv.Itoa(tls.Count()) + " tls)"
		}
		return out
	}
	var segs []string
	for _, g := range []*RouteGroup{plain, tls} {
		if g == nil || g.Count() == 0 {
			continue
		}
		seg := schemeFor(g.TLS) + " · "
		if g.SameAs != "" {
			seg += "same " + routeCount(g.Count()) + " as " + g.SameAs
		} else {
			seg += routeCount(g.Count())
		}
		segs = append(segs, seg)
	}
	if len(segs) == 0 {
		segs = []string{"no routes"}
	}
	return "traefik " + ep.Name + " · " + strings.Join(segs, " + ") + " (i)"
}

// routeCount is "1 route" or "N routes".
func routeCount(n int) string {
	if n == 1 {
		return "1 route"
	}
	return strconv.Itoa(n) + " routes"
}
