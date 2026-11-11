// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 UncleJS

package ui

import (
	"bytes"
	"context"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/UncleJS/podmanTUI/internal/actions"
	"github.com/UncleJS/podmanTUI/internal/podman"
	"github.com/UncleJS/podmanTUI/internal/probe"
	"github.com/UncleJS/podmanTUI/internal/urls"
)

var t0 = time.Date(2026, 11, 8, 14, 5, 9, 0, time.UTC)

func fixture() podman.Snapshot {
	tcp := func(hp, cp int) podman.Port {
		return podman.Port{HostIP: "0.0.0.0", HostPort: hp, ContainerPort: cp, Protocol: "tcp"}
	}
	return podman.Snapshot{
		Pods: []podman.Pod{
			{
				ID: "pod1aaaaaaaaaaaa", Name: "demo", Status: "Running", Unit: "demo-pod.service", Created: t0,
				Ports: []podman.Port{tcp(18081, 9000), tcp(18080, 80)},
				Containers: []podman.Container{
					{ID: "infra111", Name: "demo-infra", IsInfra: true, State: "running"},
					{ID: "web11111", Name: "demo-web", Image: "docker.io/library/nginx:latest", State: "running", PodID: "pod1aaaaaaaaaaaa", PodName: "demo", Unit: "demo-web.service", Created: t0},
					{ID: "tcp11111", Name: "demo-tcp", Image: "docker.io/library/alpine:3", State: "exited", PodID: "pod1aaaaaaaaaaaa", PodName: "demo", Created: t0},
				},
			},
			{
				ID: "pod2bbbbbbbbbbbb", Name: "old", Status: "Exited", Created: t0,
				Containers: []podman.Container{{ID: "old11111", Name: "old-app", Image: "busybox", State: "exited"}},
			},
		},
		Standalone: []podman.Container{
			{ID: "redis111", Name: "redis", Image: "docker.io/library/redis:7", State: "running", Created: t0,
				Ports: []podman.Port{{HostIP: "127.0.0.1", HostPort: 6379, ContainerPort: 6379, Protocol: "tcp"}, {HostPort: 5353, ContainerPort: 53, Protocol: "udp"}}},
			{ID: "stopped1", Name: "batch", Image: "alpine", State: "exited", Created: t0},
		},
		Taken: t0,
	}
}

func names(rows []Row) []string {
	var out []string
	for _, r := range rows {
		out = append(out, r.Name)
	}
	return out
}

func TestBuildRowsRunningOnly(t *testing.T) {
	rows := BuildRows(fixture(), Filter{})
	got := strings.Join(names(rows), ",")
	if got != "demo,demo-web,demo-tcp,redis" {
		t.Fatalf("rows = %s", got)
	}
	if rows[0].Kind != RowPod || rows[1].Kind != RowMember || rows[3].Kind != RowContainer {
		t.Fatalf("kinds wrong: %+v", rows)
	}
	if rows[1].Last || !rows[2].Last {
		t.Fatal("Last flag wrong")
	}
	if rows[1].Ports != nil || len(rows[1].LinkPorts) != 2 {
		t.Fatal("member rows must not show ports but must link to the pod's ports")
	}
	if rows[0].Members != 2 {
		t.Fatalf("members = %d", rows[0].Members)
	}
}

func TestBuildRowsAllAndQuery(t *testing.T) {
	s := fixture()
	if got := strings.Join(names(BuildRows(s, Filter{All: true})), ","); got != "demo,demo-web,demo-tcp,old,old-app,redis,batch" {
		t.Fatalf("all = %s", got)
	}
	tests := map[string]string{
		"nginx": "demo,demo-web",               // image match keeps the pod as parent
		"DEMO":  "demo,demo-web,demo-tcp",      // pod name match shows all members
		"redis": "redis",                       // standalone
		"old":   "old,old-app",                 // pod (needs All)
		"zzz":   "",
	}
	for q, want := range tests {
		got := strings.Join(names(BuildRows(s, Filter{All: true, Query: q})), ",")
		if got != want {
			t.Errorf("query %q = %q want %q", q, got, want)
		}
	}
}

