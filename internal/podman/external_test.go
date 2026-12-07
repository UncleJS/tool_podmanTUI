// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 UncleJS

package podman

import (
	"context"
	"testing"
	"time"
)

const testVolPath = "/home/u/.local/share/containers/storage/volumes"

func TestParseInspectMounts(t *testing.T) {
	got := parseInspectMounts([]byte(`aaa [{"Type":"bind","Source":"/srv/my data","Destination":"/d"}]
bbb []
Error: no such container ccc
`))
	if len(got) != 2 || len(got["aaa"]) != 1 || got["aaa"][0].Source != "/srv/my data" || len(got["bbb"]) != 0 {
		t.Fatalf("got %+v", got)
	}
}

func TestExternal(t *testing.T) {
	e := extState{volPath: testVolPath, vols: map[string]volumeEntry{
		"plain":  {Name: "plain", Driver: "local", Mountpoint: testVolPath + "/plain/_data"},
		"device": {Name: "device", Driver: "local", Mountpoint: testVolPath + "/device/_data", Options: map[string]string{"device": "/srv/data", "o": "bind", "type": "none"}},
		"nfs":    {Name: "nfs", Driver: "local", Mountpoint: testVolPath + "/nfs/_data", Options: map[string]string{"device": ":/export", "type": "nfs"}},
		"plugin": {Name: "plugin", Driver: "rclone", Mountpoint: "/run/plugin/x"},
		"moved":  {Name: "moved", Driver: "local", Mountpoint: "/data/volumes/moved/_data"},
	}}
	for _, c := range []struct {
		typ, name, src string
		ext            bool
		host           string
	}{
		{"volume", "plain", testVolPath + "/plain/_data", false, ""},
		{"volume", "device", testVolPath + "/device/_data", true, "/srv/data"},
		{"volume", "nfs", testVolPath + "/nfs/_data", true, ":/export"},
		{"volume", "plugin", "/run/plugin/x", true, ""},
		{"volume", "moved", "/data/volumes/moved/_data", true, ""},
		{"volume", "unknown", "/x", false, ""},
		{"bind", "", "/etc/app.conf", true, ""},
		{"bind", "", testVolPath + "/plain/_data", false, ""},
		{"bind", "", testVolPath + "-other/x", true, ""},
		{"tmpfs", "", "tmpfs", false, ""},
	} {
		ext, host := e.external(c.typ, c.name, c.src)
		if ext != c.ext || host != c.host {
			t.Errorf("external(%s %s %s) = %v %q, want %v %q", c.typ, c.name, c.src, ext, host, c.ext, c.host)
		}
	}
}

func TestFillExternalCachesByID(t *testing.T) {
	cmd := func(ids string) string { return "inspect --type container --format " + inspectMountsFormat + " " + ids }
	const volsCmd = "volume ls --format json"
	r := &fakeRunner{out: map[string][]byte{
		"info --format {{.Store.VolumePath}}": []byte(testVolPath + "\n"),
		cmd("p1 s1"): []byte(`p1 [{"Type":"volume","Name":"plain","Source":"` + testVolPath + `/plain/_data"},{"Type":"bind","Source":"/srv"}]
s1 [{"Type":"volume","Name":"device","Source":"` + testVolPath + `/device/_data"}]
`),
		cmd("s2"): []byte(`s2 [{"Type":"tmpfs","Source":"tmpfs"}]`),
		volsCmd: []byte(`[{"Name":"plain","Driver":"local","Mountpoint":"` + testVolPath + `/plain/_data","Options":{}},
{"Name":"device","Driver":"local","Mountpoint":"` + testVolPath + `/device/_data","Options":{"device":"/srv/data","o":"bind","type":"none"}}]`),
	}}
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	c := NewClient(r)
	c.now = func() time.Time { return now }
	snap := Snapshot{
		Pods:       []Pod{{ID: "pod", Containers: []Container{{ID: "p1"}}}},
		Standalone: []Container{{ID: "s1"}},
	}
	c.fillExternal(context.Background(), &snap)
	if snap.Pods[0].Containers[0].External != 1 || snap.Standalone[0].External != 1 {
		t.Fatalf("external %+v", snap)
	}
	// cached: known IDs are not inspected again, the volume list is reused
	snap.Standalone = append(snap.Standalone, Container{ID: "s2"})
	c.fillExternal(context.Background(), &snap)
	if r.count(cmd("p1 s1")) != 1 || r.count(cmd("s2")) != 1 || r.count(volsCmd) != 1 {
		t.Fatalf("calls %q", r.seen)
	}
	if snap.Pods[0].Containers[0].External != 1 || snap.Standalone[1].External != 0 {
		t.Fatalf("external after cache %+v", snap)
	}
	// the volume list is read again after volumeTTL
	now = now.Add(volumeTTL + time.Second)
	c.fillExternal(context.Background(), &snap)
	if r.count(volsCmd) != 2 || r.count("info --format {{.Store.VolumePath}}") != 1 {
		t.Fatalf("calls %q", r.seen)
	}
	// a removed container leaves the cache
	snap.Standalone = snap.Standalone[:1]
	c.fillExternal(context.Background(), &snap)
	if _, ok := c.ext.mounts["s2"]; ok {
		t.Fatal("s2 still cached")
	}
}
