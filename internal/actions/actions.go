// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 UncleJS

// Package actions runs user-triggered side effects: opening URLs, copying
// to the clipboard via OSC 52, lifecycle verbs, health checks, inspect and
// log and event streaming.
package actions

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Kind tells whether a Target is a container or a pod.
type Kind int

const (
	// KindContainer is a single container.
	KindContainer Kind = iota
	// KindPod is a pod.
	KindPod
)

// Target is the object a lifecycle verb or log stream acts on.
type Target struct {
	Kind Kind
	ID   string
	Name string
	Unit string // systemd --user unit; when set, lifecycle goes through systemctl
}

// Lifecycle verbs.
const (
	VerbStart   = "start"
	VerbStop    = "stop"
	VerbRestart = "restart"
)

// TimeLayout is the user-facing timestamp format (yyyy-MM-dd HH:mm:ss, 24h).
const TimeLayout = "2006-01-02 15:04:05"

// Executor runs external commands. Its function fields are injectable for tests.
type Executor struct {
	Podman    string // podman binary, default "podman"
	Systemctl string // systemctl binary, default "systemctl"
	Opener    string // URL opener, default "xdg-open"
	// Run executes a command to completion and returns combined stdout+stderr.
	Run func(ctx context.Context, name string, args ...string) ([]byte, error)
	// Command builds a command for streaming or detached use.
	Command func(ctx context.Context, name string, args ...string) *exec.Cmd
	// Loc is the time zone log timestamps are shown in (default time.Local).
	Loc *time.Location
}

// New returns an Executor backed by os/exec.
func New() *Executor {
	return &Executor{
		Podman:    "podman",
		Systemctl: "systemctl",
		Opener:    "xdg-open",
		Run: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return exec.CommandContext(ctx, name, args...).CombinedOutput()
		},
		Command: exec.CommandContext,
	}
}

// Default is the Executor used by the package-level functions.
var Default = New()

// OpenURL opens u with the Default executor.
func OpenURL(u string) error { return Default.OpenURL(u) }

// Lifecycle runs verb on t with the Default executor.
func Lifecycle(ctx context.Context, verb string, t Target) error {
	return Default.Lifecycle(ctx, verb, t)
}

// StreamLogs follows a container's logs with the Default executor.
func StreamLogs(ctx context.Context, id string, opt LogOptions) (<-chan string, error) {
	return Default.StreamLogs(ctx, id, opt)
}

// StreamPodLogs follows a pod's logs with the Default executor.
func StreamPodLogs(ctx context.Context, id string, opt LogOptions) (<-chan string, error) {
	return Default.StreamPodLogs(ctx, id, opt)
}

// OpenURL launches the opener detached from the TUI: no stdio, own session,
// and the child is reaped in a goroutine so it never becomes a zombie.
func (e *Executor) OpenURL(u string) error {
	pu, err := url.Parse(u)
	if err != nil || (pu.Scheme != "http" && pu.Scheme != "https") || pu.Host == "" {
		return fmt.Errorf("refusing to open %q: not an http(s) URL", u)
	}
	cmd := e.Command(context.Background(), e.Opener, u)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, nil, nil
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("%s: %w", e.Opener, err)
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

// OSC52Copy returns the OSC 52 escape sequence that asks the terminal to put
// text on the system clipboard.
func OSC52Copy(text string) string {
	return "\x1b]52;c;" + base64.StdEncoding.EncodeToString([]byte(text)) + "\x1b\\"
}

// LifecycleArgs returns the command and arguments Lifecycle would run.
func (e *Executor) LifecycleArgs(verb string, t Target) (string, []string, error) {
	switch verb {
	case VerbStart, VerbStop, VerbRestart:
	default:
		return "", nil, fmt.Errorf("unknown verb %q", verb)
	}
	if t.Unit != "" {
		return e.Systemctl, []string{"--user", verb, t.Unit}, nil
	}
	id := t.ID
	if id == "" {
		id = t.Name
	}
	if id == "" {
		return "", nil, errors.New("no target id")
	}
	if t.Kind == KindPod {
		return e.Podman, []string{"pod", verb, id}, nil
	}
	return e.Podman, []string{verb, id}, nil
}

// Lifecycle starts, stops or restarts t. Objects with a systemd unit go
// through `systemctl --user` so Quadlet state stays consistent.
func (e *Executor) Lifecycle(ctx context.Context, verb string, t Target) error {
	name, args, err := e.LifecycleArgs(verb, t)
	if err != nil {
		return err
	}
	out, err := e.Run(ctx, name, args...)
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			return fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
		}
		return fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, msg)
	}
	return nil
}

