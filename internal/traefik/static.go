// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 UncleJS

package traefik

import (
	"errors"
	"io/fs"
	"path"
	"sort"
	"strconv"
	"strings"
)

// defaultConfigPaths are tried in order when no --configFile is given.
var defaultConfigPaths = []string{
	"/etc/traefik/traefik.yml",
	"/etc/traefik/traefik.yaml",
	"/traefik.yml",
	"/traefik.yaml",
}

// defaultTOMLPath is reported as unsupported when no YAML config is found.
const defaultTOMLPath = "/etc/traefik/traefik.toml"

// epDef is an entrypoint as the static config defines it.
type epDef struct {
	name           string
	address        string
	tls            bool
	redirectTo     string
	redirectScheme string
}

// staticCfg is the part of the static configuration podmanTUI uses.
type staticCfg struct {
	eps           []*epDef
	fileFilename  string
	fileDirectory string
	docker        bool
	notExposed    bool // providers.docker.exposedByDefault: false
}

// ep returns the entrypoint name (matched case-insensitively), adding it
// when new.
func (s *staticCfg) ep(name string) *epDef {
	for _, e := range s.eps {
		if strings.EqualFold(e.name, name) {
			return e
		}
	}
	e := &epDef{name: name}
	s.eps = append(s.eps, e)
	return e
}

// cliFlag is one "--name=value" (or "--name value") argument.
type cliFlag struct {
	name  string // without dashes, case as written
	value string
}

// parseFlags extracts the flags from a container command. Non-flag words
// (such as a leading "traefik") are skipped. A flag without "=" takes the
// next word as its value unless that is another flag; a bare flag is "true".
func parseFlags(args []string) []cliFlag {
	var out []cliFlag
	for i := 0; i < len(args); i++ {
		a := strings.TrimSpace(args[i])
		if !strings.HasPrefix(a, "-") {
			continue
		}
		a = strings.TrimLeft(a, "-")
		if a == "" {
			continue
		}
		name, val, ok := strings.Cut(a, "=")
		if !ok {
			val = "true"
			if i+1 < len(args) && !strings.HasPrefix(strings.TrimSpace(args[i+1]), "-") {
				val = args[i+1]
				i++
			}
		}
		out = append(out, cliFlag{name: name, value: val})
	}
	return out
}

// applyYAML merges a decoded static config file.
func (s *staticCfg) applyYAML(m map[string]any) {
	eps := getMap(m, "entrypoints")
	for _, name := range sortedKeys(eps) {
		def, _ := asMap(eps[name])
		e := s.ep(name)
		e.address = asString(getv(def, "address"))
		h := getMap(def, "http")
		if v, ok := get(h, "tls"); on(v, ok) {
			e.tls = true
		}
		if r := getMap(h, "redirections", "entrypoint"); r != nil {
			e.redirectTo = asString(getv(r, "to"))
			e.redirectScheme = asString(getv(r, "scheme"))
		}
	}
	prov := getMap(m, "providers")
	if f := getMap(prov, "file"); f != nil {
		s.fileFilename = asString(getv(f, "filename"))
		s.fileDirectory = asString(getv(f, "directory"))
	}
	if d, ok := get(prov, "docker"); on(d, ok) {
		s.docker = true
		if dm, ok := asMap(d); ok {
			if v, ok := get(dm, "exposedbydefault"); ok {
				s.notExposed = isFalse(v)
			}
		}
	}
}

// applyFlags merges CLI static flags on top of the file config.
func (s *staticCfg) applyFlags(flags []cliFlag) {
	for _, f := range flags {
		low := strings.ToLower(f.name)
		parts := strings.Split(f.name, ".")
		switch {
		case len(parts) >= 3 && strings.EqualFold(parts[0], "entrypoints"):
			e := s.ep(parts[1])
			switch field := strings.ToLower(strings.Join(parts[2:], ".")); {
			case field == "address":
				e.address = f.value
			case field == "http.tls":
				e.tls = flagTrue(f.value)
			case strings.HasPrefix(field, "http.tls."):
				e.tls = true
			case field == "http.redirections.entrypoint.to":
				e.redirectTo = f.value
			case field == "http.redirections.entrypoint.scheme":
				e.redirectScheme = f.value
			}
		case low == "providers.file.filename":
			s.fileFilename = f.value
		case low == "providers.file.directory":
			s.fileDirectory = f.value
		case low == "providers.docker":
			s.docker = flagTrue(f.value)
		case strings.HasPrefix(low, "providers.docker."):
			s.docker = true
			if low == "providers.docker.exposedbydefault" {
				s.notExposed = !flagTrue(f.value)
			}
		}
	}
}

