// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 UncleJS

package podman

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	// diskInterval is how often the disk usage is measured again; failed
	// scans are retried after the same time.
	diskInterval = 60 * time.Second
	// diskTimeout bounds one whole background scan.
	diskTimeout = 20 * time.Second
)

// inspectVolumesFormat prints "<id> <volume names...>" per container.
const inspectVolumesFormat = `{{.Id}}{{range .Mounts}}{{if eq .Type "volume"}} {{.Name}}{{end}}{{end}}`

// startScanDefault runs a disk scan; tests make it synchronous.
var startScanDefault = func(f func()) { go f() }

// diskScanner measures disk usage in the background and keeps the latest
// finished result. The zero value is ready to use.
type diskScanner struct {
	mu        sync.Mutex
	running   bool      // a scan is in flight
	started   time.Time // when the last scan started
	result    *diskResult
	graphRoot string // podman's graph root, "" until known

	start  func(f func())                                    // runs f; nil uses startScanDefault
	statfs func(path string) (used, total uint64, err error) // nil uses statfsPath
}

// diskResult is one finished scan. It is not modified after it is stored.
type diskResult struct {
	at   time.Time
	ctrs map[string]*DiskUsage // full container ID -> usage

	images, containers, volumes int64 // podman system df
	fsUsed, fsTotal             uint64
}

type psSizeEntry struct {
	ID   string `json:"Id"`
	Size *struct {
		RootFS int64 `json:"rootFsSize"`
		RW     int64 `json:"rwSize"`
	} `json:"Size"`
}

type dfEntry struct {
	Type    string `json:"Type"`
	RawSize int64  `json:"RawSize"`
}

// fillDisk starts a background disk scan when the last one is older than
// diskInterval and none is running, then attaches the latest finished
// result to snap. It never waits for a scan.
func (c *Client) fillDisk(ctx context.Context, snap *Snapshot) {
	c.maybeScanDisk(ctx)
	d := &c.disk
	d.mu.Lock()
	res := d.result
	d.mu.Unlock()
	if res != nil {
		res.attach(snap)
	}
}

func (c *Client) maybeScanDisk(ctx context.Context) {
	d := &c.disk
	d.mu.Lock()
	now := c.now()
	if d.running || (!d.started.IsZero() && now.Sub(d.started) < diskInterval && !now.Before(d.started)) {
		d.mu.Unlock()
		return
	}
	d.running, d.started = true, now
	start := d.start
	d.mu.Unlock()
	if start == nil {
		start = startScanDefault
	}
	sctx := context.WithoutCancel(ctx) // the scan outlives the refresh that started it
	start(func() {
		ctx, cancel := context.WithTimeout(sctx, diskTimeout)
		defer cancel()
		res, err := c.scanDisk(ctx)
		d.mu.Lock()
		defer d.mu.Unlock()
		d.running = false
		if err == nil {
			d.result = res // a failed scan keeps the previous result
		}
	})
}

// scanDisk runs the read-only podman commands for one disk usage scan.
func (c *Client) scanDisk(ctx context.Context) (*diskResult, error) {
	psOut, err := c.r.Run(ctx, "ps", "-a", "--size", "--format", "json")
	if err != nil {
		return nil, err
	}
	entries, err := decodeList[psSizeEntry](psOut, "ps --size")
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, e := range entries {
		if e.ID != "" {
			ids = append(ids, e.ID)
		}
	}
	var mounts map[string][]string
	if len(ids) > 0 {
		args := append([]string{"inspect", "--type", "container", "--format", inspectVolumesFormat}, ids...)
		out, err := c.r.Run(ctx, args...)
		mounts = parseInspectVolumes(out)
		if err != nil && len(mounts) == 0 { // a container removed meanwhile still leaves the others
			return nil, err
		}
	}
	dfvOut, err := c.r.Run(ctx, "system", "df", "-v")
	if err != nil {
		return nil, err
	}
	volSizes := parseVolumeTable(dfvOut)
	dfOut, err := c.r.Run(ctx, "system", "df", "--format", "json")
	if err != nil {
		return nil, err
	}
	totals, err := decodeList[dfEntry](dfOut, "system df")
	if err != nil {
		return nil, err
	}

	res := &diskResult{ctrs: make(map[string]*DiskUsage, len(entries))}
	for _, t := range totals {
		switch t.Type {
		case "Images":
			res.images = t.RawSize
		case "Containers":
			res.containers = t.RawSize
		case "Local Volumes":
			res.volumes = t.RawSize
		}
	}
	if root := c.graphRoot(ctx); root != "" {
		statfs := c.disk.statfs
		if statfs == nil {
			statfs = statfsPath
		}
		if used, total, err := statfs(root); err == nil {
			res.fsUsed, res.fsTotal = used, total
		}
	}
	res.at = c.now()
	for _, e := range entries {
		if e.ID == "" {
			continue
		}
		du := &DiskUsage{Scanned: res.at}
		if e.Size != nil {
			du.RW, du.RootFS = e.Size.RW, e.Size.RootFS
		}
		names, _ := lookupID(mounts, e.ID)
		for _, n := range names {
			size, ok := volSizes[n]
			if !ok {
				size = -1
			}
			du.Volumes = append(du.Volumes, VolumeUsage{Name: n, Size: size})
		}
		du.Volumes = sortVolumes(du.Volumes)
		res.ctrs[e.ID] = du
	}
	return res, nil
}

