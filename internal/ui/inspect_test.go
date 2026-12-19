// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 UncleJS

package ui

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/UncleJS/podmanTUI/internal/podman"
)

type fakeInspector struct {
	data  map[string]podman.Inspect
	calls [][]string
}

func (f *fakeInspector) Inspect(_ context.Context, ids []string) (map[string]podman.Inspect, error) {
	f.calls = append(f.calls, ids)
	out := map[string]podman.Inspect{}
	for _, id := range ids {
		if in, ok := f.data[id]; ok {
			out[id] = in
		}
	}
	return out, nil
}

func inspectModel(t *testing.T) (*Model, *fakeActions, *fakeInspector) {
	t.Helper()
	m, src, act, _ := newTestModel(t)
	src.snap.Pods[0].InfraID = "infra111"
	src.snap.Pods[0].Containers[1].Health = "unhealthy" // demo-web
	in := &fakeInspector{data: map[string]podman.Inspect{
		"web11111": {
			ID: "web11111", Name: "demo-web", Status: "running", NetworkMode: "container:infra111",
			StartedAt: time.Date(2026, 11, 8, 14, 5, 9, 0, time.UTC),
			Mounts: []podman.Mount{
				{Type: "volume", Name: "demo-data", Source: "/home/u/.local/share/containers/storage/volumes/demo-data/_data", Destination: "/usr/share/nginx/html", RW: true},
				{Type: "tmpfs", Source: "tmpfs", Destination: "/tmp", RW: true, Options: []string{"size=16m"}},
				{Type: "bind", Source: "/etc/demo.conf", Destination: "/etc/nginx/conf.d/demo.conf", External: true},
			},
			Health:    &podman.Health{Status: "unhealthy", FailingStreak: 2, Log: []podman.HealthLog{{ExitCode: 1, Output: "connection refused"}}},
			HealthCmd: "wget -q -O /dev/null http://127.0.0.1/",
		},
		"tcp11111": {ID: "tcp11111", Name: "demo-tcp", Status: "exited", ExitCode: 137, OOMKilled: true, NetworkMode: "container:infra111"},
		"infra111": {ID: "infra111", Name: "demo-infra", Status: "running", NetworkMode: "bridge",
			Networks: []podman.NetAttach{{Name: "podman", IP: "10.88.0.5", PrefixLen: 16, Gateway: "10.88.0.1"}}},
		"redis111": {ID: "redis111", Name: "redis", Status: "running", NetworkMode: "pasta",
			Networks: []podman.NetAttach{{Name: "pasta"}}},
	}}
	m.cfg.Inspector = in
	run(m, m.fetch())
	return m, act, in
}

func selectRow(t *testing.T, m *Model, name string) {
	t.Helper()
	for i, r := range m.rows {
		if r.Name == name {
			m.cursor = i
			return
		}
	}
	t.Fatalf("no row %q", name)
}

func TestInfoInspectMember(t *testing.T) {
	m, _, in := inspectModel(t)
	selectRow(t, m, "demo-web")
	press(m, "i")
	if len(in.calls) == 0 || strings.Join(in.calls[0], ",") != "web11111,infra111" {
		t.Fatalf("inspect ids %v", in.calls)
	}
	v := ansi.Strip(strings.Join(func() []string {
		var s []string
		for _, l := range m.infoLines {
			s = append(s, l.text)
		}
		return s
	}(), "\n"))
	for _, want := range []string{
		"demo-data", "→ /usr/share/nginx/html", extMark + " outside podman storage", "tmpfs", "size=16m", "/etc/demo.conf", " ro ",
		"unhealthy", "failing streak 2", "connection refused", "wget -q",
		"shared with pod demo", "10.88.0.5/16", "gw 10.88.0.1",
	} {
		if !strings.Contains(v, want) {
			t.Errorf("info view lacks %q:\n%s", want, v)
		}
	}
}

