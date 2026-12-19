// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 UncleJS

package ui

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/UncleJS/podmanTUI/internal/podman"
	"github.com/UncleJS/podmanTUI/internal/urls"
)

// infoLine is one line of the info view. Lines with a URL are selectable;
// key identifies them across refreshes.
type infoLine struct {
	text string
	url  string
	path string // host path of a mount: enter/y copy it
	key  string
}

// selectable lines carry a URL to open or a host path to copy.
func (l infoLine) selectable() bool { return l.url != "" || l.path != "" }

// Column caps of the route table.
const (
	infoPathW    = 32
	infoServiceW = 36
	infoBackendW = 24
	infoBadgeW   = 40
	infoGutter   = 2 // "▶ " / "  " before every line
)

// routeBadge is the access badge column of a route: "[login]" when an auth
// middleware applies, plus "[ip a,b]" or "[blocked]" for an ipAllowList.
func routeBadge(rl RouteLink) string {
	var parts []string
	if rl.Route.Auth {
		parts = append(parts, "[login]")
	}
	if b := IPBadge(rl.Route.IPAllow); b != "" {
		parts = append(parts, b)
	}
	return strings.Join(parts, " ")
}

// infoBodyHeight is the number of content lines: everything but the header
// bar, the status line and the help line.
func (m *Model) infoBodyHeight() int { return max(1, m.height-3) }

// findAnyRow finds the row with key in the snapshot regardless of the
// filter and collapsed pods.
func (m *Model) findAnyRow(key string) (Row, bool) {
	for _, r := range BuildRows(m.snap, Filter{All: true}, nil) {
		if r.Key() == key {
			return r, true
		}
	}
	return Row{}, false
}

// openInfo shows the info view of the selected row and starts reading its
// podman inspect details.
func (m *Model) openInfo() tea.Cmd {
	r, ok := m.selected()
	if !ok {
		return nil
	}
	m.mode = modeInfo
	m.infoKey, m.infoRow = r.Key(), r
	m.infoSelKey, m.infoCur, m.infoOffset = "", -1, 0
	if m.inspKey != m.infoKey {
		m.insp, m.inspErr = nil, ""
	}
	m.rebuildInfo()
	return m.fetchInspect()
}

// rebuildInfo re-renders the info content from the current snapshot and
// keeps the selection on the line with the same key (or the nearest
// selectable line when it is gone).
func (m *Model) rebuildInfo() {
	if r, ok := m.findAnyRow(m.infoKey); ok {
		m.infoRow = r
	}
	m.infoLines = m.infoContent(m.infoRow)
	cur := -1
	if m.infoSelKey != "" {
		for i, l := range m.infoLines {
			if l.selectable() && l.key == m.infoSelKey {
				cur = i
				break
			}
		}
	}
	if cur < 0 {
		cur = m.nearestSelectable(m.infoCur)
	}
	moved := cur != m.infoCur
	m.infoCur = cur
	if cur >= 0 {
		m.infoSelKey = m.infoLines[cur].key
	}
	if moved {
		m.infoEnsureVisible()
	}
	m.infoClamp()
}

func (m *Model) infoSelectable() []int {
	var out []int
	for i, l := range m.infoLines {
		if l.selectable() {
			out = append(out, i)
		}
	}
	return out
}

// nearestSelectable is the first selectable line at or after i, else the
// last one before it (-1 when there is none).
func (m *Model) nearestSelectable(i int) int {
	sel := m.infoSelectable()
	if len(sel) == 0 {
		return -1
	}
	i = max(0, i)
	for _, s := range sel {
		if s >= i {
			return s
		}
	}
	return sel[len(sel)-1]
}

func (m *Model) infoClamp() {
	m.infoOffset = max(0, min(m.infoOffset, len(m.infoLines)-m.infoBodyHeight()))
}

