// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 UncleJS

package ui

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/UncleJS/podmanTUI/internal/podman"
)

// healthLogShown is how many of the last health check runs the info view lists.
const healthLogShown = 3

type inspectMsg struct {
	key  string
	data map[string]podman.Inspect
	err  error
}

// inspectIDs are the containers the info view of r inspects: the container
// itself, or a pod's members, plus the pod's infra container (it holds the
// network namespace the members share).
func (m *Model) inspectIDs(r Row) []string {
	var ids []string
	podID := ""
	switch r.Kind {
	case RowContainer:
		return []string{r.ID}
	case RowMember:
		ids = append(ids, r.ID)
		podID = r.PodID
	case RowPod:
		podID = r.ID
	}
	if p, ok := findPod(m.snap, podID); ok {
		if r.Kind == RowPod {
			for _, c := range p.Containers {
				if !c.IsInfra {
					ids = append(ids, c.ID)
				}
			}
		}
		if p.InfraID != "" {
			ids = append(ids, p.InfraID)
		}
	}
	return ids
}

// fetchInspect reads the podman inspect details of the info view's row in
// the background. Only one read runs at a time.
func (m *Model) fetchInspect() tea.Cmd {
	if m.inspecting || m.cfg.Inspector == nil || m.mode != modeInfo {
		return nil
	}
	ids := m.inspectIDs(m.infoRow)
	if len(ids) == 0 {
		return nil
	}
	m.inspecting = true
	in, key := m.cfg.Inspector, m.infoKey
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), fetchTimeout)
		defer cancel()
		data, err := in.Inspect(ctx, ids)
		return inspectMsg{key: key, data: data, err: err}
	}
}

// infoInspect is the state, health, mounts and network sections of the info
// view, from podman inspect.
func (m *Model) infoInspect(r Row, ruleW int) []infoLine {
	var out []infoLine
	add := func(s string) { out = append(out, infoLine{text: s}) }
	if m.cfg.Inspector == nil {
		return nil
	}
	if m.insp == nil || m.inspKey != m.infoKey {
		add("")
		add(m.rule("state", ruleW))
		if m.inspErr != "" && m.inspKey == m.infoKey {
			add(styleErr.Render("podman inspect failed: ") + m.inspErr)
		} else {
			add(styleDim.Render("reading podman inspect…"))
		}
		return out
	}
	var ctrs []podman.Inspect // the containers shown, in display order
	if r.Kind == RowPod {
		if p, ok := findPod(m.snap, r.ID); ok {
			for _, c := range p.Containers {
				if in, ok := m.insp[c.ID]; ok && !c.IsInfra {
					ctrs = append(ctrs, in)
				}
			}
		}
	} else if in, ok := m.insp[r.ID]; ok {
		ctrs = append(ctrs, in)
	}

	add("")
	add(m.rule("state", ruleW))
	switch {
	case len(ctrs) == 0 && r.Kind == RowPod:
		add(styleDim.Render("no member containers"))
	case len(ctrs) == 0:
		add(styleDim.Render("not found (removed?)"))
	case r.Kind == RowPod:
		out = append(out, podStateLines(ctrs)...)
	default:
		out = append(out, stateLines(ctrs[0])...)
	}

	add("")
	add(m.rule("mounts", ruleW))
	sizes := m.volumeSizes()
	if r.Kind == RowPod {
		any := false
		for _, in := range ctrs {
			if len(in.Mounts) == 0 {
				continue
			}
			any = true
			add(styleText.Bold(true).Render(in.Name))
			for _, l := range mountLines(in.Mounts, sizes, in.Name) {
				l.text = "  " + l.text
				out = append(out, l)
			}
		}
		if !any {
			add(styleDim.Render("no mounts"))
		}
	} else if len(ctrs) > 0 {
		if len(ctrs[0].Mounts) == 0 {
			add(styleDim.Render("no mounts"))
		}
		out = append(out, mountLines(ctrs[0].Mounts, sizes, ctrs[0].Name)...)
	}

	add("")
	add(m.rule("network", ruleW))
	out = append(out, m.networkLines(r, ctrs)...)
	return out
}

