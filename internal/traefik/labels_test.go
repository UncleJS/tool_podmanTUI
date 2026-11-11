// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 UncleJS

package traefik

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"
)

const labelsStatic = `
entryPoints:
  web:
    address: ":80"
  websecure:
    address: ":443"
    http:
      tls: {}
providers:
  docker:
    endpoint: unix:///run/podman/podman.sock
  file:
    filename: /etc/traefik/dynamic.yml
`

const labelsDynamic = `
http:
  middlewares:
    sso:
      forwardAuth:
        address: http://127.0.0.1:9000/auth
    to-https:
      redirectScheme:
        scheme: https
        port: 443
    lan-only:
      ipAllowList:
        sourceRange: ["10.0.0.0/8", "192.168.0.0/16"]
    lan-chain:
      chain:
        middlewares: [lan-only, old-lan]
    old-lan:
      ipWhiteList:
        sourceRange: ["192.168.0.0/16", "172.16.0.0/12"]
  routers:
    file-route:
      rule: Host(` + "`file.test`" + `)
      entryPoints: [web]
      service: shared
  services:
    shared:
      loadBalancer:
        servers:
          - url: http://127.0.0.1:7000
`

func labelsConfig(t *testing.T, static string) Config {
	t.Helper()
	c := DiscoverFiles(fstest.MapFS{
		"etc/traefik/traefik.yml": {Data: []byte(static)},
		"etc/traefik/dynamic.yml": {Data: []byte(labelsDynamic)},
	}, nil)
	if len(c.Errors) != 0 {
		t.Fatalf("errors: %v", c.Errors)
	}
	return c
}

var testLabelled = []Labelled{
	{
		Name: "app", SamePod: true,
		Labels: map[string]string{
			"traefik.enable":                                                "true",
			"traefik.http.routers.app.rule":                                 "Host(`app.test`) && PathPrefix(`/ui`)",
			"traefik.http.routers.app.entrypoints":                          "web, websecure",
			"traefik.http.routers.app.middlewares":                          "sso@file,local-redirect",
			"traefik.http.routers.app.priority":                             "50",
			"traefik.http.services.app-svc.loadbalancer.server.port":        "3000",
			"traefik.http.middlewares.local-redirect.redirectscheme.scheme": "https",
			"traefik.http.middlewares.local-redirect.redirectscheme.port":   "8443",
		},
	},
	{
		Name: "git",
		Labels: map[string]string{
			"traefik.http.routers.git.rule":                            "Host(`git.test`)",
			"traefik.http.routers.git.service":                         "git-web",
			"traefik.http.routers.git.tls":                             "true",
			"traefik.http.routers.git-dash.rule":                       "PathPrefix(`/dash`)",
			"traefik.http.routers.git-dash.service":                    "api@internal",
			"traefik.http.routers.git-file.rule":                       "PathPrefix(`/f`)",
			"traefik.http.routers.git-file.service":                    "shared@file",
			"traefik.http.services.git-web.loadbalancer.server.port":   "3000",
			"traefik.http.services.git-web.loadbalancer.server.scheme": "https",
			"traefik.http.services.git-other.loadbalancer.server.port": "3001",
			"traefik.Http.Middlewares.git-auth.BasicAuth.Users":        "u:x",
			"traefik.http.routers.git-auth.rule":                       "Host(`auth.git.test`)",
			"traefik.http.routers.git-auth.middlewares":                "git-auth@docker",
			"traefik.http.routers.git-auth.service":                    "git-other",
			"traefik.tcp.routers.git-ssh.rule":                         "HostSNI(`*`)",
			"traefik.tcp.routers.git-ssh.entrypoints":                  "ssh",
			"traefik.tcp.services.git-ssh.loadbalancer.server.port":    "22",
		},
	},
	{
		// Only enabled: Traefik's default router and implicit service.
		Name:   "notes",
		Labels: map[string]string{"traefik.enable": "true"},
	},
	{
		Name: "off",
		Labels: map[string]string{
			"traefik.enable":                "false",
			"traefik.http.routers.off.rule": "Host(`off.test`)",
		},
	},
	{
		// No traefik labels at all: not listed.
		Name:   "db",
		Labels: map[string]string{"io.podman.compose": "x"},
	},
	{
		// Only a service: default router using it.
		Name:   "svc-only",
		Labels: map[string]string{"traefik.http.services.only.loadbalancer.server.port": "8080"},
	},
}