func TestInfoInspectPodAndPasta(t *testing.T) {
	m, _, _ := inspectModel(t)
	selectRow(t, m, "demo")
	press(m, "i")
	v := ansi.Strip(m.View().Content)
	for _, want := range []string{"RESTARTS", "demo-tcp", "137 OOM", "infra container demo-infra"} {
		if !strings.Contains(v, want) {
			t.Errorf("pod info lacks %q:\n%s", want, v)
		}
	}
	press(m, "esc")
	selectRow(t, m, "redis")
	press(m, "i")
	var s []string
	for _, l := range m.infoLines {
		s = append(s, ansi.Strip(l.text))
	}
	if v := strings.Join(s, "\n"); !strings.Contains(v, "pasta (user-mode networking") || !strings.Contains(v, "no mounts") {
		t.Fatalf("redis info:\n%s", v)
	}
}

func TestHealthKey(t *testing.T) {
	m, act, _ := inspectModel(t)
	selectRow(t, m, "redis")
	press(m, "H")
	if len(act.health) != 0 || !strings.Contains(m.status, "no health check") {
		t.Fatalf("redis has no check: health=%v status=%q", act.health, m.status)
	}
	selectRow(t, m, "demo")
	press(m, "H")
	if strings.Join(act.health, ",") != "web11111" || !strings.Contains(m.status, "demo-web healthy") {
		t.Fatalf("pod health: %v status=%q", act.health, m.status)
	}
}

func TestLogWindowKey(t *testing.T) {
	m, act, _ := inspectModel(t)
	selectRow(t, m, "redis")
	press(m, "l", "t", "t")
	if len(act.logOpts) != 3 || act.logOpts[0].Tail != 200 || act.logOpts[1].Since != "10m" || act.logOpts[2].Since != "1h" {
		t.Fatalf("log options %+v", act.logOpts)
	}
	if v := ansi.Strip(m.View().Content); !strings.Contains(v, "logs · container redis · since 1h") {
		t.Fatalf("logs title:\n%s", v)
	}
}

func TestEventsView(t *testing.T) {
	m, act, _ := inspectModel(t)
	selectRow(t, m, "redis")
	press(m, "e")
	if len(act.evOpts) != 1 || act.evOpts[0].Since != "30m" || act.evOpts[0].Target == nil || act.evOpts[0].Target.ID != "redis111" {
		t.Fatalf("event options %+v", act.evOpts)
	}
	v := ansi.Strip(m.View().Content)
	if !strings.Contains(v, "died") || strings.Contains(v, "health_status") || !strings.Contains(v, "2 of 3 events") {
		t.Fatalf("default filter:\n%s", v)
	}
	press(m, "f", "f") // lifecycle, then health checks
	v = ansi.Strip(m.View().Content)
	if !strings.Contains(v, "health_status") || strings.Contains(v, " died ") || !strings.Contains(v, "1 of 3 events") {
		t.Fatalf("health filter:\n%s", v)
	}
	press(m, "t")
	if len(act.evOpts) != 2 || act.evOpts[1].Since != "1h" {
		t.Fatalf("since cycle %+v", act.evOpts)
	}
	press(m, "q", "E")
	if n := len(act.evOpts); act.evOpts[n-1].Target != nil {
		t.Fatal("E should stream all events")
	}
}

func TestJSONPagerAndBackToInfo(t *testing.T) {
	m, _, _ := inspectModel(t)
	selectRow(t, m, "redis")
	press(m, "i", "J")
	if m.mode != modeLogs || m.pager != pagerJSON {
		t.Fatal("J should open the JSON pager")
	}
	if v := ansi.Strip(m.View().Content); !strings.Contains(v, `"Id": "abc"`) || !strings.Contains(v, "inspect · container redis") {
		t.Fatalf("json view:\n%s", v)
	}
	press(m, "y")
	if !strings.Contains(m.status, "copied 5 lines") {
		t.Fatalf("copy status %q", m.status)
	}
	press(m, "esc")
	if m.mode != modeInfo {
		t.Fatalf("esc should return to the info view, mode %v", m.mode)
	}
}

