package specguard

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// StagedReport is what CheckStaged found in the changes staged for a commit.
type StagedReport struct {
	Skipped  string   `json:"skipped,omitempty"` // why nothing was checked, when that is the case
	Findings []string `json:"findings"`          // "path: message" for changes a human should review
	Notes    []string `json:"notes"`             // "path: message" worth showing, not worth review
}

// CheckStaged applies the edit-time rules to the changes staged in the
// repository containing dir, comparing HEAD with the index. It never reads the
// working tree, so partly staged files are judged by what will be committed.
//
// Git runs with this process's environment unchanged: `git commit -a` and
// `git commit <path>` stage into a temporary index named by GIT_INDEX_FILE.
//
// An error means the repository couldn't be read at all. A document that
// can't be read or compared is reported as a finding instead.
func CheckStaged(ctx context.Context, dir string) (StagedReport, error) {
	top, err := gitOutput(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return StagedReport{}, err
	}
	dir = strings.TrimSpace(string(top))

	gitDir, err := gitOutput(ctx, dir, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return StagedReport{}, err
	}
	// Resolving a merge stages every change from the other branch, which was
	// checked when it was committed there.
	if _, err := os.Stat(filepath.Join(strings.TrimSpace(string(gitDir)), "MERGE_HEAD")); err == nil {
		return StagedReport{Skipped: "merge in progress"}, nil
	}

	_, headErr := gitOutput(ctx, dir, "rev-parse", "-q", "--verify", "HEAD^{commit}")
	hasHead := headErr == nil

	args := []string{"diff", "--cached", "--name-status", "-z", "-M", "--no-ext-diff", "--no-textconv"}
	if !hasHead {
		emptyTree, err := gitOutput(ctx, dir, "hash-object", "-t", "tree", os.DevNull)
		if err != nil {
			return StagedReport{}, err
		}
		args = append(args, strings.TrimSpace(string(emptyTree)))
	}
	raw, err := gitOutput(ctx, dir, args...)
	if err != nil {
		return StagedReport{}, err
	}
	changes, err := parseNameStatus(raw)
	if err != nil {
		return StagedReport{}, err
	}

	var rep StagedReport
	var index func(path string) docSource
	for _, c := range changes {
		kind := classifyPath(c.path)
		if kind == kindOther {
			// A guarded document moved out of the guarded folders loses its
			// rules there, so compare it as a deletion.
			if kind = classifyPath(c.oldPath); kind == kindOther {
				continue
			}
			c = change{status: 'D', oldPath: c.oldPath, path: c.oldPath}
		} else if c.oldPath != c.path && classifyPath(c.oldPath) != kind {
			// A file moved in from elsewhere brings no rules of this kind with
			// it, so compare it as an addition.
			c.status = 'A'
		}

		var before, after string
		if c.status != 'A' && hasHead {
			if before, err = blob(ctx, dir, "HEAD:"+c.oldPath); err != nil {
				rep.Findings = append(rep.Findings, cannotEvaluateAt(c.path, err))
				continue
			}
		}
		if c.status != 'D' {
			if after, err = blob(ctx, dir, ":"+c.path); err != nil {
				rep.Findings = append(rep.Findings, cannotEvaluateAt(c.path, err))
				continue
			}
		}

		res, err := compare(kind, before, after)
		if err != nil {
			rep.Findings = append(rep.Findings, cannotEvaluateAt(c.path, err))
			continue
		}
		if kind != kindConstitution && c.status != 'D' {
			if index == nil {
				index = indexDocs(ctx, dir)
			}
			res.Warn = append(res.Warn, checkCitations(c.path, before, after, index(c.path))...)
		}
		for _, m := range res.Ask {
			rep.Findings = append(rep.Findings, c.path+": "+m)
		}
		for _, m := range res.Warn {
			rep.Notes = append(rep.Notes, c.path+": "+m)
		}
	}
	return rep, nil
}

func cannotEvaluateAt(path string, err error) string {
	return fmt.Sprintf("%s: can't evaluate this change: %v", path, err)
}

type change struct {
	status  byte // A, C, D, M, R, T or U
	oldPath string
	path    string
}

// parseNameStatus reads `git diff --name-status -z` output.
func parseNameStatus(raw []byte) ([]change, error) {
	fields := strings.Split(strings.TrimSuffix(string(raw), "\x00"), "\x00")
	if len(fields) == 1 && fields[0] == "" {
		return nil, nil
	}
	var out []change
	for i := 0; i < len(fields); {
		status := fields[i]
		if status == "" {
			return nil, errors.New("unexpected empty status in git diff output")
		}
		switch status[0] {
		case 'R', 'C':
			if i+2 >= len(fields) {
				return nil, fmt.Errorf("truncated %s entry in git diff output", status)
			}
			c := change{status: status[0], oldPath: fields[i+1], path: fields[i+2]}
			if c.status == 'C' { // a copy leaves the source in place
				c.status = 'A'
			}
			out = append(out, c)
			i += 3
		default:
			if i+1 >= len(fields) {
				return nil, fmt.Errorf("truncated %s entry in git diff output", status)
			}
			out = append(out, change{status: status[0], oldPath: fields[i+1], path: fields[i+1]})
			i += 2
		}
	}
	return out, nil
}

// blob returns a document's text from the object database, as the edit hook
// would read it from disk.
func blob(ctx context.Context, dir, spec string) (string, error) {
	size, err := gitOutput(ctx, dir, "cat-file", "-s", spec)
	if err != nil {
		return "", err
	}
	var n int64
	if _, err := fmt.Sscan(string(size), &n); err != nil {
		return "", fmt.Errorf("read size of %s: %w", spec, err)
	}
	if n > maxFileBytes {
		return "", fmt.Errorf("file is larger than %d bytes", maxFileBytes)
	}
	b, err := gitOutput(ctx, dir, "cat-file", "blob", spec)
	if err != nil {
		return "", err
	}
	if !utf8.Valid(b) {
		return "", errors.New("file is not valid UTF-8")
	}
	return normalizeNewlines(string(b)), nil
}

func gitOutput(ctx context.Context, dir string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", args...) // #nosec G204 -- fixed program; arguments are built here
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			return nil, fmt.Errorf("git %s: %w", args[0], err)
		}
		return nil, fmt.Errorf("git %s: %w: %s", args[0], err, msg)
	}
	return out, nil
}

// indexDocs returns, per staged path, a reader of its siblings and
// constitution as they are in the index. Names are matched without case,
// since both cases are allowed; anything unreadable reports ok=false.
func indexDocs(ctx context.Context, dir string) func(path string) docSource {
	byLower := map[string]string{}
	if raw, err := gitOutput(ctx, dir, "ls-files", "-z", "--cached"); err == nil {
		for _, p := range strings.Split(string(raw), "\x00") {
			if p != "" {
				byLower[strings.ToLower(p)] = p
			}
		}
	}
	read := func(rel string) (string, bool) {
		p, ok := byLower[strings.ToLower(filepath.ToSlash(rel))]
		if !ok {
			return "", false
		}
		text, err := blob(ctx, dir, ":"+p)
		if err != nil {
			return "", false
		}
		return text, true
	}
	return func(path string) docSource {
		featureDir, constitution := featureDocs(path)
		return func(role string) (string, bool) {
			if role == "constitution" {
				return read(constitution)
			}
			return read(filepath.Join(featureDir, role))
		}
	}
}
