// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 UncleJS

package probe

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func addrOf(rawURL string) string {
	return strings.TrimPrefix(strings.TrimPrefix(rawURL, "http://"), "https://")
}

func TestResultMethods(t *testing.T) {
	tests := []struct {
		r        Result
		badge    string
		frontend bool
		scheme   string
	}{
		{Result{}, "…", false, "http"},
		{Result{Kind: Closed}, "closed", false, "http"},
		{Result{Kind: TCP}, "TCP", false, "http"},
		{Result{Kind: HTTP, StatusCode: 200}, "HTTP 200", true, "http"},
		{Result{Kind: HTTPS, StatusCode: 302}, "HTTPS 302", true, "https"},
	}
	for _, tt := range tests {
		if tt.r.Badge() != tt.badge || tt.r.Frontend() != tt.frontend || tt.r.Scheme() != tt.scheme {
			t.Errorf("%+v: %q %v %q", tt.r, tt.r.Badge(), tt.r.Frontend(), tt.r.Scheme())
		}
	}
}

// rawListener accepts connections and runs handle on each in a goroutine.
func rawListener(t *testing.T, handle func(net.Conn)) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go handle(c)
		}
	}()
	return ln.Addr().String()
}

func closedAddr(t *testing.T) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	a := ln.Addr().String()
	ln.Close()
	return a
}

func TestProbeKinds(t *testing.T) {
	httpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/login", http.StatusFound) // must not be followed
	}))
	defer httpSrv.Close()
	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(strings.Repeat("x", 1<<20))) // large body must not hang
	}))
	defer okSrv.Close()
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	}))
	defer tlsSrv.Close()

	silent := rawListener(t, func(c net.Conn) { // accepts, never answers
		time.Sleep(5 * time.Second)
		c.Close()
	})
	garbage := rawListener(t, func(c net.Conn) { // non-HTTP protocol banner
		c.Write([]byte("SSH-2.0-OpenSSH_9.9\r\n"))
		time.Sleep(50 * time.Millisecond)
		c.Close()
	})
	// Plain-HTTP 400 complaining about TLS, but TLS also fails: stays HTTP 400.
	fakeHint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte("The plain HTTP request was sent to HTTPS port"))
	}))
	defer fakeHint.Close()

	tests := []struct {
		name string
		addr string
		want Result
	}{
		{"http redirect", addrOf(httpSrv.URL), Result{Kind: HTTP, StatusCode: 302}},
		{"http big body", addrOf(okSrv.URL), Result{Kind: HTTP, StatusCode: 200}},
		{"https only", addrOf(tlsSrv.URL), Result{Kind: HTTPS, StatusCode: 418}},
		{"closed", closedAddr(t), Result{Kind: Closed}},
		{"silent tcp", silent, Result{Kind: TCP}},
		{"garbage tcp", garbage, Result{Kind: TCP}},
		{"400 hint but no tls", addrOf(fakeHint.URL), Result{Kind: HTTP, StatusCode: 400}},
	}
	p := New(300*time.Millisecond, time.Minute, 4)
	addrs := make([]string, 0, len(tests))
	for _, tt := range tests {
		addrs = append(addrs, tt.addr)
	}
	start := time.Now()
	got := p.Probe(context.Background(), addrs)
	if el := time.Since(start); el > 4*time.Second {
		t.Errorf("probing took %v", el)
	}
	for _, tt := range tests {
		r := got[tt.addr]
		if r.Kind != tt.want.Kind || r.StatusCode != tt.want.StatusCode {
			t.Errorf("%s: got %+v (%s) want %s", tt.name, r, r.Badge(), tt.want.Badge())
		}
		if r.Checked.IsZero() {
			t.Errorf("%s: Checked not set", tt.name)
		}
		if c, ok := p.Get(tt.addr); !ok || c != r {
			t.Errorf("%s: Get = %+v %v", tt.name, c, ok)
		}
	}
}

func TestProbeCacheAndDedupe(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
	}))
	defer srv.Close()
	a := addrOf(srv.URL)

	p := New(time.Second, time.Minute, 2)
	clock := time.Date(2026, 11, 11, 0, 0, 0, 0, time.UTC)
	p.now = func() time.Time { return clock }

	if _, ok := p.Get(a); ok {
		t.Fatal("cache should start empty")
	}
	r := p.Probe(context.Background(), []string{a, a, a})
	if len(r) != 1 || r[a].Kind != HTTP || hits.Load() != 1 {
		t.Fatalf("first probe: %+v hits=%d", r, hits.Load())
	}
	p.Probe(context.Background(), []string{a})
	if hits.Load() != 1 {
		t.Errorf("fresh cache should be reused, hits=%d", hits.Load())
	}
	clock = clock.Add(2 * time.Minute)
	p.Probe(context.Background(), []string{a})
	if hits.Load() != 2 {
		t.Errorf("stale cache should reprobe, hits=%d", hits.Load())
	}
}

func TestProbeCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	p := New(time.Second, time.Minute, 1)
	addr := closedAddr(t)
	r := p.Probe(ctx, []string{addr})
	if r[addr].Kind != Unknown {
		t.Errorf("cancelled probe = %+v", r[addr])
	}
	if _, ok := p.Get(addr); ok {
		t.Error("cancelled probe must not be cached")
	}
}
