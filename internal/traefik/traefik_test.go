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

const fixtureStatic = `
api:
  dashboard: true
  insecure: false
entryPoints:
  web:
    address: ":39080"
  websecure:
    address: ":39043"
  bacularis:
    address: ":39097"
providers:
  file:
    filename: /etc/traefik/dynamic.yml
    watch: true
`

const fixtureDynamic = `
http:
  middlewares:
    strip-notes:
      stripPrefix:
        prefixes: ["/notes"]
    to-https:
      redirectScheme:
        scheme: https
        port: "39043"
        permanent: true
    root-to-idp:
      redirectRegex:
        regex: "^(https?://[^/]+)/$"
        replacement: "${1}/idp/if/user/"
    auth-swagger:
      forwardAuth:
        address: http://127.0.0.1:9000/outpost.goauthentik.io/auth/traefik
    signin:
      headers:
        customRequestHeaders:
          X-Signin: "1"
    deny-all:
      ipAllowList:
        sourceRange: ["255.255.255.255/32"]
    errors:
      errors:
        status: ["500-599"]
        service: idp@file
        query: /error
  routers:
    http-to-https:
      rule: PathPrefix(` + "`/`" + `)
      entryPoints: [web]
      service: noop@internal
      middlewares: [to-https]
      priority: 1
    public-root:
      rule: "(Host(` + "`127.0.0.1`" + `) || Host(` + "`localhost`" + `)) && Path(` + "`/`" + `)"
      entryPoints: [web, websecure]
      service: noop@internal
      tls: {}
      middlewares: [root-to-idp]
      priority: 100
    public-idp-forgejo-auth:
      rule: "(Host(` + "`localhost`" + `)) && Path(` + "`/idp/application/o/authorize/`" + `) && Query(` + "`client_id`, `forgejo`" + `)"
      entryPoints: [websecure]
      service: idp@file
      tls: {}
      priority: 90
    public-idp:
      rule: PathPrefix(` + "`/idp`" + `)
      entryPoints: [websecure]
      service: idp
      tls: {}
      middlewares: [errors@file]
    public-git:
      rule: PathPrefix(` + "`/forgejo`" + `)
      entryPoints: [websecure]
      service: git
      tls: {}
    public-notes:
      rule: PathPrefix(` + "`/notes`" + `)
      entryPoints: [websecure]
      service: notes
      middlewares: [strip-notes]
      tls: {}
    public-swagger:
      rule: PathPrefix(` + "`/swagger`" + `)
      entryPoints: [websecure]
      service: app
      middlewares: [signin, auth-swagger@file]
      tls: {}
    public-dashboard:
      rule: (PathPrefix(` + "`/dashboard`" + `) || PathPrefix(` + "`/api`" + `))
      entryPoints: [websecure]
      service: api@internal
      tls: {}
    public-bacularis:
      rule: "PathPrefix(` + "`/`" + `) && !PathPrefix(` + "`/api`" + `) && !PathPrefix(` + "`/panel`" + `)"
      entryPoints: [bacularis]
      service: bacularis
    public-bacularis-blocked:
      rule: PathPrefix(` + "`/api`" + `) || PathPrefix(` + "`/panel`" + `)
      entryPoints: [bacularis]
      service: noop@internal
      middlewares: [deny-all]
    idp-host:
      rule: Host(` + "`idp.example.local`" + `)
      service: idp
      tls: {}
  services:
    idp:
      loadBalancer:
        servers:
          - url: http://127.0.0.1:9000
    git:
      loadBalancer:
        servers:
          - url: http://127.0.0.1:3000
    notes:
      loadBalancer:
        servers:
          - url: http://127.0.0.1:8080
    app:
      loadBalancer:
        servers:
          - url: http://127.0.0.1:8000
    bacularis:
      loadBalancer:
        servers:
          - url: http://127.0.0.1:9097
`

func fixtureFS() fstest.MapFS {
	return fstest.MapFS{
		"etc/traefik/traefik.yml": {Data: []byte(fixtureStatic)},
		"etc/traefik/dynamic.yml": {Data: []byte(fixtureDynamic)},
	}
}