// stateLines describe one container's state and health.
func stateLines(in podman.Inspect) []infoLine {
	var out []infoLine
	add := func(label, val string) {
		out = append(out, infoLine{text: styleDim.Render(fmt.Sprintf("%-9s", label)) + val})
	}
	sep := styleDim.Render(" · ")
	running := strings.EqualFold(in.Status, "running")
	parts := []string{stateStyle(in.Status).Render(in.Status)}
	if !running || in.ExitCode != 0 {
		parts = append(parts, exitText(in.ExitCode))
	}
	parts = append(parts, styleDim.Render("restarts ")+strconv.Itoa(in.RestartCount))
	add("status", strings.Join(parts, sep))
	times := []string{styleDim.Render("started ") + fmtTime(in.StartedAt)}
	if !in.FinishedAt.IsZero() && !running {
		times = append(times, styleDim.Render("finished ")+fmtTime(in.FinishedAt))
	}
	add("", strings.Join(times, sep))
	if in.OOMKilled {
		add("", styleErr.Render("killed for running out of memory (OOM)"))
	}
	if in.Error != "" {
		add("error", styleErr.Render(oneLine(in.Error)))
	}
	if in.Health == nil {
		add("health", styleDim.Render("no health check"))
		return out
	}
	h := in.Health
	hp := []string{healthStyle(h.Status).Render(h.Status)}
	if h.FailingStreak > 0 {
		hp = append(hp, styleErr.Render(fmt.Sprintf("failing streak %d", h.FailingStreak)))
	}
	add("health", strings.Join(hp, sep))
	if in.HealthCmd != "" {
		add("check", styleText.Render(in.HealthCmd))
	}
	for _, l := range lastHealthLogs(h.Log, healthLogShown) {
		add("", healthLogLine(l))
	}
	return out
}

// podStateLines are one line per member: name, state, exit code, restarts
// and health.
func podStateLines(ctrs []podman.Inspect) []infoLine {
	nameW := len("NAME")
	for _, in := range ctrs {
		nameW = max(nameW, min(32, lipgloss.Width(in.Name)))
	}
	out := []infoLine{{text: styleColHead.Render(fit("NAME", nameW) + "  " + fit("STATE", 10) + "  " + fit("EXIT", 8) +
		"  " + fitRight("RESTARTS", 8) + "  HEALTH")}}
	for _, in := range ctrs {
		exit := ""
		if !strings.EqualFold(in.Status, "running") || in.ExitCode != 0 {
			exit = strconv.Itoa(in.ExitCode)
			if in.OOMKilled {
				exit += " OOM"
			}
		}
		health := styleDim.Render("none")
		if h := in.Health; h != nil {
			health = healthStyle(h.Status).Render(h.Status)
			if h.FailingStreak > 0 {
				health += styleErr.Render(fmt.Sprintf(" (failing %d)", h.FailingStreak))
			}
			if logs := lastHealthLogs(h.Log, 1); len(logs) == 1 && logs[0].ExitCode != 0 && logs[0].Output != "" {
				health += styleDim.Render("  " + oneLine(logs[0].Output))
			}
		}
		exitCell := fit(exit, 8)
		if exit != "" && in.ExitCode != 0 {
			exitCell = styleErr.Render(exitCell)
		}
		out = append(out, infoLine{text: fit(styleText.Render(in.Name), nameW) + "  " + fit(stateStyle(in.Status).Render(in.Status), 10) +
			"  " + exitCell + "  " + fitRight(strconv.Itoa(in.RestartCount), 8) + "  " + health})
	}
	return out
}

func exitText(code int) string {
	s := "exit " + strconv.Itoa(code)
	if code != 0 {
		return styleErr.Render(s)
	}
	return s
}

func lastHealthLogs(logs []podman.HealthLog, n int) []podman.HealthLog {
	if len(logs) > n {
		return logs[len(logs)-n:]
	}
	return logs
}

func healthLogLine(l podman.HealthLog) string {
	s := styleDim.Render(fmtTime(l.Start)) + "  "
	exit := "exit " + strconv.Itoa(l.ExitCode)
	if l.ExitCode != 0 {
		s += styleErr.Render(exit)
	} else {
		s += styleOK.Render(exit)
	}
	if !l.Start.IsZero() && !l.End.IsZero() {
		s += styleDim.Render("  " + l.End.Sub(l.Start).Round(time.Millisecond).String())
	}
	if out := oneLine(l.Output); out != "" {
		s += "  " + ansiSafe(out, 120)
	}
	return s
}

