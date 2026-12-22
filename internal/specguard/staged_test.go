package specguard_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stand-sure-org/repokeel/internal/specguard"
)

// gitRepo makes a throwaway repository and isolates git from the user's
// configuration. CheckStaged inherits the environment, as a hook does.
func gitRepo(t *testing.T) (dir string, git func(args ...string) string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	// A hook exports these; if the tests ever run inside one, they must not
	// write into the real commit's index.
	for _, k := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_PREFIX"} {
		t.Setenv(k, "")
		if err := os.Unsetenv(k); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_AUTHOR_NAME", "t")
	t.Setenv("GIT_AUTHOR_EMAIL", "t@example.invalid")
	t.Setenv("GIT_COMMITTER_NAME", "t")
	t.Setenv("GIT_COMMITTER_EMAIL", "t@example.invalid")
	dir = t.TempDir()
	git = func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %s: %v: %s", strings.Join(args, " "), err, out)
		}
		return string(out)
	}
	git("init", "-q", "-b", "main")
	return dir, git
}

func checkStaged(t *testing.T, dir string) specguard.StagedReport {
	t.Helper()
	rep, err := specguard.CheckStaged(context.Background(), dir)
	if err != nil {
		t.Fatalf("CheckStaged: %v", err)
	}
	return rep
}

func mentions(items []string, want string) bool {
	for _, s := range items {
		if strings.Contains(s, want) {
			return true
		}
	}
	return false
}

var reworded = strings.Replace(constitution, "Widgets never leave the machine.", "Widgets rarely leave the machine.", 1)

func TestCheckStagedFlagsRewordedConstitution(t *testing.T) {
	dir, git := gitRepo(t)
	writeFile(t, dir, constitutionPath, constitution)
	writeFile(t, dir, "README.md", "hi\n")
	git("add", "-A")
	git("commit", "-q", "-m", "init")

	writeFile(t, dir, constitutionPath, reworded)
	writeFile(t, dir, "README.md", "hello\n")
	git("add", "-A")

	rep := checkStaged(t, dir)
	if !mentions(rep.Findings, constitutionPath) {
		t.Fatalf("want a finding naming %s, got %+v", constitutionPath, rep)
	}
	if mentions(rep.Findings, "README.md") || mentions(rep.Notes, "README.md") {
		t.Fatalf("README.md is not a spec document: %+v", rep)
	}
}

func TestCheckStagedComparesHeadWithIndexNotWorkingTree(t *testing.T) {
	dir, git := gitRepo(t)
	writeFile(t, dir, constitutionPath, constitution)
	git("add", "-A")
	git("commit", "-q", "-m", "init")

	// Reworded only in the working tree: nothing staged, nothing to report.
	writeFile(t, dir, constitutionPath, reworded)
	if rep := checkStaged(t, dir); len(rep.Findings) != 0 {
		t.Fatalf("unstaged change was reported: %+v", rep)
	}

	// Reworded in the index, restored in the working tree: still reported.
	git("add", constitutionPath)
	writeFile(t, dir, constitutionPath, constitution)
	if rep := checkStaged(t, dir); !mentions(rep.Findings, constitutionPath) {
		t.Fatalf("staged change was missed: %+v", rep)
	}
}

func TestCheckStagedDeletionAndRename(t *testing.T) {
	dir, git := gitRepo(t)
	writeFile(t, dir, constitutionPath, constitution)
	writeFile(t, dir, planPath, plan)
	git("add", "-A")
	git("commit", "-q", "-m", "init")

	// Moving a plan unchanged to another feature is not a change to it.
	moved := ".specify/features/gadgets/PLAN.md"
	if err := os.MkdirAll(filepath.Join(dir, filepath.Dir(moved)), 0o755); err != nil {
		t.Fatal(err)
	}
	git("mv", planPath, moved)
	if rep := checkStaged(t, dir); len(rep.Findings) != 0 {
		t.Fatalf("unchanged rename was reported: %+v", rep)
	}

	// Marking work done while moving it is still caught.
	writeFile(t, dir, moved, strings.Replace(plan, "- [ ] Store widgets", "- [x] Store widgets", 1))
	git("add", "-A")
	if rep := checkStaged(t, dir); !mentions(rep.Findings, moved) {
		t.Fatalf("unproven completion in a rename was missed: %+v", rep)
	}
	git("reset", "-q", "--hard")

	// Deleting the constitution removes every rule in it.
	git("rm", "-q", constitutionPath)
	if rep := checkStaged(t, dir); !mentions(rep.Findings, constitutionPath) {
		t.Fatalf("deleted constitution was missed: %+v", rep)
	}
}

