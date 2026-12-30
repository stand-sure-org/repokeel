package scripts_test

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// fixture is a clone of a local origin with one pull request ref, plus stubs for the
// commands that would reach GitHub or depend on the machine.
type fixture struct {
	clone, bin, log, tmp, sha string
}

var gitEnv = []string{
	"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
	"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
	"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com",
}

func write(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), gitEnv...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	base := t.TempDir()
	f := fixture{
		clone: filepath.Join(base, "clone"), bin: filepath.Join(base, "bin"),
		log: filepath.Join(base, "calls.log"), tmp: filepath.Join(base, "tmp"),
	}
	script, err := os.ReadFile("test-macos.sh")
	if err != nil {
		t.Fatal(err)
	}
	origin := filepath.Join(base, "origin")
	write(t, filepath.Join(origin, "scripts", "test-macos.sh"), string(script), 0o755)
	git(t, origin, "init", "-q", "-b", "main")
	git(t, origin, "add", "-A")
	git(t, origin, "commit", "-q", "-m", "base")
	git(t, base, "clone", "-q", origin, f.clone)
	write(t, filepath.Join(origin, "pr.txt"), "from the pull request", 0o644)
	git(t, origin, "add", "-A")
	git(t, origin, "commit", "-q", "-m", "change")
	f.sha = git(t, origin, "rev-parse", "HEAD")
	git(t, origin, "update-ref", "refs/pull/7/head", f.sha)
	if err := os.Mkdir(f.tmp, 0o755); err != nil {
		t.Fatal(err)
	}

	write(t, filepath.Join(f.bin, "uname"), "#!/bin/sh\n[ \"$1\" = -m ] && echo arm64 || echo \"${FAKE_OS:-Darwin}\"\n", 0o755)
	write(t, filepath.Join(f.bin, "sw_vers"), "#!/bin/sh\necho 27.0\n", 0o755)
	write(t, filepath.Join(f.bin, "gh"), `#!/bin/sh
echo "gh $*" >>"$CALLS"
case "$1 $2" in
  "repo view") echo acme/demo ;;
  "pr view") printf 'OPEN\t%s\t%s\n' "${FAKE_FORK:-false}" "$FAKE_SHA" ;;
  "api --method") exit "${FAKE_POST_EXIT:-0}" ;;
  *) exit 1 ;;
esac
`, 0o755)
	write(t, filepath.Join(f.bin, "go"), `#!/bin/sh
[ "$1" = env ] && { echo go1.99; exit 0; }
echo "go $1 pr=$(cat pr.txt 2>/dev/null) token=${GITHUB_TOKEN:-none}" >>"$CALLS"
[ "$1" = "${FAKE_FAIL:-}" ] && exit 1
exit 0
`, 0o755)
	return f
}

func (f fixture) run(t *testing.T, env []string, args ...string) (int, string, string) {
	t.Helper()
	cmd := exec.Command(filepath.Join(f.clone, "scripts", "test-macos.sh"), args...)
	cmd.Dir = f.clone
	cmd.Env = append(append(os.Environ(), gitEnv...),
		"PATH="+f.bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"TMPDIR="+f.tmp, "CALLS="+f.log, "FAKE_SHA="+f.sha, "GITHUB_TOKEN=not-for-tests")
	cmd.Env = append(cmd.Env, env...)
	out, err := cmd.CombinedOutput()
	code := 0
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		code = exit.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	calls, _ := os.ReadFile(f.log)

	if strings.Contains(string(out), "getcwd") {
		t.Errorf("cleanup removed the folder it was in:\n%s", out)
	}
	if left, _ := os.ReadDir(f.tmp); len(left) != 0 {
		t.Errorf("temporary files left behind: %v", left)
	}
	if trees := git(t, f.clone, "worktree", "list"); strings.Contains(trees, "\n") {
		t.Errorf("worktree left behind:\n%s", trees)
	}
	return code, string(out), string(calls)
}

func TestMacOSRunResults(t *testing.T) {
	for name, tc := range map[string]struct {
		env    []string
		args   []string
		code   int
		posted string
	}{
		"passed, not posted":    {args: []string{"7"}},
		"passed, posted":        {args: []string{"7", "--post"}, posted: "state=success"},
		"tests failed, posted":  {env: []string{"FAKE_FAIL=test"}, args: []string{"7", "--post"}, code: 1, posted: "state=failure"},
		"vet failed, posted":    {env: []string{"FAKE_FAIL=vet"}, args: []string{"--post", "7"}, code: 1, posted: "state=failure"},
		"posting itself failed": {env: []string{"FAKE_POST_EXIT=1"}, args: []string{"7", "--post"}, code: 2, posted: "state=success"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			code, out, calls := f.run(t, tc.env, tc.args...)
			if code != tc.code {
				t.Fatalf("exit %d, want %d\n%s", code, tc.code, out)
			}
			for _, step := range []string{"vet", "test"} {
				if want := "go " + step + " pr=from the pull request token=none"; !strings.Contains(calls, want) {
					t.Errorf("missing %q in:\n%s", want, calls)
				}
			}
			if tc.posted == "" && strings.Contains(calls, "gh api") {
				t.Errorf("posted without --post:\n%s", calls)
			}
			status := "repos/acme/demo/statuses/" + f.sha
			if tc.posted != "" && (!strings.Contains(calls, status) || !strings.Contains(calls, tc.posted)) {
				t.Errorf("want %s on %s in:\n%s", tc.posted, status, calls)
			}
		})
	}
}

func TestMacOSRunRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		env  []string
		args []string
		want string
	}{
		"fork":           {env: []string{"FAKE_FORK=true"}, args: []string{"7", "--post"}, want: "fork"},
		"head has moved": {env: []string{"FAKE_SHA=" + strings.Repeat("a", 40)}, args: []string{"7", "--post"}, want: "moved"},
		"not macOS":      {env: []string{"FAKE_OS=Linux"}, args: []string{"7", "--post"}, want: "macOS"},
		"no number":      {args: []string{"--post"}, want: "usage"},
		"not a number":   {args: []string{"7;id"}, want: "usage"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			code, out, calls := newFixture(t).run(t, tc.env, tc.args...)
			if code != 2 || !strings.Contains(out, tc.want) {
				t.Errorf("exit %d, output %q; want exit 2 mentioning %q", code, out, tc.want)
			}
			if strings.Contains(calls, "go ") || strings.Contains(calls, "gh api") {
				t.Errorf("ran or posted something after refusing:\n%s", calls)
			}
		})
	}
}
