// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 UncleJS

package ui

import "github.com/charmbracelet/bubbles/key"

// keyMap holds the main-list bindings; it implements help.KeyMap.
type keyMap struct {
	Up, Down, PageUp, PageDown, Home, End key.Binding
	Open, Copy                            key.Binding
	Start, Stop, Restart, Logs, Info      key.Binding
	Events, AllEvents, Health, Inspect    key.Binding
	Host, All, Filter, Clear, Refresh     key.Binding
	Sort                                  key.Binding
	Toggle, Collapse, Expand              key.Binding
	CollapseAll, ExpandAll                key.Binding
	Mouse, Click, DoubleClick, Wheel      key.Binding
	Help, Quit                            key.Binding
}

func defaultKeys() keyMap {
	return keyMap{
		Up:       key.NewBinding(key.WithKeys("up", "k"), key.WithHelp("↑/k", "up")),
		Down:     key.NewBinding(key.WithKeys("down", "j"), key.WithHelp("↓/j", "down")),
		PageUp:   key.NewBinding(key.WithKeys("pgup", "ctrl+b"), key.WithHelp("pgup", "page up")),
		PageDown: key.NewBinding(key.WithKeys("pgdown", "ctrl+f"), key.WithHelp("pgdn", "page down")),
		Home:     key.NewBinding(key.WithKeys("home", "g"), key.WithHelp("home/g", "top")),
		End:      key.NewBinding(key.WithKeys("end", "G"), key.WithHelp("end/G", "bottom")),
		Open:     key.NewBinding(key.WithKeys("enter", "o"), key.WithHelp("enter/o", "open URL")),
		Copy:     key.NewBinding(key.WithKeys("y"), key.WithHelp("y", "copy URL")),
		Start:    key.NewBinding(key.WithKeys("s"), key.WithHelp("s", "start")),
		Stop:     key.NewBinding(key.WithKeys("x"), key.WithHelp("x", "stop")),
		Restart:  key.NewBinding(key.WithKeys("R"), key.WithHelp("R", "restart")),
		Logs:     key.NewBinding(key.WithKeys("l"), key.WithHelp("l", "logs")),
		Info:     key.NewBinding(key.WithKeys("i"), key.WithHelp("i", "info/routes")),

		Events:    key.NewBinding(key.WithKeys("e"), key.WithHelp("e", "events")),
		AllEvents: key.NewBinding(key.WithKeys("E"), key.WithHelp("E", "all events")),
		Health:    key.NewBinding(key.WithKeys("H"), key.WithHelp("H", "run health check")),
		Inspect:   key.NewBinding(key.WithKeys("J"), key.WithHelp("J", "inspect JSON")),

		Host:     key.NewBinding(key.WithKeys("h"), key.WithHelp("h", "host mode")),
		All:      key.NewBinding(key.WithKeys("a"), key.WithHelp("a", "running/all")),
		Filter:   key.NewBinding(key.WithKeys("/"), key.WithHelp("/", "filter")),
		Clear:    key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "clear filter")),
		Refresh:  key.NewBinding(key.WithKeys("r"), key.WithHelp("r", "refresh")),
		Sort:     key.NewBinding(key.WithKeys("S"), key.WithHelp("S", "sort name/cpu/mem/disk")),
		Toggle:   key.NewBinding(key.WithKeys(" "), key.WithHelp("space", "fold pod")),
		Collapse: key.NewBinding(key.WithKeys("left"), key.WithHelp("←", "collapse pod")),
		Expand:   key.NewBinding(key.WithKeys("right"), key.WithHelp("→", "expand pod")),

		CollapseAll: key.NewBinding(key.WithKeys("-"), key.WithHelp("-", "collapse all")),
		ExpandAll:   key.NewBinding(key.WithKeys("+", "="), key.WithHelp("+", "expand all")),
		Mouse:       key.NewBinding(key.WithKeys("m"), key.WithHelp("m", "mouse on/off")),
		// Display-only entries for the help; no key press produces these strings.
		Click:       key.NewBinding(key.WithKeys("<click>"), key.WithHelp("click", "select / ▾▸ fold")),
		DoubleClick: key.NewBinding(key.WithKeys("<double-click>"), key.WithHelp("dbl-click", "open URL / fold")),
		Wheel:       key.NewBinding(key.WithKeys("<wheel>"), key.WithHelp("wheel", "move")),

		Help: key.NewBinding(key.WithKeys("?"), key.WithHelp("?", "help")),
		Quit: key.NewBinding(key.WithKeys("q", "ctrl+c"), key.WithHelp("q", "quit")),
	}
}

// ShortHelp is the one-line help.
func (k keyMap) ShortHelp() []key.Binding {
	return []key.Binding{k.Up, k.Down, k.Toggle, k.Open, k.Copy, k.Info, k.Logs, k.Stop, k.Host, k.All, k.Filter, k.Help, k.Quit}
}

