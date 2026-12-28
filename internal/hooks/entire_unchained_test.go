package hooks_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stand-sure-org/repokeel/internal/execx"
	"github.com/stand-sure-org/repokeel/internal/hooks"
)

// entireOwnHookText is what Entire searches a hook file for to decide the file
// is its own (entireHookMarker in its source).
const entireOwnHookText = "Entire CLI hooks"

// The wrappers Entire 0.14 writes. Without the chain is what it wrote when it
// took our dispatcher for its own hook; nothing in it runs <hook>.pre-entire.
const (
	unchainedPrePush = `#!/bin/sh
# Entire CLI hooks
# Pre-push hook: push session logs alongside user's push
# $1 is the remote name (e.g., "origin")
if command -v entire >/dev/null 2>&1; then if _entire_refs="$(mktemp "${TMPDIR:-/tmp}/entire-pre-push.XXXXXX" 2>/dev/null)"; then if cat > "$_entire_refs"; then ENTIRE_PRE_PUSH_STDIN_REFS=1 entire hooks git pre-push "$1" < "$_entire_refs" || { _entire_status=$?; rm -f "$_entire_refs"; exit "$_entire_status"; }; exec < "$_entire_refs"; rm -f "$_entire_refs"; else rm -f "$_entire_refs"; exit 1; fi; else ENTIRE_PRE_PUSH_STDIN_REFS=0 entire hooks git pre-push "$1" < /dev/null || exit $?; fi; fi
`
	prePushChain = `_entire_status=$?
if [ "$_entire_status" -ne 0 ]; then exit "$_entire_status"; fi
# Chain: run pre-existing hook
_entire_hook_dir="$(dirname "$0")"
if [ -z "${ENTIRE_CHAINING_PRE_PUSH:-}" ]; then
    ENTIRE_CHAINING_PRE_PUSH=1
    export ENTIRE_CHAINING_PRE_PUSH
    if [ -x "$_entire_hook_dir/pre-push.pre-entire" ]; then
        "$_entire_hook_dir/pre-push.pre-entire" "$@"
    fi
fi
`
)

// Entire doesn't chain to (or back up) a hook that contains its own marker, so
// a template that mentions it is silently cut off by `entire enable`.
func TestTemplatesDoNotContainEntiresOwnMarker(t *testing.T) {
	templates, err := hooks.CanonicalTemplates()
	if err != nil {
		t.Fatal(err)
	}
	for _, tmpl := range templates {
		if strings.Contains(string(tmpl.Content), entireOwnHookText) {
			t.Errorf("%s contains %q, so Entire would take it for its own hook and never run it", tmpl.RelPath, entireOwnHookText)
		}
	}
}

func wrapPrePush(t *testing.T, wrapper string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "hooks")
	installAll(t, dir)
	if err := os.Rename(filepath.Join(dir, "pre-push"), filepath.Join(dir, "pre-push.pre-entire")); err != nil {
		t.Fatal(err)
	}
	writeExec(t, filepath.Join(dir, "pre-push"), wrapper)
	return dir
}

func TestUnchainedHooks(t *testing.T) {
	mention := "# pre-push.pre-entire is not run here\n"
	probe := "[ -x \"$_entire_hook_dir/pre-push.pre-entire\" ] && echo found\n"
	for name, tt := range map[string]struct {
		wrapper string
		want    []string
	}{
		"chained":               {unchainedPrePush + prePushChain, nil},
		"unchained":             {unchainedPrePush, []string{"pre-push"}},
		"only a comment":        {unchainedPrePush + mention, []string{"pre-push"}},
		"tests it, never runs":  {unchainedPrePush + probe, []string{"pre-push"}},
		"not Entire's own hook": {"#!/bin/sh\nexit 0\n", nil}, // reported as drift instead
	} {
		t.Run(name, func(t *testing.T) {
			got, err := hooks.UnchainedHooks(wrapPrePush(t, tt.wrapper))
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, tt.want) {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestUnchainedHooksWithoutEntire(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "hooks")
	if got, err := hooks.UnchainedHooks(dir); err != nil || len(got) != 0 {
		t.Fatalf("missing directory: %v, %v", got, err)
	}
	installAll(t, dir)
	if got, err := hooks.UnchainedHooks(dir); err != nil || len(got) != 0 {
		t.Fatalf("no wrappers: %v, %v", got, err)
	}
}

func TestDoctorIsUnhealthyWhenEntireDoesNotChain(t *testing.T) {
	for name, tt := range map[string]struct {
		wrapper string
		healthy bool
	}{
		"chained":   {unchainedPrePush + prePushChain, true},
		"unchained": {unchainedPrePush, false},
	} {
		t.Run(name, func(t *testing.T) {
			dir := wrapPrePush(t, tt.wrapper)
			ignore := filepath.Join(t.TempDir(), "ignore")
			if err := os.WriteFile(ignore, []byte(".DS_Store\n.idea/\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			runner := &execx.FakeRunner{Handler: func(_ context.Context, call execx.Call) (execx.Result, error) {
				if call.Name == "gitleaks" {
					return execx.Result{Stdout: "8.30.1"}, nil
				}
				return execx.Result{Stdout: dir + "\n"}, nil // the global hooks directory
			}}
			rep, err := hooks.RunDoctor(context.Background(), runner, hooks.DoctorOptions{
				HomeDir: t.TempDir(), GlobalHooksDir: dir, GitignoreGlobal: ignore,
			})
			if err != nil {
				t.Fatal(err)
			}
			if rep.Healthy != tt.healthy {
				t.Fatalf("Healthy = %v, want %v: %+v", rep.Healthy, tt.healthy, rep)
			}
			if got := slices.Contains(rep.UnchainedHooks, "pre-push"); got == tt.healthy {
				t.Fatalf("UnchainedHooks = %v", rep.UnchainedHooks)
			}
		})
	}
}

// Runs the wrapper, the dispatcher and pre-push.d together on a simulated
// history rewrite of main. Nothing is pushed.
func TestDefaultBranchGuardRunsBehindEntiresWrapper(t *testing.T) {
	for _, bin := range []string{"bash", "python3"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skip(bin + " not available")
		}
	}
	dir := wrapPrePush(t, unchainedPrePush+prePushChain)
	stubs := t.TempDir()
	writeExec(t, filepath.Join(stubs, "entire"), "#!/bin/sh\ncat >/dev/null\n")

	repo := t.TempDir()
	git := func(stdin string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Stdin = strings.NewReader(stdin)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid")
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return strings.TrimSpace(string(out))
	}
	git("", "init", "-q")
	tree := git("", "mktree")
	theirs := git("", "commit-tree", "--no-gpg-sign", "-m", "theirs", tree)
	ours := git("", "commit-tree", "--no-gpg-sign", "-m", "ours", tree)
	// The guard looks here first for the default branch, so the test doesn't
	// depend on the machine's git config.
	git("", "update-ref", "refs/remotes/origin/main", theirs)
	git("", "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")

	cmd := exec.Command(filepath.Join(dir, "pre-push"), "origin", "https://example.invalid/r.git")
	cmd.Dir = repo
	cmd.Env = append(os.Environ(), "PATH="+stubs+string(os.PathListSeparator)+os.Getenv("PATH"))
	cmd.Stdin = strings.NewReader("refs/heads/main " + ours + " refs/heads/main " + theirs + "\n")
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "Refusing non-fast-forward") {
		t.Fatalf("the default-branch guard did not stop the push: %v\n%s", err, out)
	}
}
