// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 UncleJS

// Package actions runs user-triggered side effects: opening URLs, copying
// to the clipboard via OSC 52, lifecycle verbs and log streaming.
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
func StreamLogs(ctx context.Context, id string) (<-chan string, error) {
	return Default.StreamLogs(ctx, id)
}

// StreamPodLogs follows a pod's logs with the Default executor.
func StreamPodLogs(ctx context.Context, id string) (<-chan string, error) {
	return Default.StreamPodLogs(ctx, id)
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

// StreamLogs follows the last 200 log lines of a container and everything
// after. Timestamps are reformatted to local time. The channel is closed when
// the stream ends or ctx is cancelled.
func (e *Executor) StreamLogs(ctx context.Context, id string) (<-chan string, error) {
	return e.stream(ctx, e.Podman, "logs", "-f", "--tail", "200", "--timestamps", id)
}

// StreamPodLogs is StreamLogs for all containers of a pod.
func (e *Executor) StreamPodLogs(ctx context.Context, id string) (<-chan string, error) {
	return e.stream(ctx, e.Podman, "pod", "logs", "-f", "--tail", "200", "--timestamps", id)
}

func (e *Executor) stream(ctx context.Context, name string, args ...string) (<-chan string, error) {
	loc := e.Loc
	if loc == nil {
		loc = time.Local
	}
	pr, pw := io.Pipe()
	cmd := e.Command(ctx, name, args...)
	cmd.Stdin = nil
	cmd.Stdout = pw // same writer for both: exec serialises the writes
	cmd.Stderr = pw
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Start(); err != nil {
		_ = pw.Close()
		_ = pr.Close()
		return nil, fmt.Errorf("%s logs: %w", name, err)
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
			select {
			case ch <- FormatLogLine(sc.Text(), loc):
			case <-ctx.Done():
				return
			}
		}
		if err := sc.Err(); err != nil && ctx.Err() == nil {
			select {
			case ch <- "-- log stream ended: " + err.Error() + " --":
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
