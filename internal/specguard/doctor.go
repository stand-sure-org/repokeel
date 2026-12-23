package specguard

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"sort"
)

// SettingsStatus is the self-test result for one settings file that configures
// spec-guard hooks.
type SettingsStatus struct {
	Path     string   `json:"path"`
	Roots    []string `json:"roots,omitempty"`
	Problems []string `json:"problems,omitempty"`
}

// guardIfRE matches the "if" of a recommended hook entry: //** (anywhere) or
// /<absolute root>, then /.specify/** or /specs/**.
var guardIfRE = regexp.MustCompile(`^(?:Write|Edit)\((//\*\*|/(/.+))/(?:\.specify|specs)/\*\*\)$`)

// ConfiguredRoots returns the roots the spec-guard hooks in s guard, sorted,
// and whether s has any spec-guard hook at all. No roots with found=true means
// the hooks guard documents anywhere.
func ConfiguredRoots(s Settings) (roots []string, found bool) {
	seen := map[string]bool{}
	for _, g := range s.Hooks.PreToolUse {
		for _, h := range g.Hooks {
			if h.Type != "command" || len(h.Args) != 1 || h.Args[0] != "spec-guard" {
				continue
			}
			found = true
			m := guardIfRE.FindStringSubmatch(h.If)
			if m == nil || m[2] == "" || seen[m[2]] {
				continue
			}
			seen[m[2]] = true
			roots = append(roots, m[2])
		}
	}
	sort.Strings(roots)
	return roots, found
}

// Doctor self-tests every settings file in paths that configures spec-guard
// hooks, for the roots those hooks guard. Missing files and files without
// spec-guard hooks are left out. A file that can't be read is reported. A file
// that doesn't parse is reported only if it mentions spec-guard: otherwise it is
// some other tool's broken settings, which isn't this check's business.
func Doctor(ctx context.Context, paths, managedPaths []string) []SettingsStatus {
	var out []SettingsStatus
	for _, p := range paths {
		b, err := os.ReadFile(p) // #nosec G304 -- settings paths chosen by the caller
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			out = append(out, SettingsStatus{Path: p, Problems: []string{err.Error()}})
			continue
		}
		var s Settings
		if err := json.Unmarshal(b, &s); err != nil {
			if bytes.Contains(b, []byte("spec-guard")) {
				out = append(out, SettingsStatus{Path: p, Problems: []string{fmt.Sprintf("parse: %v", err)}})
			}
			continue
		}
		roots, found := ConfiguredRoots(s)
		if !found {
			continue
		}
		problems, err := SelfTest(ctx, p, managedPaths, roots)
		if err != nil {
			problems = append(problems, err.Error())
		}
		out = append(out, SettingsStatus{Path: p, Roots: roots, Problems: problems})
	}
	return out
}
