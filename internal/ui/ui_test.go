// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 UncleJS

package ui

import (
	"bytes"
	"context"
	"image/color"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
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
				Ports:  []podman.Port{tcp(18081, 9000), tcp(18080, 80)},
				Owners: map[string]string{"tcp/80": "demo-web"}, // 9000 has no detected listener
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
	rows := BuildRows(fixture(), Filter{}, nil)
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
	if got := strings.Join(names(BuildRows(s, Filter{All: true}, nil)), ","); got != "demo,demo-web,demo-tcp,old,old-app,redis,batch" {
		t.Fatalf("all = %s", got)
	}
	tests := map[string]string{
		"nginx": "demo,demo-web",          // image match keeps the pod as parent
		"DEMO":  "demo,demo-web,demo-tcp", // pod name match shows all members
		"redis": "redis",                  // standalone
		"old":   "old,old-app",            // pod (needs All)
		"zzz":   "",
	}
	for q, want := range tests {
		got := strings.Join(names(BuildRows(s, Filter{All: true, Query: q}, nil)), ",")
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
	rows := BuildRows(s, Filter{}, nil)
	key := rows[3].Key() // redis
	// A new pod appears before it: index changes, key keeps the selection.
	s.Pods = append([]podman.Pod{{ID: "pod0", Name: "aaa", Status: "Running"}}, s.Pods...)
	rows2 := BuildRows(s, Filter{}, nil)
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
	opened  []string
	verbs   []string
	logOpts []actions.LogOptions
	evOpts  []actions.EventOptions
	health  []string
}

func (f *fakeActions) OpenURL(u string) error { f.opened = append(f.opened, u); return nil }
func (f *fakeActions) Lifecycle(_ context.Context, verb string, t actions.Target) error {
	f.verbs = append(f.verbs, verb+" "+t.ID+" "+t.Unit)
	return nil
}
func (f *fakeActions) StreamLogs(_ context.Context, _ string, opt actions.LogOptions) (<-chan string, error) {
	f.logOpts = append(f.logOpts, opt)
	ch := make(chan string, 2)
	ch <- "2026-11-08 14:05:09 hello from logs"
	close(ch)
	return ch, nil
}
func (f *fakeActions) StreamPodLogs(ctx context.Context, id string, opt actions.LogOptions) (<-chan string, error) {
	return f.StreamLogs(ctx, id, opt)
}
func (f *fakeActions) StreamEvents(_ context.Context, opt actions.EventOptions) (<-chan string, error) {
	f.evOpts = append(f.evOpts, opt)
	ch := make(chan string, 4)
	ch <- "2026-11-08 14:05:09  container  start          web"
	ch <- "2026-11-08 14:05:10  container  health_status  web  → healthy"
	ch <- "2026-11-08 14:05:11  container  died           web  exit 137"
	close(ch)
	return ch, nil
}
func (f *fakeActions) Healthcheck(_ context.Context, id string) (string, error) {
	f.health = append(f.health, id)
	return "", nil
}
func (f *fakeActions) InspectJSON(context.Context, actions.Target) ([]byte, error) {
	return []byte("[\n  {\n    \"Id\": \"abc\"\n  }\n]\n"), nil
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
	if msg != nil && reflect.TypeOf(msg).PkgPath() == "charm.land/bubbles/v2/cursor" {
		return
	}
	if msg != nil {
		_, next := m.Update(msg)
		run(m, next)
	}
}

func press(m *Model, keys ...string) {
	for _, k := range keys {
		var msg tea.KeyPressMsg
		switch k {
		case "enter":
			msg = tea.KeyPressMsg{Code: tea.KeyEnter}
		case "esc":
			msg = tea.KeyPressMsg{Code: tea.KeyEscape}
		case "down":
			msg = tea.KeyPressMsg{Code: tea.KeyDown}
		case "up":
			msg = tea.KeyPressMsg{Code: tea.KeyUp}
		case "left":
			msg = tea.KeyPressMsg{Code: tea.KeyLeft}
		case "right":
			msg = tea.KeyPressMsg{Code: tea.KeyRight}
		case " ":
			msg = tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
		default:
			msg = tea.KeyPressMsg{Code: []rune(k)[0], Text: k}
		}
		_, cmd := m.Update(msg)
		run(m, cmd)
	}
}

func TestViewRenders(t *testing.T) {
	m, _, _, _ := newTestModel(t)
	v := ansi.Strip(m.View().Content)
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
	if !strings.Contains(m.View().Content, "\x1b]8;;http://localhost:18080/\x1b\\") {
		t.Error("no OSC 8 hyperlink in detail pane")
	}
	for i, line := range strings.Split(m.View().Content, "\n") {
		if w := ansi.StringWidth(line); w > 140 {
			t.Errorf("line %d too wide: %d", i, w)
		}
	}
	if n := len(strings.Split(m.View().Content, "\n")); n != 40 {
		t.Errorf("view height %d, want 40", n)
	}
}

func TestViewNarrow(t *testing.T) {
	m, _, _, _ := newTestModel(t)
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 20})
	for i, line := range strings.Split(m.View().Content, "\n") {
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
	if !strings.Contains(ansi.Strip(m.View().Content), "old-app") {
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

func TestPasteIntoFilter(t *testing.T) {
	m, _, _, _ := newTestModel(t)
	press(m, "a", "/")
	m.Update(tea.PasteMsg{Content: "red"})
	if m.filter.Query != "red" {
		t.Fatalf("paste should set the filter, query = %q", m.filter.Query)
	}
	if len(m.rows) != 1 || m.rows[0].Name != "redis" {
		t.Fatalf("paste should filter rows, got %v", names(m.rows))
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
	if !strings.Contains(ansi.Strip(m.View().Content), "Open which URL?") {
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
	if m.mode != modeConfirm || !strings.Contains(ansi.Strip(m.View().Content), "Stop pod demo (via systemctl --user demo-pod.service)? [y/n]") {
		t.Fatalf("no confirm prompt:\n%s", ansi.Strip(m.View().Content))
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
	v := ansi.Strip(m.View().Content)
	if !strings.Contains(v, "hello from logs") || !strings.Contains(v, "logs · container redis") {
		t.Fatalf("logs view:\n%s", v)
	}
	press(m, "q")
	if m.mode != modeList || m.logCancel != nil {
		t.Fatal("q should leave logs and cancel the stream")
	}
}

// --- collapse ---

func TestBuildRowsCollapsed(t *testing.T) {
	s := fixture()
	c := func(id string) bool { return id == "pod1aaaaaaaaaaaa" }
	rows := BuildRows(s, Filter{}, c)
	if got := strings.Join(names(rows), ","); got != "demo,redis" {
		t.Fatalf("collapsed rows = %s", got)
	}
	if !rows[0].Collapsed || rows[0].Members != 2 {
		t.Fatalf("pod row: collapsed=%v members=%d", rows[0].Collapsed, rows[0].Members)
	}
	// A query ignores collapse so matching members stay visible.
	rows = BuildRows(s, Filter{Query: "nginx"}, c)
	if got := strings.Join(names(rows), ","); got != "demo,demo-web" || rows[0].Collapsed {
		t.Fatalf("query rows = %s collapsed=%v", got, rows[0].Collapsed)
	}
}

func TestCollapseKeys(t *testing.T) {
	m, _, _, _ := newTestModel(t)
	rowsAre := func(want string) {
		t.Helper()
		if got := strings.Join(names(m.rows), ","); got != want {
			t.Fatalf("rows = %s, want %s", got, want)
		}
	}
	// space on a member collapses its pod and selects the pod.
	press(m, "down", " ")
	rowsAre("demo,redis")
	if r, _ := m.selected(); r.Kind != RowPod || !r.Collapsed {
		t.Fatalf("selected %+v", r)
	}
	if !strings.Contains(ansi.Strip(m.View().Content), "▸ demo") {
		t.Fatal("collapsed marker missing")
	}
	press(m, " ")
	rowsAre("demo,demo-web,demo-tcp,redis")
	if !strings.Contains(ansi.Strip(m.View().Content), "▾ demo") {
		t.Fatal("expanded marker missing")
	}
	press(m, "left")
	rowsAre("demo,redis")
	press(m, "right")
	rowsAre("demo,demo-web,demo-tcp,redis")
	press(m, "-")
	rowsAre("demo,redis")
	// Survives a refresh.
	run(m, m.fetch())
	rowsAre("demo,redis")
	press(m, "+")
	rowsAre("demo,demo-web,demo-tcp,redis")
}

func TestStartCollapsed(t *testing.T) {
	m := New(Config{Source: &fakeSource{snap: fixture()}, Collapsed: true})
	run(m, m.fetch())
	if got := strings.Join(names(m.rows), ","); got != "demo,redis" {
		t.Fatalf("rows = %s", got)
	}
}

// --- mouse ---

func mouseModel(t *testing.T) (*Model, *fakeActions, *time.Time) {
	t.Helper()
	m, _, act, _ := newTestModel(t)
	m.mouseOn = true
	now := t0
	m.cfg.Now = func() time.Time { return now }
	m.View()
	return m, act, &now
}

func click(m *Model, x, y int) {
	_, cmd := m.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	run(m, cmd)
	m.View()
}

func wheel(m *Model, b tea.MouseButton) {
	_, cmd := m.Update(tea.MouseWheelMsg{X: 10, Y: 3, Button: b})
	run(m, cmd)
	m.View()
}

func TestMouseSelectAndDoubleClick(t *testing.T) {
	m, act, now := mouseModel(t)
	// Body starts at y=2: demo, demo-web, demo-tcp, "standalone containers", redis.
	click(m, 20, 3)
	if r, _ := m.selected(); r.Name != "demo-web" {
		t.Fatalf("click selected %s", r.Name)
	}
	click(m, 20, 5) // group header
	if r, _ := m.selected(); r.Name != "demo-web" {
		t.Fatalf("header click moved selection to %s", r.Name)
	}
	*now = now.Add(time.Second)
	click(m, 20, 6)
	if r, _ := m.selected(); r.Name != "redis" || len(act.opened) != 0 {
		t.Fatalf("single click: %s, opened %v", r.Name, act.opened)
	}
	click(m, 20, 6) // double-click on a container opens its URL
	if len(act.opened) != 1 || act.opened[0] != "http://127.0.0.1:6379/" {
		t.Fatalf("double-click opened %v", act.opened)
	}
	// Click below the list rows does nothing.
	click(m, 20, 12)
	if r, _ := m.selected(); r.Name != "redis" {
		t.Fatalf("empty-line click selected %s", r.Name)
	}
}

func TestMouseFoldPod(t *testing.T) {
	m, _, now := mouseModel(t)
	click(m, 2, 2) // the ▾ marker
	if got := strings.Join(names(m.rows), ","); got != "demo,redis" {
		t.Fatalf("marker click rows = %s", got)
	}
	*now = now.Add(time.Second)
	click(m, 20, 2)
	if len(m.rows) != 2 {
		t.Fatal("single click on the pod name must not fold")
	}
	click(m, 20, 2) // double-click on the name expands
	if got := strings.Join(names(m.rows), ","); got != "demo,demo-web,demo-tcp,redis" {
		t.Fatalf("double-click rows = %s", got)
	}
}

func TestMouseWheel(t *testing.T) {
	m, _, _ := mouseModel(t)
	wheel(m, tea.MouseWheelDown)
	wheel(m, tea.MouseWheelDown)
	if r, _ := m.selected(); r.Name != "demo-tcp" {
		t.Fatalf("wheel down selected %s", r.Name)
	}
	wheel(m, tea.MouseWheelUp)
	if r, _ := m.selected(); r.Name != "demo-web" {
		t.Fatalf("wheel up selected %s", r.Name)
	}
}

func TestMouseDetailAndPicker(t *testing.T) {
	m, act, _ := mouseModel(t)
	top := bodyTop + m.bodyHeight()
	// Detail pane of pod demo: rule, info, 18080 (frontend), 18081.
	click(m, 5, top+2)
	if len(act.opened) != 1 || act.opened[0] != "http://localhost:18080/" {
		t.Fatalf("detail click opened %v", act.opened)
	}
	click(m, 5, top+1) // info line: no link
	if len(act.opened) != 1 {
		t.Fatalf("info click opened %v", act.opened)
	}
	// Picker: rule, then the links sorted by port.
	m.cfg.Prober = nil
	press(m, "enter")
	m.View()
	if m.mode != modePicker {
		t.Fatal("expected picker")
	}
	click(m, 5, top+2)
	if m.mode != modeList || act.opened[len(act.opened)-1] != "http://localhost:18081/" {
		t.Fatalf("picker click: mode %d opened %v", m.mode, act.opened)
	}
	press(m, "enter")
	m.View()
	click(m, 5, 0) // outside the picker cancels
	if m.mode != modeList || len(act.opened) != 2 {
		t.Fatalf("outside click: mode %d opened %v", m.mode, act.opened)
	}
}

func TestMouseToggleKey(t *testing.T) {
	m, act, _ := mouseModel(t)
	press(m, "m")
	if m.mouseOn {
		t.Fatal("m should release the mouse")
	}
	click(m, 20, 6)
	if r, _ := m.selected(); r.Name != "demo" || len(act.opened) != 0 {
		t.Fatalf("mouse off still handled clicks: %s", r.Name)
	}
	press(m, "m")
	if !m.mouseOn {
		t.Fatal("m should capture the mouse again")
	}
}

func TestViewModes(t *testing.T) {
	m, _, _ := mouseModel(t)
	v := m.View()
	if !v.AltScreen || v.MouseMode != tea.MouseModeCellMotion {
		t.Fatalf("view: alt %v mouse %v, want alt screen with cell motion", v.AltScreen, v.MouseMode)
	}
	press(m, "m")
	if v := m.View(); !v.AltScreen || v.MouseMode != tea.MouseModeNone {
		t.Fatalf("mouse off: alt %v mouse %v", v.AltScreen, v.MouseMode)
	}
	m, _, _, _ = newTestModel(t) // Config.Mouse false (--no-mouse)
	if v := m.View(); v.MouseMode != tea.MouseModeNone {
		t.Fatalf("no-mouse start: mouse %v", v.MouseMode)
	}
}

func TestMouseIgnoresReleaseMotionAndOtherButtons(t *testing.T) {
	m, act, _ := mouseModel(t)
	before, _ := m.selected()
	top := bodyTop + 3
	for _, msg := range []tea.Msg{
		tea.MouseReleaseMsg{X: 20, Y: top, Button: tea.MouseLeft},
		tea.MouseMotionMsg{X: 20, Y: top, Button: tea.MouseLeft},
		tea.MouseClickMsg{X: 20, Y: top, Button: tea.MouseRight},
	} {
		_, cmd := m.Update(msg)
		run(m, cmd)
		m.View()
		if r, _ := m.selected(); r.Key() != before.Key() || len(act.opened) != 0 {
			t.Fatalf("%T moved the selection to %s or opened %v", msg, r.Name, act.opened)
		}
	}
}

func TestBackgroundColorSwitchesTheme(t *testing.T) {
	m, _, _, _ := newTestModel(t)
	defer setTheme(true)
	dark := colText
	m.Update(tea.BackgroundColorMsg{Color: color.White})
	if colText == dark {
		t.Fatal("a light background kept the dark palette")
	}
	m.Update(tea.BackgroundColorMsg{Color: color.Black})
	if colText != dark {
		t.Fatal("a dark background did not restore the dark palette")
	}
}

// --- listening container ---

func TestOwnersInDetail(t *testing.T) {
	m, _, _, _ := newTestModel(t)
	v := ansi.Strip(m.View().Content)
	for _, want := range []string{"→ 80/tcp  demo-web", "→ 9000/tcp  ?"} {
		if !strings.Contains(v, want) {
			t.Errorf("pod detail missing %q\n%s", want, v)
		}
	}
	press(m, "down") // member demo-web: same pod links
	if v := ansi.Strip(m.View().Content); !strings.Contains(v, "→ 80/tcp  demo-web") {
		t.Errorf("member detail missing owner\n%s", v)
	}
	links := m.linksFor(m.rows[1])
	if !links[0].InPod || links[0].Owner != "demo-web" || links[1].Owner != "" {
		t.Fatalf("links %+v", links)
	}
	// Standalone containers own their ports: no owner and no "?".
	press(m, "G")
	r, _ := m.selected()
	lines, _ := m.detailLines(r, 140, "")
	for _, l := range lines {
		if strings.Contains(ansi.Strip(l), "?") {
			t.Fatalf("standalone detail shows an owner: %q", ansi.Strip(l))
		}
	}
}
