package hooks_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const pendingSHA = "pending"

type ledgerEntry struct {
	CommitSHA string   `json:"commit_sha"`
	ParentSHA string   `json:"parent_sha"`
	Files     []string `json:"files"`
}

// ledgerRepo is a repository that runs the three real ledger hooks, with a
// stand-in for the claude-ledger CLI in a temporary HOME.
type ledgerRepo struct {
	t    *testing.T
	dir  string
	home string
	env  []string
}

func newLedgerRepo(t *testing.T) *ledgerRepo {
	t.Helper()
	for _, bin := range []string{"git", "bash", "python3"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skip(bin + " not available")
		}
	}
	home, hooksDir := t.TempDir(), t.TempDir()
	r := &ledgerRepo{t: t, dir: t.TempDir(), home: home}
	r.env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + home,
		"HOOKS=" + hooksDir,
		"PYTHONDONTWRITEBYTECODE=1",
		"GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid",
	}
	r.copyFile("testdata/claude-ledger", filepath.Join(home, ".claude", "scripts", "claude-ledger"))
	r.git("init", "-q", "-b", "feature")
	// The hooks defer to a repo-local hook that names them, so the local hooks
	// are shims that reach the templates under neutral names.
	for stage, tmpl := range map[string]string{
		"pre-commit":   "pre-commit.d/90-ledger-add",
		"post-commit":  "post-commit.d/10-ledger-finalize",
		"post-rewrite": "post-rewrite.d/10-ledger-rewrite",
	} {
		r.copyFile("templates/"+tmpl, filepath.Join(hooksDir, stage))
		shim := "#!/bin/sh\nset -e\n\"$HOOKS/" + stage + "\" \"$@\"\n"
		if stage == "pre-commit" {
			shim += "if [ -n \"${GENERATE:-}\" ]; then echo x >> \"$GENERATE\"; git add \"$GENERATE\"; fi\n"
			shim += "[ -z \"${ABORT:-}\" ]\n"
		}
		r.write(filepath.Join(r.dir, ".git", "hooks", stage), []byte(shim), 0o755)
	}
	return r
}

func (r *ledgerRepo) write(path string, data []byte, mode os.FileMode) {
	r.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(path, data, mode); err != nil {
		r.t.Fatal(err)
	}
}

func (r *ledgerRepo) copyFile(src, dst string) {
	r.t.Helper()
	data, err := os.ReadFile(src)
	if err != nil {
		r.t.Fatal(err)
	}
	r.write(dst, data, 0o755)
}

