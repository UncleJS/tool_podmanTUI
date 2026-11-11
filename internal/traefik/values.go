// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 UncleJS

package traefik

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"sort"
	"strconv"
	"strings"
)

// maxFileSize caps every config file read.
const maxFileSize = 1 << 20

// errTooLarge is returned by readCapped for files over maxFileSize.
var errTooLarge = errors.New("larger than 1 MiB, not read")

// absPath makes an in-container path absolute and clean; relative paths are
// relative to "/".
func absPath(p string) string {
	return path.Clean("/" + strings.TrimSpace(p))
}

// fsPath turns an absolute in-container path into an fs.FS path.
func fsPath(abs string) string {
	p := strings.TrimPrefix(absPath(abs), "/")
	if p == "" {
		return "."
	}
	return p
}

// exists reports whether abs exists in fsys.
func exists(fsys fs.FS, abs string) bool {
	_, err := fs.Stat(fsys, fsPath(abs))
	return err == nil
}

// readCapped reads the file abs, refusing directories and files larger than
// maxFileSize.
func readCapped(fsys fs.FS, abs string) ([]byte, error) {
	f, err := fsys.Open(fsPath(abs))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if st, err := f.Stat(); err == nil {
		if st.IsDir() {
			return nil, errors.New("is a directory")
		}
		if st.Size() > maxFileSize {
			return nil, errTooLarge
		}
	}
	data, err := io.ReadAll(io.LimitReader(f, maxFileSize+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxFileSize {
		return nil, errTooLarge
	}
	return data, nil
}

// fileError formats a problem with the file abs, without repeating the path
// that fs errors carry.
func fileError(abs string, err error) string {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		err = pe.Err
	}
	return abs + ": " + err.Error()
}

// asMap returns v as a string-keyed map (YAML mappings decode to either
// map[string]any or map[any]any).
func asMap(v any) (map[string]any, bool) {
	switch m := v.(type) {
	case map[string]any:
		return m, true
	case map[any]any:
		out := make(map[string]any, len(m))
		for k, x := range m {
			out[fmt.Sprint(k)] = x
		}
		return out, true
	}
	return nil, false
}

// get looks key up case-insensitively, as Traefik does for option names.
func get(m map[string]any, key string) (any, bool) {
	if v, ok := m[key]; ok {
		return v, true
	}
	for _, k := range sortedKeys(m) {
		if strings.EqualFold(k, key) {
			return m[k], true
		}
	}
	return nil, false
}

// getv is get without the presence flag.
func getv(m map[string]any, key string) any {
	v, _ := get(m, key)
	return v
}

// getMap follows keys through nested maps; it returns nil when one is
// missing or not a map.
func getMap(m map[string]any, keys ...string) map[string]any {
	for _, k := range keys {
		var ok bool
		if m, ok = asMap(getv(m, k)); !ok {
			return nil
		}
	}
	return m
}

// sortedKeys returns the keys of m in sorted order.
func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// asString returns scalars as strings; maps, lists and nil give "".
func asString(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case int, int64, uint64, float64, bool:
		return fmt.Sprint(x)
	}
	return ""
}

// asInt returns integer scalars (or numeric strings) as int.
func asInt(v any) (int, bool) {
	switch x := v.(type) {
	case int:
		return x, true
	case int64:
		return int(x), true
	case uint64:
		return int(x), true
	case float64:
		if x == float64(int(x)) {
			return int(x), true
		}
	case string:
		if n, err := strconv.Atoi(strings.TrimSpace(x)); err == nil {
			return n, true
		}
	}
	return 0, false
}

// asStrings returns a YAML list of scalars, or a comma-separated string, as
// a slice. Empty values are dropped; nothing gives nil.
func asStrings(v any) []string {
	var out []string
	switch x := v.(type) {
	case []any:
		for _, e := range x {
			if s := strings.TrimSpace(asString(e)); s != "" {
				out = append(out, s)
			}
		}
	case []string:
		for _, s := range x {
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
	case string:
		out = splitComma(x)
	}
	return out
}

// splitComma splits a comma-separated label or flag value; "" gives nil.
func splitComma(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// isFalse reports an explicit false (YAML bool or "false" string).
func isFalse(v any) bool {
	switch x := v.(type) {
	case bool:
		return !x
	case string:
		return strings.EqualFold(strings.TrimSpace(x), "false")
	}
	return false
}

// on reports whether an option that is present with value v is enabled:
// any value except an explicit false.
func on(v any, present bool) bool { return present && !isFalse(v) }

// flagTrue reports whether a CLI/label boolean value is true; a bare flag
// ("") counts as true.
func flagTrue(v string) bool {
	v = strings.TrimSpace(v)
	return v == "" || strings.EqualFold(v, "true")
}

// splitProvider splits "name@provider".
func splitProvider(name string) (base, provider string) {
	if i := strings.LastIndexByte(name, '@'); i >= 0 {
		return name[:i], strings.ToLower(name[i+1:])
	}
	return name, ""
}

// stripFile removes an "@file" suffix.
func stripFile(name string) string {
	if base, p := splitProvider(name); p == "file" {
		return base
	}
	return name
}

// internalName maps an @internal service to Route.Internal.
func internalName(base string) string {
	if strings.EqualFold(base, "api") {
		return "dashboard"
	}
	return base
}

// dedupe removes repeated strings, keeping first-seen order.
func dedupe(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(in))
	out := in[:0:0]
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// allTLS reports whether every entrypoint the router uses (all of them when
// names is empty) is defined and has TLS.
func allTLS(names []string, eps []EntryPoint) bool {
	if len(names) == 0 {
		if len(eps) == 0 {
			return false
		}
		for _, e := range eps {
			if !e.TLS {
				return false
			}
		}
		return true
	}
	for _, n := range names {
		found := false
		for _, e := range eps {
			if strings.EqualFold(e.Name, n) {
				if !e.TLS {
					return false
				}
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// sortRoutes orders routes by kind (http first), priority (highest first)
// and name.
func sortRoutes(rs []Route) {
	kind := func(k string) int {
		switch k {
		case "http":
			return 0
		case "tcp":
			return 1
		}
		return 2
	}
	sort.SliceStable(rs, func(i, j int) bool {
		a, b := rs[i], rs[j]
		if ka, kb := kind(a.Kind), kind(b.Kind); ka != kb {
			return ka < kb
		}
		if a.Priority != b.Priority {
			return a.Priority > b.Priority
		}
		return a.Name < b.Name
	})
}
