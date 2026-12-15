package hooks_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stand-sure-org/repokeel/internal/execx"
	"github.com/stand-sure-org/repokeel/internal/hooks"
	"github.com/stand-sure-org/repokeel/internal/output"
)

func TestInstallGlobalRefusesAgentAndNonTTY(t *testing.T) {
	target := filepath.Join(t.TempDir(), "hooks")

	// 1. Agent env var -> ExitPolicyRefused (6), zero writes
	var out bytes.Buffer
	_, err := hooks.InstallGlobal(hooks.InstallGlobalOptions{
		TargetDir: target,
		Getenv: func(k string) string {
			if k == "CLAUDECODE" {
				return "1"
			}
			return ""
		},
		IsTTY: func() bool { return true },
		In:    strings.NewReader("y\n"),
		Out:   &out,
	})
	if output.CodeFromError(err) != output.ExitPolicyRefused {
		t.Fatalf("expected ExitPolicyRefused (6) for CLAUDECODE, got err=%v code=%d", err, output.CodeFromError(err))
	}
	if _, statErr := os.Stat(target); !os.IsNotExist(statErr) {
		t.Fatalf("expected zero writes when refused, but %s exists", target)
	}

	// 2. Non-TTY stdin -> ExitPolicyRefused (6), zero writes
	_, err = hooks.InstallGlobal(hooks.InstallGlobalOptions{
		TargetDir: target,
		Getenv:    func(string) string { return "" },
		IsTTY:     func() bool { return false },
		In:        strings.NewReader("y\n"),
		Out:       &out,
	})
	if output.CodeFromError(err) != output.ExitPolicyRefused {
		t.Fatalf("expected ExitPolicyRefused (6) for non-TTY, got err=%v code=%d", err, output.CodeFromError(err))
	}

	// 3. --print-commands works even for agent/non-TTY and performs zero writes
	out.Reset()
	res, err := hooks.InstallGlobal(hooks.InstallGlobalOptions{
		TargetDir:     target,
		PrintCommands: true,
		Getenv:        func(k string) string { return "1" },
		IsTTY:         func() bool { return false },
		Out:           &out,
	})
	if err != nil || !res.Skipped {
		t.Fatalf("PrintCommands failed: res=%+v err=%v", res, err)
	}
	if !strings.Contains(out.String(), "repokeel hooks install-global") {
		t.Fatalf("expected human command guidance in output: %s", out.String())
	}

	// 4. Interactive human TTY + "y" installs templates with 0755 permissions
	out.Reset()
	res, err = hooks.InstallGlobal(hooks.InstallGlobalOptions{
		TargetDir: target,
		Getenv:    func(string) string { return "" },
		IsTTY:     func() bool { return true },
		In:        strings.NewReader("y\n"),
		Out:       &out,
	})
	if err != nil {
		t.Fatalf("interactive install failed: %v", err)
	}
	if len(res.Written) == 0 {
		t.Fatal("expected written files > 0")
	}

	// Subsequent diff should be completely clean
	diffs, err := hooks.DiffGlobal(target)
	if err != nil {
		t.Fatal(err)
	}
	if len(diffs) != 0 {
		t.Fatalf("expected 0 diffs after install, got %d: %+v", len(diffs), diffs)
	}
}

func TestInstallRepoUsesIsolatedGitConfigEnv(t *testing.T) {
	ctx := context.Background()
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, ".pre-commit-config.yaml"), []byte("repos: []\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	fake := &execx.FakeRunner{
		Handler: func(_ context.Context, call execx.Call) (execx.Result, error) {
			if call.Name != "pre-commit" {
				t.Fatalf("expected pre-commit binary, got %s", call.Name)
			}
			envMap := make(map[string]string)
			for _, kv := range call.Env {
				k, v, _ := strings.Cut(kv, "=")
				envMap[k] = v
			}
			if envMap["GIT_CONFIG_COUNT"] != "1" || envMap["GIT_CONFIG_KEY_0"] != "core.hooksPath" || envMap["GIT_CONFIG_VALUE_0"] != "" {
				t.Fatalf("missing isolated GIT_CONFIG_* env: %v", call.Env)
			}
			return execx.Result{Stdout: "pre-commit installed"}, nil
		},
	}

	res, err := hooks.InstallRepo(ctx, fake, repo, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.HookTypes) != 3 {
		t.Fatalf("expected 3 default hook types, got %v", res.HookTypes)
	}
}

func TestDoctorHealthyOnInstalledTempDir(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	hooksDir := filepath.Join(home, ".config", "git", "hooks")
	gitignore := filepath.Join(home, ".gitignore_global")
	if err := os.WriteFile(gitignore, []byte(".DS_Store\n.idea/\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Install canonical hooks into temp home
	var out bytes.Buffer
	if _, err := hooks.InstallGlobal(hooks.InstallGlobalOptions{
		TargetDir: hooksDir,
		Getenv:    func(string) string { return "" },
		IsTTY:     func() bool { return true },
		In:        strings.NewReader("y\n"),
		Out:       &out,
	}); err != nil {
		t.Fatal(err)
	}

	fake := &execx.FakeRunner{
		Handler: func(_ context.Context, call execx.Call) (execx.Result, error) {
			if call.Name == "git" && strings.Join(call.Args, " ") == "config --global --get core.hooksPath" {
				return execx.Result{Stdout: hooksDir + "\n"}, nil
			}
			if call.Name == "gitleaks" {
				return execx.Result{Stdout: "gitleaks version 8.30.1\n"}, nil
			}
			return execx.Result{}, nil
		},
	}

	rep, err := hooks.RunDoctor(ctx, fake, hooks.DoctorOptions{
		HomeDir:         home,
		GlobalHooksDir:  hooksDir,
		GitignoreGlobal: gitignore,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Healthy {
		t.Fatalf("expected Healthy=true, got %+v", rep)
	}
}
