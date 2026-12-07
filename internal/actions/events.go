// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 UncleJS

package actions

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Column widths of a formatted event line (see FormatEvent).
const (
	EventTypeW   = 9
	EventStatusW = 13
)

type eventJSON struct {
	ID                string `json:"ID"`
	Image             string `json:"Image"`
	Name              string `json:"Name"`
	Status            string `json:"Status"`
	Type              string `json:"Type"`
	Time              any    `json:"Time"` // older podman: RFC 3339 string
	TimeSec           int64  `json:"time"`
	TimeNano          int64  `json:"timeNano"`
	ContainerExitCode *int   `json:"ContainerExitCode"`
	HealthStatus      string `json:"health_status"`
	HealthStatusOld   string `json:"HealthStatus"`
	Network           string `json:"Network"`
	Error             string `json:"Error"`
}

// FormatEvent turns one line of `podman events --format json` into
// "<yyyy-MM-dd HH:mm:ss>  <type>  <status>  <name>  <details>", the time in
// loc and the type and status padded to EventTypeW and EventStatusW. Lines
// that aren't an event are returned unchanged.
func FormatEvent(line string, loc *time.Location) string {
	if loc == nil {
		loc = time.Local
	}
	s := strings.TrimSpace(line)
	if !strings.HasPrefix(s, "{") {
		return line
	}
	var ev eventJSON
	if err := json.Unmarshal([]byte(s), &ev); err != nil || ev.Status == "" || ev.Type == "" {
		return line
	}
	t := eventTime(ev)
	when := strings.Repeat(" ", len(TimeLayout))
	if !t.IsZero() {
		when = t.In(loc).Format(TimeLayout)
	}
	name := ev.Name
	if name == "" && ev.ID != "" {
		name = ev.ID[:min(12, len(ev.ID))]
	}
	var details []string
	if ev.ContainerExitCode != nil && (ev.Status == "died" || ev.Status == "exited" || *ev.ContainerExitCode != 0) {
		details = append(details, "exit "+strconv.Itoa(*ev.ContainerExitCode))
	}
	if h := firstNonEmpty(ev.HealthStatus, ev.HealthStatusOld); h != "" {
		details = append(details, "→ "+h)
	}
	if ev.Network != "" {
		details = append(details, "network "+ev.Network)
	}
	if ev.Type == "container" && ev.Image != "" && (ev.Status == "create" || ev.Status == "init") {
		details = append(details, ev.Image)
	}
	if ev.Error != "" {
		details = append(details, "error: "+strings.Join(strings.Fields(ev.Error), " "))
	}
	out := fmt.Sprintf("%s  %-*s  %-*s  %s", when, EventTypeW, ev.Type, EventStatusW, ev.Status, name)
	if len(details) > 0 {
		out += "  " + strings.Join(details, " · ")
	}
	return out
}

// EventSubject returns the name and ID of a raw `podman events --format
// json` line; ok is false when the line isn't an event.
func EventSubject(line string) (name, id string, ok bool) {
	s := strings.TrimSpace(line)
	if !strings.HasPrefix(s, "{") {
		return "", "", false
	}
	var ev eventJSON
	if err := json.Unmarshal([]byte(s), &ev); err != nil || ev.Type == "" {
		return "", "", false
	}
	return ev.Name, ev.ID, true
}

// ParseEventLine splits a FormatEvent line into its type and status; ok is
// false for lines that aren't formatted events (stream notices, raw text).
func ParseEventLine(line string) (typ, status string, ok bool) {
	if len(line) < len(TimeLayout)+2 || line[4] != '-' || line[13] != ':' {
		return "", "", false
	}
	f := strings.Fields(line[len(TimeLayout):])
	if len(f) < 2 {
		return "", "", false
	}
	return f[0], f[1], true
}

func eventTime(ev eventJSON) time.Time {
	switch {
	case ev.TimeNano > 0:
		return time.Unix(0, ev.TimeNano)
	case ev.TimeSec > 0:
		return time.Unix(ev.TimeSec, 0)
	}
	if s, ok := ev.Time.(string); ok {
		if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
			return t
		}
	}
	return time.Time{}
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}
