// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 UncleJS

package podman

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/UncleJS/podmanTUI/internal/procnet"
)

type fakeRunner struct {
	mu   sync.Mutex
	out  map[string][]byte
	errs map[string]error // per command, checked after err
	err  error
	seen []string
}

func (f *fakeRunner) Run(_ context.Context, args ...string) ([]byte, error) {
	key := strings.Join(args, " ")
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seen = append(f.seen, key)
	if f.err != nil {
		return nil, f.err
	}
	if err := f.errs[key]; err != nil {
		return nil, err
	}
	return f.out[key], nil
}

// set replaces the output of a command.
func (f *fakeRunner) set(key string, out []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.out[key] = out
}

// fail makes a command fail (nil: succeed again).
func (f *fakeRunner) fail(key string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.errs == nil {
		f.errs = make(map[string]error)
	}
	f.errs[key] = err
}

// count returns how often a command ran.
func (f *fakeRunner) count(key string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, s := range f.seen {
		if s == key {
			n++
		}
	}
	return n
}

const (
	podCmd     = "pod ps --format json"
	psCmd      = "ps -a --pod --format json"
	statsCmd   = "stats --no-stream --format {{json .}}"
	psSizeCmd  = "ps -a --size --format json"
	inspectCmd = "inspect --type container --format " + inspectVolumesFormat + " infra1 db1 app1 solo1 solo2"
	mountsCmd  = "inspect --type container --format " + inspectMountsFormat + " app1 db1 solo2 lost1 solo1"
	volPathCmd = "info --format {{.Store.VolumePath}}"
	dfvCmd     = "system df -v"
	dfCmd      = "system df --format json"
	infoCmd    = "info --format {{.Store.GraphRoot}}"
)