func TestLabels(t *testing.T) {
	c := labelsConfig(t, labelsStatic)
	if !c.LabelsProvider {
		t.Fatal("LabelsProvider not set")
	}
	c.AddLabels(testLabelled)

	want := map[string]Route{
		"app": {
			Name: "app", Provider: "labels", Kind: "http",
			EntryPoints: []string{"web", "websecure"},
			Rule:        "Host(`app.test`) && PathPrefix(`/ui`)",
			Hosts:       []string{"app.test"}, Paths: []PathMatch{{Value: "/ui", Prefix: true}},
			Priority: 50, Service: "app-svc", Backends: []string{"http://127.0.0.1:3000"},
			Middlewares: []string{"sso", "local-redirect"}, Auth: true, Redirect: "https :8443",
		},
		"git": {
			Name: "git", Provider: "labels", Kind: "http",
			Rule: "Host(`git.test`)", Hosts: []string{"git.test"}, Priority: len("Host(`git.test`)"),
			TLS: true, Service: "git-web", Backends: []string{"https://git:3000"},
		},
		"git-dash": {
			Name: "git-dash", Provider: "labels", Kind: "http",
			Rule: "PathPrefix(`/dash`)", Paths: []PathMatch{{Value: "/dash", Prefix: true}},
			Priority: len("PathPrefix(`/dash`)"), Service: "api@internal", Internal: "dashboard",
		},
		"git-file": {
			Name: "git-file", Provider: "labels", Kind: "http",
			Rule: "PathPrefix(`/f`)", Paths: []PathMatch{{Value: "/f", Prefix: true}},
			Priority: len("PathPrefix(`/f`)"), Service: "shared@file", Backends: []string{"http://127.0.0.1:7000"},
		},
		"git-auth": {
			Name: "git-auth", Provider: "labels", Kind: "http",
			Rule: "Host(`auth.git.test`)", Hosts: []string{"auth.git.test"}, Priority: len("Host(`auth.git.test`)"),
			Service: "git-other", Backends: []string{"http://git:3001"},
			Middlewares: []string{"git-auth"}, Auth: true,
		},
		"git-ssh": {
			Name: "git-ssh", Provider: "labels", Kind: "tcp", EntryPoints: []string{"ssh"},
			Rule: "HostSNI(`*`)", Priority: len("HostSNI(`*`)"), Service: "git-ssh", Backends: []string{"git:22"},
		},
		"notes": {
			Name: "notes", Provider: "labels", Kind: "http",
			Rule: "Host(`notes`)", Hosts: []string{"notes"}, Priority: len("Host(`notes`)"), Service: "notes",
		},
		"svc-only": {
			Name: "svc-only", Provider: "labels", Kind: "http",
			Rule: "Host(`svc-only`)", Hosts: []string{"svc-only"}, Priority: len("Host(`svc-only`)"),
			Service: "only", Backends: []string{"http://svc-only:8080"},
		},
	}
	got := map[string]Route{}
	for _, r := range c.Routes {
		if r.Provider == "labels" {
			got[r.Name] = r
		}
	}
	if len(got) != len(want) {
		t.Errorf("label routes = %v", routeNames(c))
	}
	for name, w := range want {
		if g, ok := got[name]; !ok || !reflect.DeepEqual(g, w) {
			t.Errorf("route %s:\n got  %+v\n want %+v", name, g, w)
		}
	}
	// File route is kept; sorting puts tcp last and priority 50 first.
	findRoute(t, c, "file-route")
	if c.Routes[0].Name != "app" || c.Routes[len(c.Routes)-1].Name != "git-ssh" {
		t.Errorf("order = %v", routeNames(c))
	}
}

var ipLabelled = []Labelled{{
	Name: "ip",
	Labels: map[string]string{
		"traefik.http.middlewares.office.ipallowlist.sourcerange": "10.1.0.0/16, 10.2.0.0/16,10.1.0.0/16",
		"traefik.http.middlewares.legacy.IPWhiteList.SourceRange": "10.2.0.0/16,10.3.0.0/16",
		"traefik.http.middlewares.both.chain.middlewares":         "office,legacy@docker",
		"traefik.http.routers.ip-labels.rule":                     "Host(`l`)",
		"traefik.http.routers.ip-labels.middlewares":              "both",
		"traefik.http.routers.ip-file.rule":                       "Host(`f`)",
		"traefik.http.routers.ip-file.middlewares":                "lan-chain@file,office",
		"traefik.http.routers.ip-none.rule":                       "Host(`n`)",
		"traefik.http.routers.ip-none.middlewares":                "sso@file",
		"traefik.http.services.ip.loadbalancer.server.port":       "80",
	},
}}

