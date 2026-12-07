// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 UncleJS

package podman

import (
	"strings"
	"testing"
)

const inspectFixture = `[
 {
  "Id": "web1",
  "Name": "demo-web",
  "RestartCount": 2,
  "State": {
   "Status": "running", "ExitCode": 0, "OOMKilled": false, "Error": "",
   "StartedAt": "2026-11-08T14:05:09.123456789Z",
   "FinishedAt": "0001-01-01T00:00:00Z",
   "Health": {"Status": "unhealthy", "FailingStreak": 3, "Log": [
     {"Start": "2026-11-08T14:06:00.1Z", "End": "2026-11-08T14:06:00.3Z", "ExitCode": 1, "Output": "refused\n"}
   ]}
  },
  "Config": {"Healthcheck": {"Test": ["CMD-SHELL", "wget -q -O /dev/null http://127.0.0.1/"]}},
  "HostConfig": {"NetworkMode": "container:infra1", "Tmpfs": {"/run/x": "size=1m,ro,nosuid", "/tmp": "size=16m"}},
  "NetworkSettings": {"Networks": null},
  "Mounts": [
   {"Type": "volume", "Name": "demo-data", "Source": "/home/u/.local/share/containers/storage/volumes/demo-data/_data", "Destination": "/usr/share/nginx/html", "RW": true, "Options": ["nosuid", "nodev", "rbind"]},
   {"Type": "tmpfs", "Source": "tmpfs", "Destination": "/tmp", "RW": true, "Options": ["size=16m"]},
   {"Type": "bind", "Source": "/etc/hosts.custom", "Destination": "/etc/extra", "RW": false, "Options": ["rbind"]}
  ]
 },
 {
  "Id": "infra1",
  "Name": "demo-infra",
  "State": {"Status": "running", "StartedAt": "2026-11-08T14:00:00Z"},
  "Config": {"Healthcheck": {"Test": ["NONE"]}},
  "HostConfig": {"NetworkMode": "bridge"},
  "NetworkSettings": {"Networks": {
   "zeta": {"IPAddress": "10.89.0.2", "IPPrefixLen": 24, "Gateway": "10.89.0.1", "MacAddress": "aa:bb", "Aliases": ["x"]},
   "alpha": {"IPAddress": "10.88.0.5", "IPPrefixLen": 16}
  }},
  "Mounts": []
 },
 {
  "Id": "starting1",
  "Name": "slow",
  "State": {"Status": "exited", "ExitCode": 137, "OOMKilled": true, "FinishedAt": "2026-11-08T15:00:00Z"},
  "Config": {"Healthcheck": {"Test": ["CMD", "true"]}},
  "HostConfig": {"NetworkMode": "pasta"}
 }
]`

func TestParseInspect(t *testing.T) {
	res, err := ParseInspect([]byte(inspectFixture))
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 3 {
		t.Fatalf("got %d entries", len(res))
	}
	web := res["web1"]
	if web.Name != "demo-web" || web.Status != "running" || web.RestartCount != 2 || web.NetworkMode != "container:infra1" {
		t.Fatalf("web state %+v", web)
	}
	if web.StartedAt.IsZero() || !web.FinishedAt.IsZero() {
		t.Fatalf("times %v %v", web.StartedAt, web.FinishedAt)
	}
	if len(web.Mounts) != 4 {
		t.Fatalf("mounts %+v", web.Mounts)
	}
	// sorted by destination
	if web.Mounts[0].Destination != "/etc/extra" || web.Mounts[0].Type != "bind" || web.Mounts[0].RW {
		t.Fatalf("bind mount %+v", web.Mounts[0])
	}
	// /run/x from HostConfig.Tmpfs; /tmp is in both and listed once
	if x := web.Mounts[1]; x.Destination != "/run/x" || x.Type != "tmpfs" || x.RW || strings.Join(x.Options, ",") != "size=1m,nosuid" {
		t.Fatalf("HostConfig tmpfs %+v", x)
	}
	if web.Mounts[2].Type != "tmpfs" || web.Mounts[3].Name != "demo-data" || !web.Mounts[3].RW {
		t.Fatalf("mounts %+v", web.Mounts)
	}
	if web.HealthCmd != "wget -q -O /dev/null http://127.0.0.1/" {
		t.Fatalf("health cmd %q", web.HealthCmd)
	}
	h := web.Health
	if h == nil || h.Status != "unhealthy" || h.FailingStreak != 3 || len(h.Log) != 1 || h.Log[0].ExitCode != 1 || h.Log[0].End.Sub(h.Log[0].Start).Milliseconds() != 200 {
		t.Fatalf("health %+v", h)
	}
	if len(web.Networks) != 0 {
		t.Fatalf("member networks %+v", web.Networks)
	}

	infra := res["infra1"]
	if infra.Health != nil || infra.HealthCmd != "" {
		t.Fatalf("NONE health check should be no check: %+v", infra.Health)
	}
	if len(infra.Networks) != 2 || infra.Networks[0].Name != "alpha" || infra.Networks[1].IP != "10.89.0.2" ||
		infra.Networks[1].PrefixLen != 24 || infra.Networks[1].Gateway != "10.89.0.1" || infra.Networks[1].MAC != "aa:bb" {
		t.Fatalf("networks %+v", infra.Networks)
	}

	slow := res["starting1"]
	if slow.ExitCode != 137 || !slow.OOMKilled || slow.FinishedAt.IsZero() {
		t.Fatalf("exited state %+v", slow)
	}
	if slow.Health == nil || slow.Health.Status != "starting" || slow.HealthCmd != "true" {
		t.Fatalf("check without state should be starting: %+v", slow.Health)
	}
}

func TestHealthFromStatus(t *testing.T) {
	for in, want := range map[string]string{
		"Up 14 hours (healthy)":    "healthy",
		"Up 2 minutes (unhealthy)": "unhealthy",
		"Up 3 seconds (starting)":  "starting",
		"Up 8 hours":               "",
		"Exited (0) 2 minutes ago": "",
		"":                         "",
	} {
		if got := HealthFromStatus(in); got != want {
			t.Errorf("HealthFromStatus(%q) = %q, want %q", in, got, want)
		}
	}
}
