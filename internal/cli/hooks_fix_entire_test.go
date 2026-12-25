package cli_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestHooksFixEntireIsDryRunUntilApply(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "demo")
	for _, d := range []string{".git", ".entire"} {
		if err := os.MkdirAll(filepath.Join(repo, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	local := filepath.Join(repo, ".entire", "settings.local.json")
	if err := os.WriteFile(local, []byte(`{"enabled":true}`), 0o600); err != nil {
		t.Fatal(err)
	}

	out, err := runCLI("", "hooks", "fix-entire", root)
	if err != nil {
		t.Fatalf("dry run: %v\n%s", err, out)
	}
	if !strings.Contains(out, "would set sign_checkpoint_commits=false") || !strings.Contains(out, repo) {
		t.Errorf("dry run output:\n%s", out)
	}
	if data, _ := os.ReadFile(local); string(data) != `{"enabled":true}` {
		t.Fatalf("dry run wrote %s", data)
	}

	out, err = runCLI("", "hooks", "fix-entire", "--apply", root)
	if err != nil {
		t.Fatalf("apply: %v\n%s", err, out)
	}
	if data, _ := os.ReadFile(local); !strings.Contains(string(data), `"sign_checkpoint_commits": false`) {
		t.Fatalf("apply did not write the setting: %s", data)
	}

	out, _ = runCLI("", "hooks", "fix-entire", root)
	if !strings.Contains(out, "nothing to fix") {
		t.Errorf("second run output:\n%s", out)
	}
}

func TestHooksFolderScansHonourSkipRepos(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "vendored")
	for _, args := range [][]string{
		{"init", "-q", repo},
		{"-C", repo, "config", "--local", "remote.origin.url", "https://github.com/Upstream/Vendored.git"},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	if err := os.MkdirAll(filepath.Join(repo, ".entire"), 0o755); err != nil {
		t.Fatal(err)
	}
	local := filepath.Join(repo, ".entire", "settings.local.json")
	if err := os.WriteFile(local, []byte(`{"enabled":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(cfg, []byte("hooks:\n  skip_repos: [upstream/vendored]\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	out, err := runCLI("", "--config", cfg, "hooks", "fix-entire", "--apply", root)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "[skip]") || !strings.Contains(out, "nothing to fix (0 Entire clone(s) checked)") {
		t.Errorf("fix-entire output:\n%s", out)
	}
	if data, _ := os.ReadFile(local); string(data) != `{"enabled":true}` {
		t.Fatalf("wrote to a skipped repo: %s", data)
	}

	out, _ = runCLI("", "--config", cfg, "hooks", "doctor", "--spec-guard-settings", filepath.Join(root, "none.json"), root)
	if !strings.Contains(out, "Skipped (hooks.skip_repos): ") || strings.Contains(out, "sign_checkpoint_commits") {
		t.Errorf("doctor output:\n%s", out)
	}
}
