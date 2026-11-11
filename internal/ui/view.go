// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 UncleJS

package ui

import (
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/UncleJS/podmanTUI/internal/urls"
)

// TimeLayout is the user-facing date/time format (yyyy-MM-dd HH:mm:ss, 24h).
const TimeLayout = "2006-01-02 15:04:05"

func fmtTime(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return t.Local().Format(TimeLayout)
}

// OSC8 wraps text in an OSC 8 terminal hyperlink to url.
func OSC8(url, text string) string {
	return "\x1b]8;;" + url + "\x1b\\" + text + "\x1b]8;;\x1b\\"
}

// fit truncates s (ANSI-aware) to w cells and pads it with spaces to exactly w.
func fit(s string, w int) string {
	if w <= 0 {
		return ""
	}
	s = ansi.Truncate(s, w, "…")
	if pad := w - lipgloss.Width(s); pad > 0 {
		s += strings.Repeat(" ", pad)
	}
	return s
}

// clip truncates a full line to the terminal width.
func clip(s string, w int) string { return ansi.Truncate(s, max(1, w), "…") }

// layout holds column widths; 0 means the column is hidden.
type layout struct {
	name, state, image, ports, created int
}

const (
	cursorW = 2
	gap     = 1
	// maxDescW caps a description in the detail headline.
	maxDescW = 60
)

func computeLayout(width int) layout {
	width = max(width, 40)
	l := layout{state: 10}
	if width >= 100 {
		l.created = len(TimeLayout)
	}
	showImage := width >= 72
	used := cursorW + l.state + gap
	if l.created > 0 {
		used += l.created + gap
	}
	cols := 2 // name, ports
	if showImage {
		cols = 3
	}
	flex := max(cols*6, width-used-(cols-1)*gap)
	if showImage {
		l.name = flex * 30 / 100
		l.image = flex * 25 / 100
		l.ports = flex - l.name - l.image
	} else {
		l.name = flex * 40 / 100
		l.ports = flex - l.name
	}
	return l
}

func (l layout) line(name, state, image, ports, created string) string {
	var b strings.Builder
	b.WriteString(fit(name, l.name))
	b.WriteString(" ")
	b.WriteString(fit(state, l.state))
	if l.image > 0 {
		b.WriteString(" ")
		b.WriteString(fit(image, l.image))
	}
	b.WriteString(" ")
	b.WriteString(fit(ports, l.ports))
	if l.created > 0 {
		b.WriteString(" ")
		b.WriteString(fit(created, l.created))
	}
	return b.String()
}

func shortImage(img string) string {
	for _, p := range []string{"docker.io/library/", "docker.io/", "localhost/"} {
		if strings.HasPrefix(img, p) {
			return strings.TrimPrefix(img, p)
		}
	}
	return img
}

func shortID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

// portLabel is the compact port text for the table, e.g. ":8080" or "127.0.0.1:5432".
func portLabel(l LinkInfo) string {
	s := ":" + strconv.Itoa(l.Port.HostPort)
	if l.Pinned {
		s = l.Host + s
	}
	if l.URL == "" {
		s += "/" + strings.ToLower(l.Port.Protocol)
	}
	return s
}

func badgeStyled(l LinkInfo) string {
	b := l.Badge()
	switch {
	case !l.Probed:
		return styleDim.Render(b)
	case l.Frontend():
		return styleBadgeOK.Render(b)
	case b == "TCP":
		return styleBadgeTCP.Render(b)
	default:
		return styleBadgeOff.Render(b)
	}
}

// portsCell renders the Ports column; plain is used for the selected row.
func portsCell(links []LinkInfo, plain bool) string {
	parts := make([]string, 0, len(links))
	for _, l := range links {
		lbl := portLabel(l)
		badge := ""
		if l.URL != "" {
			badge = " " + l.Badge()
		}
		if plain {
			parts = append(parts, lbl+badge)
			continue
		}
		switch {
		case l.Frontend():
			lbl = styleFrontend.Render(lbl)
		case l.Pinned || l.URL == "":
			lbl = styleDim.Render(lbl)
		default:
			lbl = styleText.Render(lbl)
		}
		if l.URL != "" {
			badge = " " + badgeStyled(l)
		}
		parts = append(parts, lbl+badge)
	}
	sep := ", "
	if !plain {
		sep = styleDim.Render(", ")
	}
	return strings.Join(parts, sep)
}

