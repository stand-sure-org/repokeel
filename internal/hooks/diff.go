package hooks

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// FileDiff describes differences between an embedded canonical hook and the installed file.
type FileDiff struct {
	RelPath string `json:"rel_path"`
	// InstalledAs is the file compared and written when it differs from RelPath:
	// <hook>.pre-entire for a hook Entire has wrapped.
	InstalledAs string `json:"installed_as,omitempty"`
	Status      string `json:"status"` // "missing", "modified", "mode_mismatch", "symlink_refused"
	Diff        string `json:"diff,omitempty"`
}

// entireMarker is the line Entire puts in each git hook wrapper it installs.
// Never put this text in a template: Entire takes a hook that contains it for
// its own, and then never runs it.
var entireMarker = []byte("\n# Entire CLI hooks\n")

// installedPath returns where the canonical file rel lives under targetDir.
// `entire enable` moves a global hook to <hook>.pre-entire and puts its own
// wrapper (which runs Entire, then that file) in its place. For such a hook the
// canonical dispatcher belongs in <hook>.pre-entire and the wrapper is kept.
func installedPath(targetDir, rel string) string {
	if strings.Contains(rel, "/") {
		return rel
	}
	dst := filepath.Join(targetDir, rel)
	info, err := os.Lstat(dst)
	if err != nil || !info.Mode().IsRegular() {
		return rel
	}
	wrapped, err := os.Lstat(dst + ".pre-entire")
	if err != nil || !wrapped.Mode().IsRegular() {
		return rel
	}
	data, err := os.ReadFile(dst)
	if err != nil || !bytes.Contains(data, entireMarker) {
		return rel
	}
	return rel + ".pre-entire"
}

// UnchainedHooks lists the canonical hooks under targetDir that never run
// because Entire's wrapper took their place without calling <hook>.pre-entire
// (or can't be executed itself). DiffGlobal can't see this: the .pre-entire
// file is canonical, but nothing runs it. install-global can't repair it
// either, since the wrapper is Entire's; `entire configure --force` rewrites it.
func UnchainedHooks(targetDir string) ([]string, error) {
	templates, err := CanonicalTemplates()
	if err != nil {
		return nil, err
	}
	var out []string
	for _, tmpl := range templates {
		if installedPath(targetDir, tmpl.RelPath) == tmpl.RelPath {
			continue // not wrapped by Entire
		}
		wrapper := filepath.Join(targetDir, tmpl.RelPath)
		info, err := os.Lstat(wrapper)
		if err != nil {
			return nil, err
		}
		data, err := os.ReadFile(wrapper)
		if err != nil {
			return nil, err
		}
		// The wrapper must run the file, not only mention it or test for it.
		runs := regexp.MustCompile(`(?m)^\s*(?:exec\s+)?"\$.*/` + regexp.QuoteMeta(tmpl.RelPath) + `\.pre-entire"(?:\s|$)`)
		if info.Mode()&0o111 == 0 || !runs.Match(data) {
			out = append(out, tmpl.RelPath)
		}
	}
	return out, nil
}

// hasSymlinkComponent checks whether base or any relative component under base is a symlink.
func hasSymlinkComponent(base, rel string) (string, bool, error) {
	if fi, err := os.Lstat(base); err == nil {
		if fi.Mode()&os.ModeSymlink != 0 {
			return base, true, nil
		}
	} else if !os.IsNotExist(err) {
		return "", false, err
	}
	cur := base
	for _, part := range strings.Split(filepath.ToSlash(rel), "/") {
		if part == "" || part == "." {
			continue
		}
		cur = filepath.Join(cur, part)
		fi, err := os.Lstat(cur)
		if err != nil {
			if os.IsNotExist(err) {
				return "", false, nil
			}
			return "", false, err
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return cur, true, nil
		}
	}
	return "", false, nil
}

