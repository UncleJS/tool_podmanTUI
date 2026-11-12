// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 UncleJS

package ui

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"

	"github.com/UncleJS/podmanTUI/internal/podman"
)

// noData marks a missing usage value.
const noData = "–"

// Gauge thresholds: CPU in percent of one core, memory in percent of the limit.
const (
	cpuWarn = 80.0
	cpuHot  = 200.0
	memWarn = 80.0
	memHot  = 95.0
)

// siUnits are the decimal (SI) units podman uses for sizes.
var siUnits = []string{"B", "kB", "MB", "GB", "TB", "PB", "EB"}

type number interface {
	~int | ~int64 | ~uint64 | ~float64
}

// siSplit scales n to below 1000 in SI units and formats it with three
// significant digits (like podman's HumanSize). It returns the number and
// the unit index.
func siSplit(n float64) (string, int) {
	if n < 0 || math.IsNaN(n) {
		n = 0
	}
	n = math.Round(n) // whole bytes
	u := 0
	for u < len(siUnits)-1 {
		r, _ := strconv.ParseFloat(strconv.FormatFloat(n, 'g', 3, 64), 64)
		if r < 1000 {
			break
		}
		n /= 1000
		u++
	}
	return strconv.FormatFloat(n, 'g', 3, 64), u
}

// fmtBytes formats a size in SI units: "0 B", "12 kB", "99.7 MB", "1.49 GB".
func fmtBytes[T number](n T) string {
	s, u := siSplit(float64(n))
	return s + " " + siUnits[u]
}

// fmtBytesShort is the compact form for list columns: "12k", "99.7M", "1.49G".
func fmtBytesShort[T number](n T) string {
	s, u := siSplit(float64(n))
	return s + siUnits[u][:1]
}

// fmtRate formats bytes per second: "1.2 MB/s".
func fmtRate(bps float64) string { return fmtBytes(bps) + "/s" }

// fmtCPU formats a CPU percentage: one decimal under 100 ("4.6%"), none
// above ("153%").
func fmtCPU(p float64) string {
	if p < 0 || math.IsNaN(p) {
		p = 0
	}
	if math.Round(p*10)/10 < 100 {
		return strconv.FormatFloat(p, 'f', 1, 64) + "%"
	}
	return strconv.FormatFloat(p, 'f', 0, 64) + "%"
}

// cpuStyle colours a CPU percentage like a gauge.
func cpuStyle(p float64) lipgloss.Style {
	switch {
	case p >= cpuHot:
		return styleHot
	case p >= cpuWarn:
		return styleWarn
	case p < 1:
		return styleDim
	}
	return styleText
}

// memStyle colours memory use by its share of the limit.
func memStyle(st *podman.Stats) lipgloss.Style {
	switch {
	case st.MemPercent >= memHot:
		return styleHot
	case st.MemPercent >= memWarn:
		return styleWarn
	}
	return styleText
}

// usageCells are the CPU, MEM and DISK list cells. CPU and MEM show noData
// when the object isn't running or has no sample; DISK when not scanned yet.
// plain skips the styling (selected row).
func usageCells(st *podman.Stats, d *podman.DiskUsage, running, plain bool) (cpu, mem, disk string) {
	style := func(s lipgloss.Style, v string) string {
		if plain {
			return v
		}
		return s.Render(v)
	}
	cpu, mem, disk = style(styleDim, noData), style(styleDim, noData), style(styleDim, noData)
	if running && st != nil {
		cpu = style(cpuStyle(st.CPUPercent), fmtCPU(st.CPUPercent))
		mem = style(memStyle(st), fmtBytesShort(st.MemUsage))
	}
	if d != nil {
		disk = style(styleText, fmtBytesShort(d.Total()))
	}
	return cpu, mem, disk
}

// fmtUptime formats a duration compactly for the UPTIME column (at most
// six cells): "45s", "12m", "5h03m", "12d04h", "152d".
func fmtUptime(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	s := int64(d / time.Second)
	switch {
	case s < 60:
		return fmt.Sprintf("%ds", s)
	case s < 3600:
		return fmt.Sprintf("%dm", s/60)
	case s < 86400:
		return fmt.Sprintf("%dh%02dm", s/3600, s%3600/60)
	case s < 100*86400:
		return fmt.Sprintf("%dd%02dh", s/86400, s%86400/3600)
	}
	return fmt.Sprintf("%dd", s/86400)
}