// infoEnsureVisible scrolls so the selected line is on screen; selecting the
// first selectable line scrolls to the top so the header stays visible.
func (m *Model) infoEnsureVisible() {
	if m.infoCur < 0 {
		return
	}
	h := m.infoBodyHeight()
	if sel := m.infoSelectable(); len(sel) > 0 && m.infoCur == sel[0] && m.infoCur < h {
		m.infoOffset = 0
	}
	if m.infoCur < m.infoOffset {
		m.infoOffset = m.infoCur
	}
	if m.infoCur >= m.infoOffset+h {
		m.infoOffset = m.infoCur - h + 1
	}
	m.infoClamp()
}

func (m *Model) infoSetCur(i int) {
	m.infoCur = i
	if i >= 0 && i < len(m.infoLines) {
		m.infoSelKey = m.infoLines[i].key
	}
}

// infoMove moves the selection by delta selectable lines, or scrolls when
// nothing is selectable.
func (m *Model) infoMove(delta int) {
	sel := m.infoSelectable()
	if len(sel) == 0 {
		m.infoOffset += delta
		m.infoClamp()
		return
	}
	p := slices.Index(sel, m.infoCur)
	if p < 0 {
		p = 0
		if delta < 0 {
			p = len(sel) - 1
		}
	} else {
		p = max(0, min(len(sel)-1, p+delta))
	}
	m.infoSetCur(sel[p])
	m.infoEnsureVisible()
}

// infoScroll scrolls by delta lines and moves the selection into view if it
// left it (it stays put when no selectable line is visible).
func (m *Model) infoScroll(delta int) {
	m.infoOffset += delta
	m.infoClamp()
	h := m.infoBodyHeight()
	if m.infoCur >= m.infoOffset && m.infoCur < m.infoOffset+h {
		return
	}
	var in []int
	for _, s := range m.infoSelectable() {
		if s >= m.infoOffset && s < m.infoOffset+h {
			in = append(in, s)
		}
	}
	if len(in) == 0 {
		return
	}
	if delta > 0 {
		m.infoSetCur(in[0])
	} else {
		m.infoSetCur(in[len(in)-1])
	}
}

func (m *Model) infoSelected() (infoLine, bool) {
	if m.infoCur < 0 || m.infoCur >= len(m.infoLines) || !m.infoLines[m.infoCur].selectable() {
		return infoLine{}, false
	}
	return m.infoLines[m.infoCur], true
}

func (m *Model) infoUse(copyIt bool) tea.Cmd {
	l, ok := m.infoSelected()
	if !ok {
		m.setStatus("nothing selected: no published URL or mount in this view", true)
		return nil
	}
	if l.url == "" {
		return m.copyText(l.path, "copied "+l.path+" (OSC 52)")
	}
	return m.useLink(LinkInfo{Link: urls.Link{URL: l.url}}, copyIt)
}

func (m *Model) keyInfo(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	k := m.ikey
	h := m.infoBodyHeight()
	switch {
	case key.Matches(msg, k.Back):
		m.mode = modeList
	case key.Matches(msg, k.Inspect):
		return m, m.openJSON(m.infoRow, modeInfo)
	case key.Matches(msg, k.Logs):
		return m, m.openLogsFor(m.infoRow, modeInfo)
	case key.Matches(msg, k.Events):
		return m, m.openEventsFor(m.infoRow, false, modeInfo)
	case key.Matches(msg, k.Health):
		return m, m.runHealthcheck(m.infoRow)
	case key.Matches(msg, k.Up):
		m.infoMove(-1)
	case key.Matches(msg, k.Down):
		m.infoMove(1)
	case key.Matches(msg, k.PageUp):
		m.infoScroll(-max(1, h-1))
	case key.Matches(msg, k.PageDown):
		m.infoScroll(max(1, h-1))
	case key.Matches(msg, k.Home):
		m.infoOffset = 0
		if sel := m.infoSelectable(); len(sel) > 0 {
			m.infoSetCur(sel[0])
		}
	case key.Matches(msg, k.End):
		m.infoOffset = len(m.infoLines)
		m.infoClamp()
		if sel := m.infoSelectable(); len(sel) > 0 {
			m.infoSetCur(sel[len(sel)-1])
			m.infoEnsureVisible()
		}
	case key.Matches(msg, k.Open):
		return m, m.infoUse(false)
	case key.Matches(msg, k.Copy):
		return m, m.infoUse(true)
	}
	return m, nil
}

