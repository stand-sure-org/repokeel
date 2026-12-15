package hooks

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/stand-sure-org/repokeel/internal/execx"
)

// InstallRepoResult summarizes a `hooks install-repo` run.
type InstallRepoResult struct {
	RepoPath  string   `json:"repo_path"`
	HookTypes []string `json:"hook_types"`
	Output    string   `json:"output"`
}

// InstallRepo installs per-repo pre-commit hooks into .git/hooks/ without mutating
// global or local .git/config by blanking core.hooksPath via GIT_CONFIG_COUNT in
// the child `pre-commit` process only.
func InstallRepo(ctx context.Context, runner execx.Runner, repoDir string, hookTypes []string) (InstallRepoResult, error) {
	if runner == nil {
		runner = execx.OSRunner{}
	}
	if repoDir == "" {
		wd, err := os.Getwd()
		if err != nil {
			return InstallRepoResult{}, err
		}
		repoDir = wd
	}
	if len(hookTypes) == 0 {
		hookTypes = []string{"pre-commit", "post-commit", "post-rewrite"}
	}

	if _, err := os.Stat(filepath.Join(repoDir, ".pre-commit-config.yaml")); err != nil {
		return InstallRepoResult{}, fmt.Errorf("no .pre-commit-config.yaml found in %s", repoDir)
	}

	args := []string{"install"}
	for _, ht := range hookTypes {
		args = append(args, "--hook-type", ht)
	}

	spec := execx.Spec{
		Dir: repoDir,
		Env: []string{
			"GIT_CONFIG_COUNT=1",
			"GIT_CONFIG_KEY_0=core.hooksPath",
			"GIT_CONFIG_VALUE_0=",
		},
	}

	res, err := runner.Run(ctx, spec, "pre-commit", args...)
	if err != nil {
		return InstallRepoResult{}, fmt.Errorf("pre-commit install in %s: %w (%s)", repoDir, err, strings.TrimSpace(res.Stderr))
	}

	return InstallRepoResult{
		RepoPath:  filepath.Clean(repoDir),
		HookTypes: hookTypes,
		Output:    strings.TrimSpace(res.Stdout),
	}, nil
}
