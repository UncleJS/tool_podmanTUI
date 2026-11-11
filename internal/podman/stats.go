// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 UncleJS

package podman

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// statsArgs is the podman command for one stats sample of every running
// container, printed as one JSON object per line with raw numbers. (Plain
// `--format json` prints formatted strings instead.)
var statsArgs = []string{"stats", "--no-stream", "--format", "{{json .}}"}

// statsTimeout bounds the stats command.
const statsTimeout = 5 * time.Second

// statsEntry is one line of `podman stats --format '{{json .}}'`.
type statsEntry struct {
	ContainerID string                 `json:"ContainerID"`
	Name        string                 `json:"Name"`
	AvgCPU      float64                `json:"AvgCPU"`
	CPU         float64                `json:"CPU"`
	CPUNano     uint64                 `json:"CPUNano"`
	SystemNano  uint64                 `json:"SystemNano"`
	MemUsage    uint64                 `json:"MemUsage"`
	MemLimit    uint64                 `json:"MemLimit"`
	MemPerc     float64                `json:"MemPerc"`
	Network     map[string]statsNetDev `json:"Network"`
	BlockInput  uint64                 `json:"BlockInput"`
	BlockOutput uint64                 `json:"BlockOutput"`
	PIDs        uint64                 `json:"PIDs"`
}

type statsNetDev struct {
	RxBytes uint64 `json:"RxBytes"`
	TxBytes uint64 `json:"TxBytes"`
}

// statSample holds the cumulative counters of a container's last sample,
// used to compute the current CPU use and I/O rates of the next one.
type statSample struct {
	cpu, sys     uint64 // CPUNano, SystemNano (Unix ns wall clock)
	blkR, blkW   uint64
	netRx, netTx uint64
	hasNet       bool // Network had at least one interface
}

// statsCache is the per-Client state of fillStats.
type statsCache struct {
	mu   sync.Mutex
	prev map[string]statSample // full container ID -> last sample
}

// parseStats decodes podman stats output: JSON objects one per line, a JSON
// array of them, "null" or nothing.
func parseStats(out []byte) ([]statsEntry, error) {
	dec := json.NewDecoder(bytes.NewReader(out))
	var res []statsEntry
	for {
		var raw json.RawMessage
		if err := dec.Decode(&raw); err == io.EOF {
			return res, nil
		} else if err != nil {
			return nil, fmt.Errorf("decode stats json: %w", err)
		}
		raw = bytes.TrimSpace(raw)
		switch {
		case bytes.Equal(raw, []byte("null")):
		case len(raw) > 0 && raw[0] == '[':
			var list []statsEntry
			if err := json.Unmarshal(raw, &list); err != nil {
				return nil, fmt.Errorf("decode stats json: %w", err)
			}
			res = append(res, list...)
		default:
			var e statsEntry
			if err := json.Unmarshal(raw, &e); err != nil {
				return nil, fmt.Errorf("decode stats json: %w", err)
			}
			res = append(res, e)
		}
	}
}

func (e statsEntry) sample() statSample {
	s := statSample{cpu: e.CPUNano, sys: e.SystemNano, blkR: e.BlockInput, blkW: e.BlockOutput}
	for _, d := range e.Network {
		s.netRx += d.RxBytes
		s.netTx += d.TxBytes
		s.hasNet = true
	}
	return s
}

// toStats converts e, computing the current CPU use and rates against prev
// when it is an earlier sample of the same container run (ok).
func (e statsEntry) toStats(prev statSample, ok bool) *Stats {
	cur := e.sample()
	avg := e.AvgCPU
	if avg == 0 {
		avg = e.CPU
	}
	st := &Stats{
		CPUPercent: avg,
		CPUAvg:     avg,
		MemUsage:   e.MemUsage,
		MemLimit:   e.MemLimit,
		MemPercent: e.MemPerc,
		BlockRead:  e.BlockInput,
		BlockWrite: e.BlockOutput,
		NetRx:      cur.netRx,
		NetTx:      cur.netTx,
		PIDs:       int(e.PIDs),
	}
	if st.MemPercent == 0 && st.MemLimit > 0 {
		st.MemPercent = float64(st.MemUsage) / float64(st.MemLimit) * 100
	}
	// A restart resets the CPU time; a sample that isn't newer gives no rate.
	if !ok || cur.sys <= prev.sys || cur.cpu < prev.cpu {
		return st
	}
	dt := float64(cur.sys - prev.sys) // ns
	st.CPUPercent = float64(cur.cpu-prev.cpu) / dt * 100
	st.CPUCurrent = true
	rate := func(now, before uint64) float64 {
		if now < before {
			return 0 // counter reset
		}
		return float64(now-before) / (dt / 1e9)
	}
	st.BlockReadRate = rate(cur.blkR, prev.blkR)
	st.BlockWriteRate = rate(cur.blkW, prev.blkW)
	if prev.hasNet && cur.hasNet {
		st.NetRxRate = rate(cur.netRx, prev.netRx)
		st.NetTxRate = rate(cur.netTx, prev.netTx)
	}
	return st
}