// dropLine, returned by a stream's format func, skips the line.
const dropLine = "\x00drop"

// LogOptions selects which part of the log a stream starts with.
type LogOptions struct {
	// Tail limits the backlog to the last Tail lines; 0 means no limit.
	Tail int
	// Since is a podman --since value such as "10m" or "1h"; "" means from
	// the start (or the Tail).
	Since string
}

// LogArgs returns the podman arguments that follow the logs of id (a pod
// when pod is true) as opt selects.
func LogArgs(id string, pod bool, opt LogOptions) []string {
	args := []string{"logs", "-f", "--timestamps"}
	if pod {
		args = append([]string{"pod"}, args...)
	}
	if opt.Tail > 0 {
		args = append(args, "--tail", strconv.Itoa(opt.Tail))
	}
	if opt.Since != "" {
		args = append(args, "--since", opt.Since)
	}
	return append(args, id)
}

// StreamLogs follows a container's log from the part opt selects. Timestamps
// are reformatted to local time. The channel is closed when the stream ends
// or ctx is cancelled.
func (e *Executor) StreamLogs(ctx context.Context, id string, opt LogOptions) (<-chan string, error) {
	return e.stream(ctx, e.logFormatter(), e.Podman, LogArgs(id, false, opt)...)
}

// StreamPodLogs is StreamLogs for all containers of a pod.
func (e *Executor) StreamPodLogs(ctx context.Context, id string, opt LogOptions) (<-chan string, error) {
	return e.stream(ctx, e.logFormatter(), e.Podman, LogArgs(id, true, opt)...)
}

// EventOptions selects the events a stream shows.
type EventOptions struct {
	// Since is a podman --since value such as "30m"; "" means only new events.
	Since string
	// Target limits the events to one container or pod; nil means all.
	Target *Target
	// Names, when set, replaces the Target filter: only events whose name
	// (or ID) is one of these are kept. podman's pod filter matches only
	// pod events, and a pod filter ANDs with a container filter, so a pod's
	// own and its containers' events are selected this way.
	Names []string
}

// EventArgs returns the podman arguments that follow the events opt selects.
func EventArgs(opt EventOptions) []string {
	args := []string{"events", "--format", "json"}
	if opt.Since != "" {
		args = append(args, "--since", opt.Since)
	}
	if t := opt.Target; t != nil && len(opt.Names) == 0 {
		// By name when known: a Quadlet restart re-creates the container (or
		// pod) with a new ID, and the name keeps matching the new one.
		id := t.Name
		if id == "" {
			id = t.ID
		}
		if t.Kind == KindPod {
			args = append(args, "--filter", "pod="+id)
		} else {
			args = append(args, "--filter", "container="+id)
		}
	}
	return args
}

// StreamEvents follows podman events, one formatted line per event (see
// FormatEvent).
func (e *Executor) StreamEvents(ctx context.Context, opt EventOptions) (<-chan string, error) {
	loc := e.loc()
	keep := map[string]bool{}
	for _, n := range opt.Names {
		keep[n] = true
	}
	return e.stream(ctx, func(l string) string {
		if len(keep) > 0 {
			if name, id, ok := EventSubject(l); ok && !keep[name] && !keep[id] {
				return dropLine
			}
		}
		return FormatEvent(l, loc)
	}, e.Podman, EventArgs(opt)...)
}