func findRoute(t *testing.T, c Config, name string) Route {
	t.Helper()
	for _, r := range c.Routes {
		if r.Name == name {
			return r
		}
	}
	t.Fatalf("route %q not found in %+v", name, c.Routes)
	return Route{}
}

func routeNames(c Config) []string {
	var out []string
	for _, r := range c.Routes {
		out = append(out, r.Name)
	}
	return out
}

func TestFixture(t *testing.T) {
	c := DiscoverFiles(fixtureFS(), []string{"--configFile=/etc/traefik/traefik.yml"})
	if len(c.Errors) != 0 {
		t.Fatalf("errors: %v", c.Errors)
	}
	if want := []string{"/etc/traefik/traefik.yml", "/etc/traefik/dynamic.yml"}; !reflect.DeepEqual(c.Sources, want) {
		t.Errorf("Sources = %v, want %v", c.Sources, want)
	}
	wantEPs := []EntryPoint{
		{Name: "websecure", Port: 39043, Proto: "tcp"},
		{Name: "web", Port: 39080, Proto: "tcp"},
		{Name: "bacularis", Port: 39097, Proto: "tcp"},
	}
	if !reflect.DeepEqual(c.EntryPoints, wantEPs) {
		t.Errorf("EntryPoints = %+v, want %+v", c.EntryPoints, wantEPs)
	}
	if c.LabelsProvider {
		t.Error("LabelsProvider set without a docker provider")
	}

	wantOrder := []string{
		"public-root", "public-idp-forgejo-auth", "public-bacularis",
		"public-dashboard", "public-bacularis-blocked", "idp-host", "public-git", "public-swagger",
		"public-notes", "public-idp", "http-to-https",
	}
	if got := routeNames(c); !reflect.DeepEqual(got, wantOrder) {
		t.Errorf("route order = %v, want %v", got, wantOrder)
	}

	cases := []Route{
		{
			Name: "http-to-https", Provider: "file", Kind: "http",
			EntryPoints: []string{"web"}, Rule: "PathPrefix(`/`)",
			Paths: []PathMatch{{Value: "/", Prefix: true}}, Priority: 1,
			Service: "noop@internal", Internal: "noop",
			Middlewares: []string{"to-https"}, Redirect: "https :39043",
		},
		{
			Name: "public-root", Provider: "file", Kind: "http",
			EntryPoints: []string{"web", "websecure"},
			Rule:        "(Host(`127.0.0.1`) || Host(`localhost`)) && Path(`/`)",
			Hosts:       []string{"127.0.0.1", "localhost"}, Paths: []PathMatch{{Value: "/"}},
			Priority: 100, TLS: true, Service: "noop@internal", Internal: "noop",
			Middlewares: []string{"root-to-idp"}, Redirect: "${1}/idp/if/user/",
		},
		{
			Name: "public-idp-forgejo-auth", Provider: "file", Kind: "http",
			EntryPoints: []string{"websecure"},
			Rule:        "(Host(`localhost`)) && Path(`/idp/application/o/authorize/`) && Query(`client_id`, `forgejo`)",
			Hosts:       []string{"localhost"}, Paths: []PathMatch{{Value: "/idp/application/o/authorize/"}},
			Priority: 90, TLS: true, Service: "idp", Backends: []string{"http://127.0.0.1:9000"},
		},
		{
			Name: "public-idp", Provider: "file", Kind: "http",
			EntryPoints: []string{"websecure"}, Rule: "PathPrefix(`/idp`)",
			Paths: []PathMatch{{Value: "/idp", Prefix: true}}, Priority: len("PathPrefix(`/idp`)"),
			TLS: true, Service: "idp", Backends: []string{"http://127.0.0.1:9000"},
			Middlewares: []string{"errors"},
		},
		{
			Name: "public-swagger", Provider: "file", Kind: "http",
			EntryPoints: []string{"websecure"}, Rule: "PathPrefix(`/swagger`)",
			Paths: []PathMatch{{Value: "/swagger", Prefix: true}}, Priority: len("PathPrefix(`/swagger`)"),
			TLS: true, Service: "app", Backends: []string{"http://127.0.0.1:8000"},
			Middlewares: []string{"signin", "auth-swagger"}, Auth: true,
		},
		{
			Name: "public-dashboard", Provider: "file", Kind: "http",
			EntryPoints: []string{"websecure"}, Rule: "(PathPrefix(`/dashboard`) || PathPrefix(`/api`))",
			Paths:    []PathMatch{{Value: "/dashboard", Prefix: true}, {Value: "/api", Prefix: true}},
			Priority: len("(PathPrefix(`/dashboard`) || PathPrefix(`/api`))"),
			TLS:      true, Service: "api@internal", Internal: "dashboard",
		},
		{
			Name: "public-bacularis", Provider: "file", Kind: "http",
			EntryPoints: []string{"bacularis"},
			Rule:        "PathPrefix(`/`) && !PathPrefix(`/api`) && !PathPrefix(`/panel`)",
			Paths:       []PathMatch{{Value: "/", Prefix: true}},
			Priority:    len("PathPrefix(`/`) && !PathPrefix(`/api`) && !PathPrefix(`/panel`)"),
			Service:     "bacularis", Backends: []string{"http://127.0.0.1:9097"},
		},
		{
			Name: "public-bacularis-blocked", Provider: "file", Kind: "http",
			EntryPoints: []string{"bacularis"},
			Rule:        "PathPrefix(`/api`) || PathPrefix(`/panel`)",
			Paths:       []PathMatch{{Value: "/api", Prefix: true}, {Value: "/panel", Prefix: true}},
			Priority:    len("PathPrefix(`/api`) || PathPrefix(`/panel`)"),
			Service:     "noop@internal", Internal: "noop",
			Middlewares: []string{"deny-all"}, IPAllow: []string{"255.255.255.255/32"},
		},
		{
			Name: "idp-host", Provider: "file", Kind: "http",
			Rule: "Host(`idp.example.local`)", Hosts: []string{"idp.example.local"},
			Priority: len("Host(`idp.example.local`)"), TLS: true,
			Service: "idp", Backends: []string{"http://127.0.0.1:9000"},
		},
	}
	for _, want := range cases {
		got := findRoute(t, c, want.Name)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("route %s:\n got  %+v\n want %+v", want.Name, got, want)
		}
	}
}

