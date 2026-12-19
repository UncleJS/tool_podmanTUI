// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 UncleJS

package ui

import (
	"context"
	"fmt"
	"strings"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/UncleJS/podmanTUI/internal/actions"
)

// pagerKind is what the full-screen pager (modeLogs) shows.
type pagerKind int

const (
	pagerLogs pagerKind = iota
	pagerEvents
	pagerJSON
)

// logWindows are the log time windows `t` cycles through; the first is the
// default.
var logWindows = []struct {
	label string
	opt   actions.LogOptions
}{
	{"last 200 lines", actions.LogOptions{Tail: 200}},
	{"since 10m", actions.LogOptions{Since: "10m"}},
	{"since 1h", actions.LogOptions{Since: "1h"}},
	{"since 24h", actions.LogOptions{Since: "24h"}},
	{"all", actions.LogOptions{}},
}

// eventSince are the --since values `t` cycles through in the events view.
var eventSince = []string{"10m", "30m", "1h", "24h"}

// defaultEventSince is the index of the default in eventSince.
const defaultEventSince = 1

// eventCats are the event filters `f` cycles through; the first is the
// default. Health check events arrive every interval for every container
// with a check, so the default leaves them out.
var eventCats = []struct {
	label string
	match func(typ, status string) bool
}{
	{"all but health checks", func(_, s string) bool { return s != "health_status" }},
	{"lifecycle", func(t, s string) bool {
		if t != "container" && t != "pod" {
			return false
		}
		switch s {
		case "create", "init", "start", "restart", "stop", "kill", "died", "exited", "oom", "pause", "unpause", "remove", "cleanup":
			return true
		}
		return false
	}},
	{"health checks", func(_, s string) bool { return s == "health_status" }},
	{"images, volumes, networks", func(t, _ string) bool { return t == "image" || t == "volume" || t == "network" }},
	{"all", func(string, string) bool { return true }},
}

type jsonMsg struct {
	gen  int
	data []byte
	err  error
}

// openLogs follows the logs of the selected row.
func (m *Model) openLogs() tea.Cmd {
	r, ok := m.selected()
	if !ok {
		return nil
	}
	return m.openLogsFor(r, modeList)
}

func (m *Model) openLogsFor(r Row, back mode) tea.Cmd {
	m.pager, m.pagerRow, m.pagerBack = pagerLogs, r, back
	m.logWin = 0
	return m.startStream()
}

// openEvents follows the events of the selected row, or all events.
func (m *Model) openEvents(all bool) tea.Cmd {
	r, ok := m.selected()
	if !ok && !all {
		return nil
	}
	return m.openEventsFor(r, all, modeList)
}

func (m *Model) openEventsFor(r Row, all bool, back mode) tea.Cmd {
	m.pager, m.pagerRow, m.pagerBack = pagerEvents, r, back
	m.evAll = all
	m.evSince = defaultEventSince
	m.evCat = 0
	return m.startStream()
}

// startStream (re)starts the log or event stream of the pager with the
// current options.
func (m *Model) startStream() tea.Cmd {
	m.resetPager()
	m.logTitle = m.pagerTitle()
	act, r := m.cfg.Actions, m.pagerRow
	t := r.Target()
	ctx, cancel := context.WithCancel(context.Background())
	m.logCancel = cancel
	gen := m.logGen
	var start func() (<-chan string, error)
	switch m.pager {
	case pagerEvents:
		opt := actions.EventOptions{Since: eventSince[m.evSince]}
		if !m.evAll {
			opt.Target = &t
			if t.Kind == actions.KindPod {
				opt.Names = m.podEventNames(r)
			}
		}
		start = func() (<-chan string, error) { return act.StreamEvents(ctx, opt) }
	default:
		opt := logWindows[m.logWin].opt
		if t.Kind == actions.KindPod {
			start = func() (<-chan string, error) { return act.StreamPodLogs(ctx, t.ID, opt) }
		} else {
			start = func() (<-chan string, error) { return act.StreamLogs(ctx, t.ID, opt) }
		}
	}
	return func() tea.Msg {
		ch, err := start()
		return logStartMsg{gen: gen, ch: ch, err: err}
	}
}