func (m *Model) hostLabel() string {
	switch m.hostMode {
	case urls.LAN:
		if m.cfg.Hosts.LAN == "" {
			return "LAN (not detected, using localhost)"
		}
		return "LAN " + m.cfg.Hosts.LAN
	case urls.Hostname:
		if m.cfg.Hosts.Hostname == "" {
			return "hostname (unknown, using localhost)"
		}
		return "hostname " + m.cfg.Hosts.Hostname
	}
	return "localhost"
}

// View renders the UI.
func (m *Model) View() string {
	switch m.mode {
	case modeLogs:
		return m.viewLogs()
	case modeInfo:
		return m.viewInfo()
	}
	w := max(m.width, 20)
	var out []string
	out = append(out, m.viewHeader(w))
	lay := computeLayout(w)
	out = append(out, clip(styleColHead.Render(strings.Repeat(" ", cursorW)+lay.line("NAME", "STATE", "IMAGE", "PORTS / URLS", "CREATED")), w))
	out = append(out, m.viewBody(w, lay)...)
	out = append(out, m.viewDetail(w)...)
	out = append(out, clip(m.viewStatus(w), w))
	out = append(out, m.viewHelp(w))
	return strings.Join(out, "\n")
}

func (m *Model) viewHeader(w int) string {
	shown := "running only"
	if m.filter.All {
		shown = "all"
	}
	c := CountSnapshot(m.snap)
	sep := styleDim.Render(" │ ")
	parts := []string{
		styleTitle.Render("podmanTUI") + styleDim.Render(" "+m.cfg.Version),
		"host: " + styleKey.Render(m.hostLabel()),
		"show: " + shown,
	}
	if m.filter.Query != "" {
		parts = append(parts, "filter: "+stylePrompt.Render(m.filter.Query))
	}
	parts = append(parts,
		fmt.Sprintf("pods %d/%d · ctrs %d/%d running", c.PodsRunning, c.Pods, c.Running, c.Containers))
	refreshed := "refreshed " + fmtTime(m.lastFetch)
	if !m.haveSnap {
		refreshed = "loading…"
	}
	parts = append(parts, refreshed)
	line := " " + strings.Join(parts, sep)
	return styleHeaderBar.Width(w).MaxWidth(w).Render(clip(line, w))
}

func (m *Model) detailHeight() int {
	if m.height < 18 {
		return 3
	}
	return min(10, max(5, m.height/3))
}

func (m *Model) helpHeight() int {
	return lipgloss.Height(m.help.View(m.keys))
}

func (m *Model) bodyHeight() int {
	return max(1, m.height-2-m.detailHeight()-1-m.helpHeight())
}

// bodyLine is a rendered list line; row is -1 for group headers.
type bodyLine struct {
	row  int
	text string
}

func (m *Model) viewBody(w int, lay layout) []string {
	h := m.bodyHeight()
	var lines []bodyLine
	group := false
	for i, r := range m.rows {
		if r.Kind == RowContainer && !group {
			group = true
			lines = append(lines, bodyLine{row: -1, text: strings.Repeat(" ", cursorW) + styleGroup.Render("standalone containers")})
		}
		lines = append(lines, bodyLine{row: i, text: m.renderRow(i, r, w, lay)})
	}
	if len(lines) == 0 {
		msg := "no pods or containers"
		switch {
		case !m.haveSnap:
			msg = "loading…"
		case m.filter.Query != "":
			msg = fmt.Sprintf("nothing matches %q (esc clears the filter)", m.filter.Query)
		case !m.filter.All:
			msg = "nothing running (press a to show all)"
		}
		lines = append(lines, bodyLine{row: -1, text: "  " + styleDim.Render(msg)})
	}
	// Keep the cursor line visible.
	cur := -1
	for li, l := range lines {
		if l.row == m.cursor && m.cursor >= 0 {
			cur = li
			break
		}
	}
	if cur >= 0 {
		top := cur
		if cur > 0 && lines[cur-1].row == -1 {
			top = cur - 1 // show the group header above the first standalone row
		}
		if top < m.offset {
			m.offset = top
		}
		if cur >= m.offset+h {
			m.offset = cur - h + 1
		}
	}
	m.offset = max(0, min(m.offset, max(0, len(lines)-h)))
	out := make([]string, 0, h)
	m.bodyKeys = m.bodyKeys[:0]
	for li := m.offset; li < len(lines) && len(out) < h; li++ {
		out = append(out, clip(lines[li].text, w))
		k := ""
		if r := lines[li].row; r >= 0 {
			k = m.rows[r].Key()
		}
		m.bodyKeys = append(m.bodyKeys, k)
	}
	for len(out) < h {
		out = append(out, "")
	}
	return out
}

