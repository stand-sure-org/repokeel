package gitexec

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/stand-sure-org/repokeel/internal/execx"
)

// Client wraps worktree-safe Git CLI operations.
type Client struct {
	Runner execx.Runner
}

// New creates a Git client backed by r (defaults to OSRunner).
func New(r execx.Runner) *Client {
	if r == nil {
		r = execx.OSRunner{}
	}
	return &Client{Runner: r}
}

func (c *Client) run(ctx context.Context, dir string, args ...string) (execx.Result, error) {
	return c.Runner.Run(ctx, execx.Spec{Dir: dir}, "git", args...)
}

// TopLevel returns the repository working-tree root directory.
func (c *Client) TopLevel(ctx context.Context, dir string) (string, error) {
	res, err := c.run(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(res.Stdout), nil
}

// GitDir returns the absolute per-worktree .git directory.
func (c *Client) GitDir(ctx context.Context, dir string) (string, error) {
	res, err := c.run(ctx, dir, "rev-parse", "--git-dir")
	if err != nil {
		return "", err
	}
	return resolveGitPath(dir, strings.TrimSpace(res.Stdout)), nil
}

// GitCommonDir returns the absolute shared .git directory (worktree-safe).
func (c *Client) GitCommonDir(ctx context.Context, dir string) (string, error) {
	res, err := c.run(ctx, dir, "rev-parse", "--git-common-dir")
	if err != nil {
		return "", err
	}
	return resolveGitPath(dir, strings.TrimSpace(res.Stdout)), nil
}

func resolveGitPath(baseDir, raw string) string {
	if filepath.IsAbs(raw) {
		return filepath.Clean(raw)
	}
	if baseDir == "" {
		abs, err := filepath.Abs(raw)
		if err == nil {
			return abs
		}
		return filepath.Clean(raw)
	}
	return filepath.Clean(filepath.Join(baseDir, raw))
}

// ConfigGet reads a git config value; scope may be "", "global", or "local".
func (c *Client) ConfigGet(ctx context.Context, dir, scope, key string) (string, bool, error) {
	args := []string{"config"}
	switch scope {
	case "global":
		args = append(args, "--global")
	case "local":
		args = append(args, "--local")
	case "":
	default:
		return "", false, fmt.Errorf("invalid git config scope %q", scope)
	}
	args = append(args, "--get", key)
	res, err := c.run(ctx, dir, args...)
	if err != nil {
		if res.ExitCode == 1 {
			return "", false, nil
		}
		return "", false, err
	}
	return strings.TrimSpace(res.Stdout), true, nil
}

// ConfigSet sets a git config key in the specified scope ("", "global", or "local").
func (c *Client) ConfigSet(ctx context.Context, dir, scope, key, value string) error {
	args := []string{"config"}
	switch scope {
	case "global":
		args = append(args, "--global")
	case "local":
		args = append(args, "--local")
	case "":
	default:
		return fmt.Errorf("invalid git config scope %q", scope)
	}
	args = append(args, key, value)
	_, err := c.run(ctx, dir, args...)
	return err
}

// ConfigUnset unsets a git config key in the specified scope (ignoring exit code 5 when absent).
func (c *Client) ConfigUnset(ctx context.Context, dir, scope, key string) error {
	args := []string{"config"}
	switch scope {
	case "global":
		args = append(args, "--global")
	case "local":
		args = append(args, "--local")
	case "":
	default:
		return fmt.Errorf("invalid git config scope %q", scope)
	}
	args = append(args, "--unset", key)
	res, err := c.run(ctx, dir, args...)
	if err != nil && res.ExitCode != 5 {
		return err
	}
	return nil
}

// HasHead reports whether the repo has at least one commit.
func (c *Client) HasHead(ctx context.Context, dir string) bool {
	_, err := c.run(ctx, dir, "rev-parse", "--verify", "HEAD")
	return err == nil
}

// CurrentBranch returns the current branch name, or "HEAD" if detached.
func (c *Client) CurrentBranch(ctx context.Context, dir string) (string, bool, error) {
	if err := ctx.Err(); err != nil {
		return "", false, err
	}
	res, err := c.run(ctx, dir, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err == nil {
		return strings.TrimSpace(res.Stdout), false, nil
	}
	// Detached HEAD or unborn branch — verify directory is a valid git repo first.
	if _, gitErr := c.GitDir(ctx, dir); gitErr != nil {
		return "", false, gitErr
	}
	if c.HasHead(ctx, dir) {
		return "HEAD", true, nil
	}
	return "", false, nil
}

// DefaultBranch resolves the default branch name for remote (e.g. "origin"):
// refs/remotes/<remote>/HEAD -> first existing of main/master/trunk -> init.defaultBranch.
func (c *Client) DefaultBranch(ctx context.Context, dir, remote string) (string, error) {
	if remote == "" {
		remote = "origin"
	}
	prefix := "refs/remotes/" + remote + "/"
	if res, err := c.run(ctx, dir, "symbolic-ref", "--quiet", prefix+"HEAD"); err == nil {
		ref := strings.TrimSpace(res.Stdout)
		if strings.HasPrefix(ref, prefix) {
			cand := strings.TrimPrefix(ref, prefix)
			// Verify the symref target actually exists; a stale origin/HEAD can point to a deleted branch.
			if _, err := c.run(ctx, dir, "show-ref", "--verify", "--quiet", prefix+cand); err == nil {
				return cand, nil
			}
			if _, err := c.run(ctx, dir, "show-ref", "--verify", "--quiet", "refs/heads/"+cand); err == nil {
				return cand, nil
			}
		}
	}
	for _, cand := range []string{"main", "master", "trunk"} {
		if _, err := c.run(ctx, dir, "show-ref", "--verify", "--quiet", "refs/heads/"+cand); err == nil {
			return cand, nil
		}
		if _, err := c.run(ctx, dir, "show-ref", "--verify", "--quiet", prefix+cand); err == nil {
			return cand, nil
		}
	}
	if val, ok, _ := c.ConfigGet(ctx, dir, "", "init.defaultBranch"); ok && val != "" {
		return val, nil
	}
	return "", fmt.Errorf("could not determine default branch for %s", dir)
}

// StatusCounts summarizes working tree changes.
type StatusCounts struct {
	Staged    int
	Modified  int
	Untracked int
}

// Status parses `git status --porcelain=v1` into staged, modified, and untracked counts.
func (c *Client) Status(ctx context.Context, dir string) (StatusCounts, error) {
	res, err := c.run(ctx, dir, "status", "--porcelain=v1", "-uall")
	if err != nil {
		return StatusCounts{}, err
	}
	var counts StatusCounts
	for _, line := range strings.Split(res.Stdout, "\n") {
		if len(line) < 2 {
			continue
		}
		x, y := line[0], line[1]
		if x == '?' && y == '?' {
			counts.Untracked++
			continue
		}
		if x != ' ' && x != '?' {
			counts.Staged++
		}
		if y != ' ' && y != '?' {
			counts.Modified++
		}
	}
	return counts, nil
}

// AheadBehind returns (ahead, behind) commit counts of ref relative to baseRef.
func (c *Client) AheadBehind(ctx context.Context, dir, baseRef, ref string) (int, int, error) {
	res, err := c.run(ctx, dir, "rev-list", "--left-right", "--count", baseRef+"..."+ref)
	if err != nil {
		return 0, 0, err
	}
	fields := strings.Fields(res.Stdout)
	if len(fields) != 2 {
		return 0, 0, fmt.Errorf("unexpected rev-list output: %q", res.Stdout)
	}
	behind, err := strconv.Atoi(fields[0])
	if err != nil {
		return 0, 0, err
	}
	ahead, err := strconv.Atoi(fields[1])
	if err != nil {
		return 0, 0, err
	}
	return ahead, behind, nil
}

// BranchEntry represents one local branch from `git for-each-ref`.
type BranchEntry struct {
	Name       string
	CommitDate string // ISO-8601 date YYYY-MM-DD
	UnixTime   int64
	Upstream   string
}

// LocalBranches lists all local refs/heads branches with commit date and upstream.
func (c *Client) LocalBranches(ctx context.Context, dir string) ([]BranchEntry, error) {
	res, err := c.run(ctx, dir, "for-each-ref",
		"--format=%(refname:short)\t%(committerdate:short)\t%(committerdate:unix)\t%(upstream:short)",
		"refs/heads")
	if err != nil {
		return nil, err
	}
	var out []BranchEntry
	for _, line := range strings.Split(strings.TrimRight(res.Stdout, "\r\n"), "\n") {
		if line == "" {
			continue
		}
		parts := strings.Split(line, "\t")
		if len(parts) < 4 {
			continue
		}
		ts, _ := strconv.ParseInt(parts[2], 10, 64)
		out = append(out, BranchEntry{
			Name:       parts[0],
			CommitDate: parts[1],
			UnixTime:   ts,
			Upstream:   parts[3],
		})
	}
	return out, nil
}

// MergedBranches returns local branch names already merged into targetRef.
func (c *Client) MergedBranches(ctx context.Context, dir, targetRef string) (map[string]bool, error) {
	res, err := c.run(ctx, dir, "for-each-ref", "--format=%(refname:short)", "--merged="+targetRef, "refs/heads")
	if err != nil {
		return nil, err
	}
	merged := make(map[string]bool)
	for _, line := range strings.Split(strings.TrimSpace(res.Stdout), "\n") {
		if line != "" {
			merged[line] = true
		}
	}
	return merged, nil
}

// WorktreeBranches returns a map of branch name -> worktree path for all active worktrees.
func (c *Client) WorktreeBranches(ctx context.Context, dir string) (map[string]string, error) {
	res, err := c.run(ctx, dir, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	out := make(map[string]string)
	var curPath string
	for _, line := range strings.Split(res.Stdout, "\n") {
		switch {
		case strings.HasPrefix(line, "worktree "):
			curPath = strings.TrimPrefix(line, "worktree ")
		case strings.HasPrefix(line, "branch refs/heads/"):
			branch := strings.TrimPrefix(line, "branch refs/heads/")
			if curPath != "" {
				out[branch] = curPath
			}
		case line == "":
			curPath = ""
		}
	}
	return out, nil
}

func rejectLeadingDash(kind, val string) error {
	if val == "" || strings.HasPrefix(val, "-") {
		return fmt.Errorf("invalid git %s %q", kind, val)
	}
	return nil
}

// FetchPrune runs `git fetch --prune -- <remote>`.
func (c *Client) FetchPrune(ctx context.Context, dir, remote string) error {
	if remote == "" {
		remote = "origin"
	}
	if err := rejectLeadingDash("remote", remote); err != nil {
		return err
	}
	_, err := c.run(ctx, dir, "fetch", "--prune", "--", remote)
	return err
}

// Switch runs `git switch -- <branch>`.
func (c *Client) Switch(ctx context.Context, dir, branch string) error {
	if err := rejectLeadingDash("branch", branch); err != nil {
		return err
	}
	_, err := c.run(ctx, dir, "switch", "--", branch)
	return err
}

// MergeFFOnly fast-forwards current branch to targetRef.
func (c *Client) MergeFFOnly(ctx context.Context, dir, targetRef string) error {
	if err := rejectLeadingDash("ref", targetRef); err != nil {
		return err
	}
	_, err := c.run(ctx, dir, "merge", "--ff-only", targetRef)
	return err
}

// DeleteBranch safely deletes a merged local branch (`git branch -d -- <branch>`).
func (c *Client) DeleteBranch(ctx context.Context, dir, branch string) error {
	if err := rejectLeadingDash("branch", branch); err != nil {
		return err
	}
	_, err := c.run(ctx, dir, "branch", "-d", "--", branch)
	return err
}

// HasRemote reports whether remoteName exists in dir.
func (c *Client) HasRemote(ctx context.Context, dir, remoteName string) bool {
	if err := rejectLeadingDash("remote", remoteName); err != nil {
		return false
	}
	_, err := c.run(ctx, dir, "remote", "get-url", "--", remoteName)
	return err == nil
}

// StashCount returns the number of entries in refs/stash (0 if none).
func (c *Client) StashCount(ctx context.Context, dir string) int {
	res, err := c.run(ctx, dir, "rev-list", "--walk-reflogs", "--count", "refs/stash")
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(strings.TrimSpace(res.Stdout))
	return n
}
