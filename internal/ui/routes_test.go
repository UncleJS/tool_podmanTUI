// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 UncleJS

package ui

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/UncleJS/podmanTUI/internal/podman"
	"github.com/UncleJS/podmanTUI/internal/traefik"
	"github.com/UncleJS/podmanTUI/internal/urls"
)

const (
	podPeg    = "podpegxit0000001"
	ctrTraef  = "prod_pegxit_traefik"
	ctrAuth   = "prod_pegxit_authentik"
	ctrForge  = "prod_pegxit_forgejo"
	ctrSwag   = "prod_pegxit_swagger"
	ctrBacula = "prod_pegxit_bacularis"
)

// pegxitTraefik mirrors the live prod_pegxit config: no TLS or redirect on
// the entrypoints; every router is TLS on web and websecure except the
// http-to-https catch-all redirect on web; bacularis has its own TLS port.
func pegxitTraefik() *traefik.Config {
	both := []string{"web", "websecure"}
	return &traefik.Config{
		Container: ctrTraef,
		Sources:   []string{"/etc/traefik/traefik.yml", "/etc/traefik/dynamic/routes.yml"},
		EntryPoints: []traefik.EntryPoint{
			{Name: "websecure", Port: 39043, Proto: "tcp"},
			{Name: "web", Port: 39080, Proto: "tcp"},
			{Name: "bacularis", Port: 39097, Proto: "tcp"},
		},
		Routes: []traefik.Route{
			{Name: "http-to-https", Provider: "file", Kind: "http", EntryPoints: []string{"web"}, Paths: []traefik.PathMatch{{Value: "/", Prefix: true}},
				Priority: 1, Service: "noop@internal", Internal: "noop", Middlewares: []string{"to-https"}, Redirect: "https :39043"},
			{Name: "idp", Provider: "file", Kind: "http", EntryPoints: both, Paths: []traefik.PathMatch{{Value: "/idp", Prefix: true}},
				Priority: 20, TLS: true, Service: "authentik", Backends: []string{"http://127.0.0.1:9000"}},
			{Name: "forgejo", Provider: "file", Kind: "http", EntryPoints: both, Paths: []traefik.PathMatch{{Value: "/forgejo", Prefix: true}},
				Priority: 24, TLS: true, Service: "forgejo", Backends: []string{"http://127.0.0.1:3000"}},
			{Name: "swagger", Provider: "file", Kind: "http", EntryPoints: both, Paths: []traefik.PathMatch{{Value: "/swagger", Prefix: true}},
				Priority: 24, TLS: true, Service: "swagger", Auth: true, Middlewares: []string{"authentik-auth"},
				Backends: []string{"http://" + ctrSwag + ":8080"}},
			{Name: "dashboard", Provider: "file", Kind: "http", EntryPoints: both,
				Paths:    []traefik.PathMatch{{Value: "/dashboard", Prefix: true}, {Value: "/api", Prefix: true}},
				Priority: 40, TLS: true, Service: "api@internal", Internal: "dashboard",
				Middlewares: []string{"lan-only"}, IPAllow: []string{"192.168.1.0/24", "10.0.0.0/8"}},
			{Name: "root", Provider: "file", Kind: "http", EntryPoints: both, Paths: []traefik.PathMatch{{Value: "/"}},
				Priority: 1, TLS: true, Service: "noop@internal", Internal: "noop", Redirect: "${1}/idp/if/user/"},
			{Name: "idp-host", Provider: "file", Kind: "http", EntryPoints: both, Hosts: []string{"idp.example.local"},
				Priority: 30, TLS: true, Service: "authentik", Backends: []string{"http://127.0.0.1:9000"}},
			{Name: "bacularis", Provider: "file", Kind: "http", EntryPoints: []string{"bacularis"}, Paths: []traefik.PathMatch{{Value: "/", Prefix: true}},
				Priority: 10, TLS: true, Service: "bacularis", Backends: []string{"http://127.0.0.1:9097"}},
			{Name: "bacularis-block", Provider: "file", Kind: "http", EntryPoints: []string{"bacularis"},
				Paths:    []traefik.PathMatch{{Value: "/api", Prefix: true}, {Value: "/panel", Prefix: true}},
				Priority: 50, TLS: true, Service: "noop@internal", Internal: "noop",
				Middlewares: []string{"deny-all"}, IPAllow: []string{"255.255.255.255/32"}},
		},
		Errors: []string{"/etc/traefik/extra.toml: TOML is not supported"},
	}
}