func (r *ledgerRepo) run(env []string, args ...string) (string, error) {
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = r.dir
	cmd.Env = append(append([]string(nil), r.env...), env...)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func (r *ledgerRepo) git(args ...string) string {
	r.t.Helper()
	out, err := r.run(nil, append([]string{"git"}, args...)...)
	if err != nil {
		r.t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return out
}

func (r *ledgerRepo) stage(file, content string) {
	r.t.Helper()
	r.write(filepath.Join(r.dir, file), []byte(content), 0o600)
	r.git("add", file)
}

// commit stages file and commits it as session s1. It returns the new SHA.
func (r *ledgerRepo) commit(file, content string, args ...string) string {
	r.t.Helper()
	r.stage(file, content)
	if out, err := r.run([]string{"CLAUDE_CODE_SESSION_ID=s1"}, append([]string{"git", "commit", "-q", "-m", content}, args...)...); err != nil {
		r.t.Fatalf("commit: %v: %s", err, out)
	}
	return r.git("rev-parse", "HEAD")
}

// abort attempts a commit that a later pre-commit check refuses.
func (r *ledgerRepo) abort(file, content string) {
	r.t.Helper()
	r.stage(file, content)
	if out, err := r.run([]string{"CLAUDE_CODE_SESSION_ID=s1", "ABORT=1"}, "git", "commit", "-q", "-m", content); err == nil {
		r.t.Fatalf("commit should have been refused: %s", out)
	}
}

func (r *ledgerRepo) ledgerPath() string {
	return filepath.Join(r.dir, ".git", "agent-ledger", "chains.json")
}

func (r *ledgerRepo) entries() []ledgerEntry {
	r.t.Helper()
	data, err := os.ReadFile(r.ledgerPath())
	if err != nil {
		r.t.Fatal(err)
	}
	var l struct {
		Chains map[string]struct {
			Entries []ledgerEntry `json:"entries"`
		} `json:"chains"`
	}
	if err := json.Unmarshal(data, &l); err != nil {
		r.t.Fatal(err)
	}
	return l.Chains["s1"].Entries
}

// edit changes the s1 chain c in place with a Python statement; rehash makes
// the result a valid chain again.
func (r *ledgerRepo) edit(stmt string, rehash bool) {
	r.t.Helper()
	script := `import hashlib, json, sys
p, stmt, rehash = sys.argv[1:]
d = json.load(open(p)); c = d["chains"]["s1"]
exec(stmt)
prev = c["started_at"]
for e in c["entries"] if rehash == "yes" else []:
    s = prev + e["commit_sha"] + e["instruction_hash"] + ",".join(sorted(e["files"])) + e["timestamp"]
    prev = e["entry_hash"] = c["chain_hash"] = "sha256:" + hashlib.sha256(s.encode()).hexdigest()
json.dump(d, open(p, "w"))`
	mode := "no"
	if rehash {
		mode = "yes"
	}
	if out, err := r.run(nil, "python3", "-c", script, r.ledgerPath(), stmt, mode); err != nil {
		r.t.Fatalf("edit: %v: %s", err, out)
	}
}

func (r *ledgerRepo) cli(args ...string) (string, error) {
	return r.run(nil, append([]string{filepath.Join(r.home, ".claude", "scripts", "claude-ledger")}, args...)...)
}

// as runs git as session s1 and fails the test if it fails.
func (r *ledgerRepo) as(args ...string) string {
	r.t.Helper()
	if out, err := r.run([]string{"CLAUDE_CODE_SESSION_ID=s1"}, append([]string{"git"}, args...)...); err != nil {
		r.t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return r.git("rev-parse", "HEAD")
}

func (r *ledgerRepo) valid() bool {
	_, err := r.cli("verify", "--session", "s1")
	return err == nil
}

func (r *ledgerRepo) want(valid bool, shas ...string) {
	r.t.Helper()
	var got []string
	for _, e := range r.entries() {
		got = append(got, e.CommitSHA)
	}
	if !slices.Equal(got, shas) {
		r.t.Errorf("entry SHAs = %v, want %v", got, shas)
	}
	if r.valid() != valid {
		r.t.Errorf("chain valid = %v, want %v", !valid, valid)
	}
}

func TestLedgerHooksRecordOrdinaryCommits(t *testing.T) {
	t.Parallel()
	r := newLedgerRepo(t)
	first := r.commit("a.txt", "one") // no parent
	second := r.commit("a.txt", "two")
	third := r.commit("dir/b c.txt", "three")
	r.want(true, first, second, third)
}

// An entry left pending by an earlier commit must not swallow a later commit
// that changes the same files.
func TestLedgerHooksIgnoreStalePendingEntry(t *testing.T) {
	t.Parallel()
	for name, stale := range map[string]string{
		"oldest entry": `c["entries"][0]["commit_sha"] = "pending"`,
		"newest entry": `c["entries"][1]["commit_sha"] = "pending"`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newLedgerRepo(t)
			shas := []string{r.commit("a.txt", "one"), r.commit("a.txt", "two")}
			r.edit(stale, true)
			if name == "oldest entry" {
				shas[0] = pendingSHA
			} else {
				shas[1] = pendingSHA
			}
			r.want(true, append(shas, r.commit("a.txt", "three"))...)
		})
	}
}

// A commit without its own entry (here: only a deletion) leaves others alone.
func TestLedgerFinalizeLeavesUnrelatedPendingEntry(t *testing.T) {
	t.Parallel()
	r := newLedgerRepo(t)
	first := r.commit("a.txt", "one")
	r.abort("b.txt", "refused")
	r.git("rm", "-q", "--cached", "b.txt")
	r.git("rm", "-q", "a.txt")
	if out, err := r.run([]string{"CLAUDE_CODE_SESSION_ID=s1"}, "git", "commit", "-q", "-m", "delete"); err != nil {
		t.Fatalf("commit: %v: %s", err, out)
	}
	r.want(true, first, pendingSHA)
}

func TestLedgerHooksReuseEntryOfRefusedCommit(t *testing.T) {
	t.Parallel()
	r := newLedgerRepo(t)
	first := r.commit("a.txt", "one")
	r.abort("a.txt", "two")
	r.want(true, first, pendingSHA)
	r.want(true, first, r.commit("a.txt", "two"))
}

// The reused entry can sit in the middle of the chain; the entries after it
// must be rehashed.
func TestLedgerFinalizeRehashesLaterEntries(t *testing.T) {
	t.Parallel()
	r := newLedgerRepo(t)
	first := r.commit("a.txt", "one")
	r.abort("a.txt", "two")
	r.git("reset", "-q")
	r.abort("b.txt", "other")
	r.git("reset", "-q")
	r.want(true, first, r.commit("a.txt", "two"), pendingSHA)
}

func TestLedgerHooksFinalizeAmend(t *testing.T) {
	t.Parallel()
	r := newLedgerRepo(t)
	first := r.commit("a.txt", "one")
	r.commit("a.txt", "two")
	amended := r.commit("b.txt", "two, more", "--amend")
	// Both the original entry and the one for the amendment name the new commit.
	r.want(true, first, amended, amended)
}

// The repo's own pre-commit hook runs after ledger-add and may stage more.
func TestLedgerFinalizeAllowsFilesAddedByLaterHook(t *testing.T) {
	t.Parallel()
	r := newLedgerRepo(t)
	r.env = append(r.env, "GENERATE=generated.txt")
	r.want(true, r.commit("a.txt", "one"))
}

func TestLedgerFinalizeNeverChangesSealedChain(t *testing.T) {
	t.Parallel()
	r := newLedgerRepo(t)
	first := r.commit("a.txt", "one")
	r.abort("a.txt", "two")
	r.edit(`c["sealed"] = True`, false)
	r.commit("a.txt", "two")
	r.want(true, first, pendingSHA)
}

// Rehashing a chain that already fails verification would hide the failure.
func TestLedgerHooksKeepBrokenChainBroken(t *testing.T) {
	t.Parallel()
	const tamper = `c["entries"][1]["files"] = ["forged.txt"]`
	t.Run("finalize", func(t *testing.T) {
		r := newLedgerRepo(t)
		first := r.commit("a.txt", "one")
		r.abort("a.txt", "two")
		r.git("reset", "-q")
		r.abort("b.txt", "other")
		r.git("reset", "-q")
		r.edit(`c["entries"][2]["files"] = ["forged.txt"]`, false)
		r.want(false, first, r.commit("a.txt", "two"), pendingSHA)
	})
	t.Run("rewrite", func(t *testing.T) {
		r := newLedgerRepo(t)
		first := r.commit("a.txt", "one")
		second := r.commit("a.txt", "two")
		r.edit(tamper, false)
		if out, err := r.run(nil, "sh", "-c", "echo "+first+" "+strings.Repeat("1", 40)+" | \"$HOOKS/post-rewrite\" rebase"); err != nil {
			t.Fatalf("rewrite: %v: %s", err, out)
		}
		r.want(false, strings.Repeat("1", 40), second)
	})
}

func TestLedgerRewriteRehashesLaterEntries(t *testing.T) {
	t.Parallel()
	r := newLedgerRepo(t)
	first := r.commit("a.txt", "one")
	second := r.commit("a.txt", "two")
	if out, err := r.run(nil, "sh", "-c", "echo "+first+" "+strings.Repeat("1", 40)+" | \"$HOOKS/post-rewrite\" rebase"); err != nil {
		t.Fatalf("rewrite: %v: %s", err, out)
	}
	r.want(true, strings.Repeat("1", 40), second)
}

// Any change to a chain that fails verification must leave it failing.
func TestLedgerHooksNeverRepairTampering(t *testing.T) {
	t.Parallel()
	forge := func(entry string) string { return `c["entries"][` + entry + `]["files"] = ["forged.txt"]` }
	t.Run("amend of the tampered entry", func(t *testing.T) {
		t.Parallel()
		r := newLedgerRepo(t)
		first := r.commit("a.txt", "one")
		r.commit("b.txt", "two")
		r.edit(forge("1"), false)
		r.want(false, first, r.as("commit", "-q", "--amend", "-m", "reword"))
	})
	t.Run("rebase of every entry", func(t *testing.T) {
		t.Parallel()
		r := newLedgerRepo(t)
		r.commit("base.txt", "base")
		r.git("branch", "trunk")
		r.commit("a.txt", "one")
		r.commit("b.txt", "two")
		r.git("checkout", "-q", "trunk")
		r.git("commit", "-q", "--allow-empty", "-m", "advance")
		r.git("checkout", "-q", "feature")
		r.edit(forge("1"), false)
		r.as("rebase", "-q", "trunk")
		r.want(false, r.entries()[0].CommitSHA, r.git("rev-parse", "HEAD~1"), r.git("rev-parse", "HEAD"))
	})
	for name, stmt := range map[string]string{
		"pending entry": `c["entries"][1]["timestamp"] = "2020-01-01T00:00:00+00:00"`,
		"chain hash":    `c["chain_hash"] = "sha256:0"`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newLedgerRepo(t)
			first := r.commit("a.txt", "one")
			r.abort("b.txt", "two")
			r.edit(stmt, false)
			r.want(false, first, r.commit("b.txt", "two"))
		})
	}
	t.Run("chain hash before a rewrite", func(t *testing.T) {
		t.Parallel()
		r := newLedgerRepo(t)
		r.commit("a.txt", "one")
		r.edit(`c["chain_hash"] = "sha256:0"`, false)
		r.want(false, r.as("commit", "-q", "--amend", "-m", "reword"))
	})
}