func TestHealthMarkInList(t *testing.T) {
	m, _, _ := inspectModel(t)
	v := ansi.Strip(m.View().Content)
	if !strings.Contains(v, "✗") {
		t.Fatalf("unhealthy mark missing:\n%s", v)
	}
}

func TestExpandTabs(t *testing.T) {
	for in, want := range map[string]string{
		"\t{":     "    {",
		"ab\tc":   "ab  c",
		"abcd\te": "abcd    e",
		"none":    "none",
	} {
		if got := expandTabs(in, 4); got != want {
			t.Errorf("expandTabs(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPodEventsByNames(t *testing.T) {
	m, act, _ := inspectModel(t)
	selectRow(t, m, "demo")
	press(m, "e")
	opt := act.evOpts[len(act.evOpts)-1]
	got := strings.Join(opt.Names, ",")
	for _, want := range []string{"demo", "demo-web", "demo-tcp", "infra111"} {
		if !strings.Contains(","+got+",", ","+want+",") {
			t.Fatalf("pod event names %q lack %q", got, want)
		}
	}
}

func TestInspectErrorReplacesOldData(t *testing.T) {
	m, _, _ := inspectModel(t)
	selectRow(t, m, "redis")
	press(m, "i")
	if m.insp == nil {
		t.Fatal("no inspect data")
	}
	m.Update(inspectMsg{key: m.infoKey, err: context.DeadlineExceeded})
	var s []string
	for _, l := range m.infoLines {
		s = append(s, ansi.Strip(l.text))
	}
	if v := strings.Join(s, "\n"); !strings.Contains(v, "podman inspect failed") || strings.Contains(v, "no mounts") {
		t.Fatalf("error not shown:\n%s", v)
	}
}

func TestMountHostPaths(t *testing.T) {
	m, _, _ := inspectModel(t)
	selectRow(t, m, "demo-web")
	press(m, "i")
	vol := "/home/u/.local/share/containers/storage/volumes/demo-data/_data"
	var paths []string
	shown := false
	for _, l := range m.infoLines {
		if l.path != "" {
			paths = append(paths, l.path)
		}
		if strings.Contains(ansi.Strip(l.text), "└ host "+vol) {
			shown = true
		}
	}
	if !shown {
		t.Fatal("volume host path not shown")
	}
	if strings.Join(paths, ",") != vol+",/etc/demo.conf" {
		t.Fatalf("selectable mount paths %v", paths)
	}
	for i, l := range m.infoLines {
		if l.path == vol {
			m.infoSetCur(i)
		}
	}
	if m.infoLines[m.infoCur].path != vol {
		t.Fatal("cannot select the volume line")
	}
	press(m, "y")
	if m.status != "copied "+vol+" (OSC 52)" {
		t.Fatalf("status %q", m.status)
	}
}

func TestExternalMarkInList(t *testing.T) {
	m, src, _, _ := newTestModel(t)
	src.snap.Pods[0].Containers[1].External = 2 // demo-web
	run(m, m.fetch())
	marked := map[string]bool{}
	for _, l := range strings.Split(ansi.Strip(m.View().Content), "\n") {
		for _, n := range []string{"demo ", "demo-web", "demo-tcp", "redis"} {
			if strings.Contains(l, n) && strings.Contains(l, extMark) {
				marked[strings.TrimSpace(n)] = true
			}
		}
	}
	if !marked["demo"] || !marked["demo-web"] || marked["demo-tcp"] || marked["redis"] {
		t.Fatalf("bind marks %v:\n%s", marked, ansi.Strip(m.View().Content))
	}
	selectRow(t, m, "demo-web")
	if v := ansi.Strip(m.View().Content); !strings.Contains(v, extMark+" 2 mounts outside podman storage") {
		t.Fatalf("detail lacks bind count:\n%s", v)
	}
}