func TestDefaultLocationsAndTraefikArg(t *testing.T) {
	fsys := fstest.MapFS{
		"traefik.yaml": {Data: []byte("entryPoints:\n  web:\n    address: \":80\"\n")},
	}
	c := DiscoverFiles(fsys, []string{"traefik"})
	if len(c.Errors) != 0 || !reflect.DeepEqual(c.Sources, []string{"/traefik.yaml"}) {
		t.Fatalf("got %+v", c)
	}
	if len(c.EntryPoints) != 1 || c.EntryPoints[0].Port != 80 {
		t.Errorf("EntryPoints = %+v", c.EntryPoints)
	}

	// /etc/traefik/traefik.yml wins over /traefik.yml.
	fsys["etc/traefik/traefik.yml"] = &fstest.MapFile{Data: []byte("entryPoints:\n  web:\n    address: \":8080\"\n")}
	c = DiscoverFiles(fsys, nil)
	if !reflect.DeepEqual(c.Sources, []string{"/etc/traefik/traefik.yml"}) || c.EntryPoints[0].Port != 8080 {
		t.Errorf("got %+v", c)
	}
}

func TestCLIFlagsOnly(t *testing.T) {
	args := []string{
		"traefik",
		"--entryPoints.web.address=:80",
		"--entrypoints.web.http.redirections.entrypoint.to=websecure",
		"--entrypoints.web.http.redirections.entrypoint.scheme=https",
		"--entrypoints.websecure.address=[::]:443",
		"--entrypoints.websecure.http.tls=true",
		"--entrypoints.dns.address=0.0.0.0:53/udp",
		"--entrypoints.alt.address=:8080",
		"--entrypoints.alt.http.redirections.entrypoint.to=:8443",
		"--PROVIDERS.DOCKER",
		"--providers.docker.exposedByDefault=false",
		"--providers.file.directory", "/dyn",
		"--api.insecure",
	}
	fsys := fstest.MapFS{
		"dyn/a.yml": {Data: []byte("http:\n  routers:\n    r:\n      rule: Host(`a.test`)\n      service: s\n")},
	}
	c := DiscoverFiles(fsys, args)
	if len(c.Errors) != 0 {
		t.Fatalf("errors: %v", c.Errors)
	}
	want := []EntryPoint{
		{Name: "dns", Port: 53, Proto: "udp"},
		{Name: "web", Port: 80, Proto: "tcp", Redirect: "https :443"},
		{Name: "websecure", Port: 443, Proto: "tcp", TLS: true},
		{Name: "alt", Port: 8080, Proto: "tcp", Redirect: "https :8443"},
	}
	if !reflect.DeepEqual(c.EntryPoints, want) {
		t.Errorf("EntryPoints = %+v\nwant %+v", c.EntryPoints, want)
	}
	if !c.LabelsProvider || c.lp == nil || !c.lp.NotExposedByDefault {
		t.Errorf("labels provider: %v %+v", c.LabelsProvider, c.lp)
	}
	if !reflect.DeepEqual(c.Sources, []string{"/dyn/a.yml"}) || len(c.Routes) != 1 {
		t.Errorf("got %+v", c)
	}
	// The router has no entrypoints, so it uses all; not all have TLS.
	if r := c.Routes[0]; r.EntryPoints != nil || r.TLS {
		t.Errorf("route = %+v", r)
	}
}