func TestPodRunning(t *testing.T) {
	for s, want := range map[string]bool{"Running": true, "Degraded": true, "Exited": false, "Created": false, "Paused": true} {
		if PodRunning(s) != want {
			t.Errorf("PodRunning(%s)", s)
		}
	}
}

func TestFindRowStable(t *testing.T) {
	s := fixture()
	rows := BuildRows(s, Filter{})
	key := rows[3].Key() // redis
	// A new pod appears before it: index changes, key keeps the selection.
	s.Pods = append([]podman.Pod{{ID: "pod0", Name: "aaa", Status: "Running"}}, s.Pods...)
	rows2 := BuildRows(s, Filter{})
	i := FindRow(rows2, key, 3)
	if rows2[i].Name != "redis" {
		t.Fatalf("selection moved to %s", rows2[i].Name)
	}
	// Gone: clamp the fallback.
	if i := FindRow(rows2[:2], key, 7); i != 1 {
		t.Fatalf("fallback = %d", i)
	}
	if i := FindRow(nil, key, 0); i != -1 {
		t.Fatalf("empty = %d", i)
	}
}

func TestBuildLinksOrdering(t *testing.T) {
	ports := fixture().Pods[0].Ports
	get := func(addr string) (probe.Result, bool) {
		if addr == "127.0.0.1:18081" {
			return probe.Result{Kind: probe.HTTPS, StatusCode: 200}, true
		}
		return probe.Result{Kind: probe.TCP}, true
	}
	links := BuildLinks(ports, urls.Localhost, urls.Hosts{}, get)
	if len(links) != 2 || links[0].Port.HostPort != 18081 || links[0].URL != "https://localhost:18081/" {
		t.Fatalf("frontend must be first with https: %+v", links)
	}
	if l, ok := DirectLink(links); !ok || l.Port.HostPort != 18081 {
		t.Fatal("single frontend should be opened directly")
	}
	none := BuildLinks(ports, urls.LAN, urls.Hosts{LAN: "192.168.1.5"}, nil)
	if none[0].Port.HostPort != 18080 || !strings.Contains(none[0].URL, "192.168.1.5") {
		t.Fatalf("unprobed links sort by port and use LAN host: %+v", none)
	}
	if _, ok := DirectLink(none); ok {
		t.Fatal("two non-frontend links need the picker")
	}
}

func TestProbeAddrs(t *testing.T) {
	got := strings.Join(ProbeAddrs(fixture()), ",")
	if got != "127.0.0.1:18081,127.0.0.1:18080,127.0.0.1:6379" {
		t.Fatalf("addrs = %s", got)
	}
}

// --- model tests with fakes ---

type fakeSource struct {
	mu   sync.Mutex
	snap podman.Snapshot
}

func (f *fakeSource) Snapshot(context.Context) (podman.Snapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.snap, nil
}

type fakeProber struct{ res map[string]probe.Result }

func (f fakeProber) Get(a string) (probe.Result, bool) { r, ok := f.res[a]; return r, ok }
func (f fakeProber) Probe(_ context.Context, addrs []string) map[string]probe.Result {
	return f.res
}

type fakeActions struct {
	opened []string
	verbs  []string
}

func (f *fakeActions) OpenURL(u string) error { f.opened = append(f.opened, u); return nil }
func (f *fakeActions) Lifecycle(_ context.Context, verb string, t actions.Target) error {
	f.verbs = append(f.verbs, verb+" "+t.ID+" "+t.Unit)
	return nil
}
func (f *fakeActions) StreamLogs(context.Context, string) (<-chan string, error) {
	ch := make(chan string, 2)
	ch <- "2026-11-08 14:05:09 hello from logs"
	close(ch)
	return ch, nil
}
func (f *fakeActions) StreamPodLogs(ctx context.Context, id string) (<-chan string, error) {
	return f.StreamLogs(ctx, id)
}