// uptimeCell is the UPTIME list cell: the time since started, or noData
// when the object isn't running or its start time is unknown. plain skips
// the styling (selected row).
func uptimeCell(started time.Time, running bool, now time.Time, plain bool) string {
	if !running || started.IsZero() {
		if plain {
			return noData
		}
		return styleDim.Render(noData)
	}
	v := fmtUptime(now.Sub(started))
	if plain {
		return v
	}
	return styleText.Render(v)
}

// volumeSum is the sum of the known volume sizes.
func volumeSum(d *podman.DiskUsage) int64 {
	var t int64
	for _, v := range d.Volumes {
		if v.Size > 0 {
			t += v.Size
		}
	}
	return t
}

// usageParts are the parts of the detail pane's usage line; nil when there
// is no data.
func usageParts(st *podman.Stats, d *podman.DiskUsage) []string {
	lbl := func(s string) string { return styleDim.Render(s + " ") }
	var parts []string
	if st != nil {
		cpu := lbl("cpu") + cpuStyle(st.CPUPercent).Render(fmtCPU(st.CPUPercent))
		if !st.CPUCurrent {
			cpu += styleDim.Render(" avg")
		}
		mem := lbl("mem") + memStyle(st).Render(fmtBytes(st.MemUsage))
		if st.MemLimit > 0 {
			mem += styleDim.Render(" / ") + fmtBytes(st.MemLimit) + styleDim.Render(fmt.Sprintf(" (%.1f%%)", st.MemPercent))
		}
		parts = append(parts, cpu, mem,
			lbl("pids")+strconv.Itoa(st.PIDs),
			lbl("io")+lbl("r")+fmtRate(st.BlockReadRate)+" "+lbl("w")+fmtRate(st.BlockWriteRate),
			lbl("net")+lbl("↓")+fmtRate(st.NetRxRate)+" "+lbl("↑")+fmtRate(st.NetTxRate))
	}
	if d != nil {
		s := lbl("disk") + fmtBytes(d.Total())
		if len(d.Volumes) > 0 {
			s += styleDim.Render(" (rw ") + fmtBytes(d.RW) + styleDim.Render(", vol ") + fmtBytes(volumeSum(d)) + styleDim.Render(")")
		}
		parts = append(parts, s)
	}
	return parts
}

// hostUsageParts are the header totals: "cpu 6.2%", "mem 4.1 GB/30.3 GB",
// "disk 17.6 GB" (only those with data).
func hostUsageParts(h podman.HostUsage) []string {
	var parts []string
	if c := h.Containers; c != nil {
		parts = append(parts, "cpu "+cpuStyle(c.CPUPercent).Render(fmtCPU(c.CPUPercent)))
		mem := "mem " + fmtBytes(c.MemUsage)
		if h.MemTotal > 0 {
			mem += "/" + fmtBytes(h.MemTotal)
		}
		parts = append(parts, mem)
	}
	if !h.Scanned.IsZero() {
		parts = append(parts, "disk "+fmtBytes(h.ImagesSize+h.ContainersSize+h.VolumesSize))
	}
	return parts
}