// ansiSafe clips s to w cells.
func ansiSafe(s string, w int) string {
	if lipgloss.Width(s) <= w {
		return s
	}
	return fit(s, w)
}

// volumeSizes maps named volume -> size from the last disk scan.
func (m *Model) volumeSizes() map[string]int64 {
	sizes := map[string]int64{}
	addDisk := func(d *podman.DiskUsage) {
		if d == nil {
			return
		}
		for _, v := range d.Volumes {
			sizes[v.Name] = v.Size
		}
	}
	for _, p := range m.snap.Pods {
		addDisk(p.Disk)
		for _, c := range p.Containers {
			addDisk(c.Disk)
		}
	}
	for _, c := range m.snap.Standalone {
		addDisk(c.Disk)
	}
	return sizes
}

// mountSource is what a mount comes from: the volume name, the host path
// of a bind mount, or the mount type.
func mountSource(mt podman.Mount) string {
	switch {
	case mt.Type == "volume" && mt.Name != "":
		return mt.Name
	case mt.Type == "bind" && mt.Source != "":
		return mt.Source
	case mt.Name != "":
		return mt.Name
	case mt.Source != "" && mt.Type != "tmpfs":
		return mt.Source
	}
	return mt.Type
}

// mountLines are one aligned line per mount: type, source, destination,
// rw/ro, the volume size (from the disk scan) and the options. A named
// volume gets a second line with its directory on the host. Volume and
// bind mount lines are selectable: enter/y copy the host path. ctr keys
// the selection so it survives refreshes.
func mountLines(mounts []podman.Mount, sizes map[string]int64, ctr string) []infoLine {
	srcW, dstW := 1, 1
	for _, mt := range mounts {
		srcW = max(srcW, min(48, lipgloss.Width(mountSource(mt))))
		dstW = max(dstW, min(40, lipgloss.Width(mt.Destination)))
	}
	var out []infoLine
	for _, mt := range mounts {
		mode := styleOK.Render("rw")
		if !mt.RW {
			mode = styleWarn.Render("ro")
		}
		size := ""
		if mt.Type == "volume" {
			size = "?"
			if n, ok := sizes[mt.Name]; ok && n >= 0 {
				size = fmtBytes(n)
			}
		}
		s := fit(styleDim.Render(mt.Type), 6) + "  " + fit(styleText.Render(mountSource(mt)), srcW) +
			styleDim.Render(" → ") + fit(mt.Destination, dstW) + "  " + mode + "  " + fitRight(size, 8)
		if opts := mountOptions(mt.Options); opts != "" {
			s += "  " + styleDim.Render(opts)
		}
		if mt.External {
			s += "  " + styleErr.Render(extMark+" outside podman storage")
		}
		// host is where the data lives: a volume's device= directory or
		// share, else its directory in Podman's storage, or the bind source.
		host := mt.HostPath
		if host == "" {
			host = mt.Source
		}
		l := infoLine{text: s}
		if (mt.Type == "volume" || mt.Type == "bind") && host != "" {
			l.path, l.key = host, "mnt:"+ctr+":"+mt.Destination
		}
		out = append(out, l)
		if mt.Type == "volume" && host != "" && host != mountSource(mt) {
			st := styleDim
			if mt.External {
				st = styleErr
			}
			out = append(out, infoLine{text: strings.Repeat(" ", 8) + st.Render("└ host "+host)})
		}
	}
	return out
}

// mountOptions drops the options podman sets on every mount.
func mountOptions(opts []string) string {
	var keep []string
	for _, o := range opts {
		switch o {
		case "rbind", "bind", "rprivate", "private", "rw", "ro", "tmpcopyup":
			continue
		}
		keep = append(keep, o)
	}
	return strings.Join(keep, ",")
}

// networkModeText explains a network mode without addresses of its own.
func networkModeText(mode string) string {
	switch {
	case mode == "pasta":
		return "pasta (user-mode networking: uses the host's addresses; reach it through the published ports)"
	case mode == "slirp4netns":
		return "slirp4netns (user-mode networking; reach it through the published ports)"
	case mode == "host":
		return "host (shares the host's network stack)"
	case mode == "none":
		return "none (no network)"
	case mode == "":
		return "unknown"
	}
	return mode
}

