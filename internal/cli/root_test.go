package cli_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/stand-sure-org/repokeel/internal/cli"
	"github.com/stand-sure-org/repokeel/internal/output"
)

func TestRootCmdVersionAndUsageErrors(t *testing.T) {
	cmd := cli.NewRootCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"--version"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("--version failed: %v", err)
	}
	if !strings.Contains(out.String(), "repokeel version") {
		t.Fatalf("unexpected version output: %q", out.String())
	}

	// Unknown flag should return ExitUsage (2)
	cmd = cli.NewRootCmd()
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs([]string{"--no-such-flag"})
	err := cmd.Execute()
	if output.CodeFromError(err) != output.ExitUsage {
		t.Fatalf("unknown flag exit code=%d (err=%v), want %d", output.CodeFromError(err), err, output.ExitUsage)
	}

	// audit without --org / REPOKEEL_ORG / config.yaml must return ExitUsage (2)
	t.Setenv("REPOKEEL_ORG", "")
	t.Setenv("REPOKEEL_CONFIG", t.TempDir()+"/nonexistent.yaml")
	cmd = cli.NewRootCmd()
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs([]string{"audit"})
	err = cmd.Execute()
	if output.CodeFromError(err) != output.ExitUsage {
		t.Fatalf("audit without org exit code=%d (err=%v), want %d", output.CodeFromError(err), err, output.ExitUsage)
	}
}

func TestHooksInstallGlobalDryRunJSONCleanStdout(t *testing.T) {
	cmd := cli.NewRootCmd()
	var stdout, stderr bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs([]string{"hooks", "install-global", "--hooks-dir", t.TempDir(), "--dry-run", "--json"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("hooks install-global --dry-run --json failed: %v", err)
	}
	got := strings.TrimSpace(stdout.String())
	if !strings.HasPrefix(got, "{") || !strings.HasSuffix(got, "}") {
		t.Fatalf("stdout must be pure JSON in --json mode, got:\n%s", got)
	}
}