func (m *Model) renderRow(i int, r Row, w int, lay layout) string {
	sel := i == m.cursor
	var prefix string
	switch r.Kind {
	case RowPod:
		switch {
		case r.Members == 0:
			prefix = "  "
		case r.Collapsed:
			prefix = "▸ "
		default:
			prefix = "▾ "
		}
	case RowMember:
		if r.Last {
			prefix = "└─ "
		} else {
			prefix = "├─ "
		}
	}
	name := prefix + r.Name
	image := shortImage(r.Image)
	if r.Kind == RowPod {
		image = fmt.Sprintf("pod · %d ctr", r.Members)
		if r.Unit != "" {
			image += " · " + r.Unit
		}
	}
	var ports string
	if len(r.Ports) > 0 {
		ports = portsCell(BuildLinks(r.Ports, m.hostMode, m.cfg.Hosts, m.probeGet()), sel)
	}
	created := fmtTime(r.Created)
	if sel {
		line := lay.line(name, r.State, image, ports, created)
		return styleSelected.Render(fit("▶ "+line, w))
	}
	switch r.Kind {
	case RowPod:
		name = styleDim.Render(prefix) + stylePodName.Render(r.Name)
	case RowMember:
		name = styleDim.Render(prefix) + styleText.Render(r.Name)
	default:
		name = styleText.Render(name)
	}
	if r.Kind == RowPod {
		image = styleDim.Render(image)
	}
	line := lay.line(name, stateStyle(r.State).Render(r.State), image, ports, styleDim.Render(created))
	return strings.Repeat(" ", cursorW) + line
}

func (m *Model) rule(title string, w int) string {
	t := "─ " + title + " "
	return styleRule.Render(clip(t+strings.Repeat("─", max(0, w-lipgloss.Width(t))), w))
}

func (m *Model) viewDetail(w int) []string {
	h := m.detailHeight()
	var lines []string
	hits := map[int]LinkInfo{}
	self := ""
	if r, ok := m.selected(); ok && r.Kind == RowMember {
		self = r.Name
	}
	if m.mode == modePicker {
		verb := "Open"
		if m.pickCopy {
			verb = "Copy"
		}
		lines = append(lines, m.rule(verb+" which URL?  1-9 / ↑↓ enter · esc cancels", w))
		for i, l := range m.pickLinks {
			mark := "  "
			if i == m.pickCursor {
				mark = styleKey.Render("▶ ")
			}
			num := " "
			if i < 9 {
				num = strconv.Itoa(i + 1)
			}
			hits[len(lines)] = l
			lines = append(lines, clip(mark+styleKey.Render(num)+" "+m.linkLine(l, w-4, self), w))
		}
	} else if r, ok := m.selected(); ok {
		lines, hits = m.detailLines(r, w, self)
	} else {
		lines = append(lines, m.rule("details", w))
	}
	if len(lines) > h {
		lines = lines[:h]
	}
	for i := range hits {
		if i >= len(lines) {
			delete(hits, i)
		}
	}
	m.detailLinks = hits
	for len(lines) < h {
		lines = append(lines, "")
	}
	return lines
}

// ownerText names the pod member listening on a pod port ("?" when unknown);
// self, if set, is highlighted. Empty for non-pod links.
func ownerText(l LinkInfo, self string) string {
	if !l.InPod {
		return ""
	}
	if l.Owner == "" {
		return "  " + styleDim.Render("?")
	}
	st := styleText
	if self != "" && slices.Contains(strings.Split(l.Owner, ", "), self) {
		st = styleFrontend
	}
	return "  " + st.Render(l.Owner)
}

// linkLine renders one link with an OSC 8 hyperlink, badge, the listening
// container (pod ports) and notes. self is the selected member container.
func (m *Model) linkLine(l LinkInfo, w int, self string) string {
	target := fmt.Sprintf("→ %d/%s", l.Port.ContainerPort, strings.ToLower(l.Port.Protocol))
	owner := ownerText(l, self)
	if l.URL == "" {
		return styleDim.Render(fmt.Sprintf("%s:%d/%s  %s", l.Host, l.Port.HostPort, strings.ToLower(l.Port.Protocol), target)) +
			owner + styleDim.Render("  (no URL for UDP)")
	}
	text := ansi.Truncate(l.URL, max(10, w-30-lipgloss.Width(owner)), "…")
	st := styleLink
	if l.Frontend() {
		st = st.Bold(true)
	}
	s := OSC8(l.URL, st.Render(text)) + "  " + badgeStyled(l) + "  " + styleDim.Render(target) + owner
	if sum := TraefikSummary(m.snap, l); sum != "" {
		s += "  " + styleDim.Render(sum)
	}
	if l.Pinned {
		s += "  " + styleDim.Render("(pinned to "+strings.Trim(l.Host, "[]")+")")
	}
	return s
}

