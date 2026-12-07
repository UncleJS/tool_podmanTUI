// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 UncleJS

package podman

import (
	"context"
	"reflect"
	"testing"
)

func TestParseInspectBinds(t *testing.T) {
	got := parseInspectBinds([]byte("aaa b b\nbbb\nError: no such container ccc\n\n"))
	if want := map[string]int{"aaa": 2, "bbb": 0}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
}

func TestFillBindsCachesByID(t *testing.T) {
	cmd := func(ids string) string { return "inspect --type container --format " + inspectBindsFormat + " " + ids }
	r := &fakeRunner{out: map[string][]byte{
		cmd("p1 s1"): []byte("p1 b\ns1\n"),
		cmd("s2"):    []byte("s2 b b\n"),
	}}
	c := NewClient(r)
	snap := Snapshot{
		Pods:       []Pod{{ID: "pod", Containers: []Container{{ID: "p1"}}}},
		Standalone: []Container{{ID: "s1"}},
	}
	c.fillBinds(context.Background(), &snap)
	if snap.Pods[0].Containers[0].Binds != 1 || snap.Standalone[0].Binds != 0 {
		t.Fatalf("binds %+v", snap)
	}
	// cached: no new call for known IDs, one for the new container
	snap.Standalone = append(snap.Standalone, Container{ID: "s2"})
	snap.Pods[0].Containers[0].Binds = 0
	c.fillBinds(context.Background(), &snap)
	if r.count(cmd("p1 s1")) != 1 || r.count(cmd("s2")) != 1 {
		t.Fatalf("calls %q", r.seen)
	}
	if snap.Pods[0].Containers[0].Binds != 1 || snap.Standalone[1].Binds != 2 {
		t.Fatalf("binds after cache %+v", snap)
	}
	// a removed container leaves the cache
	snap.Standalone = snap.Standalone[:1]
	c.fillBinds(context.Background(), &snap)
	if _, ok := c.bindCache["s2"]; ok {
		t.Fatal("s2 still cached")
	}
}
