package hooks_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stand-sure-org/repokeel/internal/hooks"
)

// TestGitleaksHookNeverStandsAside runs the real hook with a stand-in gitleaks
// that always finds a leak. A repo's own gitleaks hook must not replace the scan:
// `gitleaks detect` and a plain `gitleaks protect` don't read staged changes.
func TestGitleaksHookNeverStandsAside(t *testing.T) {
	for _, bin := range []string{"git", "bash"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skip(bin + " not available")
		}
	}
	hook, err := filepath.Abs("templates/pre-commit.d/20-gitleaks")
	if err != nil {
		t.Fatal(err)
	}
	for name, repoHook := range map[string]struct{ id, entry string }{
		"no config":           {},
		"history scan":        {"gitleaks", "gitleaks detect"},
		"unstaged scan":       {"gitleaks-docker", "zricethezav/gitleaks protect"},
		"only checks install": {"gitleaks-check", "which gitleaks"},
		"staged scan":         {"gitleaks", "gitleaks git --staged"},
	} {
		t.Run(name, func(t *testing.T) {
			dir, bin := t.TempDir(), t.TempDir()
			env := []string{
				"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH"),
				"HOME=" + t.TempDir(),
				"GIT_CONFIG_GLOBAL=" + os.DevNull,
				"GIT_CONFIG_NOSYSTEM=1",
			}
			run := func(name string, args ...string) (string, error) {
				cmd := exec.Command(name, args...)
				cmd.Dir, cmd.Env = dir, env
				out, err := cmd.CombinedOutput()
				return string(out), err
			}
			if out, err := run("git", "init", "-q"); err != nil {
				t.Fatalf("git init: %v\n%s", err, out)
			}
			writeExec(t, filepath.Join(bin, "gitleaks"), "#!/bin/sh\necho \"scan: $*\"\nexit 1\n")
			if repoHook.id != "" {
				config := "repos:\n  - repo: local\n    hooks:\n      - id: " + repoHook.id + "\n        entry: " + repoHook.entry + "\n"
				if err := os.WriteFile(filepath.Join(dir, ".pre-commit-config.yaml"), []byte(config), 0o600); err != nil {
					t.Fatal(err)
				}
				writeExec(t, filepath.Join(dir, ".git", "hooks", "pre-commit"), "#!/bin/sh\nexec pre-commit hook-impl\n")
			}

			out, err := run("bash", hook)
			if err == nil || !strings.Contains(out, "scan: git ") || !strings.Contains(out, "--staged") || !strings.Contains(out, "--redact") {
				t.Fatalf("want a refused commit from a redacted scan of staged changes, got err=%v\n%s", err, out)
			}

			env = append(env, "SKIP=gitleaks")
			if out, err := run("bash", hook); err != nil || out != "" {
				t.Fatalf("SKIP=gitleaks: err=%v\n%s", err, out)
			}
		})
	}
}

func TestUnstagedGitleaksHooks(t *testing.T) {
	const upstream = "https://github.com/gitleaks/gitleaks"
	for _, tc := range []struct {
		name, repo, hook string
		want             bool
	}{
		{"detect reads history", "local", `{id: gitleaks, entry: gitleaks, args: [detect, --baseline-path, gitleaks-report.json]}`, true},
		{"plain protect", "local", `{id: gitleaks, entry: gitleaks, args: [protect]}`, true},
		{"docker entry override", upstream, `{id: gitleaks-docker, entry: zricethezav/gitleaks protect}`, true},
		{"git without --staged", "local", `{id: secrets, entry: gitleaks --no-banner git}`, true},
		{"inside a shell", "local", `{id: gitleaks, entry: bash, args: [-c, "gitleaks detect -v"]}`, true},
		{"upstream default", upstream, `{id: gitleaks}`, false},
		{"git --staged", "local", `{id: gitleaks, entry: gitleaks, args: [git, --staged, --redact]}`, false},
		{"protect --staged", "local", `{id: gitleaks, entry: gitleaks protect --staged}`, false},
		{"detect on files", "local", `{id: gitleaks, entry: gitleaks detect --no-git}`, false},
		{"install check", "local", `{id: gitleaks-check, entry: bash, args: [-c, "command -v gitleaks >/dev/null || exit 1"]}`, false},
		{"other hook", "local", `{id: shellcheck, entry: shellcheck}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), ".pre-commit-config.yaml")
			body := "repos:\n  - repo: " + tc.repo + "\n    hooks:\n      - " + tc.hook + "\n"
			if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := hooks.UnstagedGitleaksHooks(p)
			if err != nil || (len(got) == 1) != tc.want {
				t.Fatalf("got %v, err %v, want flagged=%v", got, err, tc.want)
			}
		})
	}
}

func TestDoctorFlagsUnstagedGitleaksHook(t *testing.T) {
	repo := doctorRepo(t)
	config := "repos:\n  - repo: local\n    hooks:\n      - {id: gitleaks, entry: gitleaks, args: [detect]}\n"
	if err := os.WriteFile(filepath.Join(repo, ".pre-commit-config.yaml"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	st := runRepoDoctor(t, doctorRunner(""), repo, "/home/x/.config/git/hooks")
	if !hasIssue(st, "doesn't scan the changes being committed") {
		t.Fatalf("expected a gitleaks issue, got %v", st.Issues)
	}
}