// detailLines renders the detail pane for r and returns the link shown on
// each URL line (by line index) for mouse clicks.
func (m *Model) detailLines(r Row, w int, self string) ([]string, map[int]LinkInfo) {
	hits := map[int]LinkInfo{}
	title := r.KindLabel() + " " + r.Name
	lines := []string{m.rule(title, w)}
	info := []string{"ID " + shortID(r.ID), "state " + stateStyle(r.State).Render(r.State)}
	if r.Status != "" {
		info = append(info, r.Status)
	}
	unit := r.Unit
	if unit == "" {
		unit = "none (podman)"
	}
	info = append(info, "unit "+unit)
	if r.Description != "" {
		info = append(info, styleText.Bold(true).Render(ansi.Truncate(r.Description, maxDescW, "…")))
	}
	if r.Kind != RowPod && r.Image != "" {
		info = append(info, "image "+r.Image)
	}
	lines = append(lines, clip(" "+strings.Join(info, styleDim.Render(" · ")), w))

	links := m.linksFor(r)
	switch {
	case len(links) == 0 && r.Kind == RowMember:
		lines = append(lines, " "+styleDim.Render("no published ports on pod "+r.PodName))
	case len(links) == 0:
		lines = append(lines, " "+styleDim.Render("no published ports"))
	default:
		if r.Kind == RowMember {
			lines = append(lines, " "+styleDim.Render("URLs via pod "+r.PodName+":"))
		}
		for _, l := range links {
			if l.URL != "" {
				hits[len(lines)] = l
			}
			lines = append(lines, clip(" "+m.linkLine(l, w-1, self), w))
		}
	}
	if lbl := labelsText(r.Labels); lbl != "" {
		lines = append(lines, clip(" "+styleDim.Render("labels "+lbl), w))
	}
	// Keep the label line visible when the links overflow the pane.
	if h := m.detailHeight(); len(lines) > h && len(r.Labels) > 0 {
		last := lines[len(lines)-1]
		lines = append(lines[:h-1], last)
		delete(hits, h-1)
	}
	return lines, hits
}

func labelsText(labels map[string]string) string {
	if len(labels) == 0 {
		return ""
	}
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+labels[k])
	}
	return strings.Join(parts, "  ")
}

func (m *Model) viewStatus(w int) string {
	switch m.mode {
	case modeFilter:
		return m.input.View()
	case modeConfirm:
		r := m.confirmRow
		how := "podman"
		if r.Unit != "" {
			how = "systemctl --user " + r.Unit
		}
		return stylePrompt.Render(fmt.Sprintf("%s %s %s (via %s)? [y/n]", strings.ToUpper(m.confirmVerb[:1])+m.confirmVerb[1:], r.KindLabel(), r.Name, how))
	}
	if m.status == "" {
		return ""
	}
	if m.isErr {
		return styleErr.Render("✗ " + m.status)
	}
	return styleOK.Render("● ") + m.status
}

func (m *Model) viewHelp(w int) string {
	m.help.Width = w
	// help.Width does not reliably truncate the short help, so clip every line.
	lines := strings.Split(m.help.View(m.keys), "\n")
	for i, l := range lines {
		lines[i] = clip(l, w)
	}
	return strings.Join(lines, "\n")
}

func (m *Model) viewLogs() string {
	w := max(m.width, 20)
	state := "following"
	if !m.logFollow {
		state = "paused (end/f follows)"
	}
	if m.logEnded {
		state = "ended"
	}
	head := styleHeaderBar.Width(w).MaxWidth(w).Render(clip(" "+styleTitle.Render(m.logTitle)+styleDim.Render(" │ ")+state+styleDim.Render(fmt.Sprintf(" │ %d lines", len(m.logLines))), w))
	m.help.Width = w
	foot := clip(m.help.ShortHelpView(m.lkey.ShortHelp()), w)
	return head + "\n" + m.logView.View() + "\n" + foot
}
