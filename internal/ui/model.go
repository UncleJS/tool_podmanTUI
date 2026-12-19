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

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"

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
	StreamLogs(ctx context.Context, id string, opt actions.LogOptions) (<-chan string, error)
	StreamPodLogs(ctx context.Context, id string, opt actions.LogOptions) (<-chan string, error)
	StreamEvents(ctx context.Context, opt actions.EventOptions) (<-chan string, error)
	Healthcheck(ctx context.Context, id string) (string, error)
	InspectJSON(ctx context.Context, t actions.Target) ([]byte, error)
}

// Inspector reads `podman inspect` details of containers. *podman.Client
// implements it.
type Inspector interface {
	Inspect(ctx context.Context, ids []string) (map[string]podman.Inspect, error)
}

// Config configures a Model.
type Config struct {
	Source  podman.Source
	Prober  Prober  // nil: no probing
	Actions Actions // nil: actions.Default
	// Inspector supplies the info view's state, mounts and networks; nil
	// uses Source when it implements Inspector.
	Inspector Inspector
	Interval  time.Duration // refresh interval, default 2s
	ShowAll   bool          // start with all (not only running) objects
	HostMode  urls.HostMode // initial URL host mode
	Hosts     urls.Hosts    // detected LAN IP / host name
	Version   string
	Out       io.Writer // where OSC 52 sequences go, default os.Stdout
	Now       func() time.Time
	// Collapsed starts with all pods collapsed.
	Collapsed bool
	// Mouse starts with mouse capture on (cell motion); the m key
	// toggles it.
	Mouse bool
}

type mode int

const (
	modeList mode = iota
	modeFilter
	modeConfirm
	modePicker
	modeLogs
	modeInfo
)