// networkLines list the networks of r: for pod members and pods those of
// the infra container, whose network namespace they share.
func (m *Model) networkLines(r Row, ctrs []podman.Inspect) []infoLine {
	var out []infoLine
	add := func(s string) { out = append(out, infoLine{text: s}) }
	var src podman.Inspect
	note := ""
	podID := r.PodID
	if r.Kind == RowPod {
		podID = r.ID
	}
	switch {
	case r.Kind == RowPod || (len(ctrs) > 0 && strings.HasPrefix(ctrs[0].NetworkMode, "container:")):
		p, ok := findPod(m.snap, podID)
		infra, found := podman.Inspect{}, false
		if ok && p.InfraID != "" {
			infra, found = m.insp[p.InfraID]
		}
		if !found && len(ctrs) > 0 && r.Kind != RowPod {
			// shares another container's namespace that isn't the pod's infra
			add(styleDim.Render("mode ") + "container " + shortID(strings.TrimPrefix(ctrs[0].NetworkMode, "container:")) +
				styleDim.Render(" (shares that container's network)"))
			return out
		}
		if !found {
			add(styleDim.Render("no infra container data"))
			return out
		}
		src = infra
		if r.Kind == RowMember {
			note = "shared with pod " + r.PodName + " (infra container)"
		} else {
			note = "infra container " + infra.Name
		}
	case len(ctrs) > 0:
		src = ctrs[0]
	default:
		return nil
	}
	if note != "" {
		add(styleDim.Render(note))
	}
	if len(src.Networks) == 0 || (len(src.Networks) == 1 && src.Networks[0].IP == "" && src.Networks[0].IPv6 == "") {
		add(styleDim.Render("mode ") + networkModeText(src.NetworkMode))
		return out
	}
	nameW := 1
	for _, n := range src.Networks {
		nameW = max(nameW, min(32, lipgloss.Width(n.Name)))
	}
	sep := styleDim.Render(" · ")
	for _, n := range src.Networks {
		parts := []string{}
		if n.IP != "" {
			ip := n.IP
			if n.PrefixLen > 0 {
				ip += "/" + strconv.Itoa(n.PrefixLen)
			}
			parts = append(parts, styleText.Render(ip))
		}
		if n.IPv6 != "" {
			parts = append(parts, styleText.Render(n.IPv6))
		}
		if n.Gateway != "" {
			parts = append(parts, styleDim.Render("gw ")+n.Gateway)
		}
		if n.MAC != "" {
			parts = append(parts, styleDim.Render("mac ")+n.MAC)
		}
		if len(n.Aliases) > 0 {
			parts = append(parts, styleDim.Render("aliases ")+strings.Join(n.Aliases, ","))
		}
		add(fit(stylePodName.Render(n.Name), nameW) + "  " + strings.Join(parts, sep))
	}
	return out
}

// runHealthcheck runs the health check of r now (for a pod: of every member
// that has one) and reports the result in the status line.
func (m *Model) runHealthcheck(r Row) tea.Cmd {
	type target struct{ id, name string }
	var targets []target
	switch r.Kind {
	case RowPod:
		if p, ok := findPod(m.snap, r.ID); ok {
			for _, c := range p.Containers {
				if !c.IsInfra && c.Health != "" {
					targets = append(targets, target{c.ID, c.Name})
				}
			}
		}
	default:
		if r.Health != "" {
			targets = append(targets, target{r.ID, r.Name})
		}
	}
	if len(targets) == 0 {
		m.setStatus("no health check defined on "+r.KindLabel()+" "+r.Name, true)
		return nil
	}
	m.setStatus("running health check on "+r.KindLabel()+" "+r.Name+"…", false)
	act, name, kind := m.cfg.Actions, r.Name, r.Kind
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), actionTimeout)
		defer cancel()
		var res []string
		bad := false
		for _, t := range targets {
			out, err := act.Healthcheck(ctx, t.id)
			state := "healthy"
			if err != nil {
				bad = true
				state = "unhealthy"
				if o := oneLine(out); o != "" && o != "unhealthy" {
					state += ": " + o
				} else if out == "" {
					state += ": " + oneLine(err.Error())
				}
			}
			if kind != RowPod {
				res = append(res, state)
			} else {
				res = append(res, t.name+" "+state)
			}
		}
		return healthMsg{name: name, text: "health check " + name + ": " + strings.Join(res, ", "), err: bad}
	}
}
