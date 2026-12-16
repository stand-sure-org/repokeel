package workflow_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stand-sure-org/repokeel/internal/execx"
	"github.com/stand-sure-org/repokeel/internal/workflow"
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

func TestCleanupDirtyAndBranches(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	remote := filepath.Join(tmp, "origin.git")
	repo := filepath.Join(tmp, "repo")

	runGit(t, tmp, "init", "--bare", "-b", "main", remote)
	runGit(t, tmp, "init", "-b", "main", repo)
	runGit(t, repo, "config", "user.email", "test@example.com")
	runGit(t, repo, "config", "user.name", "Test")
	runGit(t, repo, "config", "commit.gpgsign", "false")
	runGit(t, repo, "remote", "add", "origin", remote)

	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "add", "README.md")
	runGit(t, repo, "commit", "-m", "initial")
	runGit(t, repo, "push", "-u", "origin", "main")
	runGit(t, repo, "remote", "set-head", "origin", "main")

	// Create a merged feature branch
	runGit(t, repo, "switch", "-c", "feat/merged")

	// Dirty tracked file must refuse cleanup
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("dirty\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := workflow.Cleanup(ctx, nil, repo); err == nil || !strings.Contains(err.Error(), "uncommitted changes") {
		t.Fatalf("expected cleanup refusal on dirty tree, got: %v", err)
	}

	// Dirty scan detects the modified repo
	dirtyList, err := workflow.ScanDirty(ctx, nil, []string{tmp}, workflow.DirtyOptions{MaxDepth: 2})
	if err != nil || len(dirtyList) != 1 || !dirtyList[0].Dirty || dirtyList[0].ModifiedCount != 1 {
		t.Fatalf("unexpected dirty scan: %+v err=%v", dirtyList, err)
	}

	// Clean working tree -> cleanup switches to main and deletes feat/merged
	runGit(t, repo, "checkout", "--", "README.md")
	res, err := workflow.Cleanup(ctx, nil, repo)
	if err != nil {
		t.Fatalf("Cleanup failed: %v", err)
	}
	if res.DefaultBranch != "main" || len(res.DeletedBranches) != 1 || res.DeletedBranches[0] != "feat/merged" {
		t.Fatalf("unexpected cleanup result: %+v", res)
	}

	// InspectBranches reports main
	branches, err := workflow.InspectBranches(ctx, nil, repo, time.Now())
	if err != nil || len(branches) != 1 || !branches[0].Default {
		t.Fatalf("unexpected branches: %+v err=%v", branches, err)
	}
}

