// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 UncleJS

// Package ui is the Bubble Tea front end of podmanTUI.
package ui

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/help"
	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/UncleJS/podmanTUI/internal/actions"
	"github.com/UncleJS/podmanTUI/internal/podman"
	"github.com/UncleJS/podmanTUI/internal/probe"
	"github.com/UncleJS/podmanTUI/internal/urls"
)

// Prober is the probe cache the UI reads from. *probe.Prober implements it.
type Prober interface {
	Get(addr string) (probe.Result, bool)
	Probe(ctx context.Context, addrs []string) map[string]probe.Result
}

// Actions performs side effects. *actions.Executor implements it.
type Actions interface {
	OpenURL(url string) error
	Lifecycle(ctx context.Context, verb string, t actions.Target) error
	StreamLogs(ctx context.Context, id string) (<-chan string, error)
	StreamPodLogs(ctx context.Context, id string) (<-chan string, error)
}

// Config configures a Model.
type Config struct {
	Source   podman.Source
	Prober   Prober         // nil: no probing
	Actions  Actions        // nil: actions.Default
	Interval time.Duration  // refresh interval, default 2s
	ShowAll  bool           // start with all (not only running) objects
	HostMode urls.HostMode  // initial URL host mode
	Hosts    urls.Hosts     // detected LAN IP / host name
	Version  string
	Out      io.Writer      // where OSC 52 sequences go, default os.Stdout
	Now      func() time.Time
}

type mode int

const (
	modeList mode = iota
	modeFilter
	modeConfirm
	modePicker
	modeLogs
)

const (
	statusTTL     = 6 * time.Second
	maxLogLines   = 5000
	fetchTimeout  = 15 * time.Second
	probeTimeout  = 15 * time.Second
	actionTimeout = 90 * time.Second
)

// Model is the root Bubble Tea model.
type Model struct {
	cfg  Config
	keys keyMap
	lkey logKeys
	help help.Model

	width, height int

	snap      podman.Snapshot
	haveSnap  bool
	lastFetch time.Time
	fetching  bool
	probing   bool

	filter Filter
	rows   []Row
	cursor int
	selKey string
	offset int

	hostMode urls.HostMode

	mode   mode
	input  textinput.Model
	status string
	isErr  bool
	statAt time.Time

	confirmVerb string
	confirmRow  Row

	pickLinks  []LinkInfo
	pickCursor int
	pickCopy   bool

	logView   viewport.Model
	logLines  []string
	logTitle  string
	logGen    int
	logCancel context.CancelFunc
	logEnded  bool
	logFollow bool
}

// New builds a Model from cfg.
func New(cfg Config) *Model {
	if cfg.Interval <= 0 {
		cfg.Interval = 2 * time.Second
	}
	if cfg.Actions == nil {
		cfg.Actions = actions.Default
	}
	if cfg.Out == nil {
		cfg.Out = os.Stdout
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	ti := textinput.New()
	ti.Prompt = "/ "
	ti.Placeholder = "name, image or pod"
	ti.CharLimit = 128
	h := help.New()
	h.ShortSeparator = " · "
	return &Model{
		cfg:      cfg,
		keys:     defaultKeys(),
		lkey:     defaultLogKeys(),
		help:     h,
		filter:   Filter{All: cfg.ShowAll},
		hostMode: cfg.HostMode,
		input:    ti,
		width:    100,
		height:   30,
		cursor:   -1,
	}
}

// --- messages ---

type tickMsg time.Time

type snapshotMsg struct {
	snap podman.Snapshot
	err  error
}

type probeMsg struct{}

type actionMsg struct {
	verb, name string
	err        error
}

type statusMsg struct {
	text  string
	isErr bool
}

type logStartMsg struct {
	gen int
	ch  <-chan string
	err error
}

type logLinesMsg struct {
	gen    int
	ch     <-chan string
	lines  []string
	closed bool
}

// --- commands ---

func (m *Model) tick() tea.Cmd {
	return tea.Tick(m.cfg.Interval, func(t time.Time) tea.Msg { return tickMsg(t) })
}

func (m *Model) fetch() tea.Cmd {
	if m.fetching || m.cfg.Source == nil {
		return nil
	}
	m.fetching = true
	src := m.cfg.Source
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), fetchTimeout)
		defer cancel()
		s, err := src.Snapshot(ctx)
		return snapshotMsg{snap: s, err: err}
	}
}

