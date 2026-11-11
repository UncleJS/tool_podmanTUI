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
	ch, err := e.StreamLogs(context.Background(), "abc")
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
	want := []string{"podman", "logs", "-f", "--tail", "200", "--timestamps", "abc"}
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
	ch, err := e.StreamLogs(ctx, "abc")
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