// mouseInfo handles the mouse in the info view: the wheel moves the
// selection (or scrolls), a click selects a URL line, and a click on the
// selected line or a double-click opens it.
func (m *Model) mouseInfo(msg tea.MouseMsg) (tea.Model, tea.Cmd) {
	mouse := msg.Mouse()
	switch msg.(type) {
	case tea.MouseWheelMsg:
		switch mouse.Button {
		case tea.MouseWheelUp:
			m.infoMove(-1)
		case tea.MouseWheelDown:
			m.infoMove(1)
		}
		return m, nil
	case tea.MouseClickMsg:
		if mouse.Button != tea.MouseLeft {
			return m, nil
		}
	default: // releases and motion
		return m, nil
	}
	y := mouse.Y - 1 // below the header bar
	if y < 0 || y >= len(m.infoHits) {
		return m, nil
	}
	li := m.infoHits[y]
	if li < 0 || li >= len(m.infoLines) || !m.infoLines[li].selectable() {
		return m, nil
	}
	k := "info:" + m.infoLines[li].key
	now := m.cfg.Now()
	double := k == m.lastClick && now.Sub(m.lastClickAt) <= doubleClick
	already := li == m.infoCur
	m.lastClick, m.lastClickAt = k, now
	m.infoSetCur(li)
	if double || already {
		m.lastClickAt = time.Time{} // a third click starts over
		return m, m.infoUse(false)
	}
	return m, nil
}

// viewInfo renders the full-screen info view and records which content line
// is on each screen line for mouse clicks.
func (m *Model) viewInfo() string {
	w := max(m.width, 20)
	h := m.infoBodyHeight()
	r := m.infoRow
	routes := 0
	for _, l := range m.infoLines {
		if strings.HasPrefix(l.key, "rt:") {
			routes++
		}
	}
	sep := styleDim.Render(" │ ")
	head := " " + styleTitle.Render("info · "+r.KindLabel()+" "+r.Name) + sep + stateStyle(r.State).Render(r.State)
	if routes > 0 {
		head += sep + fmt.Sprintf("%d routes", routes)
	}
	out := []string{styleHeaderBar.Width(w).MaxWidth(w).Render(clip(head, w))}

	m.infoClamp()
	m.infoHits = m.infoHits[:0]
	for i := m.infoOffset; i < m.infoOffset+h; i++ {
		if i >= len(m.infoLines) {
			out = append(out, "")
			m.infoHits = append(m.infoHits, -1)
			continue
		}
		l := m.infoLines[i]
		if i == m.infoCur && l.selectable() {
			out = append(out, styleSelected.Render(fit("▶ "+ansi.Strip(l.text), w)))
		} else {
			out = append(out, clip(strings.Repeat(" ", infoGutter)+l.text, w))
		}
		m.infoHits = append(m.infoHits, i)
	}
	out = append(out, clip(m.viewStatus(w), w))
	m.help.SetWidth(w)
	out = append(out, clip(m.help.ShortHelpView(m.ikey.ShortHelp()), w))
	return strings.Join(out, "\n")
}

// --- content ---