// FullHelp is the expanded help.
func (k keyMap) FullHelp() [][]key.Binding {
	return [][]key.Binding{
		{k.Up, k.Down, k.PageUp, k.PageDown, k.Home, k.End},
		{k.Open, k.Copy, k.Info, k.Logs, k.Refresh},
		{k.Events, k.AllEvents, k.Inspect, k.Health},
		{k.Start, k.Stop, k.Restart},
		{k.Toggle, k.Collapse, k.Expand, k.CollapseAll, k.ExpandAll},
		{k.Host, k.All, k.Filter, k.Clear, k.Sort},
		{k.Click, k.DoubleClick, k.Wheel, k.Mouse},
		{k.Help, k.Quit},
	}
}

// logKeys are the bindings of the pager (logs, events and inspect JSON).
type logKeys struct {
	Scroll, Follow, FollowEnd, Top, Back, Quit key.Binding
	Window, Since, Filter, Copy                key.Binding
}

func defaultLogKeys() logKeys {
	return logKeys{
		Scroll:    key.NewBinding(key.WithKeys("up", "down", "pgup", "pgdown"), key.WithHelp("↑↓/pgup/pgdn", "scroll")),
		Follow:    key.NewBinding(key.WithKeys("end", "G", "f"), key.WithHelp("end/f", "follow tail")),
		FollowEnd: key.NewBinding(key.WithKeys("end", "G"), key.WithHelp("end", "follow")),
		Top:       key.NewBinding(key.WithKeys("home", "g"), key.WithHelp("home", "top")),
		Back:      key.NewBinding(key.WithKeys("esc", "q"), key.WithHelp("esc/q", "back")),
		Quit:      key.NewBinding(key.WithKeys("ctrl+c"), key.WithHelp("ctrl+c", "quit")),
		Window:    key.NewBinding(key.WithKeys("t"), key.WithHelp("t", "time window")),
		Since:     key.NewBinding(key.WithKeys("t"), key.WithHelp("t", "since")),
		Filter:    key.NewBinding(key.WithKeys("f"), key.WithHelp("f", "filter")),
		Copy:      key.NewBinding(key.WithKeys("y"), key.WithHelp("y", "copy all")),
	}
}

// helpFor is the short help of the pager showing kind.
func (k logKeys) helpFor(kind pagerKind) []key.Binding {
	switch kind {
	case pagerEvents:
		return []key.Binding{k.Scroll, k.FollowEnd, k.Since, k.Filter, k.Back, k.Quit}
	case pagerJSON:
		return []key.Binding{k.Scroll, k.Top, k.Copy, k.Back, k.Quit}
	}
	return []key.Binding{k.Scroll, k.Follow, k.Window, k.Back, k.Quit}
}

// infoKeys are the bindings of the info/routes view.
type infoKeys struct {
	Up, Down, PageUp, PageDown, Home, End key.Binding
	Open, Copy, Back                      key.Binding
	Inspect, Logs, Events, Health         key.Binding
}

func defaultInfoKeys() infoKeys {
	return infoKeys{
		Up:       key.NewBinding(key.WithKeys("up", "k"), key.WithHelp("↑↓", "select")),
		Down:     key.NewBinding(key.WithKeys("down", "j")),
		PageUp:   key.NewBinding(key.WithKeys("pgup", "ctrl+b")),
		PageDown: key.NewBinding(key.WithKeys("pgdown", "ctrl+f")),
		Home:     key.NewBinding(key.WithKeys("home", "g")),
		End:      key.NewBinding(key.WithKeys("end", "G")),
		Open:     key.NewBinding(key.WithKeys("enter", "o"), key.WithHelp("enter/o", "open")),
		Copy:     key.NewBinding(key.WithKeys("y"), key.WithHelp("y", "copy")),
		Back:     key.NewBinding(key.WithKeys("esc", "q", "i"), key.WithHelp("esc", "back")),
		Inspect:  key.NewBinding(key.WithKeys("J"), key.WithHelp("J", "JSON")),
		Logs:     key.NewBinding(key.WithKeys("l"), key.WithHelp("l", "logs")),
		Events:   key.NewBinding(key.WithKeys("e"), key.WithHelp("e", "events")),
		Health:   key.NewBinding(key.WithKeys("H"), key.WithHelp("H", "health check")),
	}
}

func (k infoKeys) ShortHelp() []key.Binding {
	return []key.Binding{k.Up, k.Open, k.Copy, k.Inspect, k.Logs, k.Events, k.Health, k.Back}
}

func (k infoKeys) FullHelp() [][]key.Binding { return [][]key.Binding{k.ShortHelp()} }