// These commits get no entry of their own, so none may be finalized for them.
func TestLedgerFinalizeLeavesRefusedCommitPending(t *testing.T) {
	t.Parallel()
	for name, amend := range map[string]func(r *ledgerRepo){
		"message-only amend": func(*ledgerRepo) {},
		"deletion amend":     func(r *ledgerRepo) { r.git("rm", "-q", "b.txt") },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newLedgerRepo(t)
			first := r.commit("init.txt", "init")
			r.abort("a.txt", "one")
			r.stage("a.txt", "one")
			r.commit("b.txt", "both")
			amend(r)
			amended := r.as("commit", "-q", "--amend", "-m", "reword")
			r.want(true, first, pendingSHA, amended)
		})
	}
	t.Run("cherry-pick", func(t *testing.T) {
		t.Parallel()
		r := newLedgerRepo(t)
		first := r.commit("init.txt", "init")
		r.git("checkout", "-q", "-b", "other")
		r.stage("a.txt", "picked")
		r.git("commit", "-q", "--no-verify", "-m", "source")
		r.git("checkout", "-q", "feature")
		r.abort("a.txt", "refused")
		r.git("reset", "-q", "--hard")
		r.as("cherry-pick", "other")
		r.want(true, first, pendingSHA)
	})
	t.Run("unverified commit of another file", func(t *testing.T) {
		t.Parallel()
		r := newLedgerRepo(t)
		first := r.commit("init.txt", "init")
		r.abort("a.txt", "refused")
		r.git("reset", "-q")
		r.stage("b.txt", "other")
		r.as("commit", "-q", "--no-verify", "-m", "other")
		r.want(true, first, pendingSHA)
	})
}

