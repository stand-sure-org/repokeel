package hooks

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/stand-sure-org/repokeel/internal/gitexec"
)

// repoTargets expands paths (repos, or directories of repos) into the repos to
// work on, each listed once, and the ones left out because their origin is in
// skipRepos (owner/repo, case-insensitive). Like audit.skip_repos, the skip
// list only applies to folder scans: a repo named directly is always included.
func repoTargets(ctx context.Context, git *gitexec.Client, paths, skipRepos []string) (include, skipped []string) {
	skip := make(map[string]bool, len(skipRepos))
	for _, name := range skipRepos {
		skip[strings.ToLower(strings.TrimSpace(name))] = true
	}
	seen := map[string]bool{}
	var scanned []string
	for _, target := range paths {
		repos := discoverRepos(target)
		if len(repos) == 1 && isRepoRoot(target) {
			if !seen[repos[0]] {
				seen[repos[0]] = true
				include = append(include, repos[0])
			}
			continue
		}
		scanned = append(scanned, repos...)
	}
	for _, repoDir := range scanned {
		if seen[repoDir] {
			continue
		}
		seen[repoDir] = true
		if len(skip) > 0 {
			originURL, _, _ := git.ConfigGet(ctx, repoDir, "local", "remote.origin.url")
			if name := originRepoName(originURL); name != "" && skip[name] {
				skipped = append(skipped, repoDir)
				continue
			}
		}
		include = append(include, repoDir)
	}
	return include, skipped
}

// isRepoRoot reports whether path is itself a repo (or worktree) root.
func isRepoRoot(path string) bool {
	return pathExists(filepath.Join(path, ".git"))
}
