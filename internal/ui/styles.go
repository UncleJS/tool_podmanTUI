// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 UncleJS

package ui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// Palette: dark-friendly, with light-terminal fallbacks.
var (
	colAccent   = lipgloss.AdaptiveColor{Light: "#5A3FC0", Dark: "#B4A2FF"}
	colText     = lipgloss.AdaptiveColor{Light: "#1F1F28", Dark: "#DCDCE4"}
	colDim      = lipgloss.AdaptiveColor{Light: "#6E6E80", Dark: "#7C7C8E"}
	colGreen    = lipgloss.AdaptiveColor{Light: "#1A7F37", Dark: "#5FD787"}
	colRed      = lipgloss.AdaptiveColor{Light: "#C62828", Dark: "#FF6B6B"}
	colYellow   = lipgloss.AdaptiveColor{Light: "#9A6700", Dark: "#F2CC60"}
	colOrange   = lipgloss.AdaptiveColor{Light: "#BC4C00", Dark: "#FFA657"}
	colCyan     = lipgloss.AdaptiveColor{Light: "#0969DA", Dark: "#79C0FF"}
	colBarBg    = lipgloss.AdaptiveColor{Light: "#E4E2F0", Dark: "#2A2838"}
	colSelectBg = lipgloss.AdaptiveColor{Light: "#D5CCFF", Dark: "#3D3660"}
)

var (
	styleTitle     = lipgloss.NewStyle().Bold(true).Foreground(colAccent)
	styleHeaderBar = lipgloss.NewStyle().Background(colBarBg).Foreground(colText)
	styleColHead   = lipgloss.NewStyle().Bold(true).Foreground(colDim)
	styleDim       = lipgloss.NewStyle().Foreground(colDim)
	styleText      = lipgloss.NewStyle().Foreground(colText)
	stylePodName   = lipgloss.NewStyle().Bold(true).Foreground(colAccent)
	styleGroup     = lipgloss.NewStyle().Bold(true).Foreground(colDim).Italic(true)
	styleSelected  = lipgloss.NewStyle().Background(colSelectBg).Foreground(colText).Bold(true)
	styleFrontend  = lipgloss.NewStyle().Bold(true).Foreground(colGreen)
	styleLink      = lipgloss.NewStyle().Foreground(colCyan).Underline(true)
	styleBadgeOK   = lipgloss.NewStyle().Foreground(colGreen)
	styleBadgeTCP  = lipgloss.NewStyle().Foreground(colYellow)
	styleBadgeOff  = lipgloss.NewStyle().Foreground(colRed)
	styleErr       = lipgloss.NewStyle().Foreground(colRed).Bold(true)
	styleOK        = lipgloss.NewStyle().Foreground(colGreen)
	stylePrompt    = lipgloss.NewStyle().Foreground(colYellow).Bold(true)
	styleRule      = lipgloss.NewStyle().Foreground(colDim)
	styleKey       = lipgloss.NewStyle().Foreground(colAccent).Bold(true)
	styleWarn      = lipgloss.NewStyle().Foreground(colYellow)
	styleHot       = lipgloss.NewStyle().Foreground(colOrange).Bold(true)
)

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
