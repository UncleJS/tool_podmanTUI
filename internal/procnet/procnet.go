// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 UncleJS

// Package procnet finds which container in a pod listens on a port by
// matching the socket inodes in the pod's /proc/<pid>/net tables against the
// open file descriptors of each member container's processes.
package procnet

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Member is one running container of a pod.
type Member struct {
	Name string // container name, used as the owner value
	Pid  int    // host PID of the container's main process, 0 if not running
}

// netTables are the kernel socket tables read from <proc>/<pid>/net, with the
// protocol name used in the result keys.
var netTables = []struct {
	file  string
	proto string
}{
	{"tcp", "tcp"},
	{"tcp6", "tcp"},
	{"udp", "udp"},
	{"udp6", "udp"},
}

// readDir is os.ReadDir; tests replace it to simulate permission errors.
var readDir = os.ReadDir

const (
	tcpListen   = "0A" // TCP_LISTEN
	udpUnconned = "07" // TCP_CLOSE, used by bound but unconnected UDP sockets
)

// Owners returns, for every listening port in the members' shared network
// namespace, the member(s) holding the socket. Keys are "<proto>/<port>"
// (e.g. "tcp/80", "udp/53"); values are container names, several owners
// joined with ", " in sorted order. procRoot is normally "/proc" and
// cgroupRoot "/sys/fs/cgroup". Unreadable files and exited processes are
// skipped. It returns nil when nothing is found.
func Owners(procRoot, cgroupRoot string, members []Member) map[string]string {
	return Lookup(procRoot, cgroupRoot, members).Owners
}

// Result is the outcome of Lookup.
type Result struct {
	Owners    map[string]string // as returned by Owners; nil when none found
	Listening []string          // sorted keys of all listening sockets in the namespace
	// Denied is true when some listening port has no owner and at least one
	// member process's fd directory could not be read for lack of permission.
	// That happens for containers that run as a non-root user: their host
	// UIDs are subordinate IDs, so only root inside the rootless user
	// namespace (podman unshare) may inspect them.
	Denied bool
}

// Lookup is Owners with extra detail about what could not be resolved.
func Lookup(procRoot, cgroupRoot string, members []Member) Result {
	inodes := listeners(procRoot, members)
	if len(inodes) == 0 {
		return Result{}
	}
	var res Result
	seenKey := make(map[string]struct{})
	for _, key := range inodes {
		if _, ok := seenKey[key]; !ok {
			seenKey[key] = struct{}{}
			res.Listening = append(res.Listening, key)
		}
	}
	sort.Strings(res.Listening)

	denied := false
	found := make(map[string]map[string]struct{})
	for _, m := range members {
		if m.Pid <= 0 {
			continue
		}
		for _, pid := range memberPids(procRoot, cgroupRoot, m.Pid) {
			inos, err := socketInodes(procRoot, pid)
			if errors.Is(err, fs.ErrPermission) {
				denied = true
			}
			for _, ino := range inos {
				key, ok := inodes[ino]
				if !ok {
					continue
				}
				if found[key] == nil {
					found[key] = make(map[string]struct{})
				}
				found[key][m.Name] = struct{}{}
			}
		}
	}
	res.Denied = denied && len(found) < len(res.Listening)
	if len(found) == 0 {
		return res
	}

	res.Owners = make(map[string]string, len(found))
	for key, set := range found {
		names := make([]string, 0, len(set))
		for n := range set {
			names = append(names, n)
		}
		sort.Strings(names)
		res.Owners[key] = strings.Join(names, ", ")
	}
	return res
}

// HelperArg is the hidden first argument that makes the podmantui binary run
// HelperMain instead of the TUI. It is used as
// `podman unshare <podmantui> __podmantui-owners name=pid ...` to read the fd
// tables of containers whose processes run as subordinate UIDs.
const HelperArg = "__podmantui-owners"

// HelperArgs encodes members as HelperMain arguments ("name=pid").
func HelperArgs(members []Member) []string {
	out := make([]string, 0, len(members))
	for _, m := range members {
		out = append(out, m.Name+"="+strconv.Itoa(m.Pid))
	}
	return out
}

// HelperMain parses "name=pid" arguments, runs Owners against /proc and
// /sys/fs/cgroup and writes the result as a JSON object to w. It returns the
// process exit code.
func HelperMain(args []string, w io.Writer) int {
	return helperMain("/proc", "/sys/fs/cgroup", args, w)
}