func TestCLIOverridesFile(t *testing.T) {
	fsys := fstest.MapFS{
		"etc/traefik/traefik.yml": {Data: []byte("entryPoints:\n  web:\n    address: \":80\"\nproviders:\n  docker: {}\n")},
	}
	c := DiscoverFiles(fsys, []string{"--entrypoints.web.address=:8000", "--providers.docker=false"})
	if len(c.EntryPoints) != 1 || c.EntryPoints[0].Port != 8000 {
		t.Errorf("EntryPoints = %+v", c.EntryPoints)
	}
	if c.LabelsProvider {
		t.Error("--providers.docker=false should win")
	}
}

func TestConfigFileForms(t *testing.T) {
	fsys := fstest.MapFS{
		"config/t.yml": {Data: []byte("entryPoints:\n  web:\n    address: \":81\"\n")},
	}
	for _, args := range [][]string{
		{"--configFile", "config/t.yml"},
		{"--configfile=config/t.yml"},
		{"traefik", "--CONFIGFILE", "/config/../config/t.yml"},
	} {
		c := DiscoverFiles(fsys, args)
		if len(c.Errors) != 0 || !reflect.DeepEqual(c.Sources, []string{"/config/t.yml"}) ||
			len(c.EntryPoints) != 1 || c.EntryPoints[0].Port != 81 {
			t.Errorf("%v: got %+v", args, c)
		}
	}
	c := DiscoverFiles(fsys, []string{"--configFile=/missing.yml"})
	if !reflect.DeepEqual(c.Errors, []string{"/missing.yml: config file not found"}) {
		t.Errorf("missing explicit config: %v", c.Errors)
	}
}