func fixtures(t *testing.T) *fakeRunner {
	t.Helper()
	files := map[string]string{
		podCmd:     "pod_ps.json",
		psCmd:      "ps.json",
		statsCmd:   "stats.jsonl",
		psSizeCmd:  "ps_size.json",
		inspectCmd: "inspect_volumes.txt",
		dfvCmd:     "system_df_v.txt",
		dfCmd:      "system_df.json",
	}
	out := map[string][]byte{infoCmd: []byte("/nonexistent/podmantui-test/storage\n")}
	for cmd, name := range files {
		b, err := os.ReadFile(filepath.Join("testdata", name))
		if err != nil {
			t.Fatal(err)
		}
		out[cmd] = b
	}
	return &fakeRunner{out: out}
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
	wantCmds := []string{podCmd, psCmd, mountsCmd, volPathCmd, statsCmd, psSizeCmd, inspectCmd, dfvCmd, dfCmd, infoCmd}
	if !reflect.DeepEqual(r.seen, wantCmds) {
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
	if !db.Started.Equal(time.Unix(1794351210, 0)) || !web.Containers[0].Started.IsZero() {
		t.Errorf("Started: db %v, web-app %v", db.Started, web.Containers[0].Started)
	}
	// A pod's start is its infra container's start.
	if !web.Started.Equal(time.Unix(1794351200, 0)) || !alpha.Started.IsZero() {
		t.Errorf("pod Started: web %v, alpha %v", web.Started, alpha.Started)
	}
	if got := db.Command; !reflect.DeepEqual(got, []string{"mariadbd"}) {
		t.Errorf("db.Command = %q", got)
	}
	if got := web.Containers[0].Command; !reflect.DeepEqual(got, []string{"--configFile=/etc/traefik/traefik.yml"}) {
		t.Errorf("web-app.Command = %q", got)
	}

	if got := names(snap.Standalone); !reflect.DeepEqual(got, []string{"beta", "gamma", "zeta"}) {
		t.Fatalf("standalone = %v", got)
	}
	beta, gamma, zeta := snap.Standalone[0], snap.Standalone[1], snap.Standalone[2]
	if beta.Ports != nil || beta.State != "exited" || beta.Command != nil {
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

func TestSnapshotPid(t *testing.T) {
	c := NewClient(fixtures(t))
	c.procRoot = "" // no owner detection against the real /proc
	snap, err := c.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	web := snap.Pods[1]
	if got := []int{web.Containers[0].Pid, web.Containers[1].Pid}; !reflect.DeepEqual(got, []int{31002, 31001}) {
		t.Errorf("web pids = %v", got)
	}
	if web.Owners != nil {
		t.Errorf("owners without procRoot = %v", web.Owners)
	}
	if got := []int{snap.Standalone[0].Pid, snap.Standalone[1].Pid, snap.Standalone[2].Pid}; !reflect.DeepEqual(got, []int{0, 0, 31003}) {
		t.Errorf("standalone pids = %v", got)
	}
}

func TestSnapshotOwners(t *testing.T) {
	root := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	link := func(rel, target string) {
		t.Helper()
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
	}
	const header = "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n"
	const tail = " 00000000:00000000 00:00000000 00000000     0        0 "
	// web-app (31002) listens on 80, web-db (31001) on 9000; the infra
	// container (31000) also holds the port 80 socket but is never a member.
	write("31002/net/tcp", header+
		"   0: 00000000:0050 00000000:0000 0A"+tail+"7001 1 0000000000000000 100 0 0 10 0\n"+
		"   1: 0100007F:2328 00000000:0000 0A"+tail+"7002 1 0000000000000000 100 0 0 10 0\n")
	link("31002/fd/3", "socket:[7001]")
	link("31001/fd/4", "socket:[7002]")
	link("31000/fd/5", "socket:[7001]")

	c := NewClient(fixtures(t))
	c.procRoot = root
	c.cgroupRoot = filepath.Join(root, "cgroup")
	snap, err := c.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	alpha, web := snap.Pods[0], snap.Pods[1]
	want := map[string]string{"tcp/80": "web-app", "tcp/9000": "web-db"}
	if !reflect.DeepEqual(web.Owners, want) {
		t.Errorf("web owners = %v want %v", web.Owners, want)
	}
	if alpha.Owners != nil {
		t.Errorf("alpha owners = %v", alpha.Owners)
	}
}

func TestSnapshotOwnersUnshareHelper(t *testing.T) {
	const helperCmd = "unshare /usr/bin/podmantui " + procnet.HelperArg + " web-app=31002 web-db=31001"
	r := fixtures(t)
	r.out[helperCmd] = []byte(`{"tcp/80":"web-app","tcp/9000":"web-db"}`)
	listening := []string{"tcp/80", "tcp/9000"}
	calls := 0
	c := NewClient(r).WithUnshareHelper("/usr/bin/podmantui")
	c.openRoot = func(string) (*os.Root, error) { return nil, fs.ErrNotExist } // no Traefik helper runs
	c.lookup = func(_, _ string, members []procnet.Member) procnet.Result {
		calls++
		if len(members) == 2 { // pod "web"
			return procnet.Result{Owners: map[string]string{"tcp/80": "web-app"}, Listening: listening, Denied: true}
		}
		return procnet.Result{}
	}
	helperRuns := func() int {
		n := 0
		for _, s := range r.seen {
			if strings.HasPrefix(s, "unshare ") {
				n++
			}
		}
		return n
	}
	want := map[string]string{"tcp/80": "web-app", "tcp/9000": "web-db"}

	for i := range 3 {
		snap, err := c.Snapshot(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if got := snap.Pods[1].Owners; !reflect.DeepEqual(got, want) {
			t.Fatalf("refresh %d: owners = %v want %v", i, got, want)
		}
	}
	if n := helperRuns(); n != 1 {
		t.Errorf("helper ran %d times over 3 unchanged refreshes, want 1", n)
	}

	// A new listening port invalidates the cache.
	listening = []string{"tcp/80", "tcp/9000", "tcp/9001"}
	if _, err := c.Snapshot(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := helperRuns(); n != 2 {
		t.Errorf("helper ran %d times after a port change, want 2", n)
	}

	// A failing helper keeps the direct result and is not retried while nothing changes.
	listening = []string{"tcp/80"}
	r.out[helperCmd] = []byte("not json")
	for range 2 {
		snap, err := c.Snapshot(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if got, want := snap.Pods[1].Owners, map[string]string{"tcp/80": "web-app"}; !reflect.DeepEqual(got, want) {
			t.Errorf("owners after helper failure = %v want %v", got, want)
		}
	}
	if n := helperRuns(); n != 3 {
		t.Errorf("helper ran %d times, want 3", n)
	}

	// Without the helper, no unshare call is made.
	c2 := NewClient(fixtures(t))
	c2.lookup = c.lookup
	snap, err := c2.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got := snap.Pods[1].Owners; !reflect.DeepEqual(got, map[string]string{"tcp/80": "web-app"}) {
		t.Errorf("owners without helper = %v", got)
	}
	if calls == 0 {
		t.Error("lookup never called")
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

func TestEarliestStart(t *testing.T) {
	t1, t2 := time.Unix(1000, 0), time.Unix(2000, 0)
	ctrs := []Container{
		{State: "running", Started: t2},
		{State: "exited", Started: time.Unix(10, 0)}, // stopped: ignored
		{State: "paused", Started: t1},
		{State: "running"}, // unknown start
	}
	if got := earliestStart(ctrs); !got.Equal(t1) {
		t.Errorf("earliestStart = %v, want %v", got, t1)
	}
	if got := earliestStart(ctrs[1:2]); !got.IsZero() {
		t.Errorf("earliestStart(no running) = %v", got)
	}
}