func TestLedgerFinalizeAmendWithoutReflog(t *testing.T) {
	t.Parallel()
	r := newLedgerRepo(t)
	r.git("config", "core.logAllRefUpdates", "false")
	first := r.commit("a.txt", "one")
	r.commit("b.txt", "two")
	amended := r.commit("c.txt", "two, more", "--amend")
	r.want(true, first, amended, amended)
}

// The later hook edits the staged file so that git sees a rename, not an add.
func TestLedgerFinalizeAllowsRenameMadeByLaterHook(t *testing.T) {
	t.Parallel()
	r := newLedgerRepo(t)
	lines := strings.Repeat("x\n", 9)
	first := r.commit("old.txt", lines)
	r.git("rm", "-q", "old.txt")
	r.env = append(r.env, "GENERATE=new.txt")
	r.want(true, first, r.commit("new.txt", strings.Repeat("x\n", 4)))
}

func TestLedgerHooksRecordPartialCommits(t *testing.T) {
	t.Parallel()
	r := newLedgerRepo(t)
	first := r.commit("a.txt", "one")
	r.stage("other.txt", "stays staged")
	r.write(filepath.Join(r.dir, "a.txt"), []byte("two"), 0o600)
	second := r.as("commit", "-q", "-m", "path", "--", "a.txt")
	third := r.as("commit", "-q", "-a", "-m", "all")
	r.want(true, first, second, third)
}