func TestDirectoryProvider(t *testing.T) {
	fsys := fstest.MapFS{
		"etc/traefik/traefik.yml": {Data: []byte("providers:\n  file:\n    directory: /etc/traefik/dynamic\n")},
		"etc/traefik/dynamic/10-a.yml": {Data: []byte(`
http:
  routers:
    a:
      rule: PathPrefix(` + "`/a`" + `)
      service: svc
    shared:
      rule: PathPrefix(` + "`/old`" + `)
      service: svc
  services:
    svc:
      loadBalancer:
        servers:
          - url: http://127.0.0.1:1
`)},
		"etc/traefik/dynamic/20-b.yaml": {Data: []byte(`
http:
  routers:
    shared:
      rule: PathPrefix(` + "`/new`" + `)
      service: svc@file
tcp:
  routers:
    db:
      rule: HostSNI(` + "`*`" + `)
      entryPoints: [pg]
      service: db
  services:
    db:
      loadBalancer:
        servers:
          - address: 127.0.0.1:5432
`)},
		"etc/traefik/dynamic/README.md":   {Data: []byte("{{ not yaml")},
		"etc/traefik/dynamic/sub/x.yml":   {Data: []byte("http: {}")},
		"etc/traefik/dynamic/old.yml.bak": {Data: []byte("x")},
	}
	c := DiscoverFiles(fsys, nil)
	if len(c.Errors) != 0 {
		t.Fatalf("errors: %v", c.Errors)
	}
	wantSrc := []string{"/etc/traefik/traefik.yml", "/etc/traefik/dynamic/10-a.yml", "/etc/traefik/dynamic/20-b.yaml"}
	if !reflect.DeepEqual(c.Sources, wantSrc) {
		t.Errorf("Sources = %v", c.Sources)
	}
	if got := routeNames(c); !reflect.DeepEqual(got, []string{"shared", "a", "db"}) {
		t.Errorf("routes = %v", got)
	}
	shared := findRoute(t, c, "shared")
	if shared.Rule != "PathPrefix(`/new`)" || shared.Service != "svc" || !reflect.DeepEqual(shared.Backends, []string{"http://127.0.0.1:1"}) {
		t.Errorf("shared = %+v", shared)
	}
	db := findRoute(t, c, "db")
	if db.Kind != "tcp" || db.Hosts != nil || !reflect.DeepEqual(db.Backends, []string{"127.0.0.1:5432"}) {
		t.Errorf("db = %+v", db)
	}
}

func TestDirectoryCap(t *testing.T) {
	fsys := fstest.MapFS{}
	for i := 0; i < maxDirFiles+3; i++ {
		fsys["dyn/"+strings.Repeat("a", i+1)+".yml"] = &fstest.MapFile{Data: []byte("http: {}\n")}
	}
	c := DiscoverFiles(fsys, []string{"--providers.file.directory=/dyn"})
	if len(c.Sources) != maxDirFiles || len(c.Errors) != 1 || !strings.Contains(c.Errors[0], "only the first 50") {
		t.Errorf("sources %d, errors %v", len(c.Sources), c.Errors)
	}
}

func TestWeightedAndMirroring(t *testing.T) {
	fsys := fstest.MapFS{
		"d.yml": {Data: []byte(`
http:
  routers:
    w:
      rule: Host(` + "`w`" + `)
      service: split
    m:
      rule: Host(` + "`m`" + `)
      service: mirror@file
  services:
    split:
      weighted:
        services:
          - name: one
            weight: 3
          - name: two@file
            weight: 1
    mirror:
      mirroring:
        service: one
        mirrors:
          - name: two
            percent: 10
    one:
      loadBalancer:
        servers:
          - url: http://127.0.0.1:1
    two:
      loadBalancer:
        servers:
          - url: http://127.0.0.1:2
          - url: http://127.0.0.1:1
`)},
	}
	c := DiscoverFiles(fsys, []string{"--providers.file.filename=d.yml"})
	want := []string{"http://127.0.0.1:1", "http://127.0.0.1:2"}
	for _, n := range []string{"w", "m"} {
		if r := findRoute(t, c, n); !reflect.DeepEqual(r.Backends, want) {
			t.Errorf("%s backends = %v", n, r.Backends)
		}
	}
	if r := findRoute(t, c, "m"); r.Service != "mirror" {
		t.Errorf("service = %q", r.Service)
	}
}