func (m *Model) probe() tea.Cmd {
	if m.probing || m.cfg.Prober == nil {
		return nil
	}
	addrs := ProbeAddrs(m.snap)
	if len(addrs) == 0 {
		return nil
	}
	m.probing = true
	p := m.cfg.Prober
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
		defer cancel()
		p.Probe(ctx, addrs)
		return probeMsg{}
	}
}

func waitLogs(gen int, ch <-chan string) tea.Cmd {
	return func() tea.Msg {
		first, ok := <-ch
		if !ok {
			return logLinesMsg{gen: gen, ch: ch, closed: true}
		}
		lines := []string{first}
		for len(lines) < 500 {
			select {
			case l, ok := <-ch:
				if !ok {
					return logLinesMsg{gen: gen, ch: ch, lines: lines, closed: true}
				}
				lines = append(lines, l)
			default:
				return logLinesMsg{gen: gen, ch: ch, lines: lines}
			}
		}
		return logLinesMsg{gen: gen, ch: ch, lines: lines}
	}
}

// Init starts the first fetch and the refresh ticker.
func (m *Model) Init() tea.Cmd {
	return tea.Batch(m.fetch(), m.tick())
}

// --- helpers ---

func (m *Model) setStatus(text string, isErr bool) {
	m.status, m.isErr, m.statAt = text, isErr, m.cfg.Now()
}

func (m *Model) rebuild() {
	m.rows = BuildRows(m.snap, m.filter)
	m.cursor = FindRow(m.rows, m.selKey, m.cursor)
	m.syncSel()
}

func (m *Model) syncSel() {
	if m.cursor >= 0 && m.cursor < len(m.rows) {
		m.selKey = m.rows[m.cursor].Key()
	}
}

func (m *Model) selected() (Row, bool) {
	if m.cursor < 0 || m.cursor >= len(m.rows) {
		return Row{}, false
	}
	return m.rows[m.cursor], true
}

func (m *Model) probeGet() func(string) (probe.Result, bool) {
	if m.cfg.Prober == nil {
		return nil
	}
	return m.cfg.Prober.Get
}

func (m *Model) linksFor(r Row) []LinkInfo {
	return BuildLinks(r.LinkPorts, m.hostMode, m.cfg.Hosts, m.probeGet())
}

func (m *Model) move(delta int) {
	if len(m.rows) == 0 {
		return
	}
	m.cursor = max(0, min(len(m.rows)-1, m.cursor+delta))
	m.syncSel()
}

// --- update ---

// Update handles messages.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.help.Width = msg.Width
		m.resizeLogs()
		return m, nil

	case tickMsg:
		if m.status != "" && m.cfg.Now().Sub(m.statAt) > statusTTL && m.mode != modeConfirm {
			m.status = ""
		}
		return m, tea.Batch(m.tick(), m.fetch())

	case snapshotMsg:
		m.fetching = false
		if msg.err != nil {
			m.setStatus("podman: "+oneLine(msg.err.Error()), true)
			return m, nil
		}
		m.snap, m.haveSnap = msg.snap, true
		m.lastFetch = msg.snap.Taken
		if m.lastFetch.IsZero() {
			m.lastFetch = m.cfg.Now()
		}
		m.rebuild()
		return m, m.probe()

	case probeMsg:
		m.probing = false
		return m, nil

	case actionMsg:
		if msg.err != nil {
			m.setStatus(fmt.Sprintf("%s %s failed: %s", msg.verb, msg.name, oneLine(msg.err.Error())), true)
		} else {
			m.setStatus(fmt.Sprintf("%s %s: done", msg.verb, msg.name), false)
		}
		return m, m.fetch()

	case statusMsg:
		m.setStatus(msg.text, msg.isErr)
		return m, nil

	case logStartMsg:
		if msg.gen != m.logGen || m.mode != modeLogs {
			return m, nil
		}
		if msg.err != nil {
			m.appendLogs([]string{"-- " + oneLine(msg.err.Error()) + " --"})
			m.logEnded = true
			return m, nil
		}
		return m, waitLogs(msg.gen, msg.ch)

	case logLinesMsg:
		if msg.gen != m.logGen || m.mode != modeLogs {
			return m, nil
		}
		m.appendLogs(msg.lines)
		if msg.closed {
			m.logEnded = true
			m.appendLogs([]string{"-- log stream ended --"})
			return m, nil
		}
		return m, waitLogs(msg.gen, msg.ch)

	case tea.KeyMsg:
		return m.handleKey(msg)
	}
	if m.mode == modeFilter {
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(msg)
		return m, cmd
	}
	return m, nil
}

