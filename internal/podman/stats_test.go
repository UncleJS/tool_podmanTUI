// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 UncleJS

package podman

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"math"
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/UncleJS/podmanTUI/internal/procnet"
)

// statsClient returns a Client on r that reads testdata/meminfo and does no
// port owner or Traefik lookups.
func statsClient(r *fakeRunner) *Client {
	c := NewClient(r)
	c.procRoot = "testdata"
	c.lookup = func(string, string, []procnet.Member) procnet.Result { return procnet.Result{} }
	c.openRoot = func(string) (*os.Root, error) { return nil, fs.ErrNotExist }
	return c
}

func snapshot(t *testing.T, c *Client) Snapshot {
	t.Helper()
	snap, err := c.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return snap
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-6 }

// sline is one generated `podman stats` line.
type sline struct {
	id             string
	cpu, sys       uint64
	mem, limit     uint64
	rx, tx, br, bw uint64
	pids           int
	avg            float64
	noNet          bool
}

func statsOut(lines ...sline) []byte {
	var b strings.Builder
	for _, l := range lines {
		m := map[string]any{
			"ContainerID": l.id, "Name": l.id, "AvgCPU": l.avg, "CPU": l.avg,
			"CPUNano": l.cpu, "SystemNano": l.sys, "MemUsage": l.mem, "MemLimit": l.limit,
			"BlockInput": l.br, "BlockOutput": l.bw, "PIDs": l.pids, "PerCPU": nil,
		}
		if l.limit > 0 {
			m["MemPerc"] = float64(l.mem) / float64(l.limit) * 100
		}
		if l.noNet {
			m["Network"] = nil
		} else {
			m["Network"] = map[string]any{"eth0": map[string]any{"RxBytes": l.rx, "TxBytes": l.tx, "RxPackets": 1}}
		}
		js, err := json.Marshal(m)
		if err != nil {
			panic(err)
		}
		b.Write(js)
		b.WriteByte('\n')
	}
	return []byte(b.String())
}

func TestParseStats(t *testing.T) {
	out, err := os.ReadFile("testdata/stats.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	es, err := parseStats(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(es) != 4 {
		t.Fatalf("got %d entries", len(es))
	}
	infra, db, app, solo := es[0], es[1], es[2], es[3]
	if infra.ContainerID != "infra1" || !strings.HasSuffix(infra.Name, "-infra") || infra.PIDs != 1 {
		t.Errorf("infra = %+v", infra)
	}
	if db.CPUNano != 1654878094000 || db.SystemNano != 1794420000001000000 || db.MemUsage != 1490755584 ||
		db.MemLimit != 30279008256 || db.BlockInput != 91093458944 || db.BlockOutput != 39150149632 || !near(db.AvgCPU, 4.557225771032234) {
		t.Errorf("db = %+v", db)
	}
	if s := app.sample(); s.netRx != 9217458+100 || s.netTx != 12888274+100 || !s.hasNet {
		t.Errorf("app net = %+v", s)
	}
	if solo.Network != nil || solo.sample().hasNet {
		t.Errorf("solo network = %+v", solo.Network)
	}

	for _, in := range []string{"", "\n", "null", "null\n", "[]", "  \n\n"} {
		es, err := parseStats([]byte(in))
		if err != nil || len(es) != 0 {
			t.Errorf("%q: %v %v", in, es, err)
		}
	}
	es, err = parseStats([]byte(`[{"ContainerID":"a","CPUNano":1},{"ContainerID":"b"}]`))
	if err != nil || len(es) != 2 || es[0].ContainerID != "a" || es[0].CPUNano != 1 || es[1].ContainerID != "b" {
		t.Errorf("array: %+v %v", es, err)
	}
	if _, err := parseStats([]byte("{\"ContainerID\":\"a\"}\n{not json")); err == nil {
		t.Error("want error for bad json")
	}
}

