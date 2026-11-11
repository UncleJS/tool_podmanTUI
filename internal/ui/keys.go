// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 UncleJS

package ui

import "github.com/charmbracelet/bubbles/key"

// keyMap holds the main-list bindings; it implements help.KeyMap.
type keyMap struct {
	Up, Down, PageUp, PageDown, Home, End key.Binding
	Open, Copy                            key.Binding
	Start, Stop, Restart, Logs            key.Binding
	Host, All, Filter, Clear, Refresh     key.Binding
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
		Host:     key.NewBinding(key.WithKeys("h"), key.WithHelp("h", "host mode")),
		All:      key.NewBinding(key.WithKeys("a"), key.WithHelp("a", "running/all")),
		Filter:   key.NewBinding(key.WithKeys("/"), key.WithHelp("/", "filter")),
		Clear:    key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "clear filter")),
		Refresh:  key.NewBinding(key.WithKeys("r"), key.WithHelp("r", "refresh")),
		Help:     key.NewBinding(key.WithKeys("?"), key.WithHelp("?", "help")),
		Quit:     key.NewBinding(key.WithKeys("q", "ctrl+c"), key.WithHelp("q", "quit")),
	}
}

// ShortHelp is the one-line help.
func (k keyMap) ShortHelp() []key.Binding {
	return []key.Binding{k.Up, k.Down, k.Open, k.Copy, k.Logs, k.Stop, k.Host, k.All, k.Filter, k.Help, k.Quit}
}

// FullHelp is the expanded help.
func (k keyMap) FullHelp() [][]key.Binding {
	return [][]key.Binding{
		{k.Up, k.Down, k.PageUp, k.PageDown, k.Home, k.End},
		{k.Open, k.Copy, k.Logs, k.Refresh},
		{k.Start, k.Stop, k.Restart},
		{k.Host, k.All, k.Filter, k.Clear},
		{k.Help, k.Quit},
	}
}

// logKeys are the bindings shown in the logs view.
type logKeys struct {
	Scroll, Follow, Back, Quit key.Binding
}

func defaultLogKeys() logKeys {
	return logKeys{
		Scroll: key.NewBinding(key.WithKeys("up", "down", "pgup", "pgdown"), key.WithHelp("↑↓/pgup/pgdn", "scroll")),
		Follow: key.NewBinding(key.WithKeys("end", "G", "f"), key.WithHelp("end/f", "follow tail")),
		Back:   key.NewBinding(key.WithKeys("esc", "q"), key.WithHelp("esc/q", "back")),
		Quit:   key.NewBinding(key.WithKeys("ctrl+c"), key.WithHelp("ctrl+c", "quit")),
	}
}

func (k logKeys) ShortHelp() []key.Binding { return []key.Binding{k.Scroll, k.Follow, k.Back, k.Quit} }

func (k logKeys) FullHelp() [][]key.Binding { return [][]key.Binding{k.ShortHelp()} }
