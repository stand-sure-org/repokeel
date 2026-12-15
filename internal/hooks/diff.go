package hooks

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// FileDiff describes differences between an embedded canonical hook and the installed file.
type FileDiff struct {
	RelPath string `json:"rel_path"`
	Status  string `json:"status"` // "missing", "modified", "mode_mismatch", "symlink_refused"
	Diff    string `json:"diff,omitempty"`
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
		if symPath, isSym, err := hasSymlinkComponent(targetDir, tmpl.RelPath); err != nil {
			return nil, err
		} else if isSym {
			diffs = append(diffs, FileDiff{
				RelPath: tmpl.RelPath,
				Status:  "symlink_refused",
				Diff:    fmt.Sprintf("# REFUSED: %s involves symlink %s (will not read symlink target)\n", tmpl.RelPath, symPath),
			})
			continue
		}

		dst := filepath.Join(targetDir, filepath.FromSlash(tmpl.RelPath))
		info, err := os.Lstat(dst)
		if err != nil {
			if os.IsNotExist(err) {
				diffs = append(diffs, FileDiff{
					RelPath: tmpl.RelPath,
					Status:  "missing",
					Diff:    formatUnifiedDiff(tmpl.RelPath, nil, tmpl.Content),
				})
				continue
			}
			return nil, err
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			diffs = append(diffs, FileDiff{
				RelPath: tmpl.RelPath,
				Status:  "symlink_refused",
				Diff:    fmt.Sprintf("# REFUSED: %s is not a regular file\n", tmpl.RelPath),
			})
			continue
		}

		cur, err := os.ReadFile(dst)
		if err != nil {
			return nil, err
		}
		if !bytes.Equal(cur, tmpl.Content) {
			diffs = append(diffs, FileDiff{
				RelPath: tmpl.RelPath,
				Status:  "modified",
				Diff:    formatUnifiedDiff(tmpl.RelPath, cur, tmpl.Content),
			})
			continue
		}
		if info.Mode()&0o111 == 0 {
			diffs = append(diffs, FileDiff{
				RelPath: tmpl.RelPath,
				Status:  "mode_mismatch",
				Diff:    fmt.Sprintf("# %s is not executable (mode %04o; want 0755)\n", tmpl.RelPath, info.Mode().Perm()),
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
