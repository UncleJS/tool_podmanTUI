// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 UncleJS

package podman

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/UncleJS/podmanTUI/internal/traefik"
)

const traefikHelperCmd = "unshare /usr/bin/podmantui " + TraefikHelperArg + " 31002 -- --configFile=/etc/traefik/traefik.yml"

// fakeDiscover reads the --configFile (default etc/traefik/traefik.yml) from
// fsys, records it in Sources and its trimmed content as a route name.
func fakeDiscover(fsys fs.FS, args []string) traefik.Config {
	path := "etc/traefik/traefik.yml"
	for _, a := range args {
		if v, ok := strings.CutPrefix(a, "--configFile=/"); ok {
			path = v
		}
	}
	data, err := fs.ReadFile(fsys, path)
	if err != nil {
		return traefik.Config{Errors: []string{err.Error()}}
	}
	return traefik.Config{
		Sources: []string{"/" + path},
		Routes:  []traefik.Route{{Name: strings.TrimSpace(string(data)), Provider: "file"}},
	}
}

// writeTree creates files (path -> content) and symlinks (path -> "->target")
// under dir.
func writeTree(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		path := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if target, ok := strings.CutPrefix(content, "->"); ok {
			if err := os.Symlink(target, path); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

type fakeClock struct{ t time.Time }

func (f *fakeClock) now() time.Time           { return f.t }
func (f *fakeClock) advance(d time.Duration)  { f.t = f.t.Add(d) }
func newClock() *fakeClock                    { return &fakeClock{t: time.Date(2026, 11, 11, 10, 0, 0, 0, time.UTC)} }
func routeNames(cfg *traefik.Config) []string { return routeNamesOf(cfg.Routes) }

func routeNamesOf(rs []traefik.Route) []string {
	var out []string
	for _, r := range rs {
		out = append(out, r.Name)
	}
	return out
}

// traefikClient returns a Client over the fixtures with procRoot at a temp
// tree in which web-app (pid 31002, the Traefik container) has a config file.
func traefikClient(t *testing.T) (*Client, *fakeRunner, *fakeClock, *int, *[][]traefik.Labelled) {
	t.Helper()
	root := t.TempDir()
	writeTree(t, root, map[string]string{"31002/root/etc/traefik/traefik.yml": "from-file\n"})
	r := fixtures(t)
	clock := newClock()
	c := NewClient(r)
	c.procRoot = root
	c.cgroupRoot = filepath.Join(root, "cgroup")
	c.now = clock.now
	discovers := 0
	c.discoverFiles = func(fsys fs.FS, args []string) traefik.Config {
		discovers++
		return fakeDiscover(fsys, args)
	}
	var labelled [][]traefik.Labelled
	c.addLabels = func(cfg *traefik.Config, ls []traefik.Labelled) {
		labelled = append(labelled, ls)
		cfg.Routes = append(cfg.Routes, traefik.Route{Name: "from-labels", Provider: "labels"})
	}
	return c, r, clock, &discovers, &labelled
}

func TestSnapshotTraefik(t *testing.T) {
	c, _, clock, discovers, labelled := traefikClient(t)
	c.traefikCache = map[string]traefikEntry{"gone": {pid: 1, at: clock.t}}

	snap, err := c.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	web := snap.Pods[1]
	app, db := web.Containers[0], web.Containers[1]
	if app.Traefik == nil {
		t.Fatal("web-app (traefik image) has no Traefik config")
	}
	if db.Traefik != nil {
		t.Errorf("web-db Traefik = %+v", db.Traefik)
	}
	for _, s := range snap.Standalone {
		if s.Traefik != nil {
			t.Errorf("%s (not traefik) Traefik = %+v", s.Name, s.Traefik)
		}
	}
	cfg := app.Traefik
	if cfg.Container != "web-app" || !reflect.DeepEqual(cfg.Sources, []string{"/etc/traefik/traefik.yml"}) || len(cfg.Errors) != 0 {
		t.Errorf("cfg = %+v", cfg)
	}
	if got := routeNames(cfg); !reflect.DeepEqual(got, []string{"from-file", "from-labels"}) {
		t.Errorf("routes = %q", got)
	}
	if len(*labelled) != 1 {
		t.Fatalf("AddLabels called %d times", len(*labelled))
	}
	// Running non-infra containers only: beta (exited) and gamma (created) are left out.
	want := []traefik.Labelled{
		{Name: "web-app", SamePod: true, Labels: map[string]string{SystemdUnitLabel: "web-app.service"}},
		{Name: "web-db", SamePod: true, Labels: map[string]string{SystemdUnitLabel: "web-db.service"}},
		{Name: "zeta", Labels: map[string]string{"traefik.enable": "true"}},
	}
	if got := (*labelled)[0]; !reflect.DeepEqual(got, want) {
		t.Errorf("labelled = %+v\nwant %+v", got, want)
	}
	if *discovers != 1 {
		t.Errorf("discover ran %d times", *discovers)
	}
	if _, ok := c.traefikCache["gone"]; ok || len(c.traefikCache) != 1 {
		t.Errorf("cache not pruned: %v", c.traefikCache)
	}

	// Within the TTL the cached files config is reused, and AddLabels on the
	// copy does not leak into the cache.
	clock.advance(10 * time.Second)
	snap2, err := c.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if *discovers != 1 {
		t.Errorf("discover ran %d times within TTL", *discovers)
	}
	if got := routeNames(snap2.Pods[1].Containers[0].Traefik); !reflect.DeepEqual(got, []string{"from-file", "from-labels"}) {
		t.Errorf("cached routes = %q", got)
	}
	if got := routeNames(cfg); !reflect.DeepEqual(got, []string{"from-file", "from-labels"}) {
		t.Errorf("first snapshot's routes changed: %q", got)
	}
	if got := routeNamesOf(c.traefikCache["app1"].cfg.Routes); !reflect.DeepEqual(got, []string{"from-file"}) {
		t.Errorf("cached cfg routes = %q", got)
	}

	// After the TTL it is read again.
	clock.advance(6 * time.Second)
	if _, err := c.Snapshot(context.Background()); err != nil {
		t.Fatal(err)
	}
	if *discovers != 2 {
		t.Errorf("discover ran %d times after TTL, want 2", *discovers)
	}

	// A new PID (container restarted) invalidates the entry right away.
	e := c.traefikCache["app1"]
	e.pid = 99
	c.traefikCache["app1"] = e
	if _, err := c.Snapshot(context.Background()); err != nil {
		t.Fatal(err)
	}
	if *discovers != 3 {
		t.Errorf("discover ran %d times after PID change, want 3", *discovers)
	}
}

func TestSnapshotTraefikDisabledWithoutProcRoot(t *testing.T) {
	c := NewClient(fixtures(t))
	c.procRoot = ""
	c.discoverFiles = func(fs.FS, []string) traefik.Config { t.Fatal("discover called"); return traefik.Config{} }
	snap, err := c.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if snap.Pods[1].Containers[0].Traefik != nil {
		t.Error("Traefik set without procRoot")
	}
}

func TestSnapshotTraefikMissingRoot(t *testing.T) {
	c, _, _, discovers, _ := traefikClient(t)
	c.procRoot = t.TempDir() // no 31002/root
	snap, err := c.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	cfg := snap.Pods[1].Containers[0].Traefik
	if cfg == nil || len(cfg.Errors) != 1 || !strings.HasPrefix(cfg.Errors[0], "reading config: ") {
		t.Fatalf("cfg = %+v", cfg)
	}
	if *discovers != 0 {
		t.Errorf("discover ran %d times", *discovers)
	}
}

func TestReadTraefikFilesStaysInRoot(t *testing.T) {
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.yml")
	if err := os.WriteFile(secret, []byte("HOST-SECRET"), 0o644); err != nil {
		t.Fatal(err)
	}
	proc := t.TempDir()
	writeTree(t, proc, map[string]string{
		"1/root/etc/traefik/traefik.yml": "->" + secret,           // absolute symlink to a host file
		"2/root/etc/traefik/traefik.yml": "->../../../secret.yml", // relative escape via ".."
		"2/secret.yml":                   "HOST-SECRET",
		"3/root/etc/traefik/traefik.yml": "->../../conf/t.yml", // stays inside the root
		"3/root/conf/t.yml":              "inside",
	})
	for _, tt := range []struct {
		pid  string
		args []string
		want string // route name, "" for an error
	}{
		{"1", nil, ""},
		{"2", nil, ""},
		{"2", []string{"--configFile=/../secret.yml"}, ""},
		{"3", nil, "inside"},
	} {
		cfg, denied := readTraefikFiles(os.OpenRoot, fakeDiscover, filepath.Join(proc, tt.pid, "root"), tt.args)
		dump, _ := json.Marshal(cfg)
		if bytes.Contains(dump, []byte("HOST-SECRET")) {
			t.Errorf("pid %s %q: read a file outside the root: %s", tt.pid, tt.args, dump)
		}
		if denied {
			t.Errorf("pid %s: denied", tt.pid)
		}
		if tt.want == "" {
			if len(cfg.Errors) == 0 || len(cfg.Routes) != 0 {
				t.Errorf("pid %s %q: want an error, got %s", tt.pid, tt.args, dump)
			}
			continue
		}
		if got := routeNames(&cfg); !reflect.DeepEqual(got, []string{tt.want}) {
			t.Errorf("pid %s: routes = %q (%s)", tt.pid, got, dump)
		}
	}
}

func deniedOpen(dir string) (*os.Root, error) {
	return nil, &fs.PathError{Op: "openat", Path: dir, Err: fs.ErrPermission}
}

func TestSnapshotTraefikUnshareHelper(t *testing.T) {
	c, r, clock, _, _ := traefikClient(t)
	c.openRoot = deniedOpen

	// Without the helper the error is reported.
	snap, err := c.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got := snap.Pods[1].Containers[0].Traefik; got == nil || !reflect.DeepEqual(got.Errors, []string{"reading config: permission denied"}) {
		t.Fatalf("cfg without helper = %+v", got)
	}

	helperRuns := func() int {
		n := 0
		for _, s := range r.seen {
			if strings.HasPrefix(s, "unshare ") {
				if s != traefikHelperCmd {
					t.Errorf("helper command = %q", s)
				}
				n++
			}
		}
		return n
	}
	r.out[traefikHelperCmd] = []byte(`{"sources":["/etc/traefik/traefik.yml"],"routes":[{"name":"via-helper","provider":"file","kind":"http","priority":0}]}`)
	c.WithUnshareHelper("/usr/bin/podmantui")
	c.traefikCache = nil
	for i := range 3 {
		snap, err := c.Snapshot(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		cfg := snap.Pods[1].Containers[0].Traefik
		if cfg == nil || cfg.Container != "web-app" || len(cfg.Errors) != 0 ||
			!reflect.DeepEqual(routeNames(cfg), []string{"via-helper", "from-labels"}) {
			t.Fatalf("refresh %d: cfg = %+v", i, cfg)
		}
		clock.advance(2 * time.Second)
	}
	if n := helperRuns(); n != 1 {
		t.Errorf("helper ran %d times within TTL, want 1", n)
	}

	// A failing helper is cached for the TTL too, and the reason is kept.
	r.out[traefikHelperCmd] = []byte("not json")
	clock.advance(traefikTTL)
	for range 3 {
		snap, err := c.Snapshot(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		cfg := snap.Pods[1].Containers[0].Traefik
		if cfg == nil || len(cfg.Errors) != 2 || cfg.Errors[0] != "reading config: permission denied" ||
			!strings.HasPrefix(cfg.Errors[1], "unshare helper: invalid output") {
			t.Fatalf("cfg after helper failure = %+v", cfg)
		}
		clock.advance(2 * time.Second)
	}
	if n := helperRuns(); n != 2 {
		t.Errorf("helper ran %d times, want 2", n)
	}
	clock.advance(traefikTTL)
	if _, err := c.Snapshot(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := helperRuns(); n != 3 {
		t.Errorf("helper ran %d times after TTL, want 3", n)
	}
}

func TestSnapshotTraefikDeniedInsideRoot(t *testing.T) {
	c, r, _, _, _ := traefikClient(t)
	c.WithUnshareHelper("/usr/bin/podmantui")
	c.discoverFiles = func(fs.FS, []string) traefik.Config {
		return traefik.Config{Errors: []string{"open etc/traefik/traefik.yml: Permission denied"}}
	}
	r.out[traefikHelperCmd] = []byte(`{"routes":[{"name":"via-helper","provider":"file","kind":"http","priority":0}]}`)
	snap, err := c.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got := snap.Pods[1].Containers[0].Traefik; got == nil || !reflect.DeepEqual(routeNames(got), []string{"via-helper", "from-labels"}) {
		t.Errorf("cfg = %+v", got)
	}
}

func TestTraefikHelperMain(t *testing.T) {
	proc := t.TempDir()
	writeTree(t, proc, map[string]string{
		"4242/root/etc/traefik/traefik.yml": "default",
		"4242/root/conf/t.yml":              "custom",
	})
	old := traefikDiscover
	t.Cleanup(func() { traefikDiscover = old })
	traefikDiscover = fakeDiscover

	run := func(args ...string) (int, traefik.Config) {
		t.Helper()
		var buf bytes.Buffer
		code := traefikHelperMain(proc, args, &buf)
		var cfg traefik.Config
		if code == 0 {
			if err := json.Unmarshal(buf.Bytes(), &cfg); err != nil {
				t.Fatalf("%q: bad JSON %q: %v", args, buf.String(), err)
			}
		} else if buf.Len() != 0 {
			t.Errorf("%q: output on failure: %q", args, buf.String())
		}
		return code, cfg
	}
	if code, cfg := run("4242", "--"); code != 0 || !reflect.DeepEqual(routeNames(&cfg), []string{"default"}) {
		t.Errorf("default: %d %+v", code, cfg)
	}
	if code, cfg := run("4242", "--", "--configFile=/conf/t.yml"); code != 0 ||
		!reflect.DeepEqual(cfg.Sources, []string{"/conf/t.yml"}) || !reflect.DeepEqual(routeNames(&cfg), []string{"custom"}) {
		t.Errorf("configFile: %d %+v", code, cfg)
	}
	if code, cfg := run("4242", "--configFile=/conf/t.yml"); code != 0 || !reflect.DeepEqual(routeNames(&cfg), []string{"custom"}) {
		t.Errorf("without --: %d %+v", code, cfg)
	}
	if code, cfg := run("4243", "--"); code != 0 || len(cfg.Errors) != 1 || !strings.HasPrefix(cfg.Errors[0], "reading config: ") {
		t.Errorf("missing pid: %d %+v", code, cfg)
	}
	for _, bad := range [][]string{nil, {"abc"}, {"0", "--"}, {"-1"}} {
		if code, _ := run(bad...); code != 2 {
			t.Errorf("%q: exit %d, want 2", bad, code)
		}
	}

	// The real parser also produces valid JSON.
	traefikDiscover = traefik.DiscoverFiles
	if code, _ := run("4242", "--"); code != 0 {
		t.Errorf("real DiscoverFiles: exit %d", code)
	}
}
