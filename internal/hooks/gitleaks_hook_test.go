package hooks_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stand-sure-org/repokeel/internal/execx"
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

func TestGitleaksHookIssues(t *testing.T) {
	const (
		upstream = "https://github.com/gitleaks/gitleaks"
		unstaged = "doesn't scan the changes being committed"
		names    = "pass_filenames: false"
		docker   = "can't read a git worktree"
	)
	for _, tc := range []struct {
		name, repo, hook, want string
	}{
		{"detect reads history", "local", `{id: gitleaks, entry: gitleaks, args: [detect, --baseline-path, gitleaks-report.json]}`, unstaged},
		{"plain protect", "local", `{id: gitleaks, entry: gitleaks, args: [protect]}`, unstaged},
		{"docker entry override", upstream, `{id: gitleaks-docker, entry: zricethezav/gitleaks protect}`, unstaged},
		{"tagged image", "local", `{id: secrets, language: docker_image, entry: "ghcr.io/gitleaks/gitleaks:v8.24.2 detect"}`, unstaged},
		{"git without --staged", "local", `{id: secrets, entry: gitleaks --no-banner git}`, unstaged},
		{"flag with a value first", "local", `{id: secrets, entry: gitleaks --config x.toml detect}`, unstaged},
		{"inside a shell", "local", `{id: gitleaks, entry: bash, args: [-c, "gitleaks detect -v"]}`, unstaged},

		{"git --staged given file names", "local", `{id: gitleaks, entry: gitleaks, args: [git, --staged, --redact]}`, names},
		{"file names asked for", "local", `{id: gitleaks, entry: gitleaks git --staged, pass_filenames: true}`, names},
		{"upstream system hook", upstream, `{id: gitleaks-system}`, names},

		{"upstream docker hook", upstream, `{id: gitleaks-docker}`, docker},
		{"own docker hook", "local", `{id: secrets, language: docker_image, entry: zricethezav/gitleaks git --staged, pass_filenames: false}`, docker},

		{"upstream default", upstream, `{id: gitleaks}`, ""},
		{"upstream default, .git URL", upstream + ".git", `{id: gitleaks, args: [--no-banner]}`, ""},
		{"git --staged", "local", `{id: gitleaks, entry: gitleaks, args: [git, --staged, --redact], pass_filenames: false}`, ""},
		{"shell ignores the names", "local", `{id: gitleaks, entry: bash, args: [-c, "gitleaks git --staged"]}`, ""},
		{"protect ignores the names", "local", `{id: gitleaks, entry: gitleaks protect --staged}`, ""},
		{"detect on files", "local", `{id: gitleaks, entry: gitleaks detect --no-git}`, ""},
		{"install check", "local", `{id: gitleaks-check, entry: bash, args: [-c, "command -v gitleaks >/dev/null || exit 1"]}`, ""},
		{"other docker hook", "local", `{id: hadolint, language: docker_image, entry: hadolint/hadolint}`, ""},
		{"other hook", "local", `{id: shellcheck, entry: shellcheck}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), ".pre-commit-config.yaml")
			body := "repos:\n  - repo: " + tc.repo + "\n    hooks:\n      - " + tc.hook + "\n"
			if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := hooks.GitleaksHookIssues(p)
			if err != nil {
				t.Fatal(err)
			}
			if tc.want == "" && len(got) != 0 {
				t.Fatalf("got %q, want no issue", got)
			}
			if tc.want != "" && (len(got) != 1 || !strings.Contains(got[0], tc.want)) {
				t.Fatalf("got %q, want one issue containing %q", got, tc.want)
			}
		})
	}
}

// TestGitleaksConfigIssue uses the real gitleaks: the point of the check is what
// gitleaks does with a config, not what the file looks like.
func TestGitleaksConfigIssue(t *testing.T) {
	if _, err := exec.LookPath("gitleaks"); err != nil {
		t.Skip("gitleaks not available")
	}
	const ruleless, broken = "misses", "can't load"
	for name, tc := range map[string]struct {
		files map[string]string
		want  string
	}{
		"no config":           {nil, ""},
		"defaults extended":   {map[string]string{".gitleaks.toml": "[extend]\nuseDefault = true\n"}, ""},
		"defaults via a file": {map[string]string{".gitleaks.toml": "[extend]\npath = \"base.toml\"\n", "base.toml": "[extend]\nuseDefault = true\n"}, ""},
		"only an allowlist":   {map[string]string{".gitleaks.toml": "[allowlist]\npaths = ['tests/']\n"}, ruleless},
		"only its own rule":   {map[string]string{".gitleaks.toml": "[[rules]]\nid = \"a\"\nregex = 'zzz'\n"}, ruleless},
		"empty":               {map[string]string{".gitleaks.toml": ""}, ruleless},
		"invalid":             {map[string]string{".gitleaks.toml": "x = [\n"}, broken},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			for file, body := range tc.files {
				if err := os.WriteFile(filepath.Join(dir, file), []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			got := hooks.GitleaksConfigIssue(context.Background(), execx.OSRunner{}, dir)
			if (got == "") != (tc.want == "") || !strings.Contains(got, tc.want) {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestDoctorFlagsRulelessGitleaksConfig(t *testing.T) {
	repo := doctorRepo(t)
	if err := os.WriteFile(filepath.Join(repo, ".gitleaks.toml"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	base := doctorRunner("")
	for exitCode, want := range map[int]string{0: "misses", 1: "can't load", 3: "", -1: ""} {
		runner := &execx.FakeRunner{Handler: func(ctx context.Context, call execx.Call) (execx.Result, error) {
			if call.Name == "gitleaks" && len(call.Args) > 0 && call.Args[0] == "stdin" {
				if filepath.Base(call.Dir) != filepath.Base(repo) || !strings.Contains(call.Stdin, "ghp_") {
					t.Errorf("unexpected probe: dir %q, stdin %q", call.Dir, call.Stdin)
				}
				return execx.Result{ExitCode: exitCode}, os.ErrNotExist
			}
			return base.Handler(ctx, call)
		}}
		st := runRepoDoctor(t, runner, repo, "/home/x/.config/git/hooks")
		if got := hasIssue(st, ".gitleaks.toml"); got != (want != "") || (want != "" && !hasIssue(st, want)) {
			t.Errorf("exit %d: got %v, want %q", exitCode, st.Issues, want)
		}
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
