// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 UncleJS

package podman

import (
	"bytes"
	"context"
	"reflect"
	"sort"
	"testing"
	"time"
)

func TestSnapshotDescriptions(t *testing.T) {
	r := fixtures(t)
	clock := newClock()
	descs := map[string]string{
		"web-pod.service": "Web stack pod",
		"web-app.service": "Web proxy",
		"web-db.service":  "web-db", // systemd fallback-like: equal to the name, ignored
		"zeta.service":    "zeta.service",
	}
	var calls [][]string
	c := NewClient(r).WithUnitDescriber(func(_ context.Context, units []string) map[string]string {
		got := append([]string(nil), units...)
		sort.Strings(got)
		calls = append(calls, got)
		if descs == nil {
			return nil
		}
		out := make(map[string]string)
		for _, u := range units {
			if d, ok := descs[u]; ok {
				out[u] = d
			}
		}
		return out
	})
	c.procRoot = ""
	c.now = clock.now
	snapshot := func() Snapshot {
		t.Helper()
		snap, err := c.Snapshot(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return snap
	}
	check := func(snap Snapshot, pod, app, db, zeta string) {
		t.Helper()
		web := snap.Pods[1]
		got := []string{web.Description, web.Containers[0].Description, web.Containers[1].Description, snap.Standalone[2].Description}
		if want := []string{pod, app, db, zeta}; !reflect.DeepEqual(got, want) {
			t.Errorf("descriptions = %q want %q", got, want)
		}
		if snap.Pods[0].Description != "" || snap.Standalone[0].Description != "" {
			t.Errorf("unit-less objects got a description")
		}
	}
	wantCalls := func(want ...[]string) {
		t.Helper()
		if !reflect.DeepEqual(calls, want) {
			t.Errorf("describer calls = %q want %q", calls, want)
		}
	}
	all3 := []string{"web-app.service", "web-db.service", "web-pod.service"}

	check(snapshot(), "Web stack pod", "Web proxy", "", "")
	wantCalls(all3)

	// Cached within the refresh interval.
	clock.advance(10 * time.Second)
	descs["web-pod.service"] = "Renamed pod"
	check(snapshot(), "Web stack pod", "Web proxy", "", "")
	wantCalls(all3)

	// A new unit triggers a lookup of just that unit.
	r.out[psCmd] = bytes.Replace(r.out[psCmd], []byte(`{"traefik.enable": "true"}`),
		[]byte(`{"traefik.enable": "true", "PODMAN_SYSTEMD_UNIT": "zeta.service"}`), 1)
	clock.advance(10 * time.Second)
	check(snapshot(), "Web stack pod", "Web proxy", "", "")
	wantCalls(all3, []string{"zeta.service"})

	// Every 60 s all units are fetched again.
	clock.advance(41 * time.Second)
	check(snapshot(), "Renamed pod", "Web proxy", "", "")
	wantCalls(all3, []string{"zeta.service"}, append(all3, "zeta.service"))

	// A failing describer keeps the known descriptions until the next refresh.
	descs = nil
	clock.advance(unitRefresh)
	check(snapshot(), "Renamed pod", "Web proxy", "", "")
	clock.advance(time.Second)
	check(snapshot(), "Renamed pod", "Web proxy", "", "")
	if len(calls) != 4 {
		t.Errorf("describer called %d times, want 4", len(calls))
	}

	// Units that are gone are dropped from the cache.
	r.out[psCmd] = []byte("[]")
	snapshot()
	if !reflect.DeepEqual(c.unitDesc, map[string]string{"web-pod.service": "Renamed pod"}) {
		t.Errorf("cache = %q", c.unitDesc)
	}
}

func TestSnapshotNoDescriber(t *testing.T) {
	c := NewClient(fixtures(t))
	c.procRoot = ""
	snap, err := c.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if snap.Pods[1].Description != "" || snap.Pods[1].Containers[0].Description != "" {
		t.Error("description without describer")
	}
}

func TestCleanDescription(t *testing.T) {
	for _, tt := range []struct{ unit, desc, want string }{
		{"a.service", "a.service", ""},
		{"a.service", "a", ""},
		{"a", "a.service", ""},
		{"a.service", "  ", ""},
		{"a.service", " My app ", "My app"},
	} {
		if got := cleanDescription(tt.unit, tt.desc); got != tt.want {
			t.Errorf("cleanDescription(%q, %q) = %q want %q", tt.unit, tt.desc, got, tt.want)
		}
	}
}

func TestParseUnitShow(t *testing.T) {
	out := []byte("Id=prod_pegxit_forgejo.service\nDescription=Pegxit Forgejo (prod_pegxit)\n\n" +
		"Id=prod_pegxit-pod.service\r\nDescription=Pod a=b\r\n\r\n" +
		"Description=no id\n\n" +
		"Id=nodesc.service\n\n" +
		"Id=empty.service\nDescription=\n\n" +
		"Description=Desc first\nId=last.service")
	want := map[string]string{
		"prod_pegxit_forgejo.service": "Pegxit Forgejo (prod_pegxit)",
		"prod_pegxit-pod.service":     "Pod a=b",
		"empty.service":               "",
		"last.service":                "Desc first",
	}
	if got := parseUnitShow(out); !reflect.DeepEqual(got, want) {
		t.Errorf("parseUnitShow = %q\nwant %q", got, want)
	}
	if got := parseUnitShow(nil); len(got) != 0 {
		t.Errorf("parseUnitShow(nil) = %q", got)
	}
}

func TestSystemctlDescriberNoUnits(t *testing.T) {
	if got := SystemctlDescriber(context.Background(), nil); got != nil {
		t.Errorf("got %q", got)
	}
}
