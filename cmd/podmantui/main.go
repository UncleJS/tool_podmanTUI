// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 UncleJS

// Command podmantui is a terminal UI for rootless Podman pods and containers.
package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/UncleJS/podmanTUI/internal/actions"
	"github.com/UncleJS/podmanTUI/internal/podman"
	"github.com/UncleJS/podmanTUI/internal/probe"
	"github.com/UncleJS/podmanTUI/internal/ui"
	"github.com/UncleJS/podmanTUI/internal/urls"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func parseHost(s string) (urls.HostMode, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "localhost":
		return urls.Localhost, nil
	case "lan":
		return urls.LAN, nil
	case "hostname":
		return urls.Hostname, nil
	}
	return 0, fmt.Errorf("invalid --host %q (want localhost, lan or hostname)", s)
}

func main() {
	interval := flag.Duration("interval", 2*time.Second, "refresh interval")
	all := flag.Bool("all", false, "show all pods/containers, not only running ones")
	host := flag.String("host", "localhost", "URL host: localhost, lan or hostname")
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Usage = func() {
		fmt.Fprintf(flag.CommandLine.Output(), "Usage: podmantui [flags]\n\nTerminal UI for rootless Podman pods and containers.\n\nFlags:\n")
		flag.PrintDefaults()
	}
	flag.Parse()

	if *showVersion {
		fmt.Println("podmantui", version)
		return
	}
	mode, err := parseHost(*host)
	if err != nil {
		fmt.Fprintln(os.Stderr, "podmantui:", err)
		os.Exit(2)
	}
	if *interval < 500*time.Millisecond {
		fmt.Fprintln(os.Stderr, "podmantui: --interval must be at least 500ms")
		os.Exit(2)
	}
	bin, err := exec.LookPath("podman")
	if err != nil {
		fmt.Fprintln(os.Stderr, "podmantui: `podman` was not found on PATH. Install rootless Podman (https://podman.io) and try again.")
		os.Exit(1)
	}

	exe := actions.New()
	exe.Podman = bin
	model := ui.New(ui.Config{
		Source:   podman.NewClient(podman.ExecRunner{Bin: bin}),
		Prober:   probe.New(time.Second, 30*time.Second, 8),
		Actions:  exe,
		Interval: *interval,
		ShowAll:  *all,
		HostMode: mode,
		Hosts:    urls.DetectHosts(),
		Version:  version,
	})
	if _, err := tea.NewProgram(model, tea.WithAltScreen()).Run(); err != nil {
		fmt.Fprintln(os.Stderr, "podmantui:", err)
		os.Exit(1)
	}
}