// Healthcheck runs the container's health check now. It returns the
// command's output and an error when the check failed or can't run.
func (e *Executor) Healthcheck(ctx context.Context, id string) (string, error) {
	out, err := e.Run(ctx, e.Podman, "healthcheck", "run", id)
	return strings.TrimSpace(string(out)), err
}

// InspectJSON returns `podman inspect` (or `podman pod inspect`) of t,
// indented as podman prints it.
func (e *Executor) InspectJSON(ctx context.Context, t Target) ([]byte, error) {
	id := t.ID
	if id == "" {
		id = t.Name
	}
	args := []string{"inspect", "--type", "container", id}
	if t.Kind == KindPod {
		args = []string{"pod", "inspect", id}
	}
	// stdout only: podman's stderr warnings would make the JSON invalid.
	var stderr strings.Builder
	cmd := e.Command(ctx, e.Podman, args...)
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			return nil, fmt.Errorf("%s %s: %w", e.Podman, strings.Join(args, " "), err)
		}
		return nil, fmt.Errorf("%s %s: %w: %s", e.Podman, strings.Join(args, " "), err, msg)
	}
	return out, nil
}

func (e *Executor) loc() *time.Location {
	if e.Loc == nil {
		return time.Local
	}
	return e.Loc
}

func (e *Executor) logFormatter() func(string) string {
	loc := e.loc()
	return func(l string) string { return FormatLogLine(l, loc) }
}

func (e *Executor) stream(ctx context.Context, format func(string) string, name string, args ...string) (<-chan string, error) {
	pr, pw := io.Pipe()
	cmd := e.Command(ctx, name, args...)
	cmd.Stdin = nil
	cmd.Stdout = pw // same writer for both: exec serialises the writes
	cmd.Stderr = pw
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Start(); err != nil {
		_ = pw.Close()
		_ = pr.Close()
		return nil, fmt.Errorf("%s %s: %w", name, args[0], err)
	}
	go func() {
		err := cmd.Wait()
		if err != nil && ctx.Err() == nil {
			_ = pw.CloseWithError(err)
			return
		}
		_ = pw.Close()
	}()

	ch := make(chan string, 256)
	go func() {
		defer close(ch)
		defer pr.Close()
		sc := bufio.NewScanner(pr)
		sc.Buffer(make([]byte, 64*1024), 1024*1024)
		for sc.Scan() {
			line := format(sc.Text())
			if line == dropLine {
				continue
			}
			select {
			case ch <- line:
			case <-ctx.Done():
				return
			}
		}
		if err := sc.Err(); err != nil && ctx.Err() == nil {
			select {
			case ch <- "-- stream ended: " + err.Error() + " --":
			case <-ctx.Done():
			}
		}
	}()
	return ch, nil
}

// FormatLogLine rewrites the RFC 3339 timestamp podman puts in front of a log
// line (optionally after one prefix field such as a container id, as
// `podman pod logs` prints) into loc using TimeLayout. Lines without a
// timestamp are returned unchanged.
func FormatLogLine(line string, loc *time.Location) string {
	if loc == nil {
		loc = time.Local
	}
	if out, ok := reformatFirst(line, loc); ok {
		return out
	}
	if i := strings.IndexByte(line, ' '); i > 0 {
		if out, ok := reformatFirst(line[i+1:], loc); ok {
			return line[:i+1] + out
		}
	}
	return line
}

func reformatFirst(s string, loc *time.Location) (string, bool) {
	tok, rest, found := strings.Cut(s, " ")
	if len(tok) < 20 || tok[4] != '-' || tok[10] != 'T' {
		return "", false
	}
	t, err := time.Parse(time.RFC3339Nano, tok)
	if err != nil {
		return "", false
	}
	out := t.In(loc).Format(TimeLayout)
	if found {
		out += " " + rest
	}
	return out, true
}
