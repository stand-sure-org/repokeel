package hooks_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stand-sure-org/repokeel/internal/execx"
	"github.com/stand-sure-org/repokeel/internal/hooks"
)

// doctorRepo makes a fake repo with a .git dir and returns its path.
func doctorRepo(t *testing.T) string {
	t.Helper()
	repo := filepath.Join(t.TempDir(), "demo")
	if err := os.MkdirAll(filepath.Join(repo, ".git", "hooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	return repo
}

// doctorRunner answers git rev-parse and the repo's local core.hooksPath.
func doctorRunner(localHooksPath string) *execx.FakeRunner {
	return &execx.FakeRunner{
		Handler: func(_ context.Context, call execx.Call) (execx.Result, error) {
			args := strings.Join(call.Args, " ")
			switch {
			case call.Name == "git" && args == "rev-parse --git-common-dir":
				return execx.Result{Stdout: ".git\n"}, nil
			case call.Name == "git" && args == "config --local --get core.hooksPath":
				if localHooksPath == "" {
					return execx.Result{ExitCode: 1}, os.ErrNotExist
				}
				return execx.Result{Stdout: localHooksPath + "\n"}, nil
			}
			return execx.Result{}, nil
		},
	}
}

func runRepoDoctor(t *testing.T, runner execx.Runner, repo, hooksDir string) hooks.RepoHookStatus {
	t.Helper()
	rep, err := hooks.RunDoctor(context.Background(), runner, hooks.DoctorOptions{
		HomeDir:         t.TempDir(),
		GlobalHooksDir:  hooksDir,
		GitignoreGlobal: filepath.Join(t.TempDir(), "none"),
		RepoPaths:       []string{repo},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Repos) != 1 {
		t.Fatalf("expected one repo, got %+v", rep.Repos)
	}
	return rep.Repos[0]
}

func hasIssue(st hooks.RepoHookStatus, substr string) bool {
	for _, i := range st.Issues {
		if strings.Contains(i, substr) {
			return true
		}
	}
	return false
}

func TestDoctorFlagsLocalHooksPathOverride(t *testing.T) {
	repo := doctorRepo(t)
	st := runRepoDoctor(t, doctorRunner(".githooks"), repo, "/home/x/.config/git/hooks")
	if !hasIssue(st, "core.hooksPath") {
		t.Fatalf("expected a core.hooksPath issue, got %v", st.Issues)
	}
}

func TestDoctorAcceptsLocalHooksPathEqualToGlobal(t *testing.T) {
	repo := doctorRepo(t)
	global := "/home/x/.config/git/hooks"
	st := runRepoDoctor(t, doctorRunner(global+"/"), repo, global)
	if hasIssue(st, "core.hooksPath") {
		t.Fatalf("a local hooksPath equal to the global one is harmless, got %v", st.Issues)
	}
}

func TestDoctorFlagsRepoLocalLedgerHook(t *testing.T) {
	repo := doctorRepo(t)
	legacy := "#!/bin/sh\n# --- Agent Commit Ledger (finalize entry) ---\nbash \"$HOME/repos/codebase-indexer/ledger-finalize.sh\" || true\n"
	if err := os.WriteFile(filepath.Join(repo, ".git", "hooks", "post-commit"), []byte(legacy), 0o755); err != nil {
		t.Fatal(err)
	}
	// Disabled copies are never run by git, so they must not be flagged.
	if err := os.WriteFile(filepath.Join(repo, ".git", "hooks", "pre-commit.legacy-ledger.bak"), []byte(legacy), 0o755); err != nil {
		t.Fatal(err)
	}
	st := runRepoDoctor(t, doctorRunner(""), repo, "/home/x/.config/git/hooks")
	if !hasIssue(st, "post-commit") || !hasIssue(st, "ledger") {
		t.Fatalf("expected a ledger issue naming post-commit, got %v", st.Issues)
	}
	if hasIssue(st, "pre-commit.legacy-ledger.bak") {
		t.Fatalf("disabled hook copies must not be flagged, got %v", st.Issues)
	}
}

func TestDoctorIgnoresHooksWithoutLedgerCode(t *testing.T) {
	repo := doctorRepo(t)
	if err := os.WriteFile(filepath.Join(repo, ".git", "hooks", "post-commit"), []byte("#!/bin/sh\nentire hooks git post-commit\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	st := runRepoDoctor(t, doctorRunner(""), repo, "/home/x/.config/git/hooks")
	if len(st.Issues) != 0 {
		t.Fatalf("expected no issues, got %v", st.Issues)
	}
}

func TestDoctor_flags_entire_clone_that_signs_checkpoints(t *testing.T) {
	repo := doctorRepo(t)
	if err := os.MkdirAll(filepath.Join(repo, ".entire"), 0o755); err != nil {
		t.Fatal(err)
	}
	local := filepath.Join(repo, ".entire", "settings.local.json")
	if err := os.WriteFile(local, []byte(`{"enabled":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	st := runRepoDoctor(t, doctorRunner(""), repo, t.TempDir())
	if !hasIssue(st, "sign_checkpoint_commits") || !hasIssue(st, "repokeel hooks fix-entire") {
		t.Fatalf("expected a signing issue, got %v", st.Issues)
	}

	if err := os.WriteFile(local, []byte(`{"enabled":true,"sign_checkpoint_commits":false}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if st := runRepoDoctor(t, doctorRunner(""), repo, t.TempDir()); hasIssue(st, "sign_checkpoint_commits") {
		t.Fatalf("unexpected issue: %v", st.Issues)
	}
}