func TestSnapshotStatsFirstSample(t *testing.T) {
	c := statsClient(fixtures(t))
	snap := snapshot(t, c)
	web := snap.Pods[1]
	app, db := web.Containers[0], web.Containers[1]
	if db.Stats == nil || app.Stats == nil {
		t.Fatalf("db %+v app %+v", db.Stats, app.Stats)
	}
	s := db.Stats
	if s.CPUCurrent || !near(s.CPUPercent, 4.557225771032234) || !near(s.CPUAvg, s.CPUPercent) {
		t.Errorf("db cpu = %+v", s)
	}
	if s.MemUsage != 1490755584 || s.MemLimit != 30279008256 || !near(s.MemPercent, 4.923396339127442) {
		t.Errorf("db mem = %+v", s)
	}
	if s.BlockRead != 91093458944 || s.BlockWrite != 39150149632 || s.BlockReadRate != 0 || s.NetRxRate != 0 {
		t.Errorf("db io = %+v", s)
	}
	if s.NetRx != 9217458 || s.NetTx != 12888274 || s.PIDs != 10 {
		t.Errorf("db net/pids = %+v", s)
	}
	if app.Stats.NetRx != 9217458+100 {
		t.Errorf("app NetRx = %d (interfaces not summed)", app.Stats.NetRx)
	}

	// The pod includes the infra container; net is the largest member value.
	p := web.Stats
	if p == nil {
		t.Fatal("pod stats nil")
	}
	if p.PIDs != 1+10+16 || p.MemUsage != 241664+1490755584+99663872 || p.CPUCurrent {
		t.Errorf("pod = %+v", p)
	}
	if !near(p.CPUAvg, 0.000017213980088688463+4.557225771032234+0.11619453949342662) {
		t.Errorf("pod cpu = %v", p.CPUAvg)
	}
	if p.MemLimit != 30279008256 || !near(p.MemPercent, float64(p.MemUsage)/30279008256*100) {
		t.Errorf("pod mem limit = %d %v", p.MemLimit, p.MemPercent)
	}
	if p.NetRx != 9217458+100 || p.NetTx != 12888274+100 {
		t.Errorf("pod net = %d/%d, want max over members", p.NetRx, p.NetTx)
	}
	if p.BlockRead != 91093458944+22151168 {
		t.Errorf("pod block = %d", p.BlockRead)
	}
	if snap.Pods[0].Stats != nil {
		t.Errorf("empty pod stats = %+v", snap.Pods[0].Stats)
	}

	beta, gamma, zeta := snap.Standalone[0], snap.Standalone[1], snap.Standalone[2]
	if beta.Stats != nil || gamma.Stats != nil {
		t.Errorf("stopped containers have stats: %+v %+v", beta.Stats, gamma.Stats)
	}
	if zeta.Stats == nil || zeta.Stats.NetRx != 0 || zeta.Stats.PIDs != 2 {
		t.Errorf("zeta = %+v", zeta.Stats)
	}

	h := snap.Host
	if h.NCPU != runtime.NumCPU() || h.MemTotal != 30279008*1024 {
		t.Errorf("host cpu/mem = %d %d", h.NCPU, h.MemTotal)
	}
	hc := h.Containers
	if hc == nil {
		t.Fatal("host containers nil")
	}
	if hc.PIDs != 29 || hc.MemUsage != p.MemUsage+10485760 || hc.NetRx != p.NetRx {
		t.Errorf("host = %+v", hc)
	}
	if hc.MemLimit != h.MemTotal || !near(hc.MemPercent, float64(hc.MemUsage)/float64(h.MemTotal)*100) {
		t.Errorf("host mem = %d %v", hc.MemLimit, hc.MemPercent)
	}
}