// infoContent builds the info lines of r: header, usage, proxy routes,
// members and ports.
func (m *Model) infoContent(r Row) []infoLine {
	var out []infoLine
	add := func(s string) { out = append(out, infoLine{text: s}) }
	ruleW := max(20, m.width-infoGutter)

	add(stylePodName.Render(r.KindLabel() + " " + r.Name))
	if r.Description != "" {
		add(styleText.Bold(true).Render(r.Description))
	}
	info := []string{"state " + stateStyle(r.State).Render(r.State)}
	if r.Status != "" {
		info = append(info, r.Status)
	}
	unit := r.Unit
	if unit == "" {
		unit = "none (podman)"
	}
	info = append(info, "unit "+unit, "ID "+shortID(r.ID))
	add(strings.Join(info, styleDim.Render(" · ")))
	if r.Kind == RowMember {
		add(styleDim.Render("pod ") + r.PodName)
	}
	if r.Kind != RowPod && r.Image != "" {
		add(styleDim.Render("image ") + r.Image)
	}

	out = append(out, m.infoUsage(r, ruleW)...)
	out = append(out, m.infoInspect(r, ruleW)...)
	out = append(out, m.infoRoutes(r, ruleW)...)

	if r.Kind == RowPod {
		if p, ok := findPod(m.snap, r.ID); ok {
			add("")
			add(m.rule("members", ruleW))
			out = append(out, membersLines(p, m.cfg.Now())...)
		}
	}

	add("")
	title := "ports"
	if r.Kind == RowMember {
		title = "ports (published by pod " + r.PodName + ")"
	}
	add(m.rule(title, ruleW))
	self := ""
	if r.Kind == RowMember {
		self = r.Name
	}
	links := m.linksFor(r)
	if len(links) == 0 {
		add(styleDim.Render("no published ports"))
	}
	for _, l := range links {
		line := infoLine{text: m.linkLine(l, max(60, m.width-infoGutter), self)}
		if l.URL != "" {
			line.url = l.URL
			line.key = "port:" + PortKey(l.Port) + "/" + l.Port.HostIP + "/" + strconv.Itoa(l.Port.HostPort)
		}
		out = append(out, line)
	}
	return out
}

func findPod(s podman.Snapshot, id string) (podman.Pod, bool) {
	for _, p := range s.Pods {
		if p.ID == id {
			return p, true
		}
	}
	return podman.Pod{}, false
}

// routeSource is one Traefik container's routes to show.
type routeSource struct {
	host   TraefikHost
	groups []RouteGroup
	// only, when set, limits the routes to those served by this container.
	only string
}

// infoRoutes renders the proxy routes relevant to r: all routes of the
// Traefik members of a pod, of a Traefik container itself, or, for any
// other container, the routes whose backend it serves.
func (m *Model) infoRoutes(r Row, ruleW int) []infoLine {
	var srcs []routeSource
	all := TraefikHosts(m.snap)
	self := false
	for _, t := range all {
		if r.Kind != RowPod && t.Ctr.ID == r.ID {
			self = true
		}
	}
	for _, t := range all {
		links := t.Links(m.hostMode, m.cfg.Hosts, m.probeGet())
		groups := BuildRoutes(*t.Ctr.Traefik, links, t.Owners, m.snap, m.cfg.Hosts)
		switch {
		case r.Kind == RowPod:
			if t.PodID == r.ID {
				srcs = append(srcs, routeSource{host: t, groups: groups})
			}
		case self:
			if t.Ctr.ID == r.ID {
				srcs = append(srcs, routeSource{host: t, groups: groups})
			}
		default:
			if g := servedBy(groups, r.Name); len(g) > 0 {
				srcs = append(srcs, routeSource{host: t, groups: g, only: r.Name})
			}
		}
	}
	var out []infoLine
	for _, src := range srcs {
		title := "routes"
		if src.only != "" {
			title = "routes to " + src.only
		}
		out = append(out, infoLine{}, infoLine{text: m.rule(title, ruleW)})
		out = append(out, routeLines(src, r)...)
	}
	return out
}

// servedBy keeps the routes whose backend owner includes name (and drops
// groups left empty).
func servedBy(groups []RouteGroup, name string) []RouteGroup {
	var out []RouteGroup
	for _, g := range groups {
		var keep []RouteLink
		for _, rl := range g.Routes {
			if slices.Contains(strings.Split(rl.Owner, ", "), name) {
				keep = append(keep, rl)
			}
		}
		if len(keep) > 0 {
			g.Routes = keep
			out = append(out, g)
		}
	}
	return out
}

