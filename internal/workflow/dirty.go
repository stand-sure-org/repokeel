package workflow

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/stand-sure-org/repokeel/internal/execx"
	"github.com/stand-sure-org/repokeel/internal/gitexec"
)

// DirtyRepoStatus summarizes working-tree and upstream state for one repository.
type DirtyRepoStatus struct {
	Path           string `json:"path"`
	Branch         string `json:"branch"`
	Detached       bool   `json:"detached"`
	StagedCount    int    `json:"staged_count"`
	ModifiedCount  int    `json:"modified_count"`
	UntrackedCount int    `json:"untracked_count"`
	StashCount     int    `json:"stash_count"`
	Ahead          int    `json:"ahead"`
	Behind         int    `json:"behind"`
	Dirty          bool   `json:"dirty"`
	Ignored        bool   `json:"ignored,omitempty"`
	Error          string `json:"error,omitempty"`
}

// DirtyOptions configures multi-repo workspace scanning.
type DirtyOptions struct {
	MaxDepth       int
	Concurrency    int
	All            bool // Include clean repos in results
	IncludeIgnored bool // Include repos marked `git config --local repokeel.ignore true`
}

// ScanDirty discovers and inspects Git repositories under roots concurrently.
func ScanDirty(ctx context.Context, runner execx.Runner, roots []string, opts DirtyOptions) ([]DirtyRepoStatus, error) {
	if opts.MaxDepth <= 0 {
		opts.MaxDepth = 2
	}
	if opts.Concurrency <= 0 {
		opts.Concurrency = 8
	}
	if len(roots) == 0 {
		wd, err := os.Getwd()
		if err != nil {
			return nil, err
		}
		roots = []string{wd}
	}

	repoDirs := findGitRepos(roots, opts.MaxDepth)
	git := gitexec.New(runner)

	results := make([]DirtyRepoStatus, len(repoDirs))
	sem := make(chan struct{}, opts.Concurrency)
	var wg sync.WaitGroup

	for i, dir := range repoDirs {
		wg.Add(1)
		go func(idx int, repoDir string) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				results[idx] = DirtyRepoStatus{Path: repoDir, Error: ctx.Err().Error()}
				return
			}
			defer func() { <-sem }()
			results[idx] = inspectOneRepo(ctx, git, repoDir)
		}(i, dir)
	}
	wg.Wait()

	var out []DirtyRepoStatus
	for _, r := range results {
		if r.Ignored && !opts.IncludeIgnored {
			continue
		}
		if opts.All || r.Dirty || r.Error != "" {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

func findGitRepos(roots []string, maxDepth int) []string {
	seen := make(map[string]bool)
	var repos []string

	for _, root := range roots {
		info, err := os.Stat(root)
		if err != nil || !info.IsDir() {
			continue
		}
		// Resolve root symlinks because filepath.WalkDir uses Lstat
		// and will not descend into a symlinked root directory.
		cleanRoot := filepath.Clean(root)
		if resolved, err := filepath.EvalSymlinks(cleanRoot); err == nil {
			cleanRoot = filepath.Clean(resolved)
		}
		rootDepth := strings.Count(cleanRoot, string(filepath.Separator))

		_ = filepath.WalkDir(cleanRoot, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return filepath.SkipDir
			}
			if !d.IsDir() {
				return nil
			}
			name := d.Name()
			if path != cleanRoot && (strings.HasPrefix(name, ".") || name == "node_modules" || name == "vendor") {
				return filepath.SkipDir
			}
			if _, err := os.Stat(filepath.Join(path, ".git")); err == nil {
				if !seen[path] {
					seen[path] = true
					repos = append(repos, path)
				}
				return filepath.SkipDir
			}
			depth := strings.Count(path, string(filepath.Separator)) - rootDepth
			if depth >= maxDepth {
				return filepath.SkipDir
			}
			return nil
		})
	}
	sort.Strings(repos)
	return repos
}

func inspectOneRepo(ctx context.Context, git *gitexec.Client, dir string) DirtyRepoStatus {
	out := DirtyRepoStatus{Path: dir}

	for _, key := range []string{"repokeel.ignore", "guardian.ignore", "guardian.dirty.ignore"} {
		if val, ok, _ := git.ConfigGet(ctx, dir, "local", key); ok && strings.EqualFold(val, "true") {
			out.Ignored = true
			break
		}
	}

	branch, detached, err := git.CurrentBranch(ctx, dir)
	if err != nil {
		out.Error = err.Error()
		return out
	}
	out.Branch = branch
	out.Detached = detached

	st, err := git.Status(ctx, dir)
	if err != nil {
		out.Error = err.Error()
		return out
	}
	out.StagedCount = st.Staged
	out.ModifiedCount = st.Modified
	out.UntrackedCount = st.Untracked
	out.StashCount = git.StashCount(ctx, dir)

	if !detached && branch != "" {
		if ahead, behind, err := git.AheadBehind(ctx, dir, "@{upstream}", "HEAD"); err == nil {
			out.Ahead = ahead
			out.Behind = behind
		}
	}

	out.Dirty = out.Detached || out.StagedCount > 0 || out.ModifiedCount > 0 || out.UntrackedCount > 0 || out.StashCount > 0 || out.Ahead > 0
	return out
}