func TestSnapshotStatsDelta(t *testing.T) {
	r := fixtures(t)
	c := statsClient(r)
	const t0 = uint64(1794420000000000000)
	const sec = uint64(1e9)

	// Sample A: first sample, averages only.
	r.set(statsCmd, statsOut(
		sline{id: "infra1", cpu: 1e6, sys: t0, rx: 1000, tx: 500, pids: 1, limit: 1 << 30},
		sline{id: "db1", cpu: 10 * sec, sys: t0, mem: 100, limit: 1 << 30, br: 1000, bw: 2000, rx: 1000, tx: 500, pids: 3, avg: 5},
		sline{id: "app1", cpu: 5 * sec, sys: t0, mem: 50, limit: 1 << 31, rx: 1000, tx: 500, pids: 2, avg: 2},
		sline{id: "solo1", cpu: 1 * sec, sys: t0, limit: 1 << 30, noNet: true, pids: 1, avg: 1},
	))
	snap := snapshot(t, c)
	if s := snap.Pods[1].Containers[1].Stats; s.CPUCurrent || s.CPUPercent != 5 || s.BlockReadRate != 0 || s.NetRxRate != 0 {
		t.Fatalf("A db = %+v", s)
	}
	if s := snap.Pods[1].Stats; s.CPUCurrent || s.CPUPercent != 7 {
		t.Fatalf("A pod = %+v", s)
	}

	// Sample B, 2 s later.
	r.set(statsCmd, statsOut(
		sline{id: "infra1", cpu: 1e6, sys: t0 + 2*sec, rx: 3000, tx: 1500, pids: 1, limit: 1 << 30},
		sline{id: "db1", cpu: 11 * sec, sys: t0 + 2*sec, mem: 100, limit: 1 << 30, br: 5000, bw: 2000, rx: 3000, tx: 1500, pids: 3, avg: 5},
		sline{id: "app1", cpu: 8 * sec, sys: t0 + 2*sec, mem: 50, limit: 1 << 31, rx: 3000, tx: 1500, pids: 2, avg: 2},
		sline{id: "solo1", cpu: 1*sec + sec/2, sys: t0 + 2*sec, limit: 1 << 30, noNet: true, pids: 1, avg: 1},
	))
	snap = snapshot(t, c)
	web := snap.Pods[1]
	app, db := web.Containers[0].Stats, web.Containers[1].Stats
	if !db.CPUCurrent || !near(db.CPUPercent, 50) || db.CPUAvg != 5 {
		t.Errorf("B db cpu = %+v", db)
	}
	if !near(db.BlockReadRate, 2000) || db.BlockWriteRate != 0 || !near(db.NetRxRate, 1000) || !near(db.NetTxRate, 500) {
		t.Errorf("B db rates = %+v", db)
	}
	if !app.CPUCurrent || !near(app.CPUPercent, 150) {
		t.Errorf("B app = %+v", app)
	}
	p := web.Stats
	if !p.CPUCurrent || !near(p.CPUPercent, 200) || !near(p.CPUAvg, 7) {
		t.Errorf("B pod cpu = %+v", p)
	}
	if !near(p.NetRxRate, 1000) || !near(p.NetTxRate, 500) || p.NetRx != 3000 {
		t.Errorf("B pod net = %+v (want max, not sum)", p)
	}
	if p.MemLimit != 1<<31 || !near(p.MemPercent, 150/float64(1<<31)*100) {
		t.Errorf("B pod mem = %d %v", p.MemLimit, p.MemPercent)
	}
	zeta := snap.Standalone[2].Stats
	if !zeta.CPUCurrent || !near(zeta.CPUPercent, 25) || zeta.NetRxRate != 0 {
		t.Errorf("B zeta = %+v", zeta)
	}
	h := snap.Host.Containers
	if !h.CPUCurrent || !near(h.CPUPercent, 225) || !near(h.NetRxRate, 1000) || !near(h.BlockReadRate, 2000) || h.PIDs != 7 {
		t.Errorf("B host = %+v", h)
	}

	// Sample C: db restarted (CPU time and counters went down).
	r.set(statsCmd, statsOut(
		sline{id: "infra1", cpu: 1e6, sys: t0 + 4*sec, rx: 5000, tx: 2500, pids: 1, limit: 1 << 30},
		sline{id: "db1", cpu: sec / 10, sys: t0 + 4*sec, mem: 10, limit: 1 << 30, br: 10, bw: 10, rx: 5000, tx: 2500, pids: 3, avg: 7},
		sline{id: "app1", cpu: 8 * sec, sys: t0 + 4*sec, mem: 50, limit: 1 << 31, rx: 5000, tx: 2500, pids: 2, avg: 2},
		sline{id: "solo1", cpu: 2 * sec, sys: t0 + 4*sec, limit: 1 << 30, noNet: true, pids: 1, avg: 1},
	))
	snap = snapshot(t, c)
	db = snap.Pods[1].Containers[1].Stats
	if db.CPUCurrent || db.CPUPercent != 7 || db.BlockReadRate != 0 || db.NetRxRate != 0 {
		t.Errorf("C restarted db = %+v", db)
	}
	if p := snap.Pods[1].Stats; p.CPUCurrent {
		t.Errorf("C pod current with a restarted member: %+v", p)
	}
	if app := snap.Pods[1].Containers[0].Stats; !app.CPUCurrent || app.CPUPercent != 0 {
		t.Errorf("C app = %+v", app)
	}

	// Sample D: deltas from the restarted base.
	r.set(statsCmd, statsOut(
		sline{id: "infra1", cpu: 1e6, sys: t0 + 5*sec, rx: 5000, tx: 2500, pids: 1, limit: 1 << 30},
		sline{id: "db1", cpu: sec/10 + sec/2, sys: t0 + 5*sec, mem: 10, limit: 1 << 30, br: 110, bw: 10, rx: 5000, tx: 2500, pids: 3, avg: 7},
		sline{id: "app1", cpu: 8 * sec, sys: t0 + 5*sec, mem: 50, limit: 1 << 31, rx: 5000, tx: 2500, pids: 2, avg: 2},
		sline{id: "solo1", cpu: 2 * sec, sys: t0 + 5*sec, limit: 1 << 30, noNet: true, pids: 1, avg: 1},
	))
	snap = snapshot(t, c)
	db = snap.Pods[1].Containers[1].Stats
	if !db.CPUCurrent || !near(db.CPUPercent, 50) || !near(db.BlockReadRate, 100) {
		t.Errorf("D db = %+v", db)
	}

	// Sample E: SystemNano didn't advance, so no delta.
	snap = snapshot(t, c)
	if db := snap.Pods[1].Containers[1].Stats; db.CPUCurrent || db.CPUPercent != 7 || db.BlockReadRate != 0 {
		t.Errorf("E db = %+v", db)
	}

	// Sample F: db stopped; its previous sample is pruned.
	r.set(statsCmd, statsOut(
		sline{id: "infra1", cpu: 1e6, sys: t0 + 6*sec, rx: 5000, tx: 2500, pids: 1, limit: 1 << 30},
		sline{id: "app1", cpu: 8 * sec, sys: t0 + 6*sec, mem: 50, limit: 1 << 31, rx: 5000, tx: 2500, pids: 2, avg: 2},
	))
	snap = snapshot(t, c)
	if db := snap.Pods[1].Containers[1].Stats; db != nil {
		t.Errorf("F db = %+v", db)
	}
	if p := snap.Pods[1].Stats; p == nil || p.PIDs != 3 || !p.CPUCurrent {
		t.Errorf("F pod = %+v", p)
	}
	c.stats.mu.Lock()
	_, hasDB := c.stats.prev["db1"]
	_, hasSolo := c.stats.prev["solo1"]
	n := len(c.stats.prev)
	c.stats.mu.Unlock()
	if hasDB || hasSolo || n != 2 {
		t.Errorf("prev samples not pruned: %d db=%v solo=%v", n, hasDB, hasSolo)
	}
}