func pegxitSnap() podman.Snapshot {
	port := func(ip string, p int) podman.Port {
		return podman.Port{HostIP: ip, HostPort: p, ContainerPort: p, Protocol: "tcp"}
	}
	member := func(id, name, desc string, labels map[string]string) podman.Container {
		return podman.Container{ID: id, Name: name, Image: "docker.io/library/" + strings.TrimPrefix(name, "prod_pegxit_") + ":1",
			State: "running", PodID: podPeg, PodName: "prod_pegxit", Unit: name + ".service", Description: desc, Labels: labels, Created: t0}
	}
	tr := member("traefik1", ctrTraef, "Pegxit Traefik", nil)
	tr.Traefik = pegxitTraefik()
	return podman.Snapshot{
		Pods: []podman.Pod{{
			ID: podPeg, Name: "prod_pegxit", Status: "Running", Unit: "prod_pegxit-pod.service", Description: "Pegxit production", Created: t0,
			Ports: []podman.Port{port("127.0.0.1", 39043), port("127.0.0.1", 39080), port("127.0.0.1", 39097)},
			Owners: map[string]string{
				"tcp/39043": ctrTraef, "tcp/39080": ctrTraef, "tcp/39097": ctrTraef,
				"tcp/9000": ctrAuth, "tcp/3000": ctrForge, "tcp/9097": ctrBacula, "tcp/8080": ctrSwag,
			},
			Containers: []podman.Container{
				{ID: "infra001", Name: "prod_pegxit-infra", IsInfra: true, State: "running"},
				member("auth0001", ctrAuth, "", map[string]string{labelTitle: "authentik", labelDescription: "Identity provider"}),
				member("bacula01", ctrBacula, "", nil),
				member("forgejo1", ctrForge, "Pegxit Forgejo", map[string]string{labelTitle: "Forgejo"}),
				member("swagger1", ctrSwag, "", map[string]string{labelTitle: "Swagger UI"}),
				tr,
			},
		}},
		Taken: t0,
	}
}

func groupsFor(t *testing.T, s podman.Snapshot) []RouteGroup {
	t.Helper()
	th := TraefikHosts(s)
	if len(th) != 1 || th[0].Ctr.Name != ctrTraef {
		t.Fatalf("traefik hosts %+v", th)
	}
	links := th[0].Links(urls.Localhost, urls.Hosts{LAN: "192.168.1.5", Hostname: "box"}, nil)
	return BuildRoutes(*th[0].Ctr.Traefik, links, th[0].Owners, s, urls.Hosts{LAN: "192.168.1.5", Hostname: "box"})
}

func groupNames(groups []RouteGroup) string {
	var out []string
	for _, g := range groups {
		n := g.Entry.Name + "/" + schemeFor(g.TLS)
		if g.SameAs != "" {
			n += "=" + g.SameAs
		}
		out = append(out, n)
	}
	return strings.Join(out, ",")
}

