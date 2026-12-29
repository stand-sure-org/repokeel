package hooks

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/stand-sure-org/repokeel/internal/execx"
	"github.com/stand-sure-org/repokeel/internal/gitexec"
	"github.com/stand-sure-org/repokeel/internal/specguard"
)

// RepoHookStatus summarizes local hook health for one repository.
type RepoHookStatus struct {
	Path                string   `json:"path"`
	HasPreCommitConfig  bool     `json:"has_pre_commit_config"`
	LocalPreCommitReady bool     `json:"local_pre_commit_ready"`
	Issues              []string `json:"issues,omitempty"`
}

// DoctorReport holds global and per-repo Git hook diagnostics.
type DoctorReport struct {
	CoreHooksPath     string   `json:"core_hooks_path"`
	ExpectedHooksPath string   `json:"expected_hooks_path"`
	CoreHooksMatch    bool     `json:"core_hooks_match"`
	MissingFiles      []string `json:"missing_files,omitempty"`
	ModifiedFiles     []string `json:"modified_files,omitempty"`
	NonExecutable     []string `json:"non_executable,omitempty"`
	SymlinkRefused    []string `json:"symlink_refused,omitempty"`
	// UnchainedHooks are global hooks that never run, because Entire's wrapper
	// doesn't call them (see UnchainedHooks).
	UnchainedHooks   []string         `json:"unchained_hooks,omitempty"`
	GitleaksVersion  string           `json:"gitleaks_version"`
	GitignoreMissing []string         `json:"gitignore_missing,omitempty"`
	Repos            []RepoHookStatus `json:"repos,omitempty"`
	// SkippedRepos are clones a folder scan left out because of SkipRepos.
	SkippedRepos []string `json:"skipped_repos,omitempty"`
	// SpecGuard holds the spec-guard self-test for each Claude Code settings
	// file that configures it. The CLI fills it in.
	SpecGuard []specguard.SettingsStatus `json:"spec_guard,omitempty"`
	Healthy   bool                       `json:"healthy"`
}

// DoctorOptions configures a `hooks doctor` run.
type DoctorOptions struct {
	HomeDir                string
	GlobalHooksDir         string
	GitignoreGlobal        string
	ExtraGitignorePatterns []string
	RepoPaths              []string
	// SkipRepos lists owner/repo origins (case-insensitive) that folder scans
	// leave out. A repo named directly in RepoPaths is still checked.
	SkipRepos []string
}

var expectedGitignorePatterns = []string{
	".DS_Store",
	".idea/",
}

var gitleaksVersionRE = regexp.MustCompile(`(\d+\.\d+\.\d+)`)

// RunDoctor inspects global Git hooks, gitleaks, ~/.gitignore_global, and optional repo directories.
func RunDoctor(ctx context.Context, runner execx.Runner, opts DoctorOptions) (DoctorReport, error) {
	if runner == nil {
		runner = execx.OSRunner{}
	}
	home := opts.HomeDir
	if home == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return DoctorReport{}, err
		}
		home = h
	}
	expectedDir := opts.GlobalHooksDir
	if expectedDir == "" {
		expectedDir = filepath.Join(home, ".config", "git", "hooks")
	}
	git := gitexec.New(runner)
	gitignorePath := opts.GitignoreGlobal
	if gitignorePath == "" {
		if configured, ok, _ := git.ConfigGet(ctx, "", "global", "core.excludesFile"); ok && configured != "" {
			gitignorePath = expandTilde(configured, home)
		} else if candidate := filepath.Join(home, ".config", "git", "ignore"); fileExists(candidate) {
			gitignorePath = candidate
		} else {
			gitignorePath = filepath.Join(home, ".gitignore_global")
		}
	}

	rep := DoctorReport{
		ExpectedHooksPath: expectedDir,
	}

	if val, ok, _ := git.ConfigGet(ctx, "", "global", "core.hooksPath"); ok {
		rep.CoreHooksPath = expandTilde(val, home)
		rep.CoreHooksMatch = filepath.Clean(rep.CoreHooksPath) == filepath.Clean(expectedDir)
	}

	diffs, err := DiffGlobal(expectedDir)
	if err != nil {
		return DoctorReport{}, err
	}
	for _, d := range diffs {
		switch d.Status {
		case "missing":
			rep.MissingFiles = append(rep.MissingFiles, d.RelPath)
		case "modified":
			rep.ModifiedFiles = append(rep.ModifiedFiles, d.RelPath)
		case "mode_mismatch":
			rep.NonExecutable = append(rep.NonExecutable, d.RelPath)
		case "symlink_refused":
			rep.SymlinkRefused = append(rep.SymlinkRefused, d.RelPath)
		}
	}

	if rep.UnchainedHooks, err = UnchainedHooks(expectedDir); err != nil {
		return DoctorReport{}, err
	}

	if res, err := runner.Run(ctx, execx.Spec{}, "gitleaks", "--version"); err == nil {
		if m := gitleaksVersionRE.FindStringSubmatch(res.Stdout + " " + res.Stderr); len(m) == 2 {
			rep.GitleaksVersion = m[1]
		} else {
			rep.GitleaksVersion = strings.TrimSpace(res.Stdout)
		}
	}

	patterns := append([]string(nil), expectedGitignorePatterns...)
	patterns = append(patterns, opts.ExtraGitignorePatterns...)
	rep.GitignoreMissing = checkGitignoreGlobal(gitignorePath, patterns)

	repoDirs, skipped := repoTargets(ctx, git, opts.RepoPaths, opts.SkipRepos)
	for _, repoDir := range repoDirs {
		rep.Repos = append(rep.Repos, inspectRepoHooks(ctx, git, repoDir, expectedDir, home))
	}
	sort.Strings(skipped)
	rep.SkippedRepos = skipped
	sort.Slice(rep.Repos, func(i, j int) bool { return rep.Repos[i].Path < rep.Repos[j].Path })

	repoIssues := false
	for _, r := range rep.Repos {
		if len(r.Issues) > 0 {
			repoIssues = true
			break
		}
	}

	rep.Healthy = rep.CoreHooksMatch &&
		len(rep.MissingFiles) == 0 &&
		len(rep.ModifiedFiles) == 0 &&
		len(rep.NonExecutable) == 0 &&
		len(rep.SymlinkRefused) == 0 &&
		len(rep.UnchainedHooks) == 0 &&
		rep.GitleaksVersion != "" &&
		len(rep.GitignoreMissing) == 0 &&
		!repoIssues

	return rep, nil
}

