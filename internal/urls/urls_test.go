// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 UncleJS

package urls

import (
	"testing"

	"github.com/UncleJS/podmanTUI/internal/podman"
)

func TestHostMode(t *testing.T) {
	if Localhost.Next() != LAN || LAN.Next() != Hostname || Hostname.Next() != Localhost {
		t.Error("Next cycle wrong")
	}
	for m, want := range map[HostMode]string{Localhost: "localhost", LAN: "LAN", Hostname: "hostname"} {
		if m.String() != want {
			t.Errorf("%d.String() = %q", m, m.String())
		}
	}
}

func TestHostsFor(t *testing.T) {
	h := Hosts{LAN: "192.168.1.5", Hostname: "box"}
	tests := []struct {
		h    Hosts
		mode HostMode
		want string
	}{
		{h, Localhost, "localhost"},
		{h, LAN, "192.168.1.5"},
		{h, Hostname, "box"},
		{Hosts{}, LAN, "localhost"},
		{Hosts{}, Hostname, "localhost"},
	}
	for _, tt := range tests {
		if got := tt.h.For(tt.mode); got != tt.want {
			t.Errorf("For(%v) = %q want %q", tt.mode, got, tt.want)
		}
	}
}

func TestDetectHosts(t *testing.T) {
	h := DetectHosts() // must not panic; values depend on environment
	t.Logf("detected %+v", h)
}

func TestBuild(t *testing.T) {
	hosts := Hosts{LAN: "10.0.0.2", Hostname: "box"}
	https := func(p podman.Port) string {
		if p.HostPort == 8443 {
			return "https"
		}
		return ""
	}
	tests := []struct {
		name   string
		port   podman.Port
		mode   HostMode
		scheme func(podman.Port) string
		host   string
		url    string
		pinned bool
	}{
		{"all ifaces localhost", podman.Port{HostPort: 8080, Protocol: "tcp"}, Localhost, nil, "localhost", "http://localhost:8080/", false},
		{"0.0.0.0 lan", podman.Port{HostIP: "0.0.0.0", HostPort: 8080, Protocol: "tcp"}, LAN, nil, "10.0.0.2", "http://10.0.0.2:8080/", false},
		{":: hostname", podman.Port{HostIP: "::", HostPort: 80, Protocol: "tcp"}, Hostname, nil, "box", "http://box:80/", false},
		{"[::] all", podman.Port{HostIP: "[::]", HostPort: 80, Protocol: "tcp"}, Localhost, nil, "localhost", "http://localhost:80/", false},
		{"pinned v4", podman.Port{HostIP: "127.0.0.1", HostPort: 9000, Protocol: "tcp"}, LAN, nil, "127.0.0.1", "http://127.0.0.1:9000/", true},
		{"pinned v6", podman.Port{HostIP: "::1", HostPort: 9000, Protocol: "tcp"}, Hostname, nil, "[::1]", "http://[::1]:9000/", true},
		{"https scheme", podman.Port{HostPort: 8443, Protocol: "tcp"}, Localhost, https, "localhost", "https://localhost:8443/", false},
		{"empty scheme falls back", podman.Port{HostPort: 8080, Protocol: "tcp"}, Localhost, https, "localhost", "http://localhost:8080/", false},
		{"udp no url", podman.Port{HostPort: 53, Protocol: "udp"}, Localhost, nil, "localhost", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ls := Build([]podman.Port{tt.port}, tt.mode, hosts, tt.scheme)
			if len(ls) != 1 {
				t.Fatalf("len = %d", len(ls))
			}
			l := ls[0]
			if l.Host != tt.host || l.URL != tt.url || l.Pinned != tt.pinned || l.Port != tt.port {
				t.Errorf("got %+v", l)
			}
		})
	}
	if Build(nil, Localhost, hosts, nil) != nil {
		t.Error("Build(nil) should be nil")
	}
}

func TestProbeAddr(t *testing.T) {
	tests := []struct {
		port podman.Port
		want string
	}{
		{podman.Port{HostPort: 80}, "127.0.0.1:80"},
		{podman.Port{HostIP: "0.0.0.0", HostPort: 80}, "127.0.0.1:80"},
		{podman.Port{HostIP: "::", HostPort: 80}, "127.0.0.1:80"},
		{podman.Port{HostIP: "192.168.1.9", HostPort: 81}, "192.168.1.9:81"},
		{podman.Port{HostIP: "::1", HostPort: 82}, "[::1]:82"},
	}
	for _, tt := range tests {
		if got := ProbeAddr(tt.port); got != tt.want {
			t.Errorf("ProbeAddr(%+v) = %q want %q", tt.port, got, tt.want)
		}
	}
}