// parseAddress returns the port and protocol of an entrypoint address
// (":39043", "0.0.0.0:80", "[::]:443", ":53/udp").
func parseAddress(addr string) (port int, proto string) {
	addr = strings.TrimSpace(addr)
	proto = "tcp"
	if a, p, ok := strings.Cut(addr, "/"); ok {
		addr = a
		if strings.EqualFold(p, "udp") {
			proto = "udp"
		}
	}
	if i := strings.LastIndexByte(addr, ':'); i >= 0 {
		addr = addr[i+1:]
	}
	port, _ = strconv.Atoi(addr)
	return port, proto
}

// entryPoints converts the definitions (those with an address) to
// EntryPoints sorted by port and name.
func (s *staticCfg) entryPoints() []EntryPoint {
	var out []EntryPoint
	ports := map[string]int{}
	for _, e := range s.eps {
		if strings.TrimSpace(e.address) == "" {
			continue
		}
		port, proto := parseAddress(e.address)
		ports[strings.ToLower(e.name)] = port
		out = append(out, EntryPoint{Name: e.name, Port: port, Proto: proto, TLS: e.tls})
	}
	for i := range out {
		e := s.ep(out[i].Name)
		to := strings.TrimSpace(e.redirectTo)
		if to == "" {
			continue
		}
		scheme := strings.TrimSpace(e.redirectScheme)
		if scheme == "" {
			scheme = "https"
		}
		port, ok := ports[strings.ToLower(to)]
		if !ok && strings.Contains(to, ":") {
			port, _ = parseAddress(to)
			ok = port > 0
		}
		if ok && port > 0 {
			out[i].Redirect = scheme + " :" + strconv.Itoa(port)
		} else {
			out[i].Redirect = scheme + " " + to
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Port != out[j].Port {
			return out[i].Port < out[j].Port
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// isTOML reports a .toml file name.
func isTOML(p string) bool { return strings.EqualFold(path.Ext(p), ".toml") }

// isYAML reports a .yml or .yaml file name.
func isYAML(p string) bool {
	ext := strings.ToLower(path.Ext(p))
	return ext == ".yml" || ext == ".yaml"
}

// loadStatic reads the static config file abs into s. found reports that the
// file exists (so the default search stops), even if it could not be used.
// explicit means it was named by --configFile, so a missing file is an
// error.
func (c *Config) loadStatic(fsys fs.FS, abs string, s *staticCfg, explicit bool) (found bool) {
	if isTOML(abs) {
		if explicit || exists(fsys, abs) {
			c.Errors = append(c.Errors, abs+": TOML config is not supported")
			return true
		}
		return false
	}
	data, err := readCapped(fsys, abs)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			if explicit {
				c.Errors = append(c.Errors, abs+": config file not found")
			}
			return false
		}
		c.Errors = append(c.Errors, fileError(abs, err))
		return true
	}
	var m map[string]any
	if err := decodeYAML(data, &m); err != nil {
		c.Errors = append(c.Errors, abs+": "+err.Error())
		return true
	}
	s.applyYAML(m)
	c.Sources = append(c.Sources, abs)
	return true
}

// discoverFiles implements DiscoverFiles.
func discoverFiles(fsys fs.FS, args []string) Config {
	var c Config
	var s staticCfg
	flags := parseFlags(args)
	cfgFile := ""
	for _, f := range flags {
		if strings.EqualFold(f.name, "configfile") && strings.TrimSpace(f.value) != "" {
			cfgFile = absPath(f.value)
		}
	}
	if cfgFile != "" {
		c.loadStatic(fsys, cfgFile, &s, true)
	} else {
		found := false
		for _, p := range defaultConfigPaths {
			if found = c.loadStatic(fsys, p, &s, false); found {
				break
			}
		}
		if !found && exists(fsys, defaultTOMLPath) {
			c.Errors = append(c.Errors, defaultTOMLPath+": TOML config is not supported")
		}
	}
	s.applyFlags(flags)
	c.EntryPoints = s.entryPoints()

	d := newDynCfg()
	if f := strings.TrimSpace(s.fileFilename); f != "" {
		c.loadDynamicFile(fsys, absPath(f), d)
	}
	if dir := strings.TrimSpace(s.fileDirectory); dir != "" {
		c.loadDynamicDir(fsys, absPath(dir), d)
	}
	c.Routes = d.routes(c.EntryPoints)
	sortRoutes(c.Routes)
	c.LabelsProvider = s.docker
	if s.docker {
		c.lp = d.labelCtx(s.notExposed)
	}
	return c
}