func expandTilde(p, home string) string {
	if p == "~" {
		return home
	}
	if strings.HasPrefix(p, "~/") {
		return filepath.Join(home, p[2:])
	}
	return p
}

func fileExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && !fi.IsDir()
}

func pathExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func checkGitignoreGlobal(path string, patterns []string) []string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return append([]string(nil), patterns...)
	}
	lines := make(map[string]bool)
	for _, l := range strings.Split(string(raw), "\n") {
		lines[strings.TrimSpace(l)] = true
	}
	var missing []string
	for _, want := range patterns {
		if want == "" {
			continue
		}
		if !lines[want] {
			missing = append(missing, want)
		}
	}
	return missing
}

func discoverRepos(root string) []string {
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return nil
	}
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	if _, err := os.Stat(filepath.Join(root, ".git")); err == nil {
		return []string{filepath.Clean(root)}
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var repos []string
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		sub := filepath.Join(root, e.Name())
		if _, err := os.Stat(filepath.Join(sub, ".git")); err == nil {
			repos = append(repos, filepath.Clean(sub))
		}
	}
	return repos
}

// gitRunHooks are the hook names whose repo-local copies are checked for
// agent-ledger code. Only exact names run; renamed copies (.bak, .disabled-*)
// are ignored.
var gitRunHooks = []string{"pre-commit", "prepare-commit-msg", "commit-msg", "post-commit", "post-rewrite", "pre-push"}

// ledgerMarkers identify agent-ledger code. The global hooks own the ledger
// (pre-commit.d/90-ledger-add, post-commit.d/10-ledger-finalize,
// post-rewrite.d/10-ledger-rewrite), and they defer to a repo-local copy, so
// an old copy here keeps old behaviour (for example, a lost session id).
var ledgerMarkers = []string{"claude-ledger", "ledger-finalize", "ledger-add", "ledger-rewrite", "agent commit ledger"}

func inspectRepoHooks(ctx context.Context, git *gitexec.Client, repoDir, globalHooksDir, home string) RepoHookStatus {
	st := RepoHookStatus{Path: repoDir}
	if _, err := os.Stat(filepath.Join(repoDir, ".pre-commit-config.yaml")); err == nil {
		st.HasPreCommitConfig = true
	}
	commonDir, err := git.GitCommonDir(ctx, repoDir)
	if err != nil {
		st.Issues = append(st.Issues, "git rev-parse --git-common-dir failed: "+err.Error())
		return st
	}
	localPreCommit := filepath.Join(commonDir, "hooks", "pre-commit")
	if info, err := os.Stat(localPreCommit); err == nil && info.Mode()&0o111 != 0 {
		st.LocalPreCommitReady = true
	}
	if st.HasPreCommitConfig && !st.LocalPreCommitReady {
		st.Issues = append(st.Issues, ".pre-commit-config.yaml present but .git/hooks/pre-commit not installed (run: repokeel hooks install-repo)")
	}
	if st.HasPreCommitConfig {
		ids, err := UnstagedGitleaksHooks(filepath.Join(repoDir, ".pre-commit-config.yaml"))
		if err != nil {
			st.Issues = append(st.Issues, ".pre-commit-config.yaml unreadable: "+err.Error())
		}
		for _, id := range ids {
			st.Issues = append(st.Issues, "hook "+id+" in .pre-commit-config.yaml doesn't scan the changes being committed (use: gitleaks git --staged --redact, or remove it, since the global hook already does that)")
		}
	}
	if val, ok, _ := git.ConfigGet(ctx, repoDir, "local", "core.hooksPath"); ok && val != "" {
		if filepath.Clean(expandTilde(val, home)) != filepath.Clean(globalHooksDir) {
			st.Issues = append(st.Issues, "local core.hooksPath="+val+" overrides the global hooks, so they never run here; unless the project manages its own hooks (husky and the like), run: git config --local --unset core.hooksPath")
		}
	}
	originURL, _, _ := git.ConfigGet(ctx, repoDir, "local", "remote.origin.url")
	if es := CheckEntireSigning(repoDir, originURL); es.Err != "" {
		st.Issues = append(st.Issues, "Entire settings unreadable: "+es.Err)
	} else if es.NeedsFix {
		st.Issues = append(st.Issues, "Entire signs checkpoint commits here (sign_checkpoint_commits is not false), so imports hang on gitsign under launchd; only the checkpoint repo may sign (run: repokeel hooks fix-entire --apply "+repoDir+")")
	}
	for _, name := range gitRunHooks {
		hook := filepath.Join(commonDir, "hooks", name)
		data, err := os.ReadFile(hook)
		if err != nil {
			continue
		}
		lower := strings.ToLower(string(data))
		for _, marker := range ledgerMarkers {
			if strings.Contains(lower, marker) {
				st.Issues = append(st.Issues, "local hook "+name+" has its own agent-ledger code; the global ledger hooks defer to it (remove that block, or rename the file if it only does that)")
				break
			}
		}
	}
	return st
}
