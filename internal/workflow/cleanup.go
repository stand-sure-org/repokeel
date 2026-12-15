package workflow

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"

	"github.com/stand-sure-org/repokeel/internal/execx"
	"github.com/stand-sure-org/repokeel/internal/gitexec"
)

// CleanupResult summarizes a `cleanup` run.
type CleanupResult struct {
	RepoPath        string   `json:"repo_path"`
	DefaultBranch   string   `json:"default_branch"`
	PreviousBranch  string   `json:"previous_branch"`
	DeletedBranches []string `json:"deleted_branches,omitempty"`
	SkippedBranches []string `json:"skipped_branches,omitempty"`
}

// Cleanup safely returns to the default branch, fast-forwards from origin,
// prunes stale remotes, and deletes merged local branches.
// Never stashes or discards uncommitted tracked changes.
func Cleanup(ctx context.Context, runner execx.Runner, dir string) (CleanupResult, error) {
	git := gitexec.New(runner)
	top, err := git.TopLevel(ctx, dir)
	if err != nil {
		return CleanupResult{}, fmt.Errorf("not a git repository: %w", err)
	}

	st, err := git.Status(ctx, top)
	if err != nil {
		return CleanupResult{}, err
	}
	if st.Staged > 0 || st.Modified > 0 {
		return CleanupResult{}, fmt.Errorf("refusing cleanup in %s: tracked files have uncommitted changes (%d staged, %d modified); commit or discard them first", top, st.Staged, st.Modified)
	}

	cur, _, err := git.CurrentBranch(ctx, top)
	if err != nil {
		return CleanupResult{}, err
	}

	hasOrigin := git.HasRemote(ctx, top, "origin")
	if hasOrigin {
		if err := git.FetchPrune(ctx, top, "origin"); err != nil {
			return CleanupResult{}, fmt.Errorf("git fetch --prune origin: %w", err)
		}
	}

	defBranch, err := git.DefaultBranch(ctx, top, "origin")
	if err != nil {
		return CleanupResult{}, err
	}

	wtBranches, err := git.WorktreeBranches(ctx, top)
	if err != nil {
		wtBranches = map[string]string{}
	}

	realTop, errTop := filepath.EvalSymlinks(top)
	if errTop != nil {
		realTop = filepath.Clean(top)
	}
	if wtPath, inUse := wtBranches[defBranch]; inUse {
		realWT, errWT := filepath.EvalSymlinks(wtPath)
		if errWT != nil {
			realWT = filepath.Clean(wtPath)
		}
		if realWT != realTop {
			return CleanupResult{}, fmt.Errorf("default branch %q is already checked out in worktree %s; run cleanup there instead", defBranch, wtPath)
		}
	}

	if cur != defBranch {
		if err := git.Switch(ctx, top, defBranch); err != nil {
			return CleanupResult{}, fmt.Errorf("git switch %s: %w", defBranch, err)
		}
		// Refresh active worktree branch map now that this worktree is on defBranch.
		if refreshed, err := git.WorktreeBranches(ctx, top); err == nil {
			wtBranches = refreshed
		}
	}

	targetRef := defBranch
	if hasOrigin {
		targetRef = "origin/" + defBranch
		if err := git.MergeFFOnly(ctx, top, targetRef); err != nil {
			return CleanupResult{}, fmt.Errorf("fast-forward %s to %s failed: %w", defBranch, targetRef, err)
		}
	}

	merged, err := git.MergedBranches(ctx, top, targetRef)
	if err != nil {
		return CleanupResult{}, err
	}

	var deleted, skipped []string
	names := make([]string, 0, len(merged))
	for b := range merged {
		names = append(names, b)
	}
	sort.Strings(names)

	for _, b := range names {
		if b == defBranch {
			continue
		}
		if wtPath, inUse := wtBranches[b]; inUse {
			skipped = append(skipped, fmt.Sprintf("%s (checked out in %s)", b, wtPath))
			continue
		}
		if err := git.DeleteBranch(ctx, top, b); err != nil {
			skipped = append(skipped, fmt.Sprintf("%s (%v)", b, err))
			continue
		}
		deleted = append(deleted, b)
	}

	return CleanupResult{
		RepoPath:        top,
		DefaultBranch:   defBranch,
		PreviousBranch:  cur,
		DeletedBranches: deleted,
		SkippedBranches: skipped,
	}, nil
}