// podEventNames are the names whose events belong to pod r: the pod and
// all of its containers, infra included.
func (m *Model) podEventNames(r Row) []string {
	names := []string{r.Name}
	if p, ok := findPod(m.snap, r.ID); ok {
		for _, c := range p.Containers {
			names = append(names, c.Name)
		}
		if p.InfraID != "" {
			names = append(names, p.InfraID)
		}
	}
	return names
}

// openJSON shows `podman inspect` of r.
func (m *Model) openJSON(r Row, back mode) tea.Cmd {
	m.pager, m.pagerRow, m.pagerBack = pagerJSON, r, back
	m.resetPager()
	m.logFollow = false
	m.logTitle = m.pagerTitle()
	gen, act, t := m.logGen, m.cfg.Actions, r.Target()
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), fetchTimeout)
		defer cancel()
		data, err := act.InspectJSON(ctx, t)
		return jsonMsg{gen: gen, data: data, err: err}
	}
}

// resetPager stops the running stream and shows an empty pager.
func (m *Model) resetPager() {
	m.stopLogs()
	m.logGen++ // drop in-flight messages of the previous stream
	m.logLines = nil
	m.logEnded = false
	m.logFollow = true
	m.mode = modeLogs
	m.logView = viewport.New(viewport.WithWidth(m.width), viewport.WithHeight(m.logHeight()))
	m.logView.SetHorizontalStep(8)
	m.logView.SetContent("")
}

func (m *Model) pagerTitle() string {
	r := m.pagerRow
	what := r.KindLabel() + " " + r.Name
	switch m.pager {
	case pagerEvents:
		if m.evAll {
			what = "all"
		}
		return fmt.Sprintf("events · %s · since %s · %s", what, eventSince[m.evSince], eventCats[m.evCat].label)
	case pagerJSON:
		return "inspect · " + what
	}
	return fmt.Sprintf("logs · %s · %s", what, logWindows[m.logWin].label)
}

func (m *Model) stopLogs() {
	if m.logCancel != nil {
		m.logCancel()
		m.logCancel = nil
	}
}

func (m *Model) logHeight() int { return max(1, m.height-2) }

func (m *Model) resizeLogs() {
	if m.mode != modeLogs {
		return
	}
	m.logView.SetWidth(m.width)
	m.logView.SetHeight(m.logHeight())
	if m.logFollow {
		m.logView.GotoBottom()
	}
}

func (m *Model) appendLogs(lines []string) {
	if len(lines) == 0 {
		return
	}
	follow := m.logFollow || m.logView.AtBottom()
	for _, l := range lines {
		// The viewport counts a tab as zero cells; expand to tab stops of 4.
		m.logLines = append(m.logLines, expandTabs(l, 4))
	}
	if n := len(m.logLines); n > maxLogLines {
		m.logLines = append([]string(nil), m.logLines[n-maxLogLines:]...)
	}
	m.renderPager()
	if follow {
		m.logView.GotoBottom()
	}
}

// pagerShown is the lines the pager shows: for events those that pass the
// filter (notices always), else all of them.
func (m *Model) pagerShown() []string {
	if m.pager != pagerEvents {
		return m.logLines
	}
	cat := eventCats[m.evCat].match
	out := make([]string, 0, len(m.logLines))
	for _, l := range m.logLines {
		typ, status, ok := actions.ParseEventLine(l)
		switch {
		case !ok:
			out = append(out, l)
		case cat(typ, status):
			out = append(out, eventStyle(l, status).Render(l))
		}
	}
	return out
}

// eventStyle colours an event line by its status (and, for health events,
// by the result).
func eventStyle(line, status string) lipgloss.Style {
	switch status {
	case "died", "oom", "kill":
		return styleErr
	case "health_status":
		switch {
		case strings.Contains(line, "→ unhealthy"):
			return styleErr
		case strings.Contains(line, "→ healthy"):
			return styleDim
		}
		return styleWarn
	case "start", "restart", "unpause", "init":
		return styleOK
	case "stop", "pause", "exited":
		return styleWarn
	case "remove", "cleanup", "create":
		return styleDim
	}
	return styleText
}