func (m *Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if msg.String() == "ctrl+c" {
		m.stopLogs()
		return m, tea.Quit
	}
	switch m.mode {
	case modeFilter:
		return m.keyFilter(msg)
	case modeConfirm:
		return m.keyConfirm(msg)
	case modePicker:
		return m.keyPicker(msg)
	case modeLogs:
		return m.keyLogs(msg)
	}
	return m.keyList(msg)
}

func (m *Model) keyList(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	k := m.keys
	switch {
	case key.Matches(msg, k.Quit):
		return m, tea.Quit
	case key.Matches(msg, k.Up):
		m.move(-1)
	case key.Matches(msg, k.Down):
		m.move(1)
	case key.Matches(msg, k.PageUp):
		m.move(-max(1, m.bodyHeight()-1))
	case key.Matches(msg, k.PageDown):
		m.move(max(1, m.bodyHeight()-1))
	case key.Matches(msg, k.Home):
		m.move(-len(m.rows))
	case key.Matches(msg, k.End):
		m.move(len(m.rows))
	case key.Matches(msg, k.Open):
		return m, m.openOrCopy(false)
	case key.Matches(msg, k.Copy):
		return m, m.openOrCopy(true)
	case key.Matches(msg, k.Start):
		if r, ok := m.selected(); ok {
			return m, m.runAction(actions.VerbStart, r)
		}
	case key.Matches(msg, k.Stop):
		m.askConfirm(actions.VerbStop)
	case key.Matches(msg, k.Restart):
		m.askConfirm(actions.VerbRestart)
	case key.Matches(msg, k.Logs):
		return m, m.openLogs()
	case key.Matches(msg, k.Host):
		m.hostMode = m.hostMode.Next()
		m.setStatus("URL host: "+m.hostLabel(), false)
	case key.Matches(msg, k.All):
		m.filter.All = !m.filter.All
		m.rebuild()
	case key.Matches(msg, k.Filter):
		m.mode = modeFilter
		m.input.SetValue(m.filter.Query)
		m.input.CursorEnd()
		return m, m.input.Focus()
	case key.Matches(msg, k.Clear):
		if m.filter.Query != "" {
			m.filter.Query = ""
			m.rebuild()
		}
	case key.Matches(msg, k.Refresh):
		m.setStatus("refreshing…", false)
		return m, m.fetch()
	case key.Matches(msg, k.Help):
		m.help.ShowAll = !m.help.ShowAll
	}
	return m, nil
}

func (m *Model) keyFilter(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.input.Blur()
		m.mode = modeList
		m.filter.Query = ""
		m.rebuild()
		return m, nil
	case "enter":
		m.input.Blur()
		m.mode = modeList
		return m, nil
	case "up", "down":
		if msg.String() == "up" {
			m.move(-1)
		} else {
			m.move(1)
		}
		return m, nil
	}
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	if q := m.input.Value(); q != m.filter.Query {
		m.filter.Query = q
		m.rebuild()
	}
	return m, cmd
}

func (m *Model) askConfirm(verb string) {
	r, ok := m.selected()
	if !ok {
		return
	}
	m.confirmVerb, m.confirmRow = verb, r
	m.mode = modeConfirm
}

func (m *Model) keyConfirm(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "y", "Y":
		m.mode = modeList
		return m, m.runAction(m.confirmVerb, m.confirmRow)
	case "n", "N", "esc", "q":
		m.mode = modeList
		m.setStatus(m.confirmVerb+" cancelled", false)
	}
	return m, nil
}

func (m *Model) runAction(verb string, r Row) tea.Cmd {
	how := "podman"
	if r.Unit != "" {
		how = "systemctl --user " + r.Unit
	}
	m.setStatus(fmt.Sprintf("%s %s %s via %s…", progressive(verb), r.KindLabel(), r.Name, how), false)
	act, t := m.cfg.Actions, r.Target()
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), actionTimeout)
		defer cancel()
		return actionMsg{verb: verb, name: r.Name, err: act.Lifecycle(ctx, verb, t)}
	}
}

func progressive(verb string) string {
	switch verb {
	case actions.VerbStop:
		return "stopping"
	case actions.VerbStart:
		return "starting"
	default:
		return "restarting"
	}
}

func (m *Model) openOrCopy(copyIt bool) tea.Cmd {
	r, ok := m.selected()
	if !ok {
		return nil
	}
	links := m.linksFor(r)
	if l, ok := DirectLink(links); ok {
		return m.useLink(l, copyIt)
	}
	cands := URLLinks(links)
	if len(cands) == 0 {
		where := r.Name
		if r.Kind == RowMember {
			where = "pod " + r.PodName
		}
		m.setStatus("no published TCP port on "+where, true)
		return nil
	}
	m.pickLinks, m.pickCursor, m.pickCopy = cands, 0, copyIt
	m.mode = modePicker
	return nil
}

