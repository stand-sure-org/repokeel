package cli_test

import (
	"os"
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