// fillStats sets Snapshot.Host's CPU count and RAM size and, when a
// container is running, the Stats of containers and pods and
// Host.Containers from one `podman stats` sample. Errors leave Stats nil.
func (c *Client) fillStats(ctx context.Context, snap *Snapshot) {
	snap.Host.NCPU = runtime.NumCPU()
	if c.procRoot != "" {
		snap.Host.MemTotal = readMemTotal(filepath.Join(c.procRoot, "meminfo"))
	}
	if !anyRunning(snap) {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, statsTimeout)
	defer cancel()
	out, err := c.r.Run(ctx, statsArgs...)
	if err != nil {
		return
	}
	entries, err := parseStats(out)
	if err != nil {
		return
	}

	byID := make(map[string]*Stats, len(entries))
	c.stats.mu.Lock()
	next := make(map[string]statSample, len(entries)) // drops containers that are gone
	for _, e := range entries {
		if e.ContainerID == "" {
			continue
		}
		prev, ok := c.stats.prev[e.ContainerID]
		byID[e.ContainerID] = e.toStats(prev, ok)
		if cur := e.sample(); !ok || cur.sys > prev.sys || cur.cpu < prev.cpu {
			next[e.ContainerID] = cur
		} else {
			next[e.ContainerID] = prev // keep the newer sample of a concurrent refresh
		}
	}
	c.stats.prev = next
	c.stats.mu.Unlock()

	var host []*Stats
	for i := range snap.Pods {
		p := &snap.Pods[i]
		var parts []*Stats
		for j := range p.Containers {
			ct := &p.Containers[j]
			ct.Stats, _ = lookupID(byID, ct.ID)
			parts = append(parts, ct.Stats)
		}
		if p.InfraID != "" {
			infra, _ := lookupID(byID, p.InfraID)
			parts = append(parts, infra)
		}
		p.Stats = sumStats(parts, true)
		host = append(host, p.Stats)
	}
	for i := range snap.Standalone {
		ct := &snap.Standalone[i]
		ct.Stats, _ = lookupID(byID, ct.ID)
		host = append(host, ct.Stats)
	}
	if h := sumStats(host, false); h != nil {
		if snap.Host.MemTotal > 0 {
			h.MemLimit = snap.Host.MemTotal
			h.MemPercent = float64(h.MemUsage) / float64(h.MemLimit) * 100
		}
		snap.Host.Containers = h
	}
}

// anyRunning reports whether the snapshot has a running container or pod.
func anyRunning(snap *Snapshot) bool {
	running := func(s string) bool { return strings.EqualFold(s, "running") }
	for _, p := range snap.Pods {
		if running(p.Status) || strings.EqualFold(p.Status, "degraded") {
			return true
		}
		for _, ct := range p.Containers {
			if running(ct.State) {
				return true
			}
		}
	}
	for _, ct := range snap.Standalone {
		if running(ct.State) {
			return true
		}
	}
	return false
}

// sumStats adds up parts, skipping nil ones; nil when all are nil. CPUCurrent
// is set only when every part is current. MemLimit is the largest limit and
// MemPercent is recomputed from it. With sharedNet (members of one pod share
// a network namespace) the network fields are the largest of the parts
// instead of their sum.
func sumStats(parts []*Stats, sharedNet bool) *Stats {
	var sum *Stats
	for _, s := range parts {
		if s == nil {
			continue
		}
		if sum == nil {
			sum = &Stats{CPUCurrent: true}
		}
		sum.CPUPercent += s.CPUPercent
		sum.CPUAvg += s.CPUAvg
		sum.CPUCurrent = sum.CPUCurrent && s.CPUCurrent
		sum.MemUsage += s.MemUsage
		sum.MemLimit = max(sum.MemLimit, s.MemLimit)
		sum.BlockRead += s.BlockRead
		sum.BlockWrite += s.BlockWrite
		sum.BlockReadRate += s.BlockReadRate
		sum.BlockWriteRate += s.BlockWriteRate
		if sharedNet {
			sum.NetRx = max(sum.NetRx, s.NetRx)
			sum.NetTx = max(sum.NetTx, s.NetTx)
			sum.NetRxRate = max(sum.NetRxRate, s.NetRxRate)
			sum.NetTxRate = max(sum.NetTxRate, s.NetTxRate)
		} else {
			sum.NetRx += s.NetRx
			sum.NetTx += s.NetTx
			sum.NetRxRate += s.NetRxRate
			sum.NetTxRate += s.NetTxRate
		}
		sum.PIDs += s.PIDs
	}
	if sum != nil && sum.MemLimit > 0 {
		sum.MemPercent = float64(sum.MemUsage) / float64(sum.MemLimit) * 100
	}
	return sum
}

// lookupID returns m[id], or else the only entry whose key and id are a
// prefix of one another (a truncated ID on either side).
func lookupID[T any](m map[string]T, id string) (T, bool) {
	var zero T
	if id == "" {
		return zero, false
	}
	if v, ok := m[id]; ok {
		return v, true
	}
	var found T
	n := 0
	for k, v := range m {
		if k != "" && (strings.HasPrefix(k, id) || strings.HasPrefix(id, k)) {
			found = v
			n++
		}
	}
	if n != 1 {
		return zero, false
	}
	return found, true
}

// readMemTotal returns MemTotal from a /proc/meminfo file in bytes, 0 when
// unknown.
func readMemTotal(path string) uint64 {
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()
	return parseMemTotal(f)
}

func parseMemTotal(r io.Reader) uint64 {
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		rest, ok := strings.CutPrefix(sc.Text(), "MemTotal:")
		if !ok {
			continue
		}
		f := strings.Fields(rest)
		if len(f) == 0 {
			return 0
		}
		n, err := strconv.ParseUint(f[0], 10, 64)
		if err != nil {
			return 0
		}
		if len(f) > 1 && !strings.EqualFold(f[1], "kb") {
			return n // unit other than kB: assume bytes
		}
		return n * 1024
	}
	return 0
}