func (m *Model) useLink(l LinkInfo, copyIt bool) tea.Cmd {
	u := l.URL
	if copyIt {
		seq := actions.OSC52Copy(u)
		if os.Getenv("TMUX") != "" {
			seq = "\x1bPtmux;" + strings.ReplaceAll(seq, "\x1b", "\x1b\x1b") + "\x1b\\"
		}
		out := m.cfg.Out
		m.setStatus("copied "+u+" (OSC 52)", false)
		return func() tea.Msg {
			if _, err := io.WriteString(out, seq); err != nil {
				return statusMsg{text: "copy failed: " + err.Error(), isErr: true}
			}
			return nil
		}
	}
	act := m.cfg.Actions
	m.setStatus("opening "+u, false)
	return func() tea.Msg {
		if err := act.OpenURL(u); err != nil {
			return statusMsg{text: "open failed: " + oneLine(err.Error()), isErr: true}
		}
		return statusMsg{text: "opened " + u}
	}
}

func (m *Model) keyPicker(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	s := msg.String()
	switch s {
	case "esc", "q":
		m.mode = modeList
		return m, nil
	case "up", "k":
		m.pickCursor = max(0, m.pickCursor-1)
	case "down", "j":
		m.pickCursor = min(len(m.pickLinks)-1, m.pickCursor+1)
	case "enter", "o", "y":
		m.mode = modeList
		copyIt := m.pickCopy || s == "y"
		return m, m.useLink(m.pickLinks[m.pickCursor], copyIt)
	default:
		if len(s) == 1 && s[0] >= '1' && s[0] <= '9' {
			if i := int(s[0] - '1'); i < len(m.pickLinks) {
				m.mode = modeList
				return m, m.useLink(m.pickLinks[i], m.pickCopy)
			}
		}
	}
	return m, nil
}

// --- logs ---

func (m *Model) openLogs() tea.Cmd {
	r, ok := m.selected()
	if !ok {
		return nil
	}
	m.stopLogs()
	m.logGen++
	gen := m.logGen
	ctx, cancel := context.WithCancel(context.Background())
	m.logCancel = cancel
	m.logLines = nil
	m.logEnded = false
	m.logFollow = true
	m.logTitle = fmt.Sprintf("logs · %s %s", r.KindLabel(), r.Name)
	m.mode = modeLogs
	m.logView = viewport.New(m.width, m.logHeight())
	m.logView.SetHorizontalStep(8)
	m.logView.SetContent("")
	act, t := m.cfg.Actions, r.Target()
	return func() tea.Msg {
		var ch <-chan string
		var err error
		if t.Kind == actions.KindPod {
			ch, err = act.StreamPodLogs(ctx, t.ID)
		} else {
			ch, err = act.StreamLogs(ctx, t.ID)
		}
		return logStartMsg{gen: gen, ch: ch, err: err}
	}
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
	m.logView.Width = m.width
	m.logView.Height = m.logHeight()
	if m.logFollow {
		m.logView.GotoBottom()
	}
}

func (m *Model) appendLogs(lines []string) {
	if len(lines) == 0 {
		return
	}
	follow := m.logFollow || m.logView.AtBottom()
	m.logLines = append(m.logLines, lines...)
	if n := len(m.logLines); n > maxLogLines {
		m.logLines = append([]string(nil), m.logLines[n-maxLogLines:]...)
	}
	m.logView.SetContent(strings.Join(m.logLines, "\n"))
	if follow {
		m.logView.GotoBottom()
	}
}

func (m *Model) keyLogs(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch {
	case key.Matches(msg, m.lkey.Back):
		m.stopLogs()
		m.logGen++ // drop in-flight messages of this stream
		m.mode = modeList
		return m, nil
	case key.Matches(msg, m.lkey.Follow):
		m.logFollow = true
		m.logView.GotoBottom()
		return m, nil
	}
	var cmd tea.Cmd
	m.logView, cmd = m.logView.Update(msg)
	m.logFollow = m.logView.AtBottom()
	return m, cmd
}

func oneLine(s string) string {
	s = strings.TrimSpace(s)
	s = strings.ReplaceAll(s, "\r", "")
	return strings.Join(strings.Fields(strings.ReplaceAll(s, "\n", " ⏎ ")), " ")
}