// routeWhere is the path (or host) column of a route.
func routeWhere(rl RouteLink) string {
	var paths []string
	for _, p := range rl.Route.Paths {
		if p.Value != "" {
			paths = append(paths, p.Value)
		}
	}
	path := strings.Join(paths, ", ")
	kind := strings.ToLower(rl.Route.Kind)
	switch {
	case kind != "" && kind != "http":
		h := "*"
		if len(rl.Hosts) > 0 {
			h = strings.Join(rl.Hosts, ", ")
		}
		return kind + " " + h
	case rl.NeedsDNS:
		s := "host " + rl.Hosts[0]
		if path != "" && path != "/" {
			s += " " + path
		}
		return s
	case path == "":
		return "/"
	}
	return path
}

// routeWhat is the service column of a route.
func routeWhat(rl RouteLink) string {
	r := rl.Route
	switch {
	case rl.IsRedirect():
		return "→ " + RedirectText(r.Redirect) + " (redirect)"
	case r.Internal == "dashboard":
		return "traefik dashboard"
	case r.Internal != "":
		return "traefik " + r.Internal
	case r.Service != "":
		return r.Service
	}
	return "-"
}

func routeLines(src routeSource, row Row) []infoLine {
	var out []infoLine
	add := func(s string) { out = append(out, infoLine{text: s}) }
	t := src.host
	cfg := t.Ctr.Traefik
	head := styleKey.Render("traefik ") + styleText.Bold(true).Render(t.Ctr.Name)
	if len(cfg.Sources) > 0 {
		head += styleDim.Render(" · " + strings.Join(cfg.Sources, ", "))
	}
	add(head)
	if len(src.groups) == 0 {
		add(styleDim.Render("  no entrypoints found"))
	}

	// Column widths over all routes of this container.
	pathW, svcW, backW, badgeW := 1, 1, 1, 0
	hasPlain := map[string]bool{}
	for _, g := range src.groups {
		if !g.TLS && len(g.Routes) > 0 {
			hasPlain[g.Entry.Name] = true
		}
		for _, rl := range g.Routes {
			pathW = max(pathW, min(infoPathW, lipgloss.Width(routeWhere(rl))))
			svcW = max(svcW, min(infoServiceW, lipgloss.Width(routeWhat(rl))))
			backW = max(backW, min(infoBackendW, lipgloss.Width(rl.Backend)))
			badgeW = max(badgeW, min(infoBadgeW, lipgloss.Width(routeBadge(rl))))
		}
	}

	for _, g := range src.groups {
		ep := g.Entry
		epText := styleKey.Render(ep.Name)
		if g.TLS && (hasPlain[ep.Name] || g.SameAs != "") {
			epText += styleDim.Render(" (TLS)")
		}
		extra := ""
		switch {
		case ep.Redirect != "":
			extra = "  " + styleText.Render("→ "+RedirectText(ep.Redirect)) + styleDim.Render(" (all requests)")
		case g.SameAs != "":
			extra = "  " + styleDim.Render("same "+routeCount(g.SameCount)+" as "+g.SameAs)
		}
		if g.URL != "" {
			half := "/http"
			if g.TLS {
				half = "/tls"
			}
			out = append(out, infoLine{
				text: "  " + OSC8(g.URL, styleLink.Render(g.URL)) + "  " + epText + extra,
				url:  g.URL,
				key:  "ep:" + t.Ctr.Name + "/" + ep.Name + half,
			})
		} else {
			add("  " + epText + styleDim.Render(fmt.Sprintf(" :%d/%s · not published", ep.Port, epProto(ep))) + extra)
		}
		if len(g.Routes) == 0 && ep.Redirect == "" && g.SameAs == "" {
			add(styleDim.Render("      no routes"))
		}
		for _, rl := range g.Routes {
			out = append(out, routeLine(rl, row, t.Owners != nil, pathW, svcW, backW, badgeW, t.Ctr.Name))
		}
	}
	for _, e := range cfg.Errors {
		add(styleBadgeTCP.Render("  ! ") + styleDim.Render(oneLine(e)))
	}
	return out
}

