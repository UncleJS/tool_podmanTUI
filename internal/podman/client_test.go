// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 UncleJS

package podman

import (
	"context"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

type fakeRunner struct {
	out  map[string][]byte
	err  error
	seen []string
}

func (f *fakeRunner) Run(_ context.Context, args ...string) ([]byte, error) {
	key := strings.Join(args, " ")
	f.seen = append(f.seen, key)
	if f.err != nil {
		return nil, f.err
	}
	return f.out[key], nil
}

const (
	podCmd = "pod ps --format json"
	psCmd  = "ps -a --pod --format json"
)

func fixtures(t *testing.T) *fakeRunner {
	t.Helper()
	pod, err := os.ReadFile("testdata/pod_ps.json")
	if err != nil {
		t.Fatal(err)
	}
	ps, err := os.ReadFile("testdata/ps.json")
	if err != nil {
		t.Fatal(err)
	}
	return &fakeRunner{out: map[string][]byte{podCmd: pod, psCmd: ps}}
}

func names(cs []Container) []string {
	var out []string
	for _, c := range cs {
		out = append(out, c.Name)
	}
	return out
}

func TestSnapshotFixtures(t *testing.T) {
	r := fixtures(t)
	snap, err := NewClient(r).Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(r.seen, []string{podCmd, psCmd}) {
		t.Fatalf("commands = %q", r.seen)
	}
	if snap.Taken.IsZero() {
		t.Error("Taken not set")
	}
	if len(snap.Pods) != 2 || snap.Pods[0].Name != "alpha" || snap.Pods[1].Name != "web" {
		t.Fatalf("pods = %+v", snap.Pods)
	}
	alpha, web := snap.Pods[0], snap.Pods[1]
	if alpha.Unit != "" || alpha.Labels != nil || len(alpha.Containers) != 0 || len(alpha.Ports) != 0 {
		t.Errorf("alpha = %+v", alpha)
	}
	if web.Unit != "web-pod.service" || web.InfraID != "infra1" || web.Status != "Running" {
		t.Errorf("web = %+v", web)
	}
	wantCreated := time.Date(2026, 11, 11, 4, 24, 32, 519379159, time.UTC)
	if !web.Created.Equal(wantCreated) {
		t.Errorf("web.Created = %v", web.Created)
	}
	if got := names(web.Containers); !reflect.DeepEqual(got, []string{"web-app", "web-db"}) {
		t.Errorf("web containers = %v", got)
	}
	wantPorts := []Port{
		{HostIP: "", HostPort: 8080, ContainerPort: 80, Protocol: "tcp"},
		{HostIP: "127.0.0.1", HostPort: 9000, ContainerPort: 9000, Protocol: "tcp"},
		{HostIP: "127.0.0.1", HostPort: 9001, ContainerPort: 9001, Protocol: "tcp"},
		{HostIP: "127.0.0.1", HostPort: 9002, ContainerPort: 9002, Protocol: "tcp"},
	}
	if !reflect.DeepEqual(web.Ports, wantPorts) {
		t.Errorf("web ports = %+v", web.Ports)
	}
	db := web.Containers[1]
	if db.Unit != "web-db.service" || db.PodName != "web" || db.PodID != "pod-web" || db.Image == "" {
		t.Errorf("db = %+v", db)
	}
	if !db.Created.Equal(time.Unix(1794351151, 0)) {
		t.Errorf("db.Created = %v", db.Created)
	}

	if got := names(snap.Standalone); !reflect.DeepEqual(got, []string{"beta", "gamma", "zeta"}) {
		t.Fatalf("standalone = %v", got)
	}
	beta, gamma, zeta := snap.Standalone[0], snap.Standalone[1], snap.Standalone[2]
	if beta.Ports != nil || beta.State != "exited" {
		t.Errorf("beta = %+v", beta)
	}
	if gamma.PodName != "missing" || gamma.Labels != nil || gamma.Unit != "" {
		t.Errorf("gamma = %+v", gamma)
	}
	wantZeta := []Port{
		{HostPort: 3000, ContainerPort: 80, Protocol: "tcp"},
		{HostPort: 5353, ContainerPort: 53, Protocol: "udp"},
	}
	if !reflect.DeepEqual(zeta.Ports, wantZeta) {
		t.Errorf("zeta ports = %+v", zeta.Ports)
	}
}

func TestSnapshotEmptyOutputs(t *testing.T) {
	for _, in := range []string{"", "[]", "null", "  \n", "null\n"} {
		r := &fakeRunner{out: map[string][]byte{podCmd: []byte(in), psCmd: []byte(in)}}
		snap, err := NewClient(r).Snapshot(context.Background())
		if err != nil {
			t.Fatalf("%q: %v", in, err)
		}
		if len(snap.Pods) != 0 || len(snap.Standalone) != 0 {
			t.Errorf("%q: %+v", in, snap)
		}
	}
}

func TestSnapshotErrors(t *testing.T) {
	boom := errors.New("boom")
	if _, err := NewClient(&fakeRunner{err: boom}).Snapshot(context.Background()); !errors.Is(err, boom) {
		t.Errorf("err = %v", err)
	}
	r := &fakeRunner{out: map[string][]byte{podCmd: []byte("[]"), psCmd: []byte("{not json")}}
	if _, err := NewClient(r).Snapshot(context.Background()); err == nil {
		t.Error("want decode error")
	}
}

func TestDedupPorts(t *testing.T) {
	tests := []struct {
		name string
		in   []Port
		want []Port
	}{
		{"nil", nil, nil},
		{"dup and default proto", []Port{
			{HostPort: 9, ContainerPort: 9, Protocol: "tcp"},
			{HostPort: 1, ContainerPort: 1},
			{HostPort: 9, ContainerPort: 9},
		}, []Port{
			{HostPort: 1, ContainerPort: 1, Protocol: "tcp"},
			{HostPort: 9, ContainerPort: 9, Protocol: "tcp"},
		}},
		{"tcp and udp same port kept", []Port{
			{HostPort: 53, ContainerPort: 53, Protocol: "udp"},
			{HostPort: 53, ContainerPort: 53, Protocol: "tcp"},
		}, []Port{
			{HostPort: 53, ContainerPort: 53, Protocol: "tcp"},
			{HostPort: 53, ContainerPort: 53, Protocol: "udp"},
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := DedupPorts(tt.in); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %+v want %+v", got, tt.want)
			}
		})
	}
}

func TestExecRunner(t *testing.T) {
	out, err := ExecRunner{Bin: "echo"}.Run(context.Background(), "hi")
	if err != nil || strings.TrimSpace(string(out)) != "hi" {
		t.Errorf("echo: %q %v", out, err)
	}
	_, err = ExecRunner{Bin: "sh"}.Run(context.Background(), "-c", "echo oops >&2; exit 3")
	if err == nil || !strings.Contains(err.Error(), "oops") {
		t.Errorf("want stderr in error, got %v", err)
	}
}