func checkIPRoutes(t *testing.T, c Config) {
	t.Helper()
	want := map[string][]string{
		"ip-labels": {"10.1.0.0/16", "10.2.0.0/16", "10.3.0.0/16"},
		"ip-file":   {"10.0.0.0/8", "192.168.0.0/16", "172.16.0.0/12", "10.1.0.0/16", "10.2.0.0/16"},
		"ip-none":   nil,
	}
	for name, w := range want {
		if r := findRoute(t, c, name); !reflect.DeepEqual(r.IPAllow, w) {
			t.Errorf("%s IPAllow = %v, want %v", name, r.IPAllow, w)
		}
	}
}

func TestLabelsIPAllow(t *testing.T) {
	c := labelsConfig(t, labelsStatic)
	if got := c.lp.Middlewares["lan-chain"].IPAllow; !reflect.DeepEqual(got, []string{"10.0.0.0/8", "192.168.0.0/16", "172.16.0.0/12"}) {
		t.Errorf("labels context lan-chain = %v", got)
	}
	before := append([]string(nil), c.lp.Middlewares["lan-only"].IPAllow...)
	c.AddLabels(ipLabelled)
	checkIPRoutes(t, c)
	// AddLabels must not write into the (shared) labels context.
	if got := c.lp.Middlewares["lan-only"].IPAllow; !reflect.DeepEqual(got, before) {
		t.Errorf("labels context changed: %v", got)
	}

	// Same result when the files part went through the helper's JSON.
	c = labelsConfig(t, labelsStatic)
	data, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"ipAllow":["10.0.0.0/8","192.168.0.0/16","172.16.0.0/12"]`) {
		t.Errorf("labels context JSON lacks ipAllow: %s", data)
	}
	var back Config
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatal(err)
	}
	back.AddLabels(ipLabelled)
	checkIPRoutes(t, back)

	// Route.IPAllow is encoded as "ipAllow".
	data, _ = json.Marshal(findRoute(t, back, "ip-labels"))
	if !strings.Contains(string(data), `"ipAllow":["10.1.0.0/16","10.2.0.0/16","10.3.0.0/16"]`) {
		t.Errorf("route JSON = %s", data)
	}
}

func TestLabelsNotExposedByDefault(t *testing.T) {
	endpoint := "    endpoint: unix:///run/podman/podman.sock\n"
	c := labelsConfig(t, strings.Replace(labelsStatic, endpoint, endpoint+"    exposedByDefault: false\n", 1))
	if c.lp == nil || !c.lp.NotExposedByDefault {
		t.Fatalf("exposedByDefault not read: %+v", c.lp)
	}
	c.AddLabels(testLabelled)
	var names []string
	for _, r := range c.Routes {
		if r.Provider == "labels" {
			names = append(names, r.Name)
		}
	}
	// Only containers with traefik.enable=true: app and notes.
	if !reflect.DeepEqual(names, []string{"app", "notes"}) {
		t.Errorf("label routes = %v", names)
	}
}

func TestLabelsDisabledProvider(t *testing.T) {
	c := DiscoverFiles(fstest.MapFS{}, []string{"--entrypoints.web.address=:80"})
	c.AddLabels(testLabelled)
	if len(c.Routes) != 0 {
		t.Errorf("routes without docker provider: %+v", c.Routes)
	}
}

func TestLabelsAfterJSON(t *testing.T) {
	// The unshare helper sends DiscoverFiles' result as JSON; AddLabels
	// must still see exposedByDefault and the @file middlewares.
	static := "providers:\n  docker:\n    exposedByDefault: false\n  file:\n    filename: /etc/traefik/dynamic.yml\n"
	c := labelsConfig(t, static)
	data, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	var back Config
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatal(err)
	}
	back.AddLabels(testLabelled)
	c.AddLabels(testLabelled)
	if !reflect.DeepEqual(back.Routes, c.Routes) {
		t.Errorf("routes differ after JSON:\n got  %+v\n want %+v", back.Routes, c.Routes)
	}
	if r := findRoute(t, back, "app"); !r.Auth {
		t.Errorf("sso@file not resolved: %+v", r)
	}
}

func TestLabelsMultipleServicesNoServiceLabel(t *testing.T) {
	c := DiscoverFiles(fstest.MapFS{}, []string{"--providers.docker"})
	c.AddLabels([]Labelled{{
		Name: "multi",
		Labels: map[string]string{
			"traefik.http.routers.m.rule":                        "Host(`m`)",
			"traefik.http.services.a.loadbalancer.server.port":   "1",
			"traefik.http.services.b.loadbalancer.server.port":   "2",
			"traefik.http.services.c.loadbalancer.server.scheme": "https",
		},
	}})
	if len(c.Routes) != 1 || c.Routes[0].Service != "" || c.Routes[0].Backends != nil {
		t.Errorf("routes = %+v", c.Routes)
	}
}