func routeLine(rl RouteLink, row Row, inPod bool, pathW, svcW, backW, badgeW int, ctr string) infoLine {
	where := ansi.Truncate(routeWhere(rl), pathW, "…")
	pad := strings.Repeat(" ", max(0, pathW-lipgloss.Width(where)))
	var b strings.Builder
	b.WriteString("      ")
	if rl.URL != "" {
		st := styleLink
		if rl.NeedsDNS {
			st = st.Foreground(colDim)
		}
		b.WriteString(OSC8(rl.URL, st.Render(where)))
	} else {
		b.WriteString(styleDim.Render(where))
	}
	b.WriteString(pad + "  ")
	what := routeWhat(rl)
	switch {
	case rl.IsRedirect():
		b.WriteString(fit(styleDim.Render(what), svcW))
	case rl.Route.Internal != "":
		b.WriteString(fit(styleKey.Render(what), svcW))
	default:
		b.WriteString(fit(styleText.Render(what), svcW))
	}
	if badgeW > 0 {
		badge := routeBadge(rl)
		if badge != "" {
			badge = styleBadgeTCP.Render(ansi.Truncate(badge, badgeW, "…"))
		}
		b.WriteString(" " + fit(badge, badgeW))
	}
	b.WriteString("  " + fit(styleDim.Render(rl.Backend), backW))
	switch {
	case rl.Owner != "":
		st := styleText
		if row.Kind != RowPod && slices.Contains(strings.Split(rl.Owner, ", "), row.Name) {
			st = styleFrontend
		}
		b.WriteString("  " + st.Render(rl.Owner))
	case rl.Loopback && inPod:
		b.WriteString("  " + styleDim.Render("?"))
	}
	// Short notes before the free-text description, so a narrow terminal
	// clips the description first.
	if rl.NeedsDNS {
		b.WriteString("  " + styleDim.Render("(needs DNS)"))
	}
	if rl.Route.Redirect != "" && !rl.IsRedirect() {
		b.WriteString("  " + styleDim.Render("(redirects → "+RedirectText(rl.Route.Redirect)+")"))
	}
	if rl.OwnerDesc != "" {
		b.WriteString("  " + styleDim.Render(rl.OwnerDesc))
	}
	l := infoLine{text: b.String()}
	if rl.URL != "" {
		l.url = rl.URL
		l.key = "rt:" + ctr + "/" + rl.Key()
	}
	return l
}

// membersLines lists a pod's member containers under a column header, with
// their CPU, memory and disk use and uptime.
func membersLines(p podman.Pod, now time.Time) []infoLine {
	var ctrs []podman.Container
	nameW := len("NAME")
	for _, c := range p.Containers {
		if c.IsInfra {
			continue
		}
		ctrs = append(ctrs, c)
		nameW = max(nameW, min(32, lipgloss.Width(c.Name)))
	}
	if len(ctrs) == 0 {
		return []infoLine{{text: styleDim.Render("no member containers")}}
	}
	out := make([]infoLine, 0, len(ctrs)+1)
	head := fit("NAME", nameW) + "  " + fit("STATE", 10) + "  " + fitRight("CPU", usageW) + "  " + fitRight("MEM", usageW) +
		"  " + fitRight("DISK", usageW) + "  " + fitRight("UPTIME", usageW) + "  " + fit("DESCRIPTION", 48) + "  IMAGE"
	out = append(out, infoLine{text: styleColHead.Render(head)})
	for _, c := range ctrs {
		desc := ContainerDescription(c)
		cpu, mem, disk := usageCells(c.Stats, c.Disk, ContainerRunning(c.State), false)
		s := fit(styleText.Render(c.Name), nameW) + "  " + fit(stateStyle(c.State).Render(c.State), 10) +
			"  " + fitRight(cpu, usageW) + "  " + fitRight(mem, usageW) + "  " + fitRight(disk, usageW) +
			"  " + fitRight(uptimeCell(c.Started, ContainerRunning(c.State), now, false), usageW)
		if desc != "" {
			s += "  " + fit(styleText.Render(desc), 48)
		} else {
			s += "  " + fit("", 48)
		}
		s += "  " + styleDim.Render(shortImage(c.Image))
		if c.Traefik != nil {
			s += styleDim.Render("  (traefik)")
		}
		out = append(out, infoLine{text: s})
	}
	return out
}