func TestBuildRoutes(t *testing.T) {
	s := pegxitSnap()
	groups := groupsFor(t, s)
	// Plain and TLS halves per entrypoint, by port, plain first; web's TLS
	// routes are websecure's and are not listed twice.
	if got := groupNames(groups); got != "websecure/https,web/http,web/https=websecure,bacularis/https" {
		t.Fatalf("groups %s", got)
	}
	ws := groups[0]
	if !ws.Published || !ws.Base.Pinned || !ws.TLS || ws.URL != "https://127.0.0.1:39043/" {
		t.Fatalf("websecure: published=%v pinned=%v tls=%v url=%q", ws.Published, ws.Base.Pinned, ws.TLS, ws.URL)
	}
	var order []string
	by := map[string]RouteLink{}
	for _, rl := range ws.Routes {
		order = append(order, rl.Route.Name)
		by[rl.Route.Name] = rl
	}
	if got := strings.Join(order, ","); got != "dashboard,idp-host,forgejo,swagger,idp,root" {
		t.Fatalf("route order %s", got)
	}
	want := map[string]struct{ url, backend, owner, desc string }{
		"idp":       {"https://127.0.0.1:39043/idp", "127.0.0.1:9000", ctrAuth, "authentik: Identity provider"},
		"forgejo":   {"https://127.0.0.1:39043/forgejo", "127.0.0.1:3000", ctrForge, "Pegxit Forgejo"},
		"swagger":   {"https://127.0.0.1:39043/swagger", ctrSwag + ":8080", ctrSwag, "Swagger UI"},
		"dashboard": {"https://127.0.0.1:39043/dashboard", "", "", ""},
		"root":      {"https://127.0.0.1:39043/", "", "", ""},
		"idp-host":  {"https://idp.example.local:39043/", "127.0.0.1:9000", ctrAuth, "authentik: Identity provider"},
	}
	for name, w := range want {
		rl := by[name]
		if rl.URL != w.url || rl.Backend != w.backend || rl.Owner != w.owner || rl.OwnerDesc != w.desc {
			t.Errorf("%s: url=%q backend=%q owner=%q desc=%q, want %+v", name, rl.URL, rl.Backend, rl.Owner, rl.OwnerDesc, w)
		}
	}
	if !by["idp-host"].NeedsDNS || by["idp"].NeedsDNS {
		t.Error("NeedsDNS wrong")
	}
	if !by["root"].IsRedirect() || routeWhat(by["root"]) != "→ /idp/if/user/ (redirect)" {
		t.Errorf("redirect route: %q", routeWhat(by["root"]))
	}
	if routeWhat(by["dashboard"]) != "traefik dashboard" || routeWhere(by["dashboard"]) != "/dashboard, /api" ||
		routeBadge(by["dashboard"]) != "[ip 192.168.1.0/24,10.0.0.0/8]" {
		t.Errorf("dashboard: %q %q %q", routeWhat(by["dashboard"]), routeWhere(by["dashboard"]), routeBadge(by["dashboard"]))
	}
	if routeBadge(by["swagger"]) != "[login]" || routeBadge(by["forgejo"]) != "" {
		t.Errorf("badges: swagger %q forgejo %q", routeBadge(by["swagger"]), routeBadge(by["forgejo"]))
	}
	if routeWhere(by["idp-host"]) != "host idp.example.local" {
		t.Errorf("host route: %q", routeWhere(by["idp-host"]))
	}
	// web: the plain half is the catch-all redirect, the TLS half points at websecure.
	web := groups[1]
	if web.TLS || web.URL != "http://127.0.0.1:39080/" || len(web.Routes) != 1 || !web.CatchAllRedirect() {
		t.Fatalf("web plain: tls=%v url=%q routes=%d", web.TLS, web.URL, len(web.Routes))
	}
	if rl := web.Routes[0]; rl.URL != "http://127.0.0.1:39080/" || routeWhat(rl) != "→ https :39043 (redirect)" || routeWhere(rl) != "/" {
		t.Errorf("web redirect: %q %q %q", rl.URL, routeWhat(rl), routeWhere(rl))
	}
	if wt := groups[2]; !wt.TLS || wt.URL != "https://127.0.0.1:39080/" || len(wt.Routes) != 0 || wt.SameAs != "websecure" || wt.Count() != 6 {
		t.Errorf("web tls: %+v", wt)
	}
	b := groups[3]
	if len(b.Routes) != 2 || b.URL != "https://127.0.0.1:39097/" {
		t.Fatalf("bacularis: url %q, %d routes", b.URL, len(b.Routes))
	}
	if blk := b.Routes[0]; blk.Route.Name != "bacularis-block" || routeWhere(blk) != "/api, /panel" ||
		routeWhat(blk) != "traefik noop" || routeBadge(blk) != "[blocked]" || blk.URL != "https://127.0.0.1:39097/api" {
		t.Errorf("bacularis block: %q %q %q %q", routeWhere(blk), routeWhat(blk), routeBadge(blk), blk.URL)
	}
	if r := b.Routes[1]; r.URL != "https://127.0.0.1:39097/" || r.Owner != ctrBacula {
		t.Errorf("bacularis: %q %q", r.URL, r.Owner)
	}
	// Unpublished entrypoints: no URL anywhere.
	s.Pods[0].Ports = s.Pods[0].Ports[:1]
	groups = groupsFor(t, s)
	if b := groups[3]; b.Published || b.URL != "" || b.Routes[0].URL != "" {
		t.Errorf("unpublished bacularis: %+v", b)
	}
}

