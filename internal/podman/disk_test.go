// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 UncleJS

package podman

import (
	"context"
	"errors"
	"os"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func init() {
	// Disk scans run synchronously in tests unless a test sets disk.start.
	startScanDefault = func(f func()) { f() }
}

const testGraphRoot = "/nonexistent/podmantui-test/storage"

func fakeStatfs(path string) (uint64, uint64, error) {
	if path != testGraphRoot {
		return 0, 0, errors.New("unexpected path " + path)
	}
	return 400, 1000, nil
}

func TestParseSize(t *testing.T) {
	tests := []struct {
		in   string
		want int64
		ok   bool
	}{
		{"0B", 0, true},
		{"12.16kB", 12160, true},
		{"1.38kB", 1380, true},
		{"169.7MB", 169700000, true},
		{"9.413GB", 9413000000, true},
		{"1.2TB", 1200000000000, true},
		{"512", 512, true},
		{"512B", 512, true},
		{"1KB", 1000, true},
		{"1KiB", 1024, true},
		{"1.5MiB", 1572864, true},
		{"2GiB", 2 << 30, true},
		{"10 MB", 10000000, true},
		{" 3kB ", 3000, true},
		{"", 0, false},
		{"B", 0, false},
		{"abc", 0, false},
		{"1XB", 0, false},
		{"1iB", 0, false},
		{"-1B", 0, false},
		{"1.2.3MB", 0, false},
	}
	for _, tt := range tests {
		got, ok := parseSize(tt.in)
		if got != tt.want || ok != tt.ok {
			t.Errorf("parseSize(%q) = %d %v want %d %v", tt.in, got, ok, tt.want, tt.ok)
		}
	}
}

func TestParseVolumeTable(t *testing.T) {
	out, err := os.ReadFile("testdata/system_df_v.txt")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int64{
		"web-db-data": 169700000,
		"web-shared":  12160,
		"zeta-cache":  1200000000,
		"unused-vol":  0,
	}
	if got := parseVolumeTable(out); !reflect.DeepEqual(got, want) {
		t.Errorf("got %v want %v", got, want)
	}

	for name, in := range map[string]string{
		"no section": "Images space usage:\n\nREPOSITORY  TAG  SIZE\nfoo  1  1MB\n",
		"no rows":    "Local Volumes space usage:\n\nVOLUME NAME  LINKS  SIZE\n",
		"empty":      "",
	} {
		if got := parseVolumeTable([]byte(in)); len(got) != 0 {
			t.Errorf("%s: %v", name, got)
		}
	}
	in := "Local Volumes space usage:\n\nVOLUME NAME   LINKS   SIZE\ncache   1   2kB\nbroken  1  ??\nlast  0  1MB"
	if got := parseVolumeTable([]byte(in)); !reflect.DeepEqual(got, map[string]int64{"cache": 2000, "last": 1000000}) {
		t.Errorf("no trailing newline: %v", got)
	}
}

func TestParseInspectVolumes(t *testing.T) {
	out, err := os.ReadFile("testdata/inspect_volumes.txt")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{
		"infra1": nil,
		"db1":    {"web-shared", "web-db-data"},
		"app1":   {"web-shared", "app-certs"},
		"solo1":  {"zeta-cache"},
		"solo2":  nil,
	}
	if got := parseInspectVolumes(append(out, "\n\n"...)); !reflect.DeepEqual(got, want) {
		t.Errorf("got %v want %v", got, want)
	}
}

func TestDiskScan(t *testing.T) {
	r := fixtures(t)
	c := statsClient(r)
	c.disk.statfs = fakeStatfs
	t0 := time.Date(2026, 11, 11, 10, 0, 0, 0, time.UTC)
	now := t0
	c.now = func() time.Time { return now }

	snap := snapshot(t, c)
	web := snap.Pods[1]
	app, db := web.Containers[0].Disk, web.Containers[1].Disk
	if db == nil || app == nil {
		t.Fatalf("db %+v app %+v", db, app)
	}
	wantDB := &DiskUsage{RW: 12048, RootFS: 339333817, Scanned: t0, Volumes: []VolumeUsage{
		{Name: "web-db-data", Size: 169700000}, {Name: "web-shared", Size: 12160},
	}}
	if !reflect.DeepEqual(db, wantDB) {
		t.Errorf("db = %+v", db)
	}
	if got := db.Total(); got != 12048+169700000+12160 {
		t.Errorf("db total = %d", got)
	}
	wantApp := []VolumeUsage{{Name: "app-certs", Size: -1}, {Name: "web-shared", Size: 12160}}
	if !reflect.DeepEqual(app.Volumes, wantApp) || app.Total() != 106503599+12160 {
		t.Errorf("app = %+v total %d", app, app.Total())
	}

	pd := web.Disk
	wantPod := &DiskUsage{RW: 12048 + 106503599, RootFS: 339333817 + 224893088, Scanned: t0, Volumes: []VolumeUsage{
		{Name: "app-certs", Size: -1}, {Name: "web-db-data", Size: 169700000}, {Name: "web-shared", Size: 12160},
	}}
	if !reflect.DeepEqual(pd, wantPod) {
		t.Errorf("pod = %+v", pd)
	}
	if got := pd.Total(); got != 12048+106503599+169700000+12160 {
		t.Errorf("pod total = %d (shared volume counted twice?)", got)
	}
	if snap.Pods[0].Disk != nil {
		t.Errorf("empty pod disk = %+v", snap.Pods[0].Disk)
	}

	beta, gamma, zeta := snap.Standalone[0], snap.Standalone[1], snap.Standalone[2]
	if beta.Disk == nil || beta.Disk.RW != 0 || beta.Disk.Volumes != nil {
		t.Errorf("beta (Size null) = %+v", beta.Disk)
	}
	if gamma.Disk != nil {
		t.Errorf("gamma not in the scan, disk = %+v", gamma.Disk)
	}
	if zeta.Disk == nil || zeta.Disk.Total() != 1240420+1200000000 {
		t.Errorf("zeta = %+v", zeta.Disk)
	}

	h := snap.Host
	if h.ImagesSize != 705600000 || h.ContainersSize != 107756067 || h.VolumesSize != 1369712160 ||
		h.FSUsed != 400 || h.FSTotal != 1000 || !h.Scanned.Equal(t0) {
		t.Errorf("host = %+v", h)
	}

	// Snapshots get their own copies.
	db.Volumes[0].Name = "changed"
	if v := snapshot(t, c).Pods[1].Containers[1].Disk.Volumes[0].Name; v != "web-db-data" {
		t.Errorf("cached result modified through a snapshot: %q", v)
	}

	scans := func() int { return r.count(psSizeCmd) }
	scanned := func() time.Time { return snapshot(t, c).Pods[1].Containers[1].Disk.Scanned }

	// Within the interval no new scan runs.
	now = t0.Add(30 * time.Second)
	if s := scanned(); !s.Equal(t0) || scans() != 1 {
		t.Errorf("30 s: scans %d scanned %v", scans(), s)
	}
	t1 := t0.Add(61 * time.Second)
	now = t1
	if s := scanned(); !s.Equal(t1) || scans() != 2 {
		t.Errorf("61 s: scans %d scanned %v", scans(), s)
	}

	// A failed scan keeps the previous result and isn't retried right away.
	r.fail(dfvCmd, errors.New("boom"))
	now = t1.Add(61 * time.Second)
	if s := scanned(); !s.Equal(t1) || scans() != 3 {
		t.Errorf("failed scan: scans %d scanned %v", scans(), s)
	}
	now = now.Add(30 * time.Second)
	if s := scanned(); !s.Equal(t1) || scans() != 3 {
		t.Errorf("after failure: scans %d scanned %v", scans(), s)
	}
	r.fail(dfvCmd, nil)
	now = now.Add(31 * time.Second)
	if s := scanned(); !s.Equal(now) || scans() != 4 {
		t.Errorf("retry: scans %d scanned %v want %v", scans(), s, now)
	}
	if n := r.count(infoCmd); n != 1 {
		t.Errorf("graph root looked up %d times, want 1", n)
	}
}

func TestDiskScanNoContainers(t *testing.T) {
	r := &fakeRunner{out: map[string][]byte{podCmd: []byte("[]"), psCmd: []byte("[]"), psSizeCmd: []byte("[]")}}
	c := statsClient(r)
	c.disk.statfs = fakeStatfs
	snap := snapshot(t, c)
	for _, s := range r.seen {
		if strings.HasPrefix(s, "inspect ") {
			t.Errorf("inspect ran without containers: %q", s)
		}
	}
	if snap.Host.Scanned.IsZero() {
		t.Error("scan without containers did not finish")
	}
}

// blockRunner holds the ps --size command until release is closed.
type blockRunner struct {
	*fakeRunner
	release chan struct{}
	started atomic.Int32
}

func (b *blockRunner) Run(ctx context.Context, args ...string) ([]byte, error) {
	if strings.Join(args, " ") == psSizeCmd {
		b.started.Add(1)
		<-b.release
	}
	return b.fakeRunner.Run(ctx, args...)
}

func TestDiskScanDoesNotBlock(t *testing.T) {
	br := &blockRunner{fakeRunner: fixtures(t), release: make(chan struct{})}
	c := NewClient(br)
	c.procRoot = ""
	c.disk.statfs = fakeStatfs
	c.disk.start = func(f func()) { go f() }
	now := time.Date(2026, 11, 11, 10, 0, 0, 0, time.UTC)
	c.now = func() time.Time { return now }

	snap := func() Snapshot {
		t.Helper()
		done := make(chan Snapshot, 1)
		go func() {
			s, err := c.Snapshot(context.Background())
			if err != nil {
				t.Error(err)
			}
			done <- s
		}()
		select {
		case s := <-done:
			return s
		case <-time.After(5 * time.Second):
			close(br.release)
			t.Fatal("Snapshot waited for the disk scan")
			return Snapshot{}
		}
	}

	if s := snap(); s.Pods[1].Containers[1].Disk != nil || !s.Host.Scanned.IsZero() {
		t.Errorf("disk before the first scan finished: %+v", s.Host)
	}
	now = now.Add(5 * time.Minute)
	snap() // the first scan is still in flight: no second one
	deadline := time.Now().Add(5 * time.Second)
	for br.started.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if n := br.started.Load(); n != 1 {
		t.Errorf("%d scans started, want 1", n)
	}

	close(br.release)
	for {
		c.disk.mu.Lock()
		done := c.disk.result != nil && !c.disk.running
		c.disk.mu.Unlock()
		if done {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("scan did not finish")
		}
		time.Sleep(time.Millisecond)
	}
	s := snap()
	if d := s.Pods[1].Containers[1].Disk; d == nil || d.RW != 12048 {
		t.Errorf("disk after the scan = %+v", d)
	}
}