const (
	statusTTL     = 6 * time.Second
	maxLogLines   = 5000
	fetchTimeout  = 15 * time.Second
	probeTimeout  = 15 * time.Second
	actionTimeout = 90 * time.Second
	doubleClick   = 500 * time.Millisecond
	bodyTop       = 2 // screen line of the first list row (after header and column heads)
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

	// collapsed holds per-pod overrides (pod ID → hidden); pods without one
	// follow collapseAll.
	collapsed   map[string]bool
	collapseAll bool

	// Hit-testing state from the last View: row key per visible body line
	// ("" for headers) and the link on each detail pane line.
	bodyKeys    []string
	detailLinks map[int]LinkInfo
	mouseOn     bool
	lastClick   string // row key of the last left click
	lastClickAt time.Time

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

	// Pager (modeLogs): logs, events or inspect JSON of pagerRow; Back
	// returns to pagerBack.
	pager     pagerKind
	pagerRow  Row
	pagerBack mode
	logWin    int  // index into logWindows
	evAll     bool // events of everything, not only pagerRow
	evSince   int  // index into eventSince
	evCat     int  // index into eventCats

	logView   viewport.Model
	logLines  []string
	logTitle  string
	logGen    int
	logCancel context.CancelFunc
	logEnded  bool
	logFollow bool

	// Info view: the row it describes (by key, refreshed from each
	// snapshot), its lines, the selected line (index and key, so the
	// selection survives refreshes), the scroll offset and, from the last
	// View, the content line on each body screen line (-1 for none).
	ikey       infoKeys
	infoKey    string
	infoRow    Row
	infoLines  []infoLine
	infoCur    int
	infoSelKey string
	infoOffset int
	infoHits   []int

	// podman inspect of the info view's row (and its pod's infra
	// container), keyed by container ID; inspKey is the info row it was
	// read for.
	insp       map[string]podman.Inspect
	inspKey    string
	inspErr    string
	inspecting bool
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
	if cfg.Inspector == nil {
		if in, ok := cfg.Source.(Inspector); ok {
			cfg.Inspector = in
		}
	}
	ti := textinput.New()
	ti.Prompt = "/ "
	ti.Placeholder = "name, image or pod"
	ti.CharLimit = 128
	ti.SetStyles(textinput.DefaultStyles(true))
	h := help.New()
	h.ShortSeparator = " · "
	h.Styles = help.DefaultStyles(true)
	return &Model{
		cfg:      cfg,
		keys:     defaultKeys(),
		lkey:     defaultLogKeys(),
		ikey:     defaultInfoKeys(),
		help:     h,
		filter:   Filter{All: cfg.ShowAll},
		hostMode: cfg.HostMode,
		input:    ti,
		width:    100,
		height:   30,
		cursor:   -1,

		collapsed:   map[string]bool{},
		collapseAll: cfg.Collapsed,
		mouseOn:     cfg.Mouse,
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

type healthMsg struct {
	name string
	text string
	err  bool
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

// Init starts the first fetch and the refresh ticker, and asks the
// terminal for its background colour (the styles start dark).
func (m *Model) Init() tea.Cmd {
	return tea.Batch(m.fetch(), m.tick(), tea.RequestBackgroundColor)
}

// setDark switches the palette and the bubbles' styles to a dark or light
// terminal background.
func (m *Model) setDark(dark bool) {
	setTheme(dark)
	m.help.Styles = help.DefaultStyles(dark)
	m.input.SetStyles(textinput.DefaultStyles(dark))
	switch {
	case m.mode == modeInfo:
		m.rebuildInfo() // the info lines are rendered with the styles
	case m.mode == modeLogs && m.pager == pagerEvents:
		m.renderPager() // so are the event lines
	}
}

// --- helpers ---

func (m *Model) setStatus(text string, isErr bool) {
	m.status, m.isErr, m.statAt = text, isErr, m.cfg.Now()
}

func (m *Model) rebuild() {
	m.rows = BuildRows(m.snap, m.filter, m.isCollapsed)
	m.cursor = FindRow(m.rows, m.selKey, m.cursor)
	m.syncSel()
}

func (m *Model) isCollapsed(podID string) bool {
	if v, ok := m.collapsed[podID]; ok {
		return v
	}
	return m.collapseAll
}

// podOf is the pod ID a pod or member row belongs to ("" for standalone).
func podOf(r Row) string {
	switch r.Kind {
	case RowPod:
		return r.ID
	case RowMember:
		return r.PodID
	}
	return ""
}

// setCollapsed collapses or expands the pod of r. Collapsing from a member
// row moves the selection to its pod.
func (m *Model) setCollapsed(r Row, hide bool) {
	id := podOf(r)
	if id == "" {
		return
	}
	if hide {
		m.selKey = "pod:" + id
	}
	m.collapsed[id] = hide
	m.rebuild()
	if m.filter.Query != "" {
		m.setStatus("pods stay expanded while a filter is set", false)
	}
}

// toggleSelected toggles the selected pod; on a member it collapses its pod.
func (m *Model) toggleSelected() {
	r, ok := m.selected()
	if !ok {
		return
	}
	switch r.Kind {
	case RowPod:
		m.setCollapsed(r, !m.isCollapsed(r.ID))
	case RowMember:
		m.setCollapsed(r, true)
	}
}

// setCollapseAll collapses or expands every pod.
func (m *Model) setCollapseAll(hide bool) {
	if r, ok := m.selected(); ok && hide && r.Kind == RowMember {
		m.selKey = "pod:" + r.PodID
	}
	m.collapseAll = hide
	m.collapsed = map[string]bool{}
	m.rebuild()
	if hide {
		m.setStatus("collapsed all pods", false)
	} else {
		m.setStatus("expanded all pods", false)
	}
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
	links := BuildLinks(r.LinkPorts, m.hostMode, m.cfg.Hosts, m.probeGet())
	if r.Kind == RowPod || r.Kind == RowMember {
		links = WithOwners(links, r.Owners)
	}
	return links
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
		m.help.SetWidth(msg.Width)
		m.resizeLogs()
		if m.mode == modeInfo {
			m.rebuildInfo()
			m.infoEnsureVisible()
		}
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
		if m.mode == modeInfo {
			m.rebuildInfo()
			return m, tea.Batch(m.probe(), m.fetchInspect())
		}
		return m, m.probe()

	case probeMsg:
		m.probing = false
		if m.mode == modeInfo {
			m.rebuildInfo() // probe results can change URL schemes
		}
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

	case healthMsg:
		m.setStatus(msg.text, msg.err)
		return m, m.fetch()

	case inspectMsg:
		m.inspecting = false
		if msg.key != m.infoKey {
			// for a row that is no longer shown; read the current one now
			return m, m.fetchInspect()
		}
		m.inspKey = msg.key
		if msg.err != nil {
			// drop the old data: it may be of a container that is gone
			m.insp, m.inspErr = nil, oneLine(msg.err.Error())
		} else {
			m.insp, m.inspErr = msg.data, ""
		}
		if m.mode == modeInfo {
			m.rebuildInfo()
		}
		return m, nil

	case jsonMsg:
		if msg.gen != m.logGen || m.mode != modeLogs {
			return m, nil
		}
		m.logEnded = true
		if msg.err != nil {
			m.appendLogs([]string{"-- " + oneLine(msg.err.Error()) + " --"})
			return m, nil
		}
		m.appendLogs(strings.Split(strings.TrimRight(string(msg.data), "\n"), "\n"))
		m.logFollow = false
		m.logView.GotoTop()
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
			m.appendLogs([]string{"-- stream ended --"})
			return m, nil
		}
		return m, waitLogs(msg.gen, msg.ch)

	case tea.BackgroundColorMsg:
		m.setDark(msg.IsDark())
		return m, nil

	case tea.KeyPressMsg:
		return m.handleKey(msg)

	case tea.MouseMsg:
		return m.handleMouse(msg)
	}
	if m.mode == modeFilter {
		// Pastes (tea.PasteMsg) and the text input's own async messages
		// land here; keep the filter in step with the input either way.
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(msg)
		m.syncFilter()
		return m, cmd
	}
	return m, nil
}

func (m *Model) handleKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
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
	case modeInfo:
		return m.keyInfo(msg)
	}
	return m.keyList(msg)
}

