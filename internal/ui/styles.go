// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 UncleJS

package ui

import (
	"image/color"
	"strings"

	"charm.land/lipgloss/v2"
)

// Palette: dark-friendly, with light-terminal variants. The colours and
// styles are set by setTheme: dark until the terminal reports its
// background (tea.BackgroundColorMsg), then light or dark to match it.
var (
	colAccent   color.Color
	colText     color.Color
	colDim      color.Color
	colGreen    color.Color
	colRed      color.Color
	colYellow   color.Color
	colOrange   color.Color
	colCyan     color.Color
	colBarBg    color.Color
	colSelectBg color.Color
)

var (
	styleTitle     lipgloss.Style
	styleHeaderBar lipgloss.Style
	styleColHead   lipgloss.Style
	styleDim       lipgloss.Style
	styleText      lipgloss.Style
	stylePodName   lipgloss.Style
	styleGroup     lipgloss.Style
	styleSelected  lipgloss.Style
	styleFrontend  lipgloss.Style
	styleLink      lipgloss.Style
	styleBadgeOK   lipgloss.Style
	styleBadgeTCP  lipgloss.Style
	styleBadgeOff  lipgloss.Style
	styleErr       lipgloss.Style
	styleOK        lipgloss.Style
	stylePrompt    lipgloss.Style
	styleRule      lipgloss.Style
	styleKey       lipgloss.Style
	styleWarn      lipgloss.Style
	styleHot       lipgloss.Style
)

func init() { setTheme(true) }

// setTheme picks the light or dark palette and rebuilds the styles from it.
// It runs before the first frame and again when the terminal reports its
// background colour, always on the Bubble Tea event loop.
func setTheme(dark bool) {
	ld := lipgloss.LightDark(dark)
	c := func(light, dark string) color.Color { return ld(lipgloss.Color(light), lipgloss.Color(dark)) }
	colAccent = c("#5A3FC0", "#B4A2FF")
	colText = c("#1F1F28", "#DCDCE4")
	colDim = c("#6E6E80", "#7C7C8E")
	colGreen = c("#1A7F37", "#5FD787")
	colRed = c("#C62828", "#FF6B6B")
	colYellow = c("#9A6700", "#F2CC60")
	colOrange = c("#BC4C00", "#FFA657")
	colCyan = c("#0969DA", "#79C0FF")
	colBarBg = c("#E4E2F0", "#2A2838")
	colSelectBg = c("#D5CCFF", "#3D3660")

	styleTitle = lipgloss.NewStyle().Bold(true).Foreground(colAccent)
	styleHeaderBar = lipgloss.NewStyle().Background(colBarBg).Foreground(colText)
	styleColHead = lipgloss.NewStyle().Bold(true).Foreground(colDim)
	styleDim = lipgloss.NewStyle().Foreground(colDim)
	styleText = lipgloss.NewStyle().Foreground(colText)
	stylePodName = lipgloss.NewStyle().Bold(true).Foreground(colAccent)
	styleGroup = lipgloss.NewStyle().Bold(true).Foreground(colDim).Italic(true)
	styleSelected = lipgloss.NewStyle().Background(colSelectBg).Foreground(colText).Bold(true)
	styleFrontend = lipgloss.NewStyle().Bold(true).Foreground(colGreen)
	styleLink = lipgloss.NewStyle().Foreground(colCyan).Underline(true)
	styleBadgeOK = lipgloss.NewStyle().Foreground(colGreen)
	styleBadgeTCP = lipgloss.NewStyle().Foreground(colYellow)
	styleBadgeOff = lipgloss.NewStyle().Foreground(colRed)
	styleErr = lipgloss.NewStyle().Foreground(colRed).Bold(true)
	styleOK = lipgloss.NewStyle().Foreground(colGreen)
	stylePrompt = lipgloss.NewStyle().Foreground(colYellow).Bold(true)
	styleRule = lipgloss.NewStyle().Foreground(colDim)
	styleKey = lipgloss.NewStyle().Foreground(colAccent).Bold(true)
	styleWarn = lipgloss.NewStyle().Foreground(colYellow)
	styleHot = lipgloss.NewStyle().Foreground(colOrange).Bold(true)
}

// stateStyle colours a pod status or container state.
func stateStyle(state string) lipgloss.Style {
	switch strings.ToLower(state) {
	case "running", "up":
		return lipgloss.NewStyle().Foreground(colGreen)
	case "paused":
		return lipgloss.NewStyle().Foreground(colYellow)
	case "degraded", "restarting", "stopping":
		return lipgloss.NewStyle().Foreground(colOrange)
	case "exited", "dead", "error":
		return lipgloss.NewStyle().Foreground(colRed)
	default: // created, stopped, configured, unknown
		return lipgloss.NewStyle().Foreground(colDim)
	}
}

// healthMark is the mark shown after the state of a container with a
// health check.
// extMark flags a row with mounts stored outside Podman's volume
// directory (bind mounts, device= volumes) in the list.
const extMark = "◆"

func healthMark(h string) string {
	switch h {
	case "healthy":
		return "♥"
	case "unhealthy":
		return "✗"
	case "starting":
		return "…"
	}
	return ""
}

// healthStyle colours a health state.
func healthStyle(h string) lipgloss.Style {
	switch h {
	case "healthy":
		return styleOK
	case "unhealthy":
		return styleErr
	case "starting":
		return styleWarn
	}
	return styleDim
}

// plural picks one or many by n.
func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
