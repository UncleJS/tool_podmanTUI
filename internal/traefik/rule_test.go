// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 UncleJS

package traefik

import (
	"reflect"
	"testing"
)

func TestParseRule(t *testing.T) {
	pre := func(v string) PathMatch { return PathMatch{Value: v, Prefix: true} }
	exact := func(v string) PathMatch { return PathMatch{Value: v} }
	cases := []struct {
		rule  string
		hosts []string
		paths []PathMatch
	}{
		{"", nil, nil},
		{"Host(`a.test`)", []string{"a.test"}, nil},
		{"Host(`a`, `b`)", []string{"a", "b"}, nil},
		{"Host(`a`) || Host(`b`) || Host(`a`)", []string{"a", "b"}, nil},
		{"PathPrefix(`/`) && !PathPrefix(`/api`) && !PathPrefix(`/panel`)", nil, []PathMatch{pre("/")}},
		{"!(Host(`x`) || PathPrefix(`/no`)) && Path(`/yes`)", nil, []PathMatch{exact("/yes")}},
		{"!!Host(`double`)", []string{"double"}, nil},
		{"((Host(`a`) && (PathPrefix(`/b`) || Path(`/c`))))", []string{"a"}, []PathMatch{pre("/b"), exact("/c")}},
		{"Host(`h`) && Query(`client_id`, `forgejo`) && Method(`GET`) && Header(`X`, `y`) && ClientIP(`10.0.0.0/8`)", []string{"h"}, nil},
		{"HostRegexp(`^.+\\.example\\.com$`) && PathPrefix(`/r`)", nil, []PathMatch{pre("/r")}},
		{"HostSNI(`*`)", nil, nil},
		{"HostSNI(`db.test`)", []string{"db.test"}, nil},
		{`Host("dq.test") && PathPrefix("/a\"b")`, []string{"dq.test"}, []PathMatch{pre(`/a"b`)}},
		{"Host('sq.test')", []string{"sq.test"}, nil},
		{"  Host ( `sp.test` ,`sp2.test` )\n\t&&\tPath( `/x` )  ", []string{"sp.test", "sp2.test"}, []PathMatch{exact("/x")}},
		{"Path(`/p`) || PathPrefix(`/p`) || Path(`/p`)", nil, []PathMatch{exact("/p"), pre("/p")}},
		{"PathPrefix(`/with)paren`) && Host(`k`)", []string{"k"}, []PathMatch{pre("/with)paren")}},
		{"host(`lower`) && pathprefix(`/l`)", []string{"lower"}, []PathMatch{pre("/l")}},
		{"PathRegexp(`^/re`)", nil, nil},
		// Malformed rules give what can be read, without hanging.
		{"Host(`a`)) && Host(`b`", []string{"a", "b"}, nil},
		{"&& || ! ( ) Host(`z`) !", []string{"z"}, nil},
		{"Host(`unterminated", []string{"unterminated"}, nil},
		{"garbage words", nil, nil},
	}
	for _, tc := range cases {
		hosts, paths := parseRule(tc.rule)
		if !reflect.DeepEqual(hosts, tc.hosts) || !reflect.DeepEqual(paths, tc.paths) {
			t.Errorf("parseRule(%q) = %v, %v; want %v, %v", tc.rule, hosts, paths, tc.hosts, tc.paths)
		}
	}
}

func TestParseAddress(t *testing.T) {
	cases := []struct {
		addr  string
		port  int
		proto string
	}{
		{":39043", 39043, "tcp"},
		{"0.0.0.0:80", 80, "tcp"},
		{"[::]:443", 443, "tcp"},
		{":53/udp", 53, "udp"},
		{":53/UDP", 53, "udp"},
		{":8080/tcp", 8080, "tcp"},
		{"bad", 0, "tcp"},
	}
	for _, tc := range cases {
		if port, proto := parseAddress(tc.addr); port != tc.port || proto != tc.proto {
			t.Errorf("parseAddress(%q) = %d %s", tc.addr, port, proto)
		}
	}
}

func TestParseFlags(t *testing.T) {
	got := parseFlags([]string{"traefik", "--a=1", "-b", "2", "--c", "--d", "--e=x=y", "word"})
	want := []cliFlag{{"a", "1"}, {"b", "2"}, {"c", "true"}, {"d", "true"}, {"e", "x=y"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("parseFlags = %+v", got)
	}
}