// DiffGlobal compares embedded canonical hooks against targetDir (read-only).
// Refuses symlinks at targetDir, any subdirectory, or any hook file without reading targets.
func DiffGlobal(targetDir string) ([]FileDiff, error) {
	templates, err := CanonicalTemplates()
	if err != nil {
		return nil, err
	}

	var diffs []FileDiff
	for _, tmpl := range templates {
		target := installedPath(targetDir, tmpl.RelPath)
		installedAs := ""
		if target != tmpl.RelPath {
			installedAs = target
		}
		if symPath, isSym, err := hasSymlinkComponent(targetDir, target); err != nil {
			return nil, err
		} else if isSym {
			diffs = append(diffs, FileDiff{
				RelPath: tmpl.RelPath, InstalledAs: installedAs,
				Status: "symlink_refused",
				Diff:   fmt.Sprintf("# REFUSED: %s involves symlink %s (will not read symlink target)\n", target, symPath),
			})
			continue
		}

		dst := filepath.Join(targetDir, filepath.FromSlash(target))
		info, err := os.Lstat(dst)
		if err != nil {
			if os.IsNotExist(err) {
				diffs = append(diffs, FileDiff{
					RelPath: tmpl.RelPath, InstalledAs: installedAs,
					Status: "missing",
					Diff:   formatUnifiedDiff(target, nil, tmpl.Content),
				})
				continue
			}
			return nil, err
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			diffs = append(diffs, FileDiff{
				RelPath: tmpl.RelPath, InstalledAs: installedAs,
				Status: "symlink_refused",
				Diff:   fmt.Sprintf("# REFUSED: %s is not a regular file\n", target),
			})
			continue
		}

		cur, err := os.ReadFile(dst)
		if err != nil {
			return nil, err
		}
		if !bytes.Equal(cur, tmpl.Content) {
			diffs = append(diffs, FileDiff{
				RelPath: tmpl.RelPath, InstalledAs: installedAs,
				Status: "modified",
				Diff:   formatUnifiedDiff(target, cur, tmpl.Content),
			})
			continue
		}
		if info.Mode()&0o111 == 0 {
			diffs = append(diffs, FileDiff{
				RelPath: tmpl.RelPath, InstalledAs: installedAs,
				Status: "mode_mismatch",
				Diff:   fmt.Sprintf("# %s is not executable (mode %04o; want 0755)\n", target, info.Mode().Perm()),
			})
		}
	}
	return diffs, nil
}

func formatUnifiedDiff(relPath string, oldBytes, newBytes []byte) string {
	var b strings.Builder
	fmt.Fprintf(&b, "--- installed/%s\n", relPath)
	fmt.Fprintf(&b, "+++ canonical/%s\n", relPath)
	if oldBytes == nil {
		lines := splitLines(string(newBytes))
		fmt.Fprintf(&b, "@@ -0,0 +1,%d @@\n", len(lines))
		for _, l := range lines {
			b.WriteString("+" + l + "\n")
		}
		return b.String()
	}

	oldLines := splitLines(string(oldBytes))
	newLines := splitLines(string(newBytes))
	// Simple prefix/suffix trimming for readable hunks without external diff dependency.
	prefix := 0
	for prefix < len(oldLines) && prefix < len(newLines) && oldLines[prefix] == newLines[prefix] {
		prefix++
	}
	oldEnd := len(oldLines)
	newEnd := len(newLines)
	for oldEnd > prefix && newEnd > prefix && oldLines[oldEnd-1] == newLines[newEnd-1] {
		oldEnd--
		newEnd--
	}

	ctxStart := max(0, prefix-2)
	oldCtxEnd := min(len(oldLines), oldEnd+2)
	newCtxEnd := min(len(newLines), newEnd+2)

	fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@\n", ctxStart+1, oldCtxEnd-ctxStart, ctxStart+1, newCtxEnd-ctxStart)
	for i := ctxStart; i < prefix; i++ {
		b.WriteString(" " + oldLines[i] + "\n")
	}
	for i := prefix; i < oldEnd; i++ {
		b.WriteString("-" + oldLines[i] + "\n")
	}
	for i := prefix; i < newEnd; i++ {
		b.WriteString("+" + newLines[i] + "\n")
	}
	for i := oldEnd; i < oldCtxEnd; i++ {
		b.WriteString(" " + oldLines[i] + "\n")
	}
	return b.String()
}

func splitLines(s string) []string {
	s = strings.TrimSuffix(s, "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}