// infoUsage is the usage section of the info view; nil when r has neither
// stats nor disk data.
func (m *Model) infoUsage(r Row, ruleW int) []infoLine {
	st, d := r.Stats, r.Disk
	if st == nil && d == nil {
		return nil
	}
	out := []infoLine{{}, {text: m.rule("usage", ruleW)}}
	add := func(label, val string) {
		out = append(out, infoLine{text: styleDim.Render(fmt.Sprintf("%-9s", label)) + val})
	}
	sep := styleDim.Render(" · ")
	switch {
	case st != nil:
		cpu := cpuStyle(st.CPUPercent).Render(fmtCPU(st.CPUPercent))
		if st.CPUCurrent {
			cpu += styleDim.Render(" now") + sep + fmtCPU(st.CPUAvg) + styleDim.Render(" avg")
		} else {
			cpu += styleDim.Render(" avg since start")
		}
		if n := m.snap.Host.NCPU; n > 0 {
			cpu += sep + styleDim.Render(fmt.Sprintf("of %d CPUs (100%% = one core)", n))
		}
		add("cpu", cpu)
		mem := memStyle(st).Render(fmtBytes(st.MemUsage))
		if st.MemLimit > 0 {
			mem += styleDim.Render(" / ") + fmtBytes(st.MemLimit) + styleDim.Render(fmt.Sprintf(" (%.1f%%)", st.MemPercent))
		}
		add("mem", mem)
		add("pids", strconv.Itoa(st.PIDs))
		add("block io", styleDim.Render("read ")+fmtBytes(st.BlockRead)+styleDim.Render(" (")+fmtRate(st.BlockReadRate)+styleDim.Render(")")+
			sep+styleDim.Render("write ")+fmtBytes(st.BlockWrite)+styleDim.Render(" (")+fmtRate(st.BlockWriteRate)+styleDim.Render(")"))
		add("net", styleDim.Render("↓ ")+fmtBytes(st.NetRx)+styleDim.Render(" (")+fmtRate(st.NetRxRate)+styleDim.Render(")")+
			sep+styleDim.Render("↑ ")+fmtBytes(st.NetTx)+styleDim.Render(" (")+fmtRate(st.NetTxRate)+styleDim.Render(")"))
	case rowRunning(r):
		add("cpu", styleDim.Render(noData+" no sample yet"))
	default:
		add("cpu", styleDim.Render(noData+" not running"))
	}
	if d == nil {
		add("disk", styleDim.Render(noData+" not scanned yet"))
		return out
	}
	disk := fmtBytes(d.Total()) + styleDim.Render(" (rw + volumes)")
	if !d.Scanned.IsZero() {
		disk += sep + styleDim.Render("scanned "+fmtTime(d.Scanned))
	}
	add("disk", disk)
	add("rw layer", fmtBytes(d.RW))
	add("image+rw", fmtBytes(d.RootFS))
	vols := append([]podman.VolumeUsage(nil), d.Volumes...)
	sort.SliceStable(vols, func(i, j int) bool {
		if vols[i].Size != vols[j].Size {
			return vols[i].Size > vols[j].Size
		}
		return vols[i].Name < vols[j].Name
	})
	nameW := 1
	for _, v := range vols {
		nameW = max(nameW, min(48, lipgloss.Width(v.Name)))
	}
	for i, v := range vols {
		size := "?"
		if v.Size >= 0 {
			size = fmtBytes(v.Size)
		}
		label := ""
		if i == 0 {
			label = "volumes"
		}
		add(label, fit(styleText.Render(v.Name), nameW)+"  "+fitRight(size, 8))
	}
	return out
}

// rowRunning reports whether the pod or container of r is running.
func rowRunning(r Row) bool {
	if r.Kind == RowPod {
		return PodRunning(r.State)
	}
	return ContainerRunning(r.State)
}

// fitRight truncates s (ANSI-aware) to w cells and right-aligns it.
func fitRight(s string, w int) string {
	if w <= 0 {
		return ""
	}
	s = fit(s, w)
	trimmed := strings.TrimRight(s, " ")
	return strings.Repeat(" ", w-lipgloss.Width(trimmed)) + trimmed
}

// --- sorting ---

// SortBy is the sort order of pods and containers in the list.
type SortBy int

const (
	// SortName sorts by name (the snapshot order).
	SortName SortBy = iota
	// SortCPU sorts by CPU use, highest first.
	SortCPU
	// SortMem sorts by memory use, highest first.
	SortMem
	// SortDisk sorts by disk use, highest first.
	SortDisk
	sortCount
)

func (s SortBy) String() string {
	switch s {
	case SortCPU:
		return "cpu"
	case SortMem:
		return "mem"
	case SortDisk:
		return "disk"
	}
	return "name"
}

// Next is the next sort order in the cycle name → cpu → mem → disk → name.
func (s SortBy) Next() SortBy { return (s + 1) % sortCount }

// metric is the value sorted on (higher first); -1 when there is no data.
func (s SortBy) metric(st *podman.Stats, d *podman.DiskUsage) float64 {
	switch s {
	case SortCPU:
		if st != nil {
			return st.CPUPercent
		}
	case SortMem:
		if st != nil {
			return float64(st.MemUsage)
		}
	case SortDisk:
		if d != nil {
			return float64(d.Total())
		}
	}
	return -1
}

// sortPods returns the pods ordered by s (a copy; stable, so equal values
// keep the name order).
func sortPods(pods []podman.Pod, s SortBy) []podman.Pod {
	if s == SortName {
		return pods
	}
	out := append([]podman.Pod(nil), pods...)
	sort.SliceStable(out, func(i, j int) bool {
		return s.metric(out[i].Stats, out[i].Disk) > s.metric(out[j].Stats, out[j].Disk)
	})
	return out
}

// sortContainers returns the containers ordered by s (a copy; stable).
func sortContainers(ctrs []podman.Container, s SortBy) []podman.Container {
	if s == SortName {
		return ctrs
	}
	out := append([]podman.Container(nil), ctrs...)
	sort.SliceStable(out, func(i, j int) bool {
		return s.metric(out[i].Stats, out[i].Disk) > s.metric(out[j].Stats, out[j].Disk)
	})
	return out
}