func TestMiddlewareChains(t *testing.T) {
	fsys := fstest.MapFS{
		"d.yml": {Data: []byte(`
http:
  middlewares:
    secure:
      chain:
        middlewares: [inner@file, to-https]
    inner:
      chain:
        middlewares: [basic, secure]
    basic:
      basicAuth:
        users: ["u:x"]
    to-https:
      redirectScheme:
        scheme: https
    loop:
      chain:
        middlewares: [loop]
  routers:
    r:
      rule: Host(` + "`r`" + `)
      middlewares: [secure@file, unknown, loop]
      service: s
`)},
	}
	c := DiscoverFiles(fsys, []string{"--providers.file.filename=/d.yml"})
	r := findRoute(t, c, "r")
	if !r.Auth || r.Redirect != "https" || !reflect.DeepEqual(r.Middlewares, []string{"secure", "unknown", "loop"}) {
		t.Errorf("route = %+v", r)
	}
}

func TestIPAllowFile(t *testing.T) {
	fsys := fstest.MapFS{
		"d.yml": {Data: []byte(`
http:
  middlewares:
    lan:
      ipAllowList:
        sourceRange: ["10.0.0.0/8", "192.168.0.0/16", "10.0.0.0/8"]
    old-lan:
      IPWhiteList:
        SourceRange:
          - 192.168.0.0/16
          - 172.16.0.0/12
    guarded:
      chain:
        middlewares: [lan@file, inner]
    inner:
      chain:
        middlewares: [old-lan, sso]
    sso:
      forwardAuth:
        address: http://127.0.0.1:9000/auth
    deny-all:
      ipAllowList:
        sourceRange: ["255.255.255.255/32"]
  routers:
    chained:
      rule: Host(` + "`c`" + `)
      service: s
      middlewares: [guarded]
    direct:
      rule: Host(` + "`d`" + `)
      service: s
      middlewares: [deny-all@file, lan]
    open:
      rule: Host(` + "`o`" + `)
      service: s
      middlewares: [sso]
`)},
	}
	c := DiscoverFiles(fsys, []string{"--providers.file.filename=/d.yml"})
	if len(c.Errors) != 0 {
		t.Fatalf("errors: %v", c.Errors)
	}
	if r := findRoute(t, c, "chained"); !r.Auth ||
		!reflect.DeepEqual(r.IPAllow, []string{"10.0.0.0/8", "192.168.0.0/16", "172.16.0.0/12"}) {
		t.Errorf("chained = %+v", r)
	}
	if r := findRoute(t, c, "direct"); !reflect.DeepEqual(r.IPAllow, []string{"255.255.255.255/32", "10.0.0.0/8", "192.168.0.0/16"}) {
		t.Errorf("direct = %+v", r)
	}
	if r := findRoute(t, c, "open"); r.IPAllow != nil {
		t.Errorf("open = %+v", r)
	}
}

func TestEntrypointTLSMakesRouteTLS(t *testing.T) {
	fsys := fstest.MapFS{
		"etc/traefik/traefik.yml": {Data: []byte(`
entryPoints:
  web:
    address: ":80"
    http:
      redirections:
        entryPoint:
          to: websecure
  websecure:
    address: ":443"
    http:
      tls:
        certResolver: le
  plain:
    address: ":8080"
    http:
      tls: false
providers:
  file:
    filename: /etc/traefik/d.yml
`)},
		"etc/traefik/d.yml": {Data: []byte(`
http:
  routers:
    a:
      rule: Host(` + "`a`" + `)
      entryPoints: [websecure]
      service: s
    b:
      rule: Host(` + "`b`" + `)
      entryPoints: [websecure, plain]
      service: s
`)},
	}
	c := DiscoverFiles(fsys, nil)
	want := []EntryPoint{
		{Name: "web", Port: 80, Proto: "tcp", Redirect: "https :443"},
		{Name: "websecure", Port: 443, Proto: "tcp", TLS: true},
		{Name: "plain", Port: 8080, Proto: "tcp"},
	}
	if !reflect.DeepEqual(c.EntryPoints, want) {
		t.Errorf("EntryPoints = %+v", c.EntryPoints)
	}
	if !findRoute(t, c, "a").TLS || findRoute(t, c, "b").TLS {
		t.Errorf("routes = %+v", c.Routes)
	}
}