func newTestModel(t *testing.T) (*Model, *fakeSource, *fakeActions, *bytes.Buffer) {
	t.Helper()
	src := &fakeSource{snap: fixture()}
	act := &fakeActions{}
	out := &bytes.Buffer{}
	m := New(Config{
		Source: src,
		Prober: fakeProber{res: map[string]probe.Result{
			"127.0.0.1:18080": {Kind: probe.HTTP, StatusCode: 200},
			"127.0.0.1:18081": {Kind: probe.TCP},
			"127.0.0.1:6379":  {Kind: probe.TCP},
		}},
		Actions: act, Version: "test", Out: out,
		Hosts: urls.Hosts{LAN: "192.168.1.5", Hostname: "box"},
	})
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	run(m, m.fetch())
	return m, src, act, out
}

// run executes cmd synchronously and feeds its messages back (one level of batch).
func run(m *Model, cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	msg := cmd()
	if b, ok := msg.(tea.BatchMsg); ok {
		for _, c := range b {
			run(m, c)
		}
		return
	}
	if _, ok := msg.(tickMsg); ok {
		return
	}
	// Cursor blink messages re-arm themselves forever (textinput.Focus starts
	// them), so following them would never return.
	if msg != nil && reflect.TypeOf(msg).PkgPath() == "github.com/charmbracelet/bubbles/cursor" {
		return
	}
	if msg != nil {
		_, next := m.Update(msg)
		run(m, next)
	}
}

func press(m *Model, keys ...string) {
	for _, k := range keys {
		var msg tea.KeyMsg
		switch k {
		case "enter":
			msg = tea.KeyMsg{Type: tea.KeyEnter}
		case "esc":
			msg = tea.KeyMsg{Type: tea.KeyEsc}
		case "down":
			msg = tea.KeyMsg{Type: tea.KeyDown}
		case "up":
			msg = tea.KeyMsg{Type: tea.KeyUp}
		default:
			msg = tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
		}
		_, cmd := m.Update(msg)
		run(m, cmd)
	}
}

func TestViewRenders(t *testing.T) {
	m, _, _, _ := newTestModel(t)
	v := ansi.Strip(m.View())
	for _, want := range []string{
		"podmanTUI", "host: localhost", "show: running only", "refreshed ",
		"demo", "├─ demo-web", "└─ demo-tcp", "standalone containers", "redis",
		":18080 HTTP 200", ":18081 TCP", "127.0.0.1:6379 TCP",
		"demo-pod.service", "http://localhost:18080/",
	} {
		if !strings.Contains(v, want) {
			t.Errorf("view missing %q\n%s", want, v)
		}
	}
	if strings.Contains(v, "old-app") {
		t.Error("exited pod shown in running-only mode")
	}
	// Frontend link (18080) is listed before the plain TCP port in the pod row.
	if strings.Index(v, ":18080 HTTP 200") > strings.Index(v, ":18081 TCP") {
		t.Error("frontend not sorted first")
	}
	// Raw output must contain an OSC 8 hyperlink.
	if !strings.Contains(m.View(), "\x1b]8;;http://localhost:18080/\x1b\\") {
		t.Error("no OSC 8 hyperlink in detail pane")
	}
	for i, line := range strings.Split(m.View(), "\n") {
		if w := ansi.StringWidth(line); w > 140 {
			t.Errorf("line %d too wide: %d", i, w)
		}
	}
	if n := len(strings.Split(m.View(), "\n")); n != 40 {
		t.Errorf("view height %d, want 40", n)
	}
}

func TestViewNarrow(t *testing.T) {
	m, _, _, _ := newTestModel(t)
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 20})
	for i, line := range strings.Split(m.View(), "\n") {
		if w := ansi.StringWidth(line); w > 60 {
			t.Errorf("line %d too wide at 60 cols: %d %q", i, w, ansi.Strip(line))
		}
	}
}

func TestSelectionStableAcrossRefresh(t *testing.T) {
	m, src, _, _ := newTestModel(t)
	press(m, "G") // last row: redis
	if r, _ := m.selected(); r.Name != "redis" {
		t.Fatalf("selected %s", r.Name)
	}
	src.mu.Lock()
	src.snap.Pods = append([]podman.Pod{{ID: "new", Name: "aaa", Status: "Running"}}, src.snap.Pods...)
	src.mu.Unlock()
	run(m, m.fetch())
	if r, _ := m.selected(); r.Name != "redis" {
		t.Fatalf("selection jumped to %s", r.Name)
	}
}

