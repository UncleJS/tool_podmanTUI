// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 UncleJS

package procnet

import (
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

const (
	tcpHeader = "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n"
	udpHeader = "   sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode ref pointer drops\n"
	zero4     = "00000000"
	zero6     = "00000000000000000000000000000000"
)

// row formats one line of a /proc/net/{tcp,udp}[6] table.
func row(sl int, local, remote, st, inode string) string {
	return "   " + strconv.Itoa(sl) + ": " + local + " " + remote + " " + st +
		" 00000000:00000000 00:00000000 00000000  1000        0 " + inode +
		" 1 0000000000000000 100 0 0 10 0\n"
}

type fakeFS struct {
	t      *testing.T
	proc   string
	cgroup string
}

func newFakeFS(t *testing.T) *fakeFS {
	t.Helper()
	root := t.TempDir()
	fs := &fakeFS{t: t, proc: filepath.Join(root, "proc"), cgroup: filepath.Join(root, "cgroup")}
	fs.mkdir(fs.proc)
	fs.mkdir(fs.cgroup)
	return fs
}

func (f *fakeFS) mkdir(dir string) {
	f.t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fakeFS) write(path, content string) {
	f.t.Helper()
	f.mkdir(filepath.Dir(path))
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

// net writes <proc>/<pid>/net/<file>.
func (f *fakeFS) net(pid int, file, content string) {
	f.write(filepath.Join(f.proc, strconv.Itoa(pid), "net", file), content)
}

// fds creates <proc>/<pid>/fd with one symlink per target.
func (f *fakeFS) fds(pid int, targets ...string) {
	f.t.Helper()
	dir := filepath.Join(f.proc, strconv.Itoa(pid), "fd")
	f.mkdir(dir)
	for i, target := range targets {
		if err := os.Symlink(target, filepath.Join(dir, strconv.Itoa(i))); err != nil {
			f.t.Fatal(err)
		}
	}
}

// cgroupOf writes <proc>/<pid>/cgroup pointing at path and lists procs in its cgroup.procs.
func (f *fakeFS) cgroupOf(pid int, path string, procs ...int) {
	f.write(filepath.Join(f.proc, strconv.Itoa(pid), "cgroup"), "0::"+path+"\n")
	var b strings.Builder
	for _, p := range procs {
		b.WriteString(strconv.Itoa(p) + "\n")
	}
	f.write(filepath.Join(f.cgroup, path, "cgroup.procs"), b.String())
}

func sock(inode int) string { return "socket:[" + strconv.Itoa(inode) + "]" }

func TestOwnersPod(t *testing.T) {
	fs := newFakeFS(t)

	// Shared netns tables, readable via app's pid 100 only:
	//   1001 tcp/80 LISTEN, held by app worker 101
	//   1002 tcp/3306 LISTEN, held by db 200
	//   1003 tcp/9999 LISTEN, held by nobody
	//   1004 tcp/8000 ESTABLISHED, ignored
	//   1005, 1006 tcp/443 LISTEN (reuseport), held by app and sidecar
	//   2001 tcp6/8080 LISTEN (IPv6 only), held by sidecar
	//   2002 tcp6/22 TIME_WAIT, ignored
	//   3001 udp/53 unconnected, held by db
	//   3002 udp/5353 connected, ignored
	//   4001 udp6/123 unconnected, held by nobody
	fs.net(100, "tcp", tcpHeader+
		row(0, zero4+":0050", zero4+":0000", "0A", "1001")+
		row(1, "0100007F:0CEA", zero4+":0000", "0A", "1002")+
		row(2, zero4+":270F", zero4+":0000", "0A", "1003")+
		row(3, "0100007F:1F40", "0100007F:A2B4", "01", "1004")+
		row(4, zero4+":01BB", zero4+":0000", "0A", "1005")+
		row(5, zero4+":01BB", zero4+":0000", "0A", "1006"))
	fs.net(100, "tcp6", tcpHeader+
		row(0, zero6+":1F90", zero6+":0000", "0A", "2001")+
		row(1, zero6+":0016", zero6+":0000", "06", "2002"))
	fs.net(100, "udp", udpHeader+
		row(0, zero4+":0035", zero4+":0000", "07", "3001")+
		row(1, zero4+":14E9", "08080808:0035", "07", "3002"))
	fs.net(100, "udp6", udpHeader+
		row(0, zero6+":007B", zero6+":0000", "07", "4001"))

	// app: main pid 100 has only the reuseport socket; worker 101 holds port 80.
	fs.cgroupOf(100, "/user.slice/libpod-app.scope/container", 100, 101)
	fs.fds(100, "/dev/null", "pipe:[77]", sock(1005), sock(1004))
	fs.fds(101, sock(1001), "anon_inode:[eventpoll]")
	// db: no cgroup file at all, falls back to its main pid.
	fs.fds(200, sock(1002), sock(3001), sock(3002), sock(1002))
	// sidecar: cgroup.procs is empty, falls back to its main pid.
	fs.cgroupOf(300, "/user.slice/libpod-sidecar.scope/container")
	fs.fds(300, sock(2001), sock(1006))
	// broken: listed first, has no net, fd or cgroup entries.
	// fdfile: fd is a regular file instead of a directory.
	fs.write(filepath.Join(fs.proc, "500", "fd"), "not a dir")

	members := []Member{
		{Name: "broken", Pid: 400},
		{Name: "app", Pid: 100},
		{Name: "db", Pid: 200},
		{Name: "sidecar", Pid: 300},
		{Name: "fdfile", Pid: 500},
		{Name: "stopped", Pid: 0},
	}
	got := Owners(fs.proc, fs.cgroup, members)
	want := map[string]string{
		"tcp/80":   "app",
		"tcp/3306": "db",
		"tcp/443":  "app, sidecar",
		"tcp/8080": "sidecar",
		"udp/53":   "db",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Owners =\n %v\nwant\n %v", got, want)
	}
}

func TestOwnersWorkerOnlyViaCgroup(t *testing.T) {
	fs := newFakeFS(t)
	fs.net(10, "tcp", tcpHeader+row(0, zero4+":1F90", zero4+":0000", "0A", "555"))
	fs.cgroupOf(10, "/a/b", 10, 11, 12)
	fs.fds(10, "/dev/null")
	fs.fds(12, sock(555))
	got := Owners(fs.proc, fs.cgroup, []Member{{Name: "web", Pid: 10}})
	if want := map[string]string{"tcp/8080": "web"}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %v want %v", got, want)
	}

	// Without the cgroup, only the main pid is scanned and the worker is missed.
	if err := os.Remove(filepath.Join(fs.cgroup, "a", "b", "cgroup.procs")); err != nil {
		t.Fatal(err)
	}
	if got := Owners(fs.proc, fs.cgroup, []Member{{Name: "web", Pid: 10}}); got != nil {
		t.Errorf("without cgroup.procs: got %v want nil", got)
	}
}

func TestOwnersNil(t *testing.T) {
	fs := newFakeFS(t)
	fs.net(1, "tcp", tcpHeader+row(0, zero4+":0050", zero4+":0000", "0A", "9"))
	fs.fds(1, "/dev/null")

	tests := []struct {
		name    string
		members []Member
	}{
		{"no members", nil},
		{"zero pids", []Member{{Name: "a"}, {Name: "b", Pid: 0}}},
		{"pids without proc entries", []Member{{Name: "a", Pid: 77}, {Name: "b", Pid: 78}}},
		{"listener not owned", []Member{{Name: "a", Pid: 1}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Owners(fs.proc, fs.cgroup, tt.members); got != nil {
				t.Errorf("got %v want nil", got)
			}
		})
	}
	if got := Owners(filepath.Join(fs.proc, "missing"), "", []Member{{Name: "a", Pid: 1}}); got != nil {
		t.Errorf("missing proc root: got %v want nil", got)
	}
}

func TestParseTableMalformed(t *testing.T) {
	inodes := map[string]string{}
	parseTable([]byte(tcpHeader+
		"garbage\n"+
		row(0, "nocolon", zero4+":0000", "0A", "1")+
		row(1, zero4+":ZZZZ", zero4+":0000", "0A", "2")+
		row(2, zero4+":0050", zero4+":0000", "0A", "0")+
		row(3, zero4+":0051", zero4+":0000", "0A", "3")), "tcp", inodes)
	if want := map[string]string{"3": "tcp/81"}; !reflect.DeepEqual(inodes, want) {
		t.Errorf("inodes = %v want %v", inodes, want)
	}
}

func TestLookupDenied(t *testing.T) {
	fs := newFakeFS(t)
	// app (10) listens on 80 and is readable; db (20) runs as a subordinate
	// UID, so its fd directory is denied and port 3306 has no owner.
	fs.net(10, "tcp", tcpHeader+
		row(0, zero4+":0050", zero4+":0000", "0A", "11")+
		row(1, zero4+":0CEA", zero4+":0000", "0A", "22"))
	fs.fds(10, sock(11))
	fs.fds(20, sock(22))
	denyDir := filepath.Join(fs.proc, "20", "fd")
	orig := readDir
	t.Cleanup(func() { readDir = orig })
	readDir = func(dir string) ([]os.DirEntry, error) {
		if dir == denyDir {
			return nil, &os.PathError{Op: "open", Path: dir, Err: os.ErrPermission}
		}
		return orig(dir)
	}
	members := []Member{{Name: "app", Pid: 10}, {Name: "db", Pid: 20}}

	res := Lookup(fs.proc, fs.cgroup, members)
	if want := map[string]string{"tcp/80": "app"}; !reflect.DeepEqual(res.Owners, want) {
		t.Errorf("Owners = %v want %v", res.Owners, want)
	}
	if want := []string{"tcp/3306", "tcp/80"}; !reflect.DeepEqual(res.Listening, want) {
		t.Errorf("Listening = %v want %v", res.Listening, want)
	}
	if !res.Denied {
		t.Error("Denied = false, want true")
	}

	// Every port owned despite the denied directory: nothing to escalate.
	fs.fds(30, sock(22))
	res = Lookup(fs.proc, fs.cgroup, append(members, Member{Name: "db2", Pid: 30}))
	if res.Denied {
		t.Errorf("Denied with all ports owned: %+v", res)
	}

	// Unowned port but no permission error (the listener is outside the pod).
	readDir = orig
	if res := Lookup(fs.proc, fs.cgroup, members); res.Denied {
		t.Errorf("Denied without permission errors: %+v", res)
	}
}

func TestHelperMain(t *testing.T) {
	fs := newFakeFS(t)
	fs.net(10, "tcp", tcpHeader+row(0, zero4+":0050", zero4+":0000", "0A", "11"))
	fs.fds(10, sock(11))
	members := []Member{{Name: "web=app", Pid: 10}, {Name: "gone", Pid: 99}}
	args := HelperArgs(members)
	if want := []string{"web=app=10", "gone=99"}; !reflect.DeepEqual(args, want) {
		t.Fatalf("HelperArgs = %v want %v", args, want)
	}

	var out strings.Builder
	if code := helperMain(fs.proc, fs.cgroup, append(args, "junk", "x=abc", "=5"), &out); code != 0 {
		t.Fatalf("exit code %d", code)
	}
	if got, want := out.String(), `{"tcp/80":"web=app"}`+"\n"; got != want {
		t.Errorf("output %q want %q", got, want)
	}

	out.Reset()
	if code := helperMain(fs.proc, fs.cgroup, nil, &out); code != 0 || out.String() != "{}\n" {
		t.Errorf("no members: code %d output %q", code, out.String())
	}
}
