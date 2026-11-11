// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 UncleJS

// Package probe checks what answers on a host:port (closed, raw TCP, HTTP or HTTPS).
package probe

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Kind is what was found listening on an address.
type Kind int

const (
	Unknown Kind = iota // not probed yet
	Closed              // nothing accepts connections
	TCP                 // accepts TCP but does not speak HTTP(S)
	HTTP
	HTTPS
)

// Result is the outcome of probing one address.
type Result struct {
	Kind       Kind
	StatusCode int // HTTP status for HTTP/HTTPS
	Checked    time.Time
}

// Badge is a short label: "…", "closed", "TCP", "HTTP 200", "HTTPS 302".
func (r Result) Badge() string {
	switch r.Kind {
	case Closed:
		return "closed"
	case TCP:
		return "TCP"
	case HTTP:
		return "HTTP " + strconv.Itoa(r.StatusCode)
	case HTTPS:
		return "HTTPS " + strconv.Itoa(r.StatusCode)
	default:
		return "…"
	}
}

// Frontend reports whether the address serves HTTP or HTTPS.
func (r Result) Frontend() bool { return r.Kind == HTTP || r.Kind == HTTPS }

// Scheme is "https" for HTTPS, else "http".
func (r Result) Scheme() string {
	if r.Kind == HTTPS {
		return "https"
	}
	return "http"
}

const maxBody = 4 << 10

// Phrases servers send when they get plain HTTP on a TLS port.
var httpsHints = []string{
	"http request to an https server",       // Go net/http
	"plain http request was sent to https",  // nginx
	"speaking plain http to an ssl-enabled", // Apache
	"this combination of host and port requires tls",
	"the plain http request was sent",
}

// Prober probes addresses with caching. It is safe for concurrent use.
type Prober struct {
	timeout time.Duration
	ttl     time.Duration
	workers int
	client  *http.Client
	now     func() time.Time

	mu    sync.Mutex
	cache map[string]Result
}

// New returns a Prober. timeout bounds each network step, results younger than
// ttl are reused, and up to workers addresses are probed at once.
func New(timeout, ttl time.Duration, workers int) *Prober {
	if timeout <= 0 {
		timeout = time.Second
	}
	if workers < 1 {
		workers = 1
	}
	tr := &http.Transport{
		Proxy:                  nil, // probe directly, never via a proxy
		DialContext:            (&net.Dialer{Timeout: timeout}).DialContext,
		TLSClientConfig:        &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // local probing of self-signed services
		TLSHandshakeTimeout:    timeout,
		ResponseHeaderTimeout:  timeout,
		DisableKeepAlives:      true,
		MaxResponseHeaderBytes: 64 << 10,
	}
	return &Prober{
		timeout: timeout,
		ttl:     ttl,
		workers: workers,
		client: &http.Client{
			Transport:     tr,
			Timeout:       2 * timeout,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		now:   time.Now,
		cache: map[string]Result{},
	}
}

// Get returns the cached result for addr, whatever its age.
func (p *Prober) Get(addr string) (Result, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	r, ok := p.cache[addr]
	return r, ok
}

// Probe returns results for addrs, probing those whose cached result is older
// than ttl (or missing). Duplicate addrs are probed once.
func (p *Prober) Probe(ctx context.Context, addrs []string) map[string]Result {
	out := make(map[string]Result, len(addrs))
	var todo []string
	now := p.now()
	p.mu.Lock()
	for _, a := range addrs {
		if _, done := out[a]; done {
			continue
		}
		if r, ok := p.cache[a]; ok && now.Sub(r.Checked) < p.ttl {
			out[a] = r
			continue
		}
		out[a] = Result{} // placeholder, marks as seen
		todo = append(todo, a)
	}
	p.mu.Unlock()
	if len(todo) == 0 {
		return out
	}

	jobs := make(chan string)
	var wg sync.WaitGroup
	var outMu sync.Mutex
	n := min(p.workers, len(todo))
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for a := range jobs {
				r := p.probeOne(ctx, a)
				if ctx.Err() != nil {
					// Cancelled: keep whatever we had cached, do not store a bogus result.
					r, _ = p.Get(a)
				} else {
					p.mu.Lock()
					p.cache[a] = r
					p.mu.Unlock()
				}
				outMu.Lock()
				out[a] = r
				outMu.Unlock()
			}
		}()
	}
feed:
	for _, a := range todo {
		select {
		case jobs <- a:
		case <-ctx.Done():
			break feed
		}
	}
	close(jobs)
	wg.Wait()
	// Addresses never handed to a worker keep their cached value if any.
	for _, a := range todo {
		if r := out[a]; r.Kind == Unknown {
			if c, ok := p.Get(a); ok {
				out[a] = c
			}
		}
	}
	return out
}

func (p *Prober) probeOne(ctx context.Context, addr string) Result {
	res := Result{Kind: Closed}
	d := net.Dialer{Timeout: p.timeout}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		res.Checked = p.now()
		return res
	}
	_ = conn.Close()

	res.Kind = TCP
	code, body, err := p.get(ctx, "http", addr)
	if err == nil {
		if code == http.StatusBadRequest && looksHTTPS(body) {
			if c2, _, err2 := p.get(ctx, "https", addr); err2 == nil {
				res.Kind, res.StatusCode = HTTPS, c2
				res.Checked = p.now()
				return res
			}
		}
		res.Kind, res.StatusCode = HTTP, code
	} else if c2, _, err2 := p.get(ctx, "https", addr); err2 == nil {
		res.Kind, res.StatusCode = HTTPS, c2
	}
	res.Checked = p.now()
	return res
}

func looksHTTPS(body []byte) bool {
	b := strings.ToLower(string(body))
	for _, h := range httpsHints {
		if strings.Contains(b, h) {
			return true
		}
	}
	return false
}

// get performs GET scheme://addr/ and returns the status and up to maxBody bytes of body.
func (p *Prober) get(ctx context.Context, scheme, addr string) (int, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*p.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, scheme+"://"+addr+"/", nil)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("User-Agent", "podmanTUI-probe")
	req.Close = true
	resp, err := p.client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	return resp.StatusCode, body, nil
}