// eventCount is "<shown> of <all> events" for the events view header.
func (m *Model) eventCount() string {
	all, shown := 0, 0
	cat := eventCats[m.evCat].match
	for _, l := range m.logLines {
		if typ, status, ok := actions.ParseEventLine(l); ok {
			all++
			if cat(typ, status) {
				shown++
			}
		}
	}
	return fmt.Sprintf("%d of %d events", shown, all)
}

func (m *Model) renderPager() {
	m.logView.SetContent(strings.Join(m.pagerShown(), "\n"))
}

func (m *Model) closePager() (tea.Model, tea.Cmd) {
	m.stopLogs()
	m.logGen++ // drop in-flight messages of this stream
	m.mode = m.pagerBack
	if m.mode == modeInfo {
		m.rebuildInfo()
		return m, m.fetchInspect()
	}
	m.mode = modeList
	return m, nil
}

func (m *Model) keyLogs(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	k := m.lkey
	switch {
	case key.Matches(msg, k.Back):
		return m.closePager()
	case m.pager == pagerEvents && key.Matches(msg, k.Filter):
		m.evCat = (m.evCat + 1) % len(eventCats)
		m.logTitle = m.pagerTitle()
		m.renderPager()
		m.logView.GotoBottom()
		m.logFollow = true
		return m, nil
	case m.pager == pagerEvents && key.Matches(msg, k.Since):
		m.evSince = (m.evSince + 1) % len(eventSince)
		return m, m.startStream()
	case m.pager == pagerLogs && key.Matches(msg, k.Window):
		m.logWin = (m.logWin + 1) % len(logWindows)
		return m, m.startStream()
	case m.pager == pagerJSON && key.Matches(msg, k.Copy):
		text := strings.Join(m.logLines, "\n")
		if text == "" {
			return m, nil
		}
		return m, m.copyText(text, fmt.Sprintf("copied %d lines of JSON (OSC 52)", len(m.logLines)))
	case m.pager == pagerJSON && key.Matches(msg, k.Top):
		m.logView.GotoTop()
		return m, nil
	case key.Matches(msg, k.Follow): // "f" filters in the events view, handled above
		m.logFollow = true
		m.logView.GotoBottom()
		return m, nil
	}
	var cmd tea.Cmd
	m.logView, cmd = m.logView.Update(msg)
	m.logFollow = m.logView.AtBottom()
	return m, cmd
}

func (m *Model) viewLogs() string {
	w := max(m.width, 20)
	var state, count string
	switch m.pager {
	case pagerJSON:
		state = "loading…"
		if m.logEnded {
			state = "podman inspect"
		}
		count = fmt.Sprintf("%d lines", len(m.logLines))
	default:
		state = "following"
		if !m.logFollow {
			state = "paused (end follows)"
		}
		if m.logEnded {
			state = "ended"
		}
		count = fmt.Sprintf("%d lines", len(m.logLines))
		if m.pager == pagerEvents {
			count = m.eventCount()
		}
	}
	sep := styleDim.Render(" │ ")
	head := styleHeaderBar.Width(w).MaxWidth(w).Render(clip(" "+styleTitle.Render(m.logTitle)+sep+state+sep+count, w))
	m.help.SetWidth(w)
	foot := clip(m.help.ShortHelpView(m.lkey.helpFor(m.pager)), w)
	return head + "\n" + m.logView.View() + "\n" + foot
}

// expandTabs replaces tabs in s with spaces up to the next multiple of n
// columns (counted in runes; ANSI sequences in s are rare here and only
// shift the stops).
func expandTabs(s string, n int) string {
	if !strings.Contains(s, "\t") {
		return s
	}
	var b strings.Builder
	col := 0
	for _, r := range s {
		if r == '\t' {
			pad := n - col%n
			b.WriteString(strings.Repeat(" ", pad))
			col += pad
			continue
		}
		b.WriteRune(r)
		col++
	}
	return b.String()
}
