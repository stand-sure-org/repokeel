package gitexec_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stand-sure-org/repokeel/internal/gitexec"
)

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=core.hooksPath", "GIT_CONFIG_VALUE_0=/dev/null")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, out)
	}
}

func TestGitClientWorktreeAndBranches(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	remote := filepath.Join(tmp, "origin.git")
	repo := filepath.Join(tmp, "repo")
	wt := filepath.Join(tmp, "wt")

	runGit(t, tmp, "init", "--bare", "-b", "main", remote)
	runGit(t, tmp, "init", "-b", "main", repo)
	runGit(t, repo, "config", "user.email", "test@example.com")
	runGit(t, repo, "config", "user.name", "Test")
	runGit(t, repo, "config", "commit.gpgsign", "false")
	runGit(t, repo, "remote", "add", "origin", remote)

	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("# demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "add", "README.md")
	runGit(t, repo, "commit", "-m", "initial")
	runGit(t, repo, "push", "-u", "origin", "main")
	runGit(t, repo, "remote", "set-head", "origin", "main")

	runGit(t, repo, "worktree", "add", "-b", "feat/wt", wt)

	g := gitexec.New(nil)

	def, err := g.DefaultBranch(ctx, wt, "origin")
	if err != nil || def != "main" {
		t.Fatalf("DefaultBranch = (%q, %v), want (main, nil)", def, err)
	}

	cur, detached, err := g.CurrentBranch(ctx, wt)
	if err != nil || detached || cur != "feat/wt" {
		t.Fatalf("CurrentBranch = (%q, %v, %v), want (feat/wt, false, nil)", cur, detached, err)
	}

	commonRepo, err := g.GitCommonDir(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	commonWT, err := g.GitCommonDir(ctx, wt)
	if err != nil {
		t.Fatal(err)
	}
	realRepo, _ := filepath.EvalSymlinks(commonRepo)
	realWT, _ := filepath.EvalSymlinks(commonWT)
	if realRepo != realWT {
		t.Fatalf("worktree common dir mismatch: %s vs %s", realRepo, realWT)
	}

	wtBranches, err := g.WorktreeBranches(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := wtBranches["main"]; !ok {
		t.Fatalf("expected main in worktree map: %v", wtBranches)
	}
	if _, ok := wtBranches["feat/wt"]; !ok {
		t.Fatalf("expected feat/wt in worktree map: %v", wtBranches)
	}

	if err := os.WriteFile(filepath.Join(wt, "untracked.txt"), []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := g.Status(ctx, wt)
	if err != nil {
		t.Fatal(err)
	}
	if st.Untracked != 1 || st.Staged != 0 || st.Modified != 0 {
		t.Fatalf("unexpected status: %+v", st)
	}

	// LocalBranches MUST NOT drop the last branch when it has no upstream (trailing tab)
	runGit(t, repo, "branch", "zzz-no-upstream")
	branches, err := g.LocalBranches(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	var sawZZZ bool
	for _, b := range branches {
		if b.Name == "zzz-no-upstream" {
			sawZZZ = true
		}
	}
	if !sawZZZ {
		t.Fatalf("LocalBranches dropped last branch with no upstream: %+v", branches)
	}

	// Stale origin/HEAD pointing to a deleted branch MUST fall back to existing main
	runGit(t, repo, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/deleted-old-default")
	def, err = g.DefaultBranch(ctx, repo, "origin")
	if err != nil || def != "main" {
		t.Fatalf("DefaultBranch with stale origin/HEAD = (%q, %v), want (main, nil)", def, err)
	}
}