func TestCaseInsensitiveYAMLKeys(t *testing.T) {
	fsys := fstest.MapFS{
		"etc/traefik/traefik.yml": {Data: []byte(`
EntryPoints:
  Web:
    ADDRESS: ":80"
Providers:
  File:
    FileName: /d.yml
  Docker:
    ExposedByDefault: false
`)},
		"d.yml": {Data: []byte(`
HTTP:
  Routers:
    r:
      Rule: Host(` + "`x`" + `)
      EntryPoints: Web
      Service: s
  Services:
    s:
      LoadBalancer:
        Servers:
          - URL: http://127.0.0.1:1
`)},
	}
	c := DiscoverFiles(fsys, nil)
	if len(c.Errors) != 0 || len(c.EntryPoints) != 1 || c.EntryPoints[0].Name != "Web" {
		t.Fatalf("got %+v", c)
	}
	if !c.LabelsProvider || !c.lp.NotExposedByDefault {
		t.Errorf("docker provider not detected: %+v", c)
	}
	r := findRoute(t, c, "r")
	if !reflect.DeepEqual(r.EntryPoints, []string{"Web"}) || !reflect.DeepEqual(r.Backends, []string{"http://127.0.0.1:1"}) {
		t.Errorf("route = %+v", r)
	}
}

func TestTOML(t *testing.T) {
	fsys := fstest.MapFS{"etc/traefik/traefik.toml": {Data: []byte("[entryPoints]\n")}}
	c := DiscoverFiles(fsys, nil)
	if !reflect.DeepEqual(c.Errors, []string{"/etc/traefik/traefik.toml: TOML config is not supported"}) {
		t.Errorf("default TOML: %v", c.Errors)
	}
	c = DiscoverFiles(fsys, []string{"--configFile=/etc/traefik/traefik.toml"})
	if !reflect.DeepEqual(c.Errors, []string{"/etc/traefik/traefik.toml: TOML config is not supported"}) {
		t.Errorf("explicit TOML: %v", c.Errors)
	}
	// A YAML config means the TOML file is not looked at.
	fsys["etc/traefik/traefik.yml"] = &fstest.MapFile{Data: []byte("api: {}\n")}
	if c = DiscoverFiles(fsys, nil); len(c.Errors) != 0 {
		t.Errorf("errors with YAML present: %v", c.Errors)
	}
}

func TestTemplateAndParseErrors(t *testing.T) {
	fsys := fstest.MapFS{
		"etc/traefik/traefik.yml": {Data: []byte("providers:\n  file:\n    directory: /dyn\n")},
		"dyn/a.yml":               {Data: []byte("http:\n  routers:\n    {{ range $i := until 3 }}r{{$i}}: {}{{ end }}\n")},
		"dyn/b.yml":               {Data: []byte("http:\n  routers: [unclosed\n")},
		"dyn/c.yml":               {Data: []byte("http:\n  routers:\n    ok:\n      rule: Host(`ok`)\n")},
	}
	c := DiscoverFiles(fsys, nil)
	if len(c.Errors) != 2 || c.Errors[0] != "/dyn/a.yml: Go template, not evaluated" ||
		!strings.HasPrefix(c.Errors[1], "/dyn/b.yml: ") {
		t.Errorf("errors = %v", c.Errors)
	}
	if !reflect.DeepEqual(c.Sources, []string{"/etc/traefik/traefik.yml", "/dyn/c.yml"}) || len(c.Routes) != 1 {
		t.Errorf("got %+v", c)
	}
}

func TestStaticParseError(t *testing.T) {
	fsys := fstest.MapFS{"etc/traefik/traefik.yml": {Data: []byte("entryPoints: [\n")}}
	c := DiscoverFiles(fsys, []string{"--entrypoints.web.address=:80"})
	if len(c.Errors) != 1 || !strings.HasPrefix(c.Errors[0], "/etc/traefik/traefik.yml: ") {
		t.Errorf("errors = %v", c.Errors)
	}
	if len(c.EntryPoints) != 1 {
		t.Errorf("CLI flags should still apply: %+v", c.EntryPoints)
	}
}