func TestSnapshotStatsFailure(t *testing.T) {
	for name, setup := range map[string]func(r *fakeRunner){
		"error":    func(r *fakeRunner) { r.fail(statsCmd, errors.New("boom")) },
		"bad json": func(r *fakeRunner) { r.set(statsCmd, []byte("{not json")) },
	} {
		t.Run(name, func(t *testing.T) {
			r := fixtures(t)
			setup(r)
			snap := snapshot(t, statsClient(r))
			if len(snap.Pods) != 2 || len(snap.Standalone) != 3 {
				t.Fatalf("snapshot incomplete: %+v", snap)
			}
			for _, p := range snap.Pods {
				if p.Stats != nil {
					t.Errorf("pod %s stats = %+v", p.Name, p.Stats)
				}
				for _, ct := range p.Containers {
					if ct.Stats != nil {
						t.Errorf("%s stats = %+v", ct.Name, ct.Stats)
					}
				}
			}
			for _, ct := range snap.Standalone {
				if ct.Stats != nil {
					t.Errorf("%s stats = %+v", ct.Name, ct.Stats)
				}
			}
			if snap.Host.Containers != nil || snap.Host.NCPU == 0 || snap.Host.MemTotal == 0 {
				t.Errorf("host = %+v", snap.Host)
			}
		})
	}
}

func TestSnapshotStatsSkippedWhenNothingRuns(t *testing.T) {
	r := &fakeRunner{out: map[string][]byte{
		podCmd: []byte("[]"),
		psCmd:  []byte(`[{"Id":"x1","Names":["cache"],"State":"exited"}]`),
	}}
	snap := snapshot(t, statsClient(r))
	if n := r.count(statsCmd); n != 0 {
		t.Errorf("stats ran %d times without running containers", n)
	}
	if snap.Standalone[0].Stats != nil || snap.Host.Containers != nil {
		t.Errorf("stats without running containers: %+v", snap)
	}
}

func TestLookupID(t *testing.T) {
	m := map[string]int{"abcdef123": 1, "abc999": 2}
	tests := []struct {
		id   string
		want int
		ok   bool
	}{
		{"abcdef123", 1, true},
		{"abcdef", 1, true},          // truncated ID
		{"abcdef123456789", 1, true}, // truncated key
		{"abc", 0, false},            // ambiguous
		{"zzz", 0, false},
		{"", 0, false},
	}
	for _, tt := range tests {
		if got, ok := lookupID(m, tt.id); got != tt.want || ok != tt.ok {
			t.Errorf("%q: %d %v want %d %v", tt.id, got, ok, tt.want, tt.ok)
		}
	}
}

func TestParseMemTotal(t *testing.T) {
	if got := readMemTotal("testdata/meminfo"); got != 30279008*1024 {
		t.Errorf("fixture = %d", got)
	}
	if got := readMemTotal("testdata/does-not-exist"); got != 0 {
		t.Errorf("missing = %d", got)
	}
	for in, want := range map[string]uint64{
		"MemTotal: 1024 kB\n":                 1024 * 1024,
		"MemFree: 5 kB\nMemTotal:\t2048 kB\n": 2048 * 1024,
		"MemTotal: lots kB\n":                 0,
		"MemFree: 5 kB\n":                     0,
		"":                                    0,
	} {
		if got := parseMemTotal(strings.NewReader(in)); got != want {
			t.Errorf("%q = %d want %d", in, got, want)
		}
	}
}