func TestToggleAllAndFilter(t *testing.T) {
	m, _, _, _ := newTestModel(t)
	press(m, "a")
	if !strings.Contains(ansi.Strip(m.View()), "old-app") {
		t.Fatal("a should show all")
	}
	press(m, "/", "r", "e", "d")
	if len(m.rows) != 1 || m.rows[0].Name != "redis" {
		t.Fatalf("filter rows = %v", names(m.rows))
	}
	press(m, "enter")
	if m.mode != modeList || m.filter.Query != "red" {
		t.Fatal("enter keeps filter")
	}
	press(m, "esc")
	if m.filter.Query != "" {
		t.Fatal("esc clears filter")
	}
}

func TestOpenCopyAndPicker(t *testing.T) {
	m, _, act, out := newTestModel(t)
	// Pod row: one frontend (18080) → opened directly.
	press(m, "enter")
	if len(act.opened) != 1 || act.opened[0] != "http://localhost:18080/" {
		t.Fatalf("opened %v", act.opened)
	}
	// Member row uses the pod's links.
	press(m, "down", "o")
	if len(act.opened) != 2 || act.opened[1] != "http://localhost:18080/" {
		t.Fatalf("member open %v", act.opened)
	}
	// h cycles to LAN.
	press(m, "h", "y")
	if !strings.Contains(out.String(), "\x1b]52;c;") {
		t.Fatal("no OSC 52 written")
	}
	if !strings.Contains(m.status, "192.168.1.5") {
		t.Fatalf("status %q", m.status)
	}
	// Two non-frontend links → picker.
	m.cfg.Prober = nil
	press(m, "enter")
	if m.mode != modePicker || len(m.pickLinks) != 2 {
		t.Fatalf("expected picker, mode=%d links=%d", m.mode, len(m.pickLinks))
	}
	if !strings.Contains(ansi.Strip(m.View()), "Open which URL?") {
		t.Fatal("picker not rendered")
	}
	press(m, "2")
	if m.mode != modeList || act.opened[len(act.opened)-1] != "http://192.168.1.5:18081/" {
		t.Fatalf("picker choice: %v", act.opened)
	}
	press(m, "enter", "esc")
	if m.mode != modeList {
		t.Fatal("esc cancels picker")
	}
}

func TestLifecycleConfirm(t *testing.T) {
	m, _, act, _ := newTestModel(t)
	press(m, "x")
	if m.mode != modeConfirm || !strings.Contains(ansi.Strip(m.View()), "Stop pod demo (via systemctl --user demo-pod.service)? [y/n]") {
		t.Fatalf("no confirm prompt:\n%s", ansi.Strip(m.View()))
	}
	press(m, "n")
	if len(act.verbs) != 0 {
		t.Fatal("cancelled stop ran")
	}
	press(m, "x", "y")
	press(m, "R", "y")
	press(m, "s")
	want := []string{"stop pod1aaaaaaaaaaaa demo-pod.service", "restart pod1aaaaaaaaaaaa demo-pod.service", "start pod1aaaaaaaaaaaa demo-pod.service"}
	if strings.Join(act.verbs, "|") != strings.Join(want, "|") {
		t.Fatalf("verbs %v", act.verbs)
	}
}

func TestLogsView(t *testing.T) {
	m, _, _, _ := newTestModel(t)
	press(m, "G", "l")
	if m.mode != modeLogs {
		t.Fatal("not in logs mode")
	}
	v := ansi.Strip(m.View())
	if !strings.Contains(v, "hello from logs") || !strings.Contains(v, "logs · container redis") {
		t.Fatalf("logs view:\n%s", v)
	}
	press(m, "q")
	if m.mode != modeList || m.logCancel != nil {
		t.Fatal("q should leave logs and cancel the stream")
	}
}