func TestMissingConfig(t *testing.T) {
	c := DiscoverFiles(fstest.MapFS{}, nil)
	if !reflect.DeepEqual(c, Config{}) {
		t.Errorf("got %+v", c)
	}
	c = DiscoverFiles(fstest.MapFS{"etc/hostname": {Data: []byte("x")}}, []string{"traefik"})
	if !reflect.DeepEqual(c, Config{}) {
		t.Errorf("got %+v", c)
	}
}

func TestMissingDynamic(t *testing.T) {
	c := DiscoverFiles(fstest.MapFS{}, []string{"--providers.file.filename=/nope.yml", "--providers.file.directory=/nodir"})
	if len(c.Errors) != 2 || !strings.HasPrefix(c.Errors[0], "/nope.yml: ") || !strings.HasPrefix(c.Errors[1], "/nodir: ") {
		t.Errorf("errors = %v", c.Errors)
	}
}

func TestOversizedFile(t *testing.T) {
	big := "# " + strings.Repeat("x", maxFileSize) + "\n"
	fsys := fstest.MapFS{
		"etc/traefik/traefik.yml": {Data: []byte("providers:\n  file:\n    filename: /big.yml\n")},
		"big.yml":                 {Data: []byte(big)},
	}
	c := DiscoverFiles(fsys, nil)
	if !reflect.DeepEqual(c.Errors, []string{"/big.yml: larger than 1 MiB, not read"}) {
		t.Errorf("errors = %v", c.Errors)
	}
	if !reflect.DeepEqual(c.Sources, []string{"/etc/traefik/traefik.yml"}) {
		t.Errorf("Sources = %v", c.Sources)
	}
	// Exactly the cap is fine.
	fsys["big.yml"] = &fstest.MapFile{Data: []byte(big[:maxFileSize])}
	if c = DiscoverFiles(fsys, nil); len(c.Errors) != 0 {
		t.Errorf("errors at the cap: %v", c.Errors)
	}
}

func TestDetect(t *testing.T) {
	cases := []struct {
		image  string
		labels map[string]string
		want   bool
	}{
		{"docker.io/library/traefik:v3.3", nil, true},
		{"traefik", nil, true},
		{"localhost/traefik@sha256:0123456789abcdef", nil, true},
		{"TRAEFIK:latest", nil, true},
		{"ghcr.io/x/not-traefik", nil, false},
		{"docker.io/library/nginx:1", nil, false},
		{"localhost/proxy:1", map[string]string{"org.opencontainers.image.title": "Traefik"}, true},
		{"localhost/proxy:1", map[string]string{"org.opencontainers.image.title": "nginx"}, false},
	}
	for _, tc := range cases {
		if got := Detect(tc.image, tc.labels); got != tc.want {
			t.Errorf("Detect(%q, %v) = %v, want %v", tc.image, tc.labels, got, tc.want)
		}
	}
}

func TestJSONRoundTrip(t *testing.T) {
	fsys := fixtureFS()
	fsys["etc/traefik/traefik.yml"] = &fstest.MapFile{Data: []byte(fixtureStatic + "  docker:\n    exposedByDefault: false\n")}
	c := DiscoverFiles(fsys, nil)
	c.Container = "proxy"
	c.Errors = []string{"some error"}
	data, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	var back Config
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back, c) {
		t.Errorf("round trip differs:\n got  %+v\n want %+v", back, c)
	}
	if back.lp == nil || !back.lp.NotExposedByDefault || !back.lp.Middlewares["auth-swagger"].Auth {
		t.Errorf("labels context lost: %+v", back.lp)
	}
	// The exported fields keep their names.
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"container", "sources", "entryPoints", "routes", "errors", "labelsProvider", "labelsContext"} {
		if _, ok := raw[k]; !ok {
			t.Errorf("JSON key %q missing in %s", k, data)
		}
	}
	// Pointers encode the same way.
	if data2, _ := json.Marshal(&c); string(data2) != string(data) {
		t.Error("*Config encodes differently")
	}
	// An empty Config stays empty.
	if data, _ := json.Marshal(Config{}); string(data) != "{}" {
		t.Errorf("empty Config = %s", data)
	}
}