// agy-commit.sh adds the entry itself before it commits, and lists deleted
// files too.
func TestLedgerHooksReuseEntryMadeBeforeCommit(t *testing.T) {
	t.Parallel()
	for name, modify := range map[string]bool{"modified and deleted": true, "only deleted": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newLedgerRepo(t)
			first := r.commit("a.txt", "one")
			second := r.commit("b.txt", "two")
			r.git("rm", "-q", "b.txt")
			files := "b.txt"
			if modify {
				r.stage("a.txt", "three")
				files = "a.txt,b.txt"
			}
			if out, err := r.cli("add", "--session", "s1", "--parent", second, "--instruction", "x", "--instruction-hash", "x", "--files", files); err != nil {
				t.Fatalf("add: %v: %s", err, out)
			}
			r.want(true, first, second, r.as("commit", "-q", "-m", "three"))
		})
	}
}

// The same content is not enough: a cherry-pick or revert can produce exactly
// what a refused commit had staged.
func TestLedgerFinalizeIgnoresSameTreeFromOtherCommands(t *testing.T) {
	t.Parallel()
	t.Run("cherry-pick", func(t *testing.T) {
		t.Parallel()
		r := newLedgerRepo(t)
		first := r.commit("init.txt", "init")
		r.git("checkout", "-q", "-b", "other")
		r.stage("a.txt", "same")
		r.git("commit", "-q", "--no-verify", "-m", "source")
		r.git("checkout", "-q", "feature")
		r.abort("a.txt", "same")
		r.git("reset", "-q", "--hard")
		r.as("cherry-pick", "other")
		r.want(true, first, pendingSHA)
	})
	t.Run("revert", func(t *testing.T) {
		t.Parallel()
		r := newLedgerRepo(t)
		first := r.commit("a.txt", "v1")
		second := r.commit("a.txt", "v2")
		r.abort("a.txt", "v1")
		r.git("reset", "-q", "--hard")
		r.as("revert", "--no-edit", "HEAD")
		r.want(true, first, second, pendingSHA)
	})
	t.Run("other branch", func(t *testing.T) {
		t.Parallel()
		r := newLedgerRepo(t)
		r.commit("a.txt", "0")
		r.git("checkout", "-q", "-b", "other")
		r.stage("b.txt", "2")
		r.git("commit", "-q", "--no-verify", "-m", "other")
		r.git("checkout", "-q", "feature")
		r.commit("a.txt", "1")
		r.abort("b.txt", "2")
		r.git("reset", "-q", "--hard")
		r.git("checkout", "-q", "other")
		r.as("cherry-pick", "feature")
		if got := r.entries()[len(r.entries())-1].CommitSHA; got != pendingSHA {
			t.Errorf("refused entry = %s, want %s", got, pendingSHA)
		}
	})
}

func TestLedgerFinalizeAllowsLaterHookWithoutReflog(t *testing.T) {
	t.Parallel()
	r := newLedgerRepo(t)
	r.git("config", "core.logAllRefUpdates", "false")
	r.env = append(r.env, "GENERATE=generated.txt")
	r.want(true, r.commit("a.txt", "one"), r.commit("a.txt", "two"))
}

// Git runs pre-commit when a conflicted cherry-pick is continued.
func TestLedgerHooksRecordContinuedCherryPick(t *testing.T) {
	t.Parallel()
	r := newLedgerRepo(t)
	first := r.commit("a.txt", "base")
	r.git("checkout", "-q", "-b", "other")
	r.stage("a.txt", "theirs")
	r.git("commit", "-q", "--no-verify", "-m", "source")
	r.git("checkout", "-q", "feature")
	second := r.commit("a.txt", "ours")
	if out, err := r.run(nil, "git", "cherry-pick", "other"); err == nil {
		t.Fatalf("expected a conflict: %s", out)
	}
	r.stage("a.txt", "resolved")
	r.want(true, first, second, r.as("-c", "core.editor=true", "cherry-pick", "--continue"))
}