func TestBuildRoutesSplit(t *testing.T) {
	r := func(name string, tls bool, eps ...string) traefik.Route {
		return traefik.Route{Name: name, Provider: "file", Kind: "http", EntryPoints: eps, TLS: tls,
			Paths: []traefik.PathMatch{{Value: "/" + name, Prefix: true}}, Service: name}
	}
	cfg := traefik.Config{
		EntryPoints: []traefik.EntryPoint{
			{Name: "a", Port: 8443, TLS: true}, // entrypoint TLS: every route is TLS
			{Name: "b", Port: 8080},
			{Name: "c", Port: 8081},
			{Name: "empty", Port: 9000},
		},
		Routes: []traefik.Route{r("x", false, "a"), r("y", true, "b", "c"), r("z", false, "b")},
	}
	g := BuildRoutes(cfg, nil, nil, podman.Snapshot{}, urls.Hosts{})
	// y is on b and c; c has no plain routes, so c lists it and b points there.
	if got := groupNames(g); got != "b/http,b/https=c,c/https,a/https,empty/http" {
		t.Fatalf("groups %s", got)
	}
	if len(g[3].Routes) != 1 || len(g[4].Routes) != 0 || g[1].Count() != 1 || len(g[2].Routes) != 1 {
		t.Errorf("counts a=%d empty=%d b-tls=%d c=%d", len(g[3].Routes), len(g[4].Routes), g[1].Count(), len(g[2].Routes))
	}
}

