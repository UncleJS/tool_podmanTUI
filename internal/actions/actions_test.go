// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 UncleJS

package actions

import (
	"context"
	"encoding/base64"
	"errors"
	"os/exec"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestFormatLogLine(t *testing.T) {
	loc := time.FixedZone("X", 2*3600)
	tests := []struct{ in, want string }{
		{"2026-11-08T12:05:09.123456789Z hello world", "2026-11-08 14:05:09 hello world"},
		{"2026-11-08T14:05:09+02:00 msg", "2026-11-08 14:05:09 msg"},
		{"2026-11-08T12:05:09Z", "2026-11-08 14:05:09"},
		{"abc123 2026-11-08T12:05:09.5Z from pod", "abc123 2026-11-08 14:05:09 from pod"},
		{"no timestamp here", "no timestamp here"},
		{"", ""},
		{"2026-11-08 not a ts", "2026-11-08 not a ts"},
	}
	for _, tc := range tests {
		if got := FormatLogLine(tc.in, loc); got != tc.want {
			t.Errorf("FormatLogLine(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestOSC52Copy(t *testing.T) {
	got := OSC52Copy("http://localhost:8080")
	want := "\x1b]52;c;" + base64.StdEncoding.EncodeToString([]byte("http://localhost:8080")) + "\x1b\\"
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestLifecycleArgs(t *testing.T) {
	e := New()
	tests := []struct {
		verb     string
		t        Target
		wantName string
		wantArgs []string
	}{
		{"stop", Target{Kind: KindContainer, ID: "abc", Unit: "web.service"}, "systemctl", []string{"--user", "stop", "web.service"}},
		{"start", Target{Kind: KindPod, ID: "p1", Unit: "demo-pod.service"}, "systemctl", []string{"--user", "start", "demo-pod.service"}},
		{"restart", Target{Kind: KindContainer, ID: "abc"}, "podman", []string{"restart", "abc"}},
		{"stop", Target{Kind: KindPod, ID: "p1"}, "podman", []string{"pod", "stop", "p1"}},
		{"start", Target{Kind: KindContainer, Name: "byname"}, "podman", []string{"start", "byname"}},
	}
	for _, tc := range tests {
		name, args, err := e.LifecycleArgs(tc.verb, tc.t)
		if err != nil || name != tc.wantName || !reflect.DeepEqual(args, tc.wantArgs) {
			t.Errorf("%s %+v: got %s %v %v", tc.verb, tc.t, name, args, err)
		}
	}
	if _, _, err := e.LifecycleArgs("kill", Target{ID: "x"}); err == nil {
		t.Error("expected error for unknown verb")
	}
	if _, _, err := e.LifecycleArgs("stop", Target{}); err == nil {
		t.Error("expected error for empty target")
	}
}

func TestLifecycleRunsAndReportsOutput(t *testing.T) {
	e := New()
	var gotName string
	var gotArgs []string
	e.Run = func(_ context.Context, name string, args ...string) ([]byte, error) {
		gotName, gotArgs = name, args
		return []byte("Error: no such container\n"), errors.New("exit status 125")
	}
	err := e.Lifecycle(context.Background(), "stop", Target{ID: "abc"})
	if err == nil || !strings.Contains(err.Error(), "no such container") {
		t.Fatalf("want combined output in error, got %v", err)
	}
	if gotName != "podman" || !reflect.DeepEqual(gotArgs, []string{"stop", "abc"}) {
		t.Fatalf("ran %s %v", gotName, gotArgs)
	}
	e.Run = func(context.Context, string, ...string) ([]byte, error) { return nil, nil }
	if err := e.Lifecycle(context.Background(), "start", Target{ID: "abc"}); err != nil {
		t.Fatal(err)
	}
}

func TestOpenURLRejectsNonHTTP(t *testing.T) {
	e := New()
	called := false
	e.Command = func(ctx context.Context, name string, args ...string) *exec.Cmd {
		called = true
		return exec.CommandContext(ctx, "true")
	}
	for _, u := range []string{"file:///etc/passwd", "javascript:alert(1)", "", "http://"} {
		if err := e.OpenURL(u); err == nil {
			t.Errorf("OpenURL(%q) should fail", u)
		}
	}
	if called {
		t.Fatal("opener must not run for rejected URLs")
	}
	var gotArgs []string
	e.Command = func(ctx context.Context, name string, args ...string) *exec.Cmd {
		gotArgs = append([]string{name}, args...)
		return exec.CommandContext(ctx, "true")
	}
	if err := e.OpenURL("http://localhost:18080"); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotArgs, []string{"xdg-open", "http://localhost:18080"}) {
		t.Fatalf("got %v", gotArgs)
	}
}

func TestStreamLogs(t *testing.T) {
	e := New()
	e.Loc = time.UTC
	var gotArgs []string
	e.Command = func(ctx context.Context, name string, args ...string) *exec.Cmd {
		gotArgs = append([]string{name}, args...)
		return exec.CommandContext(ctx, "sh", "-c",
			`printf '2026-11-08T14:05:09.1Z line one\n'; printf '2026-11-08T14:05:10Z on stderr\n' >&2; printf 'plain\n'`)
	}
	ch, err := e.StreamLogs(context.Background(), "abc", LogOptions{Tail: 200})
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	timeout := time.After(5 * time.Second)
loop:
	for {
		select {
		case l, ok := <-ch:
			if !ok {
				break loop
			}
			lines = append(lines, l)
		case <-timeout:
			t.Fatal("timeout")
		}
	}
	want := []string{"podman", "logs", "-f", "--timestamps", "--tail", "200", "abc"}
	if !reflect.DeepEqual(gotArgs, want) {
		t.Fatalf("args %v", gotArgs)
	}
	joined := strings.Join(lines, "\n")
	for _, w := range []string{"2026-11-08 14:05:09 line one", "2026-11-08 14:05:10 on stderr", "plain"} {
		if !strings.Contains(joined, w) {
			t.Errorf("missing %q in %q", w, joined)
		}
	}
}

func TestStreamLogsCancel(t *testing.T) {
	e := New()
	e.Command = func(ctx context.Context, name string, args ...string) *exec.Cmd {
		return exec.CommandContext(ctx, "sh", "-c", `while true; do echo tick; sleep 0.05; done`)
	}
	ctx, cancel := context.WithCancel(context.Background())
	ch, err := e.StreamLogs(ctx, "abc", LogOptions{})
	if err != nil {
		t.Fatal(err)
	}
	<-ch
	cancel()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case _, ok := <-ch:
			if !ok {
				return
			}
		case <-timeout:
			t.Fatal("channel not closed after cancel")
		}
	}
}

func TestLogArgs(t *testing.T) {
	tests := []struct {
		pod  bool
		opt  LogOptions
		want string
	}{
		{false, LogOptions{Tail: 200}, "logs -f --timestamps --tail 200 web"},
		{false, LogOptions{Since: "1h"}, "logs -f --timestamps --since 1h web"},
		{true, LogOptions{}, "pod logs -f --timestamps web"},
	}
	for _, tt := range tests {
		if got := strings.Join(LogArgs("web", tt.pod, tt.opt), " "); got != tt.want {
			t.Errorf("LogArgs(%v, %+v) = %q, want %q", tt.pod, tt.opt, got, tt.want)
		}
	}
}

func TestEventArgs(t *testing.T) {
	if got := strings.Join(EventArgs(EventOptions{Since: "30m"}), " "); got != "events --format json --since 30m" {
		t.Errorf("all events: %q", got)
	}
	c := Target{Kind: KindContainer, ID: "abc"}
	if got := strings.Join(EventArgs(EventOptions{Target: &Target{Kind: KindContainer, ID: "abc", Name: "web"}}), " "); got != "events --format json --filter container=web" {
		t.Errorf("named container events: %q", got)
	}
	if got := strings.Join(EventArgs(EventOptions{Since: "1h", Target: &c}), " "); got != "events --format json --since 1h --filter container=abc" {
		t.Errorf("container events: %q", got)
	}
	if got := strings.Join(EventArgs(EventOptions{Since: "1h", Target: &Target{Kind: KindPod, Name: "demo"}, Names: []string{"demo", "web"}}), " "); got != "events --format json --since 1h" {
		t.Errorf("pod events by names: %q", got)
	}
	p := Target{Kind: KindPod, ID: "p1"}
	if got := strings.Join(EventArgs(EventOptions{Target: &p}), " "); got != "events --format json --filter pod=p1" {
		t.Errorf("pod events: %q", got)
	}
}

func TestFormatEvent(t *testing.T) {
	loc := time.FixedZone("X", -5*3600) // non-UTC on purpose
	in := `{"ID":"0123456789abcdef","Image":"nginx","Name":"web","Status":"died","time":1794233109,"timeNano":1794233109000000000,"Type":"container","ContainerExitCode":137}`
	got := FormatEvent(in, loc)
	want := "2026-11-09 09:05:09  container  died           web  exit 137"
	if got != want {
		t.Fatalf("FormatEvent =\n%q\nwant\n%q", got, want)
	}
	for _, bad := range []string{"AM", "PM", "11/8/2026"} {
		if strings.Contains(got, bad) {
			t.Fatalf("locale format %q in %q", bad, got)
		}
	}
	typ, status, ok := ParseEventLine(got)
	if !ok || typ != "container" || status != "died" {
		t.Fatalf("ParseEventLine = %q %q %v", typ, status, ok)
	}
	h := FormatEvent(`{"ID":"0123456789abcdef","Status":"health_status","Type":"container","time":1794233109,"health_status":"unhealthy"}`, loc)
	if !strings.HasSuffix(h, "0123456789ab  → unhealthy") {
		t.Fatalf("health event %q", h)
	}
	if n, id, ok := EventSubject(in); !ok || n != "web" || id != "0123456789abcdef" {
		t.Fatalf("EventSubject = %q %q %v", n, id, ok)
	}
	if _, _, ok := EventSubject("plain"); ok {
		t.Fatal("EventSubject on non-JSON")
	}
	if typeless := `{"Status":"start","Name":"x"}`; FormatEvent(typeless, loc) != typeless {
		t.Fatal("an event without a type must pass through unchanged")
	}
	if FormatEvent("-- stream ended --", loc) != "-- stream ended --" {
		t.Fatal("notices must pass through")
	}
	if _, _, ok := ParseEventLine("-- stream ended --"); ok {
		t.Fatal("notice parsed as event")
	}
}