func TestPRWatchGreenHoldAndFailure(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	polls := 0

	fake := &execx.FakeRunner{
		Handler: func(_ context.Context, call execx.Call) (execx.Result, error) {
			if call.Args[0] == "pr" {
				polls++
				return execx.Result{Stdout: `{
					"number": 62,
					"url": "https://github.com/example-org/example-repo/pull/62",
					"state": "OPEN",
					"mergeable": "MERGEABLE",
					"reviewDecision": "",
					"headRefOid": "deadbeef1234",
					"reviews": []
				}`}, nil
			}
			// Check runs endpoint
			return execx.Result{Stdout: `{"check_runs": [
				{"name": "go-test", "status": "completed", "conclusion": "success"},
				{"name": "merge-checks / secrets", "status": "completed", "conclusion": "success"}
			]}`}, nil
		},
	}

	outcome, err := workflow.WatchPR(ctx, fake, workflow.PRWatchOptions{
		Ref:          "https://github.com/example-org/example-repo/pull/62",
		GreenHold:    15 * time.Second,
		DisableEvent: true,
		Now:          func() time.Time { return now },
		Sleep: func(_ context.Context, d time.Duration) error {
			now = now.Add(d)
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if outcome.State != workflow.PRStateGreen || outcome.PassedChecks != 2 || polls < 2 {
		t.Fatalf("expected GREEN after 15s hold (>=2 polls), got outcome=%+v polls=%d", outcome, polls)
	}
	if outcome.ExitCode != 0 {
		t.Fatalf("expected exit 0 for GREEN, got %d", outcome.ExitCode)
	}
}

func TestPRWatchOnMergeAndVerdictExtraction(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)

	base := t.TempDir()
	hookDir := filepath.Join(base, "repokeel", "on-merge.d")
	if err := os.MkdirAll(hookDir, 0o755); err != nil {
		t.Fatal(err)
	}
	hookPath := filepath.Join(hookDir, "reload-svc")
	if err := os.WriteFile(hookPath, []byte("#!/bin/sh\necho deployed\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	resolvedHookPath, err := filepath.EvalSymlinks(hookPath)
	if err != nil {
		t.Fatal(err)
	}
	allRoot := func(os.FileInfo) (uint32, bool) { return 0, true }

	stateSeq := []string{"OPEN", "MERGED"}
	idx := 0
	var hookCalled bool
	var hookArgs []string
	var hookEnv []string

	fake := &execx.FakeRunner{
		Handler: func(_ context.Context, call execx.Call) (execx.Result, error) {
			if call.Name == resolvedHookPath {
				hookCalled = true
				hookArgs = call.Args
				hookEnv = call.Env
				return execx.Result{Stdout: "deployed ok\n"}, nil
			}
			if call.Name == "gh" && call.Args[0] == "pr" {
				st := stateSeq[min(idx, len(stateSeq)-1)]
				idx++
				return execx.Result{Stdout: `{
					"number": 11,
					"url": "https://github.com/example-org/example-svc/pull/11",
					"state": "` + st + `",
					"mergeable": "MERGEABLE",
					"headRefOid": "abc1234567",
					"commits": [{"committedDate": "2026-12-15T11:55:00Z"}],
					"reviews": []
				}`}, nil
			}
			endpoint := call.Args[len(call.Args)-1]
			switch {
			case strings.Contains(endpoint, "check-runs"):
				return execx.Result{Stdout: `{"check_runs":[{"name":"ci","status":"completed","conclusion":"success"}]}`}, nil
			case strings.HasSuffix(endpoint, "/pulls/11/comments"):
				return execx.Result{Stdout: `[{"created_at":"2026-12-15T11:58:00Z"}]`}, nil
			case strings.HasSuffix(endpoint, "/issues/11/comments"):
				return execx.Result{Stdout: `[{"updated_at":"2026-12-15T11:59:00Z","author_association":"NONE","user":{"login":"claude[bot]","type":"Bot"},"performed_via_github_app":{"slug":"claude"},"body":"## Verdict\nLGTM — ready to merge.\n"}]`}, nil
			default:
				return execx.Result{Stdout: `[]`}, nil
			}
		},
	}

	outcome, err := workflow.WatchPR(ctx, fake, workflow.PRWatchOptions{
		Ref:            "11",
		Repo:           "example-org/example-svc",
		OnMerge:        "reload-svc",
		OnMergeDir:     hookDir,
		OnMergeOwnerOf: allRoot,
		DisableEvent:   true,
		Now:            func() time.Time { return now },
		Sleep: func(_ context.Context, d time.Duration) error {
			now = now.Add(d)
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if outcome.State != workflow.PRStateMerged || outcome.ExitCode != 3 {
		t.Fatalf("expected MERGED (exit 3), got %+v", outcome)
	}
	if !hookCalled || len(hookArgs) != 0 {
		t.Fatalf("expected --on-merge hook called with 0 args, called=%v args=%v", hookCalled, hookArgs)
	}
	if !strings.Contains(strings.Join(hookEnv, " "), "PR_WATCH_PR=11") {
		t.Fatalf("expected PR_WATCH_PR=11 in env, got %v", hookEnv)
	}
	if outcome.InlineReviewComments != 1 {
		t.Fatalf("expected 1 inline review comment, got %d", outcome.InlineReviewComments)
	}
	if len(outcome.Comments) != 1 || !outcome.Comments[0].Trusted || outcome.Comments[0].Verdict != "LGTM — ready to merge." {
		t.Fatalf("unexpected bot comment verdict: %+v", outcome.Comments)
	}
	if outcome.OnMergeLog != "" {
		_ = os.Remove(outcome.OnMergeLog)
	}

	// Already-merged PR on poll 1 MUST refuse running --on-merge unless RunIfAlreadyMerged is set
	hookCalled = false
	if _, err := workflow.WatchPR(ctx, fake, workflow.PRWatchOptions{
		Ref:            "11",
		Repo:           "example-org/example-svc",
		OnMerge:        "reload-svc",
		OnMergeDir:     hookDir,
		OnMergeOwnerOf: allRoot,
		DisableEvent:   true,
		Now:            func() time.Time { return now },
	}); err == nil || hookCalled {
		t.Fatalf("expected refusal when PR is already merged on poll 1, err=%v hookCalled=%v", err, hookCalled)
	}
}

func TestDirtyFollowsSymlinkRootAndDetectsStashes(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	realRoot := filepath.Join(tmp, "real-repos")
	repo := filepath.Join(realRoot, "stashed-repo")
	linkRoot := filepath.Join(tmp, "repos-link")

	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realRoot, linkRoot); err != nil {
		t.Fatal(err)
	}

	runGit(t, repo, "init", "-b", "main")
	runGit(t, repo, "config", "user.email", "test@example.com")
	runGit(t, repo, "config", "user.name", "Test")
	runGit(t, repo, "config", "commit.gpgsign", "false")

	if err := os.WriteFile(filepath.Join(repo, "f.txt"), []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "add", "f.txt")
	runGit(t, repo, "commit", "-m", "init")

	// Stash a modification so working tree is clean but refs/stash exists
	if err := os.WriteFile(filepath.Join(repo, "f.txt"), []byte("v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "stash", "push", "-m", "wip")

	results, err := workflow.ScanDirty(ctx, nil, []string{linkRoot}, workflow.DirtyOptions{MaxDepth: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 || !results[0].Dirty || results[0].StashCount != 1 {
		t.Fatalf("expected 1 dirty stashed repo via symlink root, got: %+v", results)
	}

	// Mark repo ignored via git config --local repokeel.ignore true
	runGit(t, repo, "config", "--local", "repokeel.ignore", "true")
	filtered, err := workflow.ScanDirty(ctx, nil, []string{linkRoot}, workflow.DirtyOptions{MaxDepth: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(filtered) != 0 {
		t.Fatalf("expected ignored repo to be excluded by default, got: %+v", filtered)
	}

	included, err := workflow.ScanDirty(ctx, nil, []string{linkRoot}, workflow.DirtyOptions{MaxDepth: 2, IncludeIgnored: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(included) != 1 || !included[0].Ignored {
		t.Fatalf("expected ignored repo with IncludeIgnored=true, got: %+v", included)
	}
}