// graphRoot returns podman's graph root, asking podman once.
func (c *Client) graphRoot(ctx context.Context) string {
	d := &c.disk
	d.mu.Lock()
	root := d.graphRoot
	d.mu.Unlock()
	if root != "" {
		return root
	}
	out, err := c.r.Run(ctx, "info", "--format", "{{.Store.GraphRoot}}")
	if err != nil {
		return ""
	}
	root = strings.TrimSpace(string(out))
	d.mu.Lock()
	d.graphRoot = root
	d.mu.Unlock()
	return root
}

// statfsPath returns the used and total bytes of the filesystem holding path.
func statfsPath(path string) (used, total uint64, err error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, 0, err
	}
	bs := uint64(st.Bsize)
	return (st.Blocks - st.Bfree) * bs, st.Blocks * bs, nil
}

// attach sets Container.Disk, Pod.Disk and the Host storage fields of snap.
// Every snapshot gets its own copies.
func (r *diskResult) attach(snap *Snapshot) {
	get := func(id string) *DiskUsage {
		du, ok := lookupID(r.ctrs, id)
		if !ok || du == nil {
			return nil
		}
		cp := *du
		cp.Volumes = slices.Clone(du.Volumes)
		return &cp
	}
	for i := range snap.Pods {
		p := &snap.Pods[i]
		var parts []*DiskUsage
		for j := range p.Containers {
			ct := &p.Containers[j]
			ct.Disk = get(ct.ID)
			parts = append(parts, ct.Disk)
		}
		if p.InfraID != "" {
			parts = append(parts, get(p.InfraID))
		}
		p.Disk = sumDisk(parts, r.at)
	}
	for i := range snap.Standalone {
		snap.Standalone[i].Disk = get(snap.Standalone[i].ID)
	}
	h := &snap.Host
	h.ImagesSize, h.ContainersSize, h.VolumesSize = r.images, r.containers, r.volumes
	h.FSUsed, h.FSTotal = r.fsUsed, r.fsTotal
	h.Scanned = r.at
}

// sumDisk adds up parts (nil ones skipped), counting each volume once; nil
// when all are nil.
func sumDisk(parts []*DiskUsage, at time.Time) *DiskUsage {
	var sum *DiskUsage
	seen := make(map[string]struct{})
	for _, d := range parts {
		if d == nil {
			continue
		}
		if sum == nil {
			sum = &DiskUsage{Scanned: at}
		}
		sum.RW += d.RW
		sum.RootFS += d.RootFS
		for _, v := range d.Volumes {
			if _, ok := seen[v.Name]; !ok {
				seen[v.Name] = struct{}{}
				sum.Volumes = append(sum.Volumes, v)
			}
		}
	}
	if sum != nil {
		sum.Volumes = sortVolumes(sum.Volumes)
	}
	return sum
}

// sortVolumes sorts vs by name and drops repeated names.
func sortVolumes(vs []VolumeUsage) []VolumeUsage {
	slices.SortStableFunc(vs, func(a, b VolumeUsage) int { return strings.Compare(a.Name, b.Name) })
	return slices.CompactFunc(vs, func(a, b VolumeUsage) bool { return a.Name == b.Name })
}

// parseInspectVolumes parses lines of "<id> <volume names...>" into
// id -> volume names.
func parseInspectVolumes(out []byte) map[string][]string {
	res := make(map[string][]string)
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 0 {
			continue
		}
		res[f[0]] = append(res[f[0]], f[1:]...)
	}
	return res
}

// parseVolumeTable returns volume name -> size in bytes from the "Local
// Volumes space usage:" section of `podman system df -v`. Rows whose size
// can't be parsed are left out.
func parseVolumeTable(out []byte) map[string]int64 {
	res := make(map[string]int64)
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	in, rows := false, false
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if !in {
			in = line == "Local Volumes space usage:"
			continue
		}
		if line == "" {
			if rows {
				break // end of the table
			}
			continue
		}
		if strings.HasPrefix(line, "VOLUME NAME") {
			rows = true
			continue
		}
		if strings.HasSuffix(line, "space usage:") {
			break // next section
		}
		rows = true
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		if n, ok := parseSize(f[len(f)-1]); ok {
			res[f[0]] = n
		}
	}
	return res
}

// parseSize parses a size as podman prints it ("0B", "12.16kB", "169.7MB",
// "9.413GB"; powers of 1000) and also binary units ("KiB", "MiB", ...). A
// missing unit means bytes.
func parseSize(s string) (int64, bool) {
	s = strings.TrimSpace(s)
	i := strings.IndexFunc(s, func(r rune) bool { return (r < '0' || r > '9') && r != '.' })
	num, unit := s, ""
	if i >= 0 {
		num, unit = s[:i], strings.TrimSpace(s[i:])
	}
	if num == "" {
		return 0, false
	}
	n, err := strconv.ParseFloat(num, 64)
	if err != nil || n < 0 {
		return 0, false
	}
	mult, err := unitMultiplier(unit)
	if err != nil {
		return 0, false
	}
	v := n * mult
	if v > math.MaxInt64 {
		return 0, false
	}
	return int64(math.Round(v)), true
}

func unitMultiplier(unit string) (float64, error) {
	u := strings.ToLower(unit)
	u = strings.TrimSuffix(u, "b")
	base := 1000.0
	if strings.HasSuffix(u, "i") {
		u, base = strings.TrimSuffix(u, "i"), 1024
		if u == "" {
			return 0, errors.New("bad unit")
		}
	}
	switch u {
	case "":
		return 1, nil
	case "k":
		return base, nil
	case "m":
		return base * base, nil
	case "g":
		return base * base * base, nil
	case "t":
		return base * base * base * base, nil
	case "p":
		return base * base * base * base * base, nil
	case "e":
		return base * base * base * base * base * base, nil
	}
	return 0, errors.New("bad unit " + unit)
}
