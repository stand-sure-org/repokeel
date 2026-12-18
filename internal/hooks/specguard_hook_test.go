package hooks_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const guardConstitution = "# Constitution\n\n## Rules\n\n1. **Local.** Widgets never leave the machine.\n2. **Counted.** Every widget is stored.\n"

// buildRepokeel compiles the CLI once per test that needs it.
func buildRepokeel(t *testing.T) string {
	t.Helper()
	if testing.Short() {
		t.Skip("builds the repokeel binary")
	}
	bin := filepath.Join(t.TempDir(), "repokeel")
	cmd := exec.Command("go", "build", "-o", bin, "../../cmd/repokeel")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v: %s", err, out)
	}
	return bin
}

// guardRepo makes a repository whose only pre-commit hook is 52-spec-guard,
// with one committed constitution.
func guardRepo(t *testing.T) (repo string, run func(env []string, args ...string) (string, error)) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	hook, err := os.ReadFile("templates/pre-commit.d/52-spec-guard")
	if err != nil {
		t.Fatal(err)
	}
	repo = t.TempDir()
	base := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + t.TempDir(),
		"GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid",
	}
	run = func(env []string, args ...string) (string, error) {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = append(append([]string(nil), base...), env...)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	must := func(args ...string) {
		t.Helper()
		if out, err := run(nil, args...); err != nil {
			t.Fatalf("git %s: %v: %s", strings.Join(args, " "), err, out)
		}
	}
	must("init", "-q", "-b", "feature")
	// With the user's global config switched off, git runs the repo's own
	// hooks folder.
	if err := os.WriteFile(filepath.Join(repo, ".git", "hooks", "pre-commit"), hook, 0o755); err != nil { // #nosec G306 -- a hook must be executable
		t.Fatal(err)
	}
	p := filepath.Join(repo, ".specify", "memory", "constitution.md")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(guardConstitution), 0o600); err != nil {
		t.Fatal(err)
	}
	must("add", "-A")
	must("commit", "-q", "-m", "init")
	// Reword a rule in the working tree only: commit -a and commit <path>
	// stage it into a temporary index.
	reworded := strings.Replace(guardConstitution, "never leave", "rarely leave", 1)
	if err := os.WriteFile(p, []byte(reworded), 0o600); err != nil {
		t.Fatal(err)
	}
	return repo, run
}

func TestSpecGuardHookWarnsButCommits(t *testing.T) {
	bin := buildRepokeel(t)
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	for _, args := range [][]string{
		{"commit", "-a", "-m", "reword"},
		{"commit", "-m", "reword", "--", ".specify/memory/constitution.md"},
	} {
		t.Run(strings.Join(args[:2], " "), func(t *testing.T) {
			_, run := guardRepo(t)
			if out, err := run(nil, "config", "hooks.specguard", "true"); err != nil {
				t.Fatalf("%v: %s", err, out)
			}
			if out, err := run(nil, "config", "hooks.specguardCommand", bin); err != nil {
				t.Fatalf("%v: %s", err, out)
			}
			out, err := run(nil, args...)
			if err != nil {
				t.Fatalf("the commit must go ahead: %v: %s", err, out)
			}
			if !strings.Contains(out, "need a human's review") || !strings.Contains(out, "constitution.md") {
				t.Fatalf("want a warning naming the constitution, got:\n%s", out)
			}
		})
	}
}

func TestSpecGuardHookQuietUnlessOptedIn(t *testing.T) {
	_, run := guardRepo(t)
	out, err := run(nil, "commit", "-a", "-m", "reword")
	if err != nil || strings.Contains(out, "spec-guard") {
		t.Fatalf("not opted in: want a silent commit, got err=%v:\n%s", err, out)
	}

	_, run = guardRepo(t)
	if out, err := run(nil, "config", "hooks.specguard", "true"); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	out, err = run([]string{"SKIP=lint, spec-guard"}, "commit", "-a", "-m", "reword")
	if err != nil || strings.Contains(out, "spec-guard") {
		t.Fatalf("SKIP=spec-guard: want a silent commit, got err=%v:\n%s", err, out)
	}
}

func TestSpecGuardHookExplainsAMissingOrOldProgram(t *testing.T) {
	oldBin := filepath.Join(t.TempDir(), "repokeel-old")
	script := "#!/bin/sh\necho 'Usage: repokeel spec-guard [flags]'\necho '      --self-test'\n"
	if err := os.WriteFile(oldBin, []byte(script), 0o755); err != nil { // #nosec G306 -- a stand-in program must be executable
		t.Fatal(err)
	}
	for name, tc := range map[string]struct{ bin, want string }{
		"missing": {filepath.Join(t.TempDir(), "nope"), "not found"},
		"old":     {oldBin, "too old"},
	} {
		t.Run(name, func(t *testing.T) {
			_, run := guardRepo(t)
			for _, kv := range [][2]string{{"hooks.specguard", "true"}, {"hooks.specguardCommand", tc.bin}} {
				if out, err := run(nil, "config", kv[0], kv[1]); err != nil {
					t.Fatalf("%v: %s", err, out)
				}
			}
			out, err := run(nil, "commit", "-a", "-m", "reword")
			if err != nil {
				t.Fatalf("the commit must go ahead: %v: %s", err, out)
			}
			if !strings.Contains(out, tc.want) {
				t.Fatalf("want %q in:\n%s", tc.want, out)
			}
		})
	}
}

// Agents commit from linked worktrees, where .git is a file and git points
// the hook at the worktree's own git dir.
func TestSpecGuardHookInALinkedWorktree(t *testing.T) {
	bin := buildRepokeel(t)
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	_, run := guardRepo(t)
	for _, kv := range [][2]string{{"hooks.specguard", "true"}, {"hooks.specguardCommand", bin}} {
		if out, err := run(nil, "config", kv[0], kv[1]); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	if out, err := run(nil, "stash", "-q"); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	wt := filepath.Join(t.TempDir(), "wt")
	if out, err := run(nil, "worktree", "add", "-q", "-b", "agent", wt); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	p := filepath.Join(wt, ".specify", "memory", "constitution.md")
	reworded := strings.Replace(guardConstitution, "never leave", "rarely leave", 1)
	if err := os.WriteFile(p, []byte(reworded), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := run(nil, "-C", wt, "commit", "-a", "-m", "reword")
	if err != nil {
		t.Fatalf("the commit must go ahead: %v: %s", err, out)
	}
	if !strings.Contains(out, "need a human's review") || !strings.Contains(out, "constitution.md") {
		t.Fatalf("want a warning naming the constitution, got:\n%s", out)
	}
}
