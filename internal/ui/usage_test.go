// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 UncleJS

package ui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/UncleJS/podmanTUI/internal/podman"
)

func TestFormatting(t *testing.T) {
	bytes := []struct {
		n           float64
		long, short string
	}{
		{0, "0 B", "0B"},
		{999, "999 B", "999B"},
		{1234, "1.23 kB", "1.23k"},
		{12_000, "12 kB", "12k"},
		{999_600, "1 MB", "1M"},
		{99_700_000, "99.7 MB", "99.7M"},
		{1_490_000_000, "1.49 GB", "1.49G"},
		{9_410_000_000, "9.41 GB", "9.41G"},
		{1_200_000_000_000, "1.2 TB", "1.2T"},
		{-5, "0 B", "0B"},
	}
	for _, tc := range bytes {
		if got := fmtBytes(tc.n); got != tc.long {
			t.Errorf("fmtBytes(%v) = %q, want %q", tc.n, got, tc.long)
		}
		if got := fmtBytesShort(tc.n); got != tc.short {
			t.Errorf("fmtBytesShort(%v) = %q, want %q", tc.n, got, tc.short)
		}
	}
	if got := fmtBytes(uint64(30_300_000_000)); got != "30.3 GB" {
		t.Errorf("fmtBytes(uint64) = %q", got)
	}
	for in, want := range map[float64]string{0: "0 B/s", 1_200_000: "1.2 MB/s", 3000: "3 kB/s", 0.4: "0 B/s"} {
		if got := fmtRate(in); got != want {
			t.Errorf("fmtRate(%v) = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[float64]string{0: "0.0%", 0.1: "0.1%", 4.6: "4.6%", 99.94: "99.9%", 99.96: "100%", 153.2: "153%", 1236.6: "1237%", -3: "0.0%"} {
		if got := fmtCPU(in); got != want {
			t.Errorf("fmtCPU(%v) = %q, want %q", in, got, want)
		}
	}
	if got := fitRight("ab", 5); got != "   ab" {
		t.Errorf("fitRight = %q", got)
	}
}

// usageFixture is fixture() with resource usage, plus a running pod
// "alpha" and a standalone "zeta" whose order changes with the sort.
func usageFixture() podman.Snapshot {
	s := fixture()
	demo := &s.Pods[0]
	demo.Stats = &podman.Stats{CPUPercent: 4.6, CPUAvg: 3, CPUCurrent: true, MemUsage: 1_490_000_000, MemLimit: 30_300_000_000, MemPercent: 4.9,
		PIDs: 10, BlockRead: 5_000_000, BlockReadRate: 1_200_000, NetRx: 9_000_000, NetRxRate: 12_000, NetTxRate: 3000}
	demo.Disk = &podman.DiskUsage{RW: 12_000, RootFS: 300_000_000, Scanned: t0, Volumes: []podman.VolumeUsage{
		{Name: "demo-cache", Size: 5_000_000}, {Name: "demo-data", Size: 1_200_000_000}, {Name: "demo-x", Size: -1}}}
	web := &demo.Containers[1]
	web.Stats = &podman.Stats{CPUPercent: 153.2, CPUAvg: 153.2, MemUsage: 99_700_000, MemLimit: 30_300_000_000, MemPercent: 0.33, PIDs: 3}
	web.Disk = &podman.DiskUsage{RW: 12_000, RootFS: 200_000_000, Scanned: t0, Volumes: []podman.VolumeUsage{{Name: "demo-data", Size: 1_200_000_000}}}
	demo.Containers[2].Disk = &podman.DiskUsage{RW: 512, Scanned: t0} // demo-tcp, exited
	s.Pods = append([]podman.Pod{{ID: "podAaaaaaaaaaaaa", Name: "alpha", Status: "Running", Created: t0,
		Stats: &podman.Stats{CPUPercent: 1, CPUCurrent: true, MemUsage: 5_000_000_000, MemLimit: 30_300_000_000, MemPercent: 16.5},
		Disk:  &podman.DiskUsage{RW: 100_000_000, Scanned: t0}}}, s.Pods...)
	s.Standalone[0].Stats = &podman.Stats{CPUPercent: 0.1, CPUCurrent: true, MemUsage: 9_000_000, MemLimit: 30_300_000_000, MemPercent: 0.03}
	s.Standalone = append(s.Standalone, podman.Container{ID: "zeta1111", Name: "zeta", Image: "alpine", State: "running", Created: t0,
		Stats: &podman.Stats{CPUPercent: 2, CPUCurrent: true, MemUsage: 1000}})
	s.Host = podman.HostUsage{NCPU: 16, MemTotal: 30_300_000_000,
		Containers: &podman.Stats{CPUPercent: 6.2, CPUCurrent: true, MemUsage: 4_100_000_000},
		ImagesSize: 10_000_000_000, ContainersSize: 600_000_000, VolumesSize: 7_000_000_000, Scanned: t0}
	return s
}

func usageModel(t *testing.T, width int) *Model {
	t.Helper()
	m, src, _, _ := newTestModel(t)
	src.mu.Lock()
	src.snap = usageFixture()
	src.mu.Unlock()
	m.Update(tea.WindowSizeMsg{Width: width, Height: 40})
	run(m, m.fetch())
	return m
}

// lineWith is the first stripped view line containing s.
func lineWith(t *testing.T, view, s string) string {
	t.Helper()
	for _, l := range strings.Split(ansi.Strip(view), "\n") {
		if strings.Contains(l, s) {
			return l
		}
	}
	t.Fatalf("no line with %q in\n%s", s, ansi.Strip(view))
	return ""
}

func TestUsageColumns(t *testing.T) {
	m := usageModel(t, 140)
	v := m.View().Content
	head := lineWith(t, v, "NAME")
	for _, col := range []string{"STATE", "CPU", "MEM", "DISK", "UPTIME", "IMAGE", "PORTS / URLS", "CREATED"} {
		if !strings.Contains(head, col) {
			t.Errorf("column head missing %s: %q", col, head)
		}
	}
	if strings.Index(head, "STATE") > strings.Index(head, "CPU") || strings.Index(head, "DISK") > strings.Index(head, "UPTIME") ||
		strings.Index(head, "UPTIME") > strings.Index(head, "IMAGE") {
		t.Errorf("usage columns not between STATE and IMAGE, UPTIME right of DISK: %q", head)
	}
	tests := []struct {
		row  string
		want []string
	}{
		{"▾ demo ", []string{"4.6%", "1.49G", "1.21G", "pod · 2 ctr"}},
		{"├─ demo-web", []string{"153%", "99.7M", "1.2G", "nginx:latest"}},
		{"└─ demo-tcp", []string{"–      –   512B      –"}},
		{"redis", []string{"0.1%", "9M", "–"}},
	}
	for _, tc := range tests {
		l := lineWith(t, v, tc.row)
		for _, w := range tc.want {
			if !strings.Contains(l, w) {
				t.Errorf("row %q missing %q: %q", tc.row, w, l)
			}
		}
	}
	// Columns are right-aligned under their heads.
	if c := strings.Index(head, "CPU") + len("CPU"); !strings.HasSuffix(string([]rune(lineWith(t, v, "├─ demo-web"))[:c]), "153%") {
		t.Errorf("CPU not right-aligned:\n%q\n%q", head, lineWith(t, v, "├─ demo-web"))
	}
}

func TestUsageColumnsDrop(t *testing.T) {
	shown := func(l layout) string {
		var s []string
		for _, c := range []struct {
			n string
			w int
		}{{"cpu", l.cpu}, {"mem", l.mem}, {"disk", l.disk}, {"uptime", l.uptime}, {"image", l.image}, {"created", l.created}} {
			if c.w > 0 {
				s = append(s, c.n)
			}
		}
		return strings.Join(s, ",")
	}
	for w, want := range map[int]string{
		140: "cpu,mem,disk,uptime,image,created",
		100: "cpu,mem,disk,uptime,image",
		90:  "cpu,mem,disk,image",
		85:  "cpu,mem,image",
		78:  "cpu,image",
		60:  "cpu",
		40:  "",
	} {
		if got := shown(computeLayout(w)); got != want {
			t.Errorf("width %d: columns %q, want %q", w, got, want)
		}
	}
	// Dropping is monotonic: CREATED goes before UPTIME, UPTIME before DISK,
	// DISK before MEM, MEM before CPU, and the
	// ports column stays usable while any of them is shown.
	for w := 40; w <= 220; w++ {
		l := computeLayout(w)
		if (l.disk > 0 && l.mem == 0) || (l.mem > 0 && l.cpu == 0) || (l.uptime > 0 && l.disk == 0) || (l.created > 0 && l.uptime == 0) {
			t.Errorf("width %d: drop order broken: %+v", w, l)
		}
		if l.cpu > 0 && l.ports < minPortsW {
			t.Errorf("width %d: ports %d < %d with usage columns shown", w, l.ports, minPortsW)
		}
	}
	m := usageModel(t, 140)
	for _, w := range []int{50, 60, 75, 85, 95, 105, 120} {
		m.Update(tea.WindowSizeMsg{Width: w, Height: 30})
		for i, line := range strings.Split(m.View().Content, "\n") {
			if lw := ansi.StringWidth(line); lw > w {
				t.Errorf("width %d: line %d is %d wide: %q", w, i, lw, ansi.Strip(line))
			}
		}
	}
}

func TestHeaderTotals(t *testing.T) {
	m := usageModel(t, 200)
	head := ansi.Strip(m.viewHeader(200))
	want := "pods 2/3 · ctrs 3/6 running │ cpu 6.2% · mem 4.1 GB/30.3 GB · disk 17.6 GB │ refreshed "
	if !strings.Contains(head, want) {
		t.Fatalf("header %q, want %q", head, want)
	}
	// Narrow: the totals are dropped from the end before "refreshed" is clipped.
	head = ansi.Strip(m.viewHeader(130))
	if !strings.Contains(head, "refreshed ") || strings.Contains(head, "disk 17.6 GB") || ansi.StringWidth(head) > 130 {
		t.Errorf("narrow header %q", head)
	}
	if !strings.Contains(head, "cpu 6.2%") {
		t.Errorf("narrow header lost cpu: %q", head)
	}
	// No data: no totals.
	m.snap.Host = podman.HostUsage{}
	if head := ansi.Strip(m.viewHeader(200)); strings.Contains(head, "cpu ") || strings.Contains(head, "disk ") {
		t.Errorf("header without data %q", head)
	}
}

func TestDetailUsage(t *testing.T) {
	m := usageModel(t, 180)
	want := "cpu 4.6% · mem 1.49 GB / 30.3 GB (4.9%) · pids 10 · io r 1.2 MB/s w 0 B/s · net ↓ 12 kB/s ↑ 3 kB/s · disk 1.21 GB (rw 12 kB, vol 1.21 GB)"
	// The selection stays on pod demo when alpha appears before it.
	if r, _ := m.selected(); r.Name != "demo" {
		t.Fatalf("selected %s", r.Name)
	}
	if v := ansi.Strip(m.View().Content); !strings.Contains(v, want) {
		t.Fatalf("pod detail missing %q\n%s", want, v)
	}
	press(m, "down") // demo-web: first sample, CPU is the average
	if l := lineWith(t, m.View().Content, "pids 3"); !strings.Contains(l, "cpu 153% avg · mem 99.7 MB / 30.3 GB (0.3%)") ||
		!strings.Contains(l, "disk 1.2 GB (rw 12 kB, vol 1.2 GB)") {
		t.Errorf("member usage line %q", l)
	}
	press(m, "down") // demo-tcp: exited, only disk
	r, _ := m.selected()
	lines, _ := m.detailLines(r, 180, "")
	if len(lines) < 3 || ansi.Strip(lines[2]) != " disk 512 B" {
		t.Errorf("stopped container usage line %q", ansi.Strip(strings.Join(lines, "\n")))
	}
	// No stats and no disk: no usage line.
	r.Stats, r.Disk = nil, nil
	lines, _ = m.detailLines(r, 180, "")
	for _, l := range lines {
		if strings.Contains(ansi.Strip(l), "disk ") || strings.Contains(ansi.Strip(l), "cpu ") {
			t.Errorf("usage line without data: %q", ansi.Strip(l))
		}
	}
}

func TestDetailPruning(t *testing.T) {
	m := usageModel(t, 180)
	// Pod demo (selected): rule, info, usage, 2 links.
	m.Update(tea.WindowSizeMsg{Width: 180, Height: 17})
	if h := m.detailHeight(); h != 3 {
		t.Fatalf("detail height %d", h)
	}
	r, _ := m.selected()
	lines, hits := m.detailLines(r, 180, "")
	got := ansi.Strip(strings.Join(lines, "\n"))
	if len(lines) != 3 || strings.Contains(got, "pids") || !strings.Contains(got, "http://localhost:18080/") {
		t.Fatalf("pruned to 3, the first link must beat usage:\n%s", got)
	}
	if hits[2].URL != "http://localhost:18080/" || len(hits) != 1 {
		t.Fatalf("hits %+v", hits)
	}
	for i, l := range strings.Split(m.View().Content, "\n") {
		if w := ansi.StringWidth(l); w > 180 {
			t.Errorf("line %d too wide: %d", i, w)
		}
	}

	// Ranking: head, first link, usage, labels, "via pod" header, other links.
	link1, link2 := &LinkInfo{}, &LinkInfo{}
	link1.URL, link2.URL = "u1", "u2"
	dl := []detailLine{
		{"rule", prioHead, nil}, {"info", prioHead, nil}, {"usage", prioUsage, nil},
		{"via", prioViaPod, nil}, {"link1", prioFirstLink, link1}, {"link2", prioMoreLinks, link2},
		{"labels", prioLabels, nil},
	}
	for h, want := range map[int]string{
		3: "rule,info,link1",
		4: "rule,info,usage,link1",
		5: "rule,info,usage,link1,labels",
		6: "rule,info,usage,via,link1,labels",
		7: "rule,info,usage,via,link1,link2,labels",
		9: "rule,info,usage,via,link1,link2,labels",
	} {
		lines, hits := pruneDetail(dl, h)
		if got := strings.Join(lines, ","); got != want {
			t.Errorf("h=%d: %s, want %s", h, got, want)
		}
		for i, l := range hits {
			if lines[i] != "link"+l.URL[1:] {
				t.Errorf("h=%d: hit %d is %q on line %q", h, i, l.URL, lines[i])
			}
		}
	}
}

func TestInfoUsage(t *testing.T) {
	m := usageModel(t, 180)
	press(m, "i") // pod demo
	v := ansi.Strip(m.View().Content)
	scanned := "scanned " + t0.Local().Format("2006-01-02 15:04:05")
	for _, want := range []string{
		"─ usage ",
		"cpu      4.6% now · 3.0% avg · of 16 CPUs (100% = one core)",
		"mem      1.49 GB / 30.3 GB (4.9%)",
		"pids     10",
		"block io read 5 MB (1.2 MB/s) · write 0 B (0 B/s)",
		"net      ↓ 9 MB (12 kB/s) · ↑ 0 B (3 kB/s)",
		"disk     1.21 GB (rw + volumes) · " + scanned,
		"rw layer 12 kB",
		"image+rw 300 MB",
		"volumes  demo-data     1.2 GB",
		"         demo-cache      5 MB",
		"         demo-x             ?",
	} {
		if !strings.Contains(v, want) {
			t.Errorf("info usage missing %q\n%s", want, v)
		}
	}
	if !(strings.Index(v, "─ usage ") < strings.Index(v, "─ members ") && strings.Index(v, "─ members ") < strings.Index(v, "─ ports ")) {
		t.Errorf("usage must come before members and ports\n%s", v)
	}
	// Members table: CPU/MEM/DISK columns.
	if l := lineWith(t, m.View().Content, "NAME"); !strings.Contains(l, "STATE") || !strings.Contains(l, "CPU") || !strings.Contains(l, "DISK") {
		t.Errorf("members head %q", l)
	}
	if l := strings.Join(strings.Fields(lineWith(t, m.View().Content, "demo-web")), " "); !strings.HasPrefix(l, "demo-web running 153% 99.7M 1.2G") {
		t.Errorf("members demo-web %q", l)
	}
	if l := strings.Join(strings.Fields(lineWith(t, m.View().Content, "demo-tcp")), " "); !strings.HasPrefix(l, "demo-tcp exited – – 512B") {
		t.Errorf("members demo-tcp %q", l)
	}

	// A member on its first sample: average only.
	press(m, "esc", "down", "i")
	v = ansi.Strip(m.View().Content)
	if !strings.Contains(v, "cpu      153% avg since start · of 16 CPUs") || !strings.Contains(v, "volumes  demo-data    1.2 GB") {
		t.Errorf("member info usage\n%s", v)
	}
	// Exited container with disk only.
	press(m, "esc", "down", "i")
	if v = ansi.Strip(m.View().Content); !strings.Contains(v, "cpu      – not running") || !strings.Contains(v, "rw layer 512 B") {
		t.Errorf("exited info usage\n%s", v)
	}
	// Running without data yet.
	lines := m.infoUsage(Row{State: "running", Disk: &podman.DiskUsage{}}, 80)
	if got := ansi.Strip(lines[2].text); got != "cpu      – no sample yet" {
		t.Errorf("no sample line %q", got)
	}
	if m.infoUsage(Row{State: "running"}, 80) != nil {
		t.Error("usage section without data")
	}
}

func TestSortCycle(t *testing.T) {
	m := usageModel(t, 140)
	for i, r := range m.rows {
		if r.Name == "redis" {
			m.cursor = i
			m.syncSel()
		}
	}
	steps := []struct {
		sort, rows string
	}{
		{"cpu", "demo,demo-web,demo-tcp,alpha,zeta,redis"},
		{"mem", "alpha,demo,demo-web,demo-tcp,redis,zeta"},
		{"disk", "demo,demo-web,demo-tcp,alpha,redis,zeta"},
		{"name", "alpha,demo,demo-web,demo-tcp,redis,zeta"},
	}
	for _, st := range steps {
		press(m, "S")
		if m.filter.Sort.String() != st.sort {
			t.Fatalf("sort %s, want %s", m.filter.Sort, st.sort)
		}
		if got := strings.Join(names(m.rows), ","); got != st.rows {
			t.Errorf("sort %s: rows %s, want %s", st.sort, got, st.rows)
		}
		if r, _ := m.selected(); r.Name != "redis" {
			t.Errorf("sort %s: selection moved to %s", st.sort, r.Name)
		}
		head := ansi.Strip(m.viewHeader(200))
		if has := strings.Contains(head, "sort: "+st.sort); has != (st.sort != "name") {
			t.Errorf("sort %s: header %q", st.sort, head)
		}
	}
	// The sort survives a refresh and does not reorder the snapshot itself.
	press(m, "S")
	run(m, m.fetch())
	if got := strings.Join(names(m.rows), ","); got != steps[0].rows {
		t.Errorf("after refresh rows %s", got)
	}
	if m.snap.Pods[0].Name != "alpha" {
		t.Error("sorting changed the snapshot order")
	}
}

func TestFmtUptime(t *testing.T) {
	for d, want := range map[time.Duration]string{
		-time.Second:                    "0s",
		0:                               "0s",
		59 * time.Second:                "59s",
		time.Minute:                     "1m",
		59*time.Minute + 59*time.Second: "59m",
		time.Hour + 3*time.Minute:       "1h03m",
		23*time.Hour + 59*time.Minute:   "23h59m",
		24 * time.Hour:                  "1d00h",
		12*24*time.Hour + 4*time.Hour:   "12d04h",
		99*24*time.Hour + 23*time.Hour:  "99d23h",
		152*24*time.Hour + 5*time.Hour:  "152d",
	} {
		if got := fmtUptime(d); got != want {
			t.Errorf("fmtUptime(%v) = %q, want %q", d, got, want)
		}
		if len(fmtUptime(d)) > usageW {
			t.Errorf("fmtUptime(%v) wider than %d", d, usageW)
		}
	}
}

func TestUptimeColumn(t *testing.T) {
	m, src, _, _ := newTestModel(t)
	now := t0.Add(48 * time.Hour)
	m.cfg.Now = func() time.Time { return now }
	snap := usageFixture()
	demo := &snap.Pods[1]
	demo.Started = now.Add(-(5*time.Hour + 3*time.Minute))
	demo.Containers[1].Started = now.Add(-90 * time.Second) // demo-web, running
	demo.Containers[2].Started = now.Add(-time.Hour)        // demo-tcp, exited: no uptime
	src.mu.Lock()
	src.snap = snap
	src.mu.Unlock()
	m.Update(tea.WindowSizeMsg{Width: 160, Height: 40})
	run(m, m.fetch())
	v := m.View().Content
	head := lineWith(t, v, "NAME")
	end := strings.Index(head, "UPTIME") + len("UPTIME")
	for row, want := range map[string]string{"▾ demo ": "5h03m", "├─ demo-web": "1m", "└─ demo-tcp": "–", "redis": "–"} {
		l := []rune(lineWith(t, v, row))
		if got := strings.TrimSpace(string(l[end-usageW : end])); got != want {
			t.Errorf("row %q uptime = %q, want %q", row, got, want)
		}
	}
}
