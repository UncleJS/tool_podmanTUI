// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 UncleJS

// Package urls turns published ports into clickable URLs.
package urls

import (
	"net"
	"os"
	"strconv"
	"strings"

	"github.com/UncleJS/podmanTUI/internal/podman"
)

// HostMode selects which host name is used in URLs for unpinned ports.
type HostMode int

const (
	Localhost HostMode = iota
	LAN
	Hostname
)

// Next cycles Localhost -> LAN -> Hostname -> Localhost.
func (m HostMode) Next() HostMode {
	switch m {
	case Localhost:
		return LAN
	case LAN:
		return Hostname
	default:
		return Localhost
	}
}

func (m HostMode) String() string {
	switch m {
	case LAN:
		return "LAN"
	case Hostname:
		return "hostname"
	default:
		return "localhost"
	}
}

// Hosts holds the detected LAN IP and host name ("" when unknown).
type Hosts struct {
	LAN      string
	Hostname string
}

// DetectHosts finds the primary LAN IPv4 address and the host name.
func DetectHosts() Hosts {
	h := Hosts{LAN: detectLAN()}
	if name, err := os.Hostname(); err == nil {
		h.Hostname = name
	}
	return h
}

func detectLAN() string {
	// UDP "dial" sends no packets; it only picks the outbound source address.
	if c, err := net.Dial("udp", "192.0.2.1:9"); err == nil {
		defer c.Close()
		if a, ok := c.LocalAddr().(*net.UDPAddr); ok && a.IP != nil && !a.IP.IsLoopback() && !a.IP.IsUnspecified() {
			if v4 := a.IP.To4(); v4 != nil {
				return v4.String()
			}
		}
	}
	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := ifc.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			var ip net.IP
			switch v := a.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			if v4 := ip.To4(); v4 != nil && !v4.IsLoopback() && !v4.IsLinkLocalUnicast() {
				return v4.String()
			}
		}
	}
	return ""
}

// For returns the host to use for mode, falling back to "localhost".
func (h Hosts) For(mode HostMode) string {
	var s string
	switch mode {
	case LAN:
		s = h.LAN
	case Hostname:
		s = h.Hostname
	}
	if s == "" {
		return "localhost"
	}
	return s
}

// Link is a port with the host and URL to show for it.
type Link struct {
	Port   podman.Port
	Host   string // as used in the URL (IPv6 bracketed)
	URL    string // "" for udp
	Pinned bool   // port is bound to a specific IP, Host is that IP
}

// pinnedIP returns the specific bound IP, or "" if bound to all interfaces.
func pinnedIP(p podman.Port) string {
	ip := strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(p.HostIP), "["), "]")
	switch ip {
	case "", "0.0.0.0", "::":
		return ""
	}
	return ip
}

func urlHost(h string) string {
	if strings.Contains(h, ":") && !strings.HasPrefix(h, "[") {
		return "[" + h + "]"
	}
	return h
}

// Build creates Links for ports. scheme may be nil, meaning "http".
func Build(ports []podman.Port, mode HostMode, hosts Hosts, scheme func(podman.Port) string) []Link {
	if len(ports) == 0 {
		return nil
	}
	links := make([]Link, 0, len(ports))
	for _, p := range ports {
		l := Link{Port: p}
		if ip := pinnedIP(p); ip != "" {
			l.Pinned = true
			l.Host = urlHost(ip)
		} else {
			l.Host = urlHost(hosts.For(mode))
		}
		if !strings.EqualFold(p.Protocol, "udp") {
			s := "http"
			if scheme != nil {
				if v := scheme(p); v != "" {
					s = v
				}
			}
			l.URL = s + "://" + l.Host + ":" + strconv.Itoa(p.HostPort) + "/"
		}
		links = append(links, l)
	}
	return links
}

// ProbeAddr is the "host:port" to probe from this host: the bound IP when
// pinned, else 127.0.0.1.
func ProbeAddr(p podman.Port) string {
	host := pinnedIP(p)
	if host == "" {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, strconv.Itoa(p.HostPort))
}