func helperMain(procRoot, cgroupRoot string, args []string, w io.Writer) int {
	var members []Member
	for _, a := range args {
		i := strings.LastIndexByte(a, '=')
		if i <= 0 {
			continue
		}
		pid, err := strconv.Atoi(a[i+1:])
		if err != nil || pid <= 0 {
			continue
		}
		members = append(members, Member{Name: a[:i], Pid: pid})
	}
	owners := Owners(procRoot, cgroupRoot, members)
	if owners == nil {
		owners = map[string]string{}
	}
	if err := json.NewEncoder(w).Encode(owners); err != nil {
		return 1
	}
	return 0
}

// listeners reads the socket tables of the first member whose net directory
// is readable and returns socket inode -> "<proto>/<port>" for listening sockets.
func listeners(procRoot string, members []Member) map[string]string {
	for _, m := range members {
		if m.Pid <= 0 {
			continue
		}
		dir := filepath.Join(procRoot, strconv.Itoa(m.Pid), "net")
		inodes := make(map[string]string)
		readable := false
		for _, t := range netTables {
			data, err := os.ReadFile(filepath.Join(dir, t.file))
			if err != nil {
				continue
			}
			readable = true
			parseTable(data, t.proto, inodes)
		}
		if readable {
			return inodes
		}
	}
	return nil
}

// parseTable adds the listening sockets of one /proc/net/{tcp,udp}[6] table to inodes.
func parseTable(data []byte, proto string, inodes map[string]string) {
	sc := bufio.NewScanner(bytes.NewReader(data))
	first := true
	for sc.Scan() {
		if first {
			first = false // header line
			continue
		}
		f := strings.Fields(sc.Text())
		if len(f) < 10 {
			continue
		}
		local, remote, st, ino := f[1], f[2], f[3], f[9]
		switch proto {
		case "tcp":
			if st != tcpListen {
				continue
			}
		case "udp":
			if st != udpUnconned || hexPort(remote) != "0000" {
				continue
			}
		}
		if ino == "0" {
			continue
		}
		port, err := strconv.ParseUint(hexPort(local), 16, 16)
		if err != nil {
			continue
		}
		inodes[ino] = proto + "/" + strconv.FormatUint(port, 10)
	}
}

// hexPort returns the port part of a "HEXIP:HEXPORT" address.
func hexPort(addr string) string {
	i := strings.LastIndexByte(addr, ':')
	if i < 0 {
		return ""
	}
	return addr[i+1:]
}

// memberPids returns the PIDs in the cgroup of pid (from cgroup.procs),
// always including pid itself, without duplicates.
func memberPids(procRoot, cgroupRoot string, pid int) []int {
	pids := []int{pid}
	seen := map[int]struct{}{pid: {}}
	path := cgroupPath(procRoot, pid)
	if path == "" {
		return pids
	}
	data, err := os.ReadFile(filepath.Join(cgroupRoot, path, "cgroup.procs"))
	if err != nil {
		return pids
	}
	for _, line := range strings.Fields(string(data)) {
		p, err := strconv.Atoi(line)
		if err != nil || p <= 0 {
			continue
		}
		if _, ok := seen[p]; ok {
			continue
		}
		seen[p] = struct{}{}
		pids = append(pids, p)
	}
	return pids
}

// cgroupPath returns the cgroup v2 path ("0::<path>") of pid, "" if unknown.
func cgroupPath(procRoot string, pid int) string {
	data, err := os.ReadFile(filepath.Join(procRoot, strconv.Itoa(pid), "cgroup"))
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		if p, ok := strings.CutPrefix(line, "0::"); ok {
			return strings.TrimSpace(p)
		}
	}
	return ""
}

// socketInodes returns the inode numbers of the sockets pid has open, and the
// error from reading its fd directory, if any.
func socketInodes(procRoot string, pid int) ([]string, error) {
	dir := filepath.Join(procRoot, strconv.Itoa(pid), "fd")
	entries, err := readDir(dir)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		target, err := os.Readlink(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		if ino, ok := strings.CutPrefix(target, "socket:["); ok && strings.HasSuffix(ino, "]") {
			out = append(out, strings.TrimSuffix(ino, "]"))
		}
	}
	return out, nil
}