func (m *Model) keyList(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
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
	case key.Matches(msg, k.Toggle):
		m.toggleSelected()
	case key.Matches(msg, k.Collapse):
		if r, ok := m.selected(); ok {
			m.setCollapsed(r, true)
		}
	case key.Matches(msg, k.Expand):
		if r, ok := m.selected(); ok && r.Kind == RowPod {
			m.setCollapsed(r, false)
		}
	case key.Matches(msg, k.CollapseAll):
		m.setCollapseAll(true)
	case key.Matches(msg, k.ExpandAll):
		m.setCollapseAll(false)
	case key.Matches(msg, k.Mouse):
		m.mouseOn = !m.mouseOn
		if m.mouseOn {
			m.setStatus("mouse on (m releases it for text selection and ctrl+click)", false)
			return m, nil // View turns the capture on
		}
		m.setStatus("mouse off: the terminal handles selection and links (m captures it again)", false)
		return m, nil // View turns the capture off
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
	case key.Matches(msg, k.Events):
		return m, m.openEvents(false)
	case key.Matches(msg, k.AllEvents):
		return m, m.openEvents(true)
	case key.Matches(msg, k.Inspect):
		if r, ok := m.selected(); ok {
			return m, m.openJSON(r, modeList)
		}
	case key.Matches(msg, k.Health):
		if r, ok := m.selected(); ok {
			return m, m.runHealthcheck(r)
		}
	case key.Matches(msg, k.Info):
		return m, m.openInfo()
	case key.Matches(msg, k.Host):
		m.hostMode = m.hostMode.Next()
		m.setStatus("URL host: "+m.hostLabel(), false)
	case key.Matches(msg, k.All):
		m.filter.All = !m.filter.All
		m.rebuild()
	case key.Matches(msg, k.Sort):
		m.filter.Sort = m.filter.Sort.Next()
		m.rebuild() // the selection follows its row key
		m.setStatus("sort: "+m.filter.Sort.String(), false)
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

func (m *Model) keyFilter(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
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
	m.syncFilter()
	return m, cmd
}

// syncFilter applies the text input's value as the filter query.
func (m *Model) syncFilter() {
	if q := m.input.Value(); q != m.filter.Query {
		m.filter.Query = q
		m.rebuild()
	}
}

func (m *Model) askConfirm(verb string) {
	r, ok := m.selected()
	if !ok {
		return
	}
	m.confirmVerb, m.confirmRow = verb, r
	m.mode = modeConfirm
}

func (m *Model) keyConfirm(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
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
		return m.copyText(u, "copied "+u+" (OSC 52)")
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

// copyText puts text on the clipboard with OSC 52 and shows done.
func (m *Model) copyText(text, done string) tea.Cmd {
	seq := actions.OSC52Copy(text)
	if os.Getenv("TMUX") != "" {
		seq = "\x1bPtmux;" + strings.ReplaceAll(seq, "\x1b", "\x1b\x1b") + "\x1b\\"
	}
	out := m.cfg.Out
	m.setStatus(done, false)
	return func() tea.Msg {
		if _, err := io.WriteString(out, seq); err != nil {
			return statusMsg{text: "copy failed: " + err.Error(), isErr: true}
		}
		return nil
	}
}

func (m *Model) keyPicker(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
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

// --- mouse ---

// handleMouse maps a mouse event onto the layout of the last View: header
// and column heads, the body (bodyHeight lines from bodyTop), then the
// detail pane.
func (m *Model) handleMouse(msg tea.MouseMsg) (tea.Model, tea.Cmd) {
	if !m.mouseOn {
		return m, nil
	}
	if m.mode == modeLogs {
		if _, ok := msg.(tea.MouseWheelMsg); !ok {
			return m, nil
		}
		var cmd tea.Cmd
		m.logView, cmd = m.logView.Update(msg)
		m.logFollow = m.logView.AtBottom()
		return m, cmd
	}
	if m.mode == modeInfo {
		return m.mouseInfo(msg)
	}
	if m.mode != modeList && m.mode != modePicker {
		return m, nil
	}
	mouse := msg.Mouse()
	detailTop := bodyTop + m.bodyHeight()
	inBody := mouse.Y >= bodyTop && mouse.Y < detailTop
	link, onLink := m.detailLinks[mouse.Y-detailTop]

	if _, ok := msg.(tea.MouseWheelMsg); ok {
		delta := 1
		if mouse.Button == tea.MouseWheelUp {
			delta = -1
		} else if mouse.Button != tea.MouseWheelDown {
			return m, nil
		}
		if m.mode == modePicker {
			m.pickCursor = max(0, min(len(m.pickLinks)-1, m.pickCursor+delta))
		} else {
			m.move(delta)
		}
		return m, nil
	}
	// Only a left press acts; releases, motion and other buttons are ignored.
	if _, ok := msg.(tea.MouseClickMsg); !ok || mouse.Button != tea.MouseLeft {
		return m, nil
	}

	if m.mode == modePicker {
		m.mode = modeList // a click anywhere else cancels
		if onLink {
			return m, m.useLink(link, m.pickCopy)
		}
		return m, nil
	}
	if onLink {
		return m, m.useLink(link, false)
	}
	if !inBody || mouse.Y-bodyTop >= len(m.bodyKeys) {
		return m, nil
	}
	k := m.bodyKeys[mouse.Y-bodyTop]
	if k == "" {
		return m, nil // group header or empty line
	}
	i := FindRow(m.rows, k, -1)
	if i < 0 || m.rows[i].Key() != k {
		return m, nil
	}
	now := m.cfg.Now()
	double := k == m.lastClick && now.Sub(m.lastClickAt) <= doubleClick
	m.lastClick, m.lastClickAt = k, now
	if double {
		m.lastClickAt = time.Time{} // a third click starts over
	}
	m.cursor = i
	m.syncSel()
	r := m.rows[i]
	if r.Kind == RowPod && r.Members > 0 && (double || mouse.X < cursorW+2) {
		m.lastClickAt = time.Time{} // the marker click must not pair with the next one
		m.setCollapsed(r, !m.isCollapsed(r.ID))
		return m, nil
	}
	if double {
		return m, m.openOrCopy(false)
	}
	return m, nil
}

func oneLine(s string) string {
	s = strings.TrimSpace(s)
	s = strings.ReplaceAll(s, "\r", "")
	return strings.Join(strings.Fields(strings.ReplaceAll(s, "\n", " ⏎ ")), " ")
}