func TestRedirectText(t *testing.T) {
	for in, want := range map[string]string{
		"https :39043":           "https :39043",
		"${1}/idp/if/user/":      "/idp/if/user/",
		"$1/x":                   "/x",
		"${1}":                   "/",
		"${1}/idp/flows/${2}":    "/idp/flows/…",
		"https://example.com/$2": "https://example.com/…",
	} {
		if got := RedirectText(in); got != want {
			t.Errorf("RedirectText(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestIPBadge(t *testing.T) {
	for _, tc := range []struct {
		in   []string
		want string
	}{
		{nil, ""},
		{[]string{"255.255.255.255/32"}, "[blocked]"},
		{[]string{"0.0.0.0/32", "255.255.255.255/32"}, "[blocked]"},
		{[]string{"10.0.0.0/8", "192.168.0.0/16"}, "[ip 10.0.0.0/8,192.168.0.0/16]"},
		{[]string{"255.255.255.255/32", "10.0.0.0/8"}, "[ip 255.255.255.255/32,10.0.0.0/8]"},
	} {
		if got := IPBadge(tc.in); got != tc.want {
			t.Errorf("IPBadge(%v) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func summaries(s podman.Snapshot) map[int]string {
	links := WithOwners(BuildLinks(s.Pods[0].Ports, urls.Localhost, urls.Hosts{}, nil), s.Pods[0].Owners)
	got := map[int]string{}
	for _, l := range links {
		got[l.Port.ContainerPort] = TraefikSummary(s, l)
	}
	return got
}

func TestTraefikSummary(t *testing.T) {
	s := pegxitSnap()
	got := summaries(s)
	want := map[int]string{
		39043: "traefik websecure · https · 6 routes (i)",
		39080: "traefik web → https :39043",
		39097: "traefik bacularis · https · 2 routes (i)",
	}
	for p, w := range want {
		if got[p] != w {
			t.Errorf("summary %d = %q, want %q", p, got[p], w)
		}
	}

	// TLS routes only on web: they are not a duplicate, so they are counted.
	cfg := pegxitTraefik()
	for i := range cfg.Routes {
		if len(cfg.Routes[i].EntryPoints) == 2 {
			cfg.Routes[i].EntryPoints = []string{"web"}
		}
	}
	s.Pods[0].Containers[5].Traefik = cfg
	if got := summaries(s)[39080]; got != "traefik web → https :39043 (+6 tls)" {
		t.Errorf("web with own tls routes: %q", got)
	}
	if got := summaries(s)[39043]; got != "traefik websecure · no routes (i)" {
		t.Errorf("empty websecure: %q", got)
	}

	// web with a second plain route is no longer just a redirect.
	cfg = pegxitTraefik()
	cfg.Routes = append(cfg.Routes, traefik.Route{Name: "plain", Provider: "file", Kind: "http", EntryPoints: []string{"web"},
		Paths: []traefik.PathMatch{{Value: "/plain", Prefix: true}}, Priority: 5, Service: "plain"})
	s.Pods[0].Containers[5].Traefik = cfg
	if got := summaries(s)[39080]; got != "traefik web · http · 2 routes + https · same 6 routes as websecure (i)" {
		t.Errorf("mixed web: %q", got)
	}

	// An entrypoint-level redirect wins.
	cfg = pegxitTraefik()
	cfg.EntryPoints[1].Redirect = "https :39043"
	s.Pods[0].Containers[5].Traefik = cfg
	if got := summaries(s)[39080]; got != "traefik web → https :39043" {
		t.Errorf("entrypoint redirect: %q", got)
	}

	// Ports not owned by Traefik get no summary.
	if sum := TraefikSummary(fixture(), WithOwners(BuildLinks(fixture().Pods[0].Ports, urls.Localhost, urls.Hosts{}, nil), fixture().Pods[0].Owners)[0]); sum != "" {
		t.Errorf("non-traefik summary %q", sum)
	}
}

func newRoutesModel(t *testing.T) (*Model, *fakeSource, *fakeActions, *bytes.Buffer) {
	t.Helper()
	src := &fakeSource{snap: pegxitSnap()}
	act := &fakeActions{}
	out := &bytes.Buffer{}
	m := New(Config{Source: src, Actions: act, Version: "test", Out: out,
		Hosts: urls.Hosts{LAN: "192.168.1.5", Hostname: "box"}})
	m.Update(tea.WindowSizeMsg{Width: 180, Height: 50})
	run(m, m.fetch())
	return m, src, act, out
}

func TestDetailTraefikSummary(t *testing.T) {
	m, _, _, _ := newRoutesModel(t)
	v := ansi.Strip(m.View().Content)
	for _, want := range []string{
		"→ 39043/tcp  " + ctrTraef + "  traefik websecure · https · 6 routes (i)",
		"traefik web → https :39043",
		"traefik bacularis · https · 2 routes (i)",
		"Pegxit production", // pod description in the headline
	} {
		if !strings.Contains(v, want) {
			t.Errorf("detail missing %q\n%s", want, v)
		}
	}
	press(m, "down") // member authentik: OCI description
	if v := ansi.Strip(m.View().Content); !strings.Contains(v, "unit "+ctrAuth+".service · authentik: Identity provider") {
		t.Errorf("member headline missing description\n%s", v)
	}
}

func infoURL(m *Model) string {
	if l, ok := m.infoSelected(); ok {
		return l.url
	}
	return ""
}

func TestInfoViewRoutes(t *testing.T) {
	m, src, act, out := newRoutesModel(t)
	press(m, "i")
	if m.mode != modeInfo {
		t.Fatal("i should open the info view")
	}
	raw := m.View().Content
	v := ansi.Strip(raw)
	for _, want := range []string{
		"info · pod prod_pegxit", "Pegxit production", "unit prod_pegxit-pod.service",
		"traefik " + ctrTraef + " · /etc/traefik/traefik.yml, /etc/traefik/dynamic/routes.yml",
		"https://127.0.0.1:39043/  websecure",
		"http://127.0.0.1:39080/  web",
		"→ https :39043 (redirect)",
		"https://127.0.0.1:39080/  web (TLS)  same 6 routes as websecure",
		"https://127.0.0.1:39097/  bacularis",
		"/dashboard, /api", "traefik dashboard", "[ip 192.168.1.0/24,10.0.0.0/8]",
		"/idp ", "authentik ", "127.0.0.1:9000 ", ctrAuth + "  authentik: Identity provider",
		ctrAuth + "  (needs DNS)  authentik",
		"/forgejo", "127.0.0.1:3000 ", ctrForge + "  Pegxit Forgejo",
		"[login]", ctrSwag + ":8080",
		"→ /idp/if/user/ (redirect)",
		"/api, /panel", "traefik noop", "[blocked]",
		"host idp.example.local", "(needs DNS)",
		"! /etc/traefik/extra.toml: TOML is not supported",
		"members", ctrForge, "(traefik)", "ports",
		"↑↓ select · enter/o open · y copy · J JSON · l logs · e events · H health check · esc back",
	} {
		if !strings.Contains(v, want) {
			t.Errorf("info view missing %q\n%s", want, v)
		}
	}
	if !strings.Contains(raw, "\x1b]8;;https://127.0.0.1:39043/forgejo\x1b\\") {
		t.Error("route line has no OSC 8 hyperlink")
	}
	for _, bad := range []string{":39043/tcp", "${1}", "websecure (TLS)", "bacularis (TLS)"} {
		if strings.Contains(v, bad) {
			t.Errorf("info view shows %q\n%s", bad, v)
		}
	}
	// The prod_pegxit layout, in order: each entrypoint half and its routes.
	layout := []string{
		"https://127.0.0.1:39043/  websecure",
		"/dashboard, /api", "host idp.example.local", "/forgejo", "/swagger", "/idp ", "→ /idp/if/user/ (redirect)",
		"http://127.0.0.1:39080/  web",
		"→ https :39043 (redirect)",
		"https://127.0.0.1:39080/  web (TLS)  same 6 routes as websecure",
		"https://127.0.0.1:39097/  bacularis",
		"/api, /panel", "127.0.0.1:9097",
		"members",
	}
	at := 0
	for _, want := range layout {
		i := strings.Index(v[at:], want)
		if i < 0 {
			t.Fatalf("layout: %q not after offset %d\n%s", want, at, v)
		}
		at += i + len(want)
	}
	if n := strings.Count(v, "/forgejo"); n != 1 {
		t.Errorf("/forgejo listed %d times (web TLS duplicate not folded)", n)
	}
	lines := strings.Split(raw, "\n")
	if len(lines) != 50 {
		t.Errorf("info view height %d, want 50", len(lines))
	}
	for i, l := range lines {
		if w := ansi.StringWidth(l); w > 180 {
			t.Errorf("line %d too wide: %d", i, w)
		}
	}

	// The first selectable line is the websecure entrypoint; ↓ is the dashboard.
	if infoURL(m) != "https://127.0.0.1:39043/" {
		t.Fatalf("initial selection %q", infoURL(m))
	}
	press(m, "down", "enter")
	if len(act.opened) != 1 || act.opened[0] != "https://127.0.0.1:39043/dashboard" {
		t.Fatalf("opened %v", act.opened)
	}
	press(m, "y")
	enc := base64.StdEncoding.EncodeToString([]byte("https://127.0.0.1:39043/dashboard"))
	if !strings.Contains(out.String(), "\x1b]52;c;"+enc) {
		t.Fatalf("no OSC 52 copy of the route: %q", out.String())
	}
	if v := ansi.Strip(m.View().Content); !strings.Contains(v, "copied https://127.0.0.1:39043/dashboard") {
		t.Error("copy status not shown")
	}

	// A refresh with a new higher-priority route keeps the selection on the dashboard.
	src.mu.Lock()
	cfg := pegxitTraefik()
	cfg.Routes = append(cfg.Routes, traefik.Route{Name: "aaa", Provider: "file", Kind: "http", EntryPoints: []string{"web", "websecure"},
		Paths: []traefik.PathMatch{{Value: "/aaa", Prefix: true}}, Priority: 99, TLS: true, Service: "aaa", Backends: []string{"http://127.0.0.1:3000"}})
	src.snap.Pods[0].Containers[5].Traefik = cfg
	src.mu.Unlock()
	run(m, m.fetch())
	if infoURL(m) != "https://127.0.0.1:39043/dashboard" {
		t.Fatalf("selection after refresh %q", infoURL(m))
	}
	if !strings.Contains(ansi.Strip(m.View().Content), "/aaa") {
		t.Fatal("refresh did not rebuild the info view")
	}
	press(m, "up")
	if infoURL(m) != "https://127.0.0.1:39043/aaa" {
		t.Fatalf("up selected %q", infoURL(m))
	}
	press(m, "G")
	if !strings.Contains(infoURL(m), ":39097/") {
		t.Fatalf("end selected %q", infoURL(m))
	}
	press(m, "g")
	if infoURL(m) != "https://127.0.0.1:39043/" || m.infoOffset != 0 {
		t.Fatalf("home selected %q offset %d", infoURL(m), m.infoOffset)
	}

	// Narrow terminal: nothing wraps, the selection stays visible.
	press(m, "G")
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 12})
	lines = strings.Split(m.View().Content, "\n")
	if len(lines) != 12 {
		t.Errorf("narrow info height %d", len(lines))
	}
	for i, l := range lines {
		if w := ansi.StringWidth(l); w > 60 {
			t.Errorf("narrow line %d too wide: %d %q", i, w, ansi.Strip(l))
		}
	}
	if !strings.Contains(ansi.Strip(m.View().Content), "▶ ") {
		t.Error("selected line scrolled out of view")
	}
	m.Update(tea.WindowSizeMsg{Width: 180, Height: 50})

	press(m, "esc")
	if m.mode != modeList {
		t.Fatal("esc should return to the list")
	}
	press(m, "i", "q")
	if m.mode != modeList {
		t.Fatal("q should return to the list")
	}
}

func TestInfoViewMouse(t *testing.T) {
	m, _, act, out := newRoutesModel(t)
	m.mouseOn = true
	now := t0
	m.cfg.Now = func() time.Time { return now }
	press(m, "i")
	m.View()
	y := -1
	for i, li := range m.infoHits {
		if li >= 0 && m.infoLines[li].url == "https://127.0.0.1:39043/forgejo" {
			y = i + 1
		}
	}
	if y < 0 {
		t.Fatal("forgejo route not on screen")
	}
	click(m, 10, y)
	if infoURL(m) != "https://127.0.0.1:39043/forgejo" || len(act.opened) != 0 {
		t.Fatalf("click: selected %q opened %v", infoURL(m), act.opened)
	}
	now = now.Add(2 * time.Second)
	click(m, 10, y) // click on the selected line opens it
	if len(act.opened) != 1 || act.opened[0] != "https://127.0.0.1:39043/forgejo" {
		t.Fatalf("second click opened %v", act.opened)
	}
	press(m, "y") // TLS route: the copied URL is https on websecure
	if enc := base64.StdEncoding.EncodeToString([]byte("https://127.0.0.1:39043/forgejo")); !strings.Contains(out.String(), "\x1b]52;c;"+enc) {
		t.Fatalf("y did not copy the forgejo URL: %q", out.String())
	}
	click(m, 10, 0) // header bar: nothing
	if len(act.opened) != 1 || m.mode != modeInfo {
		t.Fatalf("header click: mode %d opened %v", m.mode, act.opened)
	}
	wheel(m, tea.MouseWheelDown)
	if infoURL(m) != "https://127.0.0.1:39043/swagger" {
		t.Fatalf("wheel moved to %q", infoURL(m))
	}
}

func TestInfoViewMember(t *testing.T) {
	m, _, _, _ := newRoutesModel(t)
	press(m, "down", "down", "down", "i") // authentik, bacularis, forgejo
	v := ansi.Strip(m.View().Content)
	if !strings.Contains(v, "info · container "+ctrForge) || !strings.Contains(v, "routes to "+ctrForge) {
		t.Fatalf("member info:\n%s", v)
	}
	if !strings.Contains(v, "/forgejo") || strings.Contains(v, "/swagger") || strings.Contains(v, "/dashboard") {
		t.Errorf("member routes not filtered:\n%s", v)
	}
	if !strings.Contains(v, "ports (published by pod prod_pegxit)") {
		t.Errorf("member ports missing:\n%s", v)
	}
	// The Traefik member shows all its routes.
	press(m, "esc", "down", "down", "i")
	v = ansi.Strip(m.View().Content)
	if !strings.Contains(v, "info · container "+ctrTraef) || !strings.Contains(v, "/swagger") || !strings.Contains(v, "traefik dashboard") {
		t.Errorf("traefik member info:\n%s", v)
	}
}

func TestInfoViewPlainContainer(t *testing.T) {
	m, src, act, _ := newTestModel(t)
	src.mu.Lock()
	src.snap.Standalone[0].Labels = map[string]string{labelTitle: "Redis", labelDescription: "In-memory store"}
	src.mu.Unlock()
	run(m, m.fetch())
	press(m, "G", "i")
	v := ansi.Strip(m.View().Content)
	for _, want := range []string{"info · container redis", "Redis: In-memory store", "image docker.io/library/redis:7", "ports", "http://127.0.0.1:6379/", "5353/udp"} {
		if !strings.Contains(v, want) {
			t.Errorf("container info missing %q\n%s", want, v)
		}
	}
	if strings.Contains(v, "routes") {
		t.Errorf("plain container shows routes\n%s", v)
	}
	press(m, "enter")
	if len(act.opened) != 1 || act.opened[0] != "http://127.0.0.1:6379/" {
		t.Fatalf("opened %v", act.opened)
	}
}

func TestDescriptions(t *testing.T) {
	both := map[string]string{labelTitle: "Forgejo", labelDescription: "Git forge"}
	tests := []struct {
		c    podman.Container
		want string
	}{
		{podman.Container{Description: "Pegxit Forgejo", Labels: both}, "Pegxit Forgejo"},
		{podman.Container{Labels: both}, "Forgejo: Git forge"},
		{podman.Container{Labels: map[string]string{labelTitle: "Forgejo"}}, "Forgejo"},
		{podman.Container{Labels: map[string]string{labelDescription: "Git forge"}}, "Git forge"},
		{podman.Container{Labels: map[string]string{labelTitle: "redis", labelDescription: "Redis"}}, "redis"},
		{podman.Container{}, ""},
	}
	for i, tc := range tests {
		if got := ContainerDescription(tc.c); got != tc.want {
			t.Errorf("%d: %q, want %q", i, got, tc.want)
		}
	}
	rows := BuildRows(pegxitSnap(), Filter{}, nil)
	if rows[0].Description != "Pegxit production" || rows[1].Description != "authentik: Identity provider" || rows[3].Description != "Pegxit Forgejo" {
		t.Errorf("row descriptions %q %q %q", rows[0].Description, rows[1].Description, rows[3].Description)
	}
}