func TestCheckStagedMoveIntoGuardedFolderIsAnAddition(t *testing.T) {
	dir, git := gitRepo(t)
	writeFile(t, dir, "notes.md", constitution)
	git("add", "-A")
	git("commit", "-q", "-m", "init")
	if err := os.MkdirAll(filepath.Join(dir, ".specify", "memory"), 0o755); err != nil {
		t.Fatal(err)
	}
	git("mv", "notes.md", constitutionPath)
	writeFile(t, dir, constitutionPath, reworded)
	git("add", "-A")
	if rep := checkStaged(t, dir); len(rep.Findings) != 0 {
		t.Fatalf("a new constitution has no earlier text to change: %+v", rep)
	}
}

func TestCheckStagedFirstCommit(t *testing.T) {
	dir, git := gitRepo(t)
	writeFile(t, dir, planPath, strings.Replace(plan, "- [ ] Store widgets", "- [x] Store widgets", 1))
	git("add", "-A")
	rep := checkStaged(t, dir)
	if !mentions(rep.Findings, planPath) {
		t.Fatalf("unproven completion in the first commit was missed: %+v", rep)
	}
}

func TestCheckStagedSkipsMergeCommits(t *testing.T) {
	dir, git := gitRepo(t)
	writeFile(t, dir, constitutionPath, constitution)
	git("add", "-A")
	git("commit", "-q", "-m", "init")
	writeFile(t, dir, constitutionPath, reworded)
	git("add", "-A")
	head := strings.TrimSpace(git("rev-parse", "HEAD"))
	gitDir := strings.TrimSpace(git("rev-parse", "--absolute-git-dir"))
	if err := os.WriteFile(filepath.Join(gitDir, "MERGE_HEAD"), []byte(head+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	rep := checkStaged(t, dir)
	if rep.Skipped == "" || len(rep.Findings) != 0 {
		t.Fatalf("a merge commit should be skipped: %+v", rep)
	}
}

func TestCheckStagedCannotEvaluateLargeDocument(t *testing.T) {
	dir, git := gitRepo(t)
	writeFile(t, dir, specPath, strings.Repeat("x", 2<<20))
	git("add", "-A")
	rep := checkStaged(t, dir)
	if !mentions(rep.Findings, "can't evaluate") {
		t.Fatalf("an oversized document should be reported as unchecked: %+v", rep)
	}
}

func TestCheckStagedOutsideARepository(t *testing.T) {
	t.Setenv("GIT_CEILING_DIRECTORIES", os.TempDir())
	if _, err := specguard.CheckStaged(context.Background(), t.TempDir()); err == nil {
		t.Fatal("want an error outside a git repository")
	}
}

func TestStagedCitationsReadTheIndex(t *testing.T) {
	dir, git := gitRepo(t)
	feat := filepath.Join(dir, "specs", "demo")
	if err := os.MkdirAll(feat, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name, s string) {
		if err := os.WriteFile(filepath.Join(feat, name), []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// The index defines only D1; the working tree also defines D2, unstaged.
	write("decision.md", "# Decisions\n\n| D1 | One process. |\n")
	git("add", ".")
	git("commit", "-q", "-m", "init")
	write("decision.md", "# Decisions\n\n| D1 | One process. |\n| D2 | Local data. |\n")
	write("DESIGN.md", "# Design\n\nPer D1 and D2.\n")
	git("add", "specs/demo/DESIGN.md")

	rep := checkStaged(t, dir)
	if !mentions(rep.Notes, "D2 (DECISION.md)") || len(rep.Findings) != 0 {
		t.Fatalf("D2 is not defined in the index, so it must warn: %+v", rep)
	}
}
